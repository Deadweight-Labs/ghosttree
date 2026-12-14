package store

import (
	"errors"
	"testing"
)

// A negative number is no subject: it must not fall through to the schedule
// path and start a run of a schedule workflow.
func TestARunByHandRefusesANegativePullRequestOrIdeaNumber(t *testing.T) {
	w := startFixture(t)
	st := w.st
	mustTrigger(t, st, WorkflowTrigger{Project: roleProject, Workflow: "ghosttree/echo", EventKind: EventSchedule, EveryMinutes: 60})
	for name, in := range map[string]WorkflowStartInput{"pr": {PR: -1}, "idea": {Idea: -3}, "both": {PR: -1, Idea: -1}} {
		in.Project, in.Workflow = roleProject, "ghosttree/echo"
		if _, err := st.StartWorkflowRun(principalOfID(2), in); !errors.Is(err, ErrWorkflowStart) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if n := len(runsOf(t, st, roleProject, WorkflowRunFilter{})); n != 0 {
		t.Fatalf("a negative number queued %d runs", n)
	}
}

// A switched-off trigger is refused at once: no skipped run is written, so
// nothing counts against the cap.
func TestARunByHandOfASwitchedOffWorkflowIsRefusedAndWritesNothing(t *testing.T) {
	w := startFixture(t)
	st := w.st
	if _, err := st.SetWorkflowTriggerAsOperator(WorkflowTrigger{Project: roleProject, Workflow: "ghosttree/echo", EventKind: EventPRMerged, Branch: "release", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	_, err := st.StartWorkflowRun(principalOfID(2), WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", PR: 7})
	if !errors.Is(err, ErrWorkflowStartOff) {
		t.Fatalf("switched off: %v", err)
	}
	if n := len(runsOf(t, st, roleProject, WorkflowRunFilter{})); n != 0 {
		t.Fatalf("runs: %d", n)
	}
	var events int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM workflow_events`).Scan(&events); err != nil || events != 0 {
		t.Fatalf("events: %d %v", events, err)
	}
}
