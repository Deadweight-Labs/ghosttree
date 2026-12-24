package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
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
	if err := st.CloseOutdatedProposal(id, 1, "alice (automatisch)", nil); err != nil {
		t.Fatal(err)
	}
	if k, _ := st.KnowledgeByID(id); k.Status != "deprecated" || k.Confidence != "staged" || k.Body != "Text" {
		t.Fatalf("closed: %+v", k)
	}
	if err := st.CloseOutdatedProposal(id, 1, "alice", nil); !errors.Is(err, ErrNotCurrent) {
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
	if err := st.CloseOutdatedProposal(id, 1, "alice", nil); !errors.Is(err, ErrNotCurrent) {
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

// Closing and its line in the log are one step, and so are reopening and the
// mark on that line: when the log cannot be written, the note stays as it was.
func TestClosingAndReopeningAreOneStepWithTheLog(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.AddPerson("alice"); err != nil {
		t.Fatal(err)
	}
	o, err := st.CreateOrg("person:1", "Alpha", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	id, err := st.InsertKnowledge(Knowledge{Type: "note", Title: "Vorschlag", Body: "Text", Scope: scope.Axes{Project: "github.com/a/b"}, Person: "alice", Confidence: "staged"})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(stmt string) {
		t.Helper()
		if _, err := st.DB().Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	status := func() string {
		t.Helper()
		k, err := st.KnowledgeByID(id)
		if err != nil {
			t.Fatal(err)
		}
		return k.Status
	}
	line := &GardenAuto{OrgID: o.ID, Rule: GardenRuleAll, NoteID: id, Project: "github.com/a/b", TargetKind: GardenAutoClosed, TargetID: "KN-1", After: ApplyOutdated, EnabledBy: 1}
	exec(`CREATE TRIGGER no_log BEFORE INSERT ON garden_auto_log BEGIN SELECT RAISE(ABORT, 'no log'); END`)
	if err := st.CloseOutdatedProposal(id, 1, "alice", line); err == nil || status() != "active" {
		t.Fatalf("closed without its log: %v, %s", err, status())
	}
	if h, _ := st.KnowledgeHistory(id); len(h) != 0 {
		t.Fatalf("the refused closing left a version: %+v", h)
	}
	exec(`DROP TRIGGER no_log`)
	if err := st.CloseOutdatedProposal(id, 1, "alice", line); err != nil || status() != "deprecated" {
		t.Fatalf("close: %v, %s", err, status())
	}
	exec(`CREATE TRIGGER no_mark BEFORE UPDATE ON garden_auto_log BEGIN SELECT RAISE(ABORT, 'no mark'); END`)
	if err := st.ReopenOutdatedProposal(id, 1, "alice"); err == nil || status() != "deprecated" {
		t.Fatalf("reopened without the mark: %v, %s", err, status())
	}
	exec(`DROP TRIGGER no_mark`)
	if err := st.ReopenOutdatedProposal(id, 1, "alice"); err != nil || status() != "active" {
		t.Fatalf("reopen: %v, %s", err, status())
	}
	if log, err := st.GardenAutoLog(o.ID, 10); err != nil || len(log) != 1 || log[0].UndoneAt == "" || log[0].UndoneBy != 1 {
		t.Fatalf("log = %+v %v", log, err)
	}
}

// Only a criterion that is not there says that nothing vanished. A read that
// fails says nothing about the proposal, which would be closed for it.
func TestAFailedReadIsNotAProofThatStillStands(t *testing.T) {
	const project = "github.com/a/b"
	for name, stmts := range map[string][]string{
		"criterion": {`ALTER TABLE request_criteria RENAME COLUMN state TO state_away`},
		"evidence": {`ALTER TABLE request_evidence RENAME TO evidence_away`, `CREATE TABLE request_evidence AS SELECT * FROM evidence_away`,
			`UPDATE request_evidence SET ref=NULL`},
	} {
		t.Run(name, func(t *testing.T) {
			st, err := Open(filepath.Join(t.TempDir(), "s.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			d, err := st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "Anmeldung", Scope: scope.Axes{Project: project}, Person: "alice"}, Criteria: []string{"Ein Link läuft ab"}})
			if err != nil {
				t.Fatal(err)
			}
			id := d.Criteria[0].ID
			if err := st.SetCriterionState(id, "met", requestdomain.Evidence{Kind: "commit", Ref: "deadbeef0001", Person: "alice"}); err != nil {
				t.Fatal(err)
			}
			if _, err := st.ReplaceVanishedEvidence(id+1, project, "deadbeef0002", "alice"); !errors.Is(err, ErrNotVanished) {
				t.Fatalf("a criterion that is not there: %v", err)
			}
			for _, stmt := range stmts {
				if _, err := st.DB().Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := st.ReplaceVanishedEvidence(id, project, "deadbeef0002", "alice"); err == nil || errors.Is(err, ErrNotVanished) {
				t.Fatalf("a failed read: %v", err)
			}
		})
	}
}
