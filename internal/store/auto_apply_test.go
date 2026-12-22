package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// A log from before the rule "all" is rebuilt with every row, stays
// append-only, and takes the new kinds of target.
func TestTheGardenAutoLogIsRebuiltWithItsRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddPerson("alice"); err != nil {
		t.Fatal(err)
	}
	o, err := st.CreateOrg("person:1", "Alpha", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`DROP TABLE garden_auto_log`,
		`CREATE TABLE garden_auto_log(
  id INTEGER PRIMARY KEY,
  org_id INTEGER NOT NULL REFERENCES orgs(id) ON DELETE RESTRICT,
  rule TEXT NOT NULL, note_id INTEGER NOT NULL, project TEXT NOT NULL,
  target_kind TEXT NOT NULL CHECK(target_kind IN ('criterion','ghost','regression')),
  target_id TEXT NOT NULL,
  before TEXT NOT NULL DEFAULT '', after TEXT NOT NULL DEFAULT '',
  enabled_by INTEGER NOT NULL, created_at TEXT NOT NULL,
  undone_at TEXT NOT NULL DEFAULT '', undone_by INTEGER NOT NULL DEFAULT 0)`,
		`INSERT INTO garden_auto_log(id,org_id,rule,note_id,project,target_kind,target_id,after,enabled_by,created_at,undone_at,undone_by) VALUES(4,1,'description',77,'p','ghost','a.go','text',1,'2026-12-01T00:00:00Z','2026-12-02T00:00:00Z',1)`,
	} {
		if _, err := st.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()
	for i := 0; i < 2; i++ { // the second opening finds nothing to do
		if st, err = Open(path); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			st.Close()
		}
	}
	defer st.Close()
	log, err := st.GardenAutoLog(o.ID, 10)
	if err != nil || len(log) != 1 || log[0].ID != 4 || log[0].NoteID != 77 || log[0].UndoneAt == "" || log[0].UndoneBy != 1 || log[0].After != "text" {
		t.Fatalf("log = %+v %v", log, err)
	}
	if _, err := st.RecordGardenAuto(GardenAuto{OrgID: o.ID, Rule: GardenRuleAll, NoteID: 78, Project: "p", TargetKind: "merge", TargetID: "KN-1", EnabledBy: 1, Undo: `{"x":1}`}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordGardenAuto(GardenAuto{OrgID: o.ID, Rule: GardenRuleAll, NoteID: 78, Project: "p", TargetKind: "note", TargetID: "KN-1", EnabledBy: 1}); err == nil {
		t.Error("a note was logged twice")
	}
	if _, err := st.db.Exec(`DELETE FROM garden_auto_log`); err == nil {
		t.Error("the log is no longer append-only")
	}
}

// Undoing a supersession returns every entry to where it stood, chains
// included, revokes the relation and refuses when something moved since.
func TestUndoSupersedeRestoresTheChain(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var ids []int64
	for _, title := range []string{"eins", "zwei", "drei"} {
		id, err := st.InsertKnowledge(Knowledge{Type: "note", Title: title, Body: title, Scope: scope.Axes{Project: "github.com/a/b"}, Person: "alice"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	who := RelationActor{Name: "alice", Via: "web"}
	if err := st.SupersedeKnowledge(ids[1], ids[:1], "alt", who); err != nil {
		t.Fatal(err)
	}
	links, err := st.SupersededLinks([]int64{ids[1]})
	if err != nil || len(links) != 2 {
		t.Fatalf("links = %+v %v", links, err)
	}
	if err := st.SupersedeKnowledge(ids[2], []int64{ids[1]}, "doppelt", who); err != nil {
		t.Fatal(err)
	}
	if err := st.UndoSupersede(ids[2], links, "zurück", who); err != nil {
		t.Fatal(err)
	}
	one, _ := st.KnowledgeByID(ids[0])
	two, _ := st.KnowledgeByID(ids[1])
	if one.Status != "superseded" || one.SupersededBy != ids[1] || two.Status != "active" || two.SupersededBy != 0 {
		t.Fatalf("after the undo: %s by %d, %s by %d", one.Status, one.SupersededBy, two.Status, two.SupersededBy)
	}
	rels, _ := st.RelationsOf(ids[2])
	for _, r := range rels {
		if r.State == RelActive {
			t.Errorf("the relation still stands: %+v", r)
		}
	}
	if err := st.UndoSupersede(ids[2], links, "zurück", who); !errors.Is(err, ErrApplyUndo) {
		t.Fatalf("second undo: %v", err)
	}
	if _, err := st.KnowledgeByID(99); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
