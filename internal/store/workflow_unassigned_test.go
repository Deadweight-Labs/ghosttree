package store

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// REQ-881, review of PR #377: a session is read from its newest end; the daily
// look keeps what it owes with the earlier bound and drops what it read; what
// any subject read of a session comes back per subject, with the first look of
// the daily one.
func TestTheDailyLookStoreKeepsTheNewestLinesAndWhatIsOwed(t *testing.T) {
	st := turnsStore(t)
	const p = "github.com/dw/turns"
	sid, err := st.UpsertSession(Session{Harness: "claude-code", ExternalID: "tail", Scope: scope.Axes{Project: p}})
	if err != nil {
		t.Fatal(err)
	}
	if last, err := st.SessionLastSeq(sid); err != nil || last != -1 {
		t.Fatalf("empty session: %d %v", last, err)
	}
	var chunks []Chunk
	for i := 1; i <= 7; i++ {
		chunks = append(chunks, Chunk{Seq: i, Role: "user", Text: "x", Raw: `{"type":"user","message":{"role":"user","content":"x"}}`})
	}
	if err := st.AppendChunks(sid, chunks); err != nil {
		t.Fatal(err)
	}
	if last, err := st.SessionLastSeq(sid); err != nil || last != 7 {
		t.Fatalf("last line: %d %v", last, err)
	}
	page, err := st.ReadSessionBefore(sid, 8, 3)
	if err != nil || len(page) != 3 || page[0].Seq != 5 || page[2].Seq != 7 || page[0].Raw == "" {
		t.Fatalf("newest page: %+v %v", page, err)
	}
	if page, _ := st.ReadSessionBefore(sid, 5, 10); len(page) != 4 || page[0].Seq != 1 {
		t.Fatalf("older page: %+v", page)
	}

	if err := st.SetUnassignedPending(p, []PendingSession{{SessionID: 1, NotBefore: "2026-12-02T00:00:00Z"}, {SessionID: 2, NotBefore: "2026-12-01T00:00:00Z"}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.SetUnassignedPending(p, []PendingSession{{SessionID: 1, NotBefore: "2026-12-01T12:00:00Z"}, {SessionID: 2, NotBefore: "2026-12-03T00:00:00Z"}}, []int64{3}); err != nil {
		t.Fatal(err)
	}
	owed, err := st.UnassignedPending(p)
	if err != nil || len(owed) != 2 || owed[1] != "2026-12-01T12:00:00Z" || owed[2] != "2026-12-01T00:00:00Z" {
		t.Fatalf("owed: %v %v", owed, err)
	}
	if err := st.SetUnassignedPending(p, nil, []int64{1, 2}); err != nil {
		t.Fatal(err)
	}
	if owed, _ := st.UnassignedPending(p); len(owed) != 0 {
		t.Fatalf("still owed: %v", owed)
	}

	if err := st.RecordWorkflowSeen(p, CheckinUnassigned, "project", []CheckinSeen{{Session: "s1", Messages: 2, Seq: 9}}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordWorkflowSeen(p, CheckinPR, "42", []CheckinSeen{{Session: "s1", Messages: 1, Seq: 4}}); err != nil {
		t.Fatal(err)
	}
	first := st.WorkflowSeenOfSession(p, "s1")
	if first.Seq[SeenKey(CheckinUnassigned, "project")] != 9 || first.Seq[SeenKey(CheckinPR, "42")] != 4 || first.FirstAt == "" {
		t.Fatalf("seen: %+v", first)
	}
	if _, err := st.db.Exec(`UPDATE workflow_checkin_seen SET first_at='2026-12-01T00:00:00Z' WHERE subject_kind=?`, CheckinUnassigned); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordWorkflowSeen(p, CheckinUnassigned, "project", []CheckinSeen{{Session: "s1", Messages: 3, Seq: 12}}); err != nil {
		t.Fatal(err)
	}
	if again := st.WorkflowSeenOfSession(p, "s1"); again.FirstAt != "2026-12-01T00:00:00Z" || again.Seq[SeenKey(CheckinUnassigned, "project")] != 12 {
		t.Fatalf("the first look stays: %+v", again)
	}
}

// Finding 5: the daily look queues a run of its own per owner; a part is queued
// once per run and subject and keeps the dry run and its starter.
func TestAPartOfARunIsItsOwnRunOnce(t *testing.T) {
	w := startFixture(t)
	st := w.st
	if _, err := st.SetWorkflowTriggerAsOperator(WorkflowTrigger{Project: roleProject, Workflow: "ghosttree/echo", EventKind: EventSchedule, EveryMinutes: 1440, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	parent, err := st.StartWorkflowRun(principalOfID(1), WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", Event: EventSchedule, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	part, created, err := st.QueueWorkflowPartRun(parent.ID, CheckinUnassigned, "2", map[string]string{"not_before": "2026-12-01T00:00:00Z"})
	if err != nil || !created || part.ID == parent.ID || part.SubjectKind != CheckinUnassigned || part.SubjectID != "2" || !part.DryRun || part.StartedBy != parent.StartedBy || part.TriggerID != parent.TriggerID || part.State != RunQueued {
		t.Fatalf("part: %+v %v %v", part, created, err)
	}
	ev, err := st.WorkflowEventByID(part.EventID)
	if err != nil || ev.Data["not_before"] != "2026-12-01T00:00:00Z" || ev.Data[ManualEventKey] != "1" || ev.DispatchedAt == "" {
		t.Fatalf("event of the part: %+v %v", ev, err)
	}
	again, created, err := st.QueueWorkflowPartRun(parent.ID, CheckinUnassigned, "2", nil)
	if err != nil || created || again.ID != part.ID {
		t.Fatalf("queued twice: %+v %v %v", again, created, err)
	}
	if _, _, err := st.QueueWorkflowPartRun(99999, CheckinUnassigned, "2", nil); err == nil {
		t.Fatal("a part of an unknown run")
	}
}
