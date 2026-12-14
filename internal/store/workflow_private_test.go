package store

import (
	"context"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/snapshot"
)

// REQ-833, AC-833.10: a staged note of a workflow is read by its owner alone,
// and a note without a result row (the mark is written after the note) or with
// an unreadable one is read by nobody. A snapshot belongs to every reader of the
// project, so it carries only the notes that are everybody's.
func TestWorkflowNotesFromPrivateSessionsAreHeldAndLeftOutOfSnapshots(t *testing.T) {
	s, err := Open(t.TempDir() + "/private.db")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	conn, err := s.DB().Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	for _, q := range []string{
		`PRAGMA foreign_keys=OFF`,
		`INSERT INTO knowledge(id,type,title,body,project,confidence,status,origin,person,harness,created_at,updated_at) VALUES
			(10,'note','[Workflow] private','b','p','staged','active','distilled','x','workflow','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z'),
			(11,'note','[Workflow] public','b','p','staged','active','distilled','x','workflow','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z'),
			(12,'note','[Workflow] no row','b','p','staged','active','distilled','x','workflow','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z'),
			(13,'note','plain','b','p','trusted','active','human','x','','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
		`INSERT INTO workflow_run_results(run_id,project,kind,state,note_id,created_at,owner) VALUES
			(1,'p','idea','rejected',10,'2026-01-01T00:00:00Z',5),(1,'p','idea','proposed',11,'2026-01-01T00:00:00Z',0)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	// Whatever the state of the result: a rejected private proposal is still its owner's; no row: nobody's.
	for id, want := range map[int64]int64{10: 5, 11: 0, 12: -1} {
		if got := s.workflowNoteOwner(id); got != want {
			t.Errorf("owner of note %d = %d, want %d", id, got, want)
		}
	}
	for _, tc := range []struct {
		id     int64
		viewer int64
		held   bool
	}{{10, 5, false}, {10, 6, true}, {11, 6, false}, {12, 5, true}, {12, 0, true}} {
		k, err := s.KnowledgeByID(tc.id)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.workflowNoteHeldFrom(k, tc.viewer); got != tc.held {
			t.Errorf("note %d for %d: held = %v, want %v", tc.id, tc.viewer, got, tc.held)
		}
	}
	entries, err := captureContextEntries(ctx, conn, "p", snapshot.SchemaVersion, snapshot.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, e := range entries {
		if e.Domain == "knowledge" {
			keys = append(keys, e.Key)
		}
	}
	if len(keys) != 2 || keys[0] != "11" || keys[1] != "13" {
		t.Errorf("knowledge in the snapshot: %v, want the public proposal and the plain note only", keys)
	}
}

// A check-in note shows a viewer the counts they may read: the shared ones and
// their own, never those of somebody else's private sessions; the insights count
// the shared ones only.
func TestCheckinCountsAreSummedPerOwnerAndPerViewer(t *testing.T) {
	s, err := Open(t.TempDir() + "/checkin.db")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, in := range []WorkflowCheckinInput{
		{Project: "p", SubjectKind: CheckinPR, SubjectID: "1", RunID: 4, Owner: 0, Captured: 2, Done: 1, New: 1},
		{Project: "p", SubjectKind: CheckinPR, SubjectID: "1", RunID: 4, Owner: 5, Captured: 10, Done: 10, New: 10},
	} {
		if err := s.RecordWorkflowCheckin(in); err != nil {
			t.Fatal(err)
		}
	}
	other, _ := s.WorkflowCheckinOf("p", CheckinPR, "1", 6)
	mine, _ := s.WorkflowCheckinOf("p", CheckinPR, "1", 5)
	if other.Captured != 2 || other.Done != 1 || mine.Captured != 12 || mine.Done != 11 {
		t.Fatalf("counts: other %+v, owner %+v", other, mine)
	}
}
