package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// REQ-918: an outdated proposal is closed and opened again as one step each, and
// neither touches a note that somebody decided meanwhile.
func TestAnOutdatedProposalIsClosedAndReopened(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	id, err := st.InsertKnowledge(Knowledge{Type: "note", Title: "Vorschlag", Body: "Text", Scope: scope.Axes{Project: "github.com/a/b"}, Person: "alice", Confidence: "staged"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ReopenOutdatedProposal(id, 1, "alice"); !errors.Is(err, ErrApplyUndo) {
		t.Fatalf("reopened an open note: %v", err)
	}
	if err := st.CloseOutdatedProposal(id, 1, "alice (automatisch)"); err != nil {
		t.Fatal(err)
	}
	if k, _ := st.KnowledgeByID(id); k.Status != "deprecated" || k.Confidence != "staged" || k.Body != "Text" {
		t.Fatalf("closed: %+v", k)
	}
	if err := st.CloseOutdatedProposal(id, 1, "alice"); !errors.Is(err, ErrNotCurrent) {
		t.Fatalf("closed twice: %v", err)
	}
	if err := st.ReopenOutdatedProposal(id, 1, "alice"); err != nil {
		t.Fatal(err)
	}
	if k, _ := st.KnowledgeByID(id); k.Status != "active" || k.Confidence != "staged" {
		t.Fatalf("reopened: %+v", k)
	}
	if err := st.UpdateKnowledgeBy(id, map[string]string{"confidence": "verified", "confirmed_by": "alice"}, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := st.CloseOutdatedProposal(id, 1, "alice"); !errors.Is(err, ErrNotCurrent) {
		t.Fatalf("closed a confirmed note: %v", err)
	}
}

// The log as #387 left it takes the new target kind after the update and keeps
// its rows, the backlog mark included. A closed proposal does not use up the day.
func TestTheGardenAutoLogTakesClosedProposalsAfterTheUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "387.db")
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
  id INTEGER PRIMARY KEY, org_id INTEGER NOT NULL REFERENCES orgs(id) ON DELETE RESTRICT,
  rule TEXT NOT NULL, note_id INTEGER NOT NULL, project TEXT NOT NULL,
  target_kind TEXT NOT NULL CHECK(target_kind IN ('criterion','ghost','regression','criterion_met','merge','stale','note','correction')),
  target_id TEXT NOT NULL, before TEXT NOT NULL DEFAULT '', after TEXT NOT NULL DEFAULT '',
  enabled_by INTEGER NOT NULL, created_at TEXT NOT NULL,
  undone_at TEXT NOT NULL DEFAULT '', undone_by INTEGER NOT NULL DEFAULT 0, undo TEXT NOT NULL DEFAULT '', backlog INTEGER NOT NULL DEFAULT 0)`,
		`INSERT INTO garden_auto_log(id,org_id,rule,note_id,project,target_kind,target_id,enabled_by,created_at,undo,backlog) VALUES(9,1,'all',77,'p','correction','KN-3',1,'2026-12-22T00:00:00Z','{"version":4}',1)`,
	} {
		if _, err := st.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()
	if st, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	log, err := st.GardenAutoLog(o.ID, 10)
	if err != nil || len(log) != 1 || log[0].ID != 9 || log[0].Undo != `{"version":4}` || !log[0].Backlog {
		t.Fatalf("log = %+v %v", log, err)
	}
	if _, err := st.RecordGardenAuto(GardenAuto{OrgID: o.ID, Rule: GardenRuleAll, NoteID: 78, Project: "p", TargetKind: GardenAutoClosed, TargetID: "KN-78", After: ApplyOutdated, EnabledBy: 1}); err != nil {
		t.Fatal(err)
	}
	if n, err := st.GardenAutoCountSince("p", time.Now().Add(-time.Hour)); err != nil || n != 0 {
		t.Fatalf("counted %d %v", n, err)
	}
}
