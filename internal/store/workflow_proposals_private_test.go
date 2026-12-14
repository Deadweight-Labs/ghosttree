package store

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// REQ-833 with the proposal inbox (REQ-847): a proposal from somebody's private
// session is listed, decided and counted for its owner alone. The inbox groups,
// the queue's list, the accept/reject statistics and the hints built from them
// leave it out for everybody else.
func TestProposalInboxQueueAndStatsLeaveOutPrivateProposals(t *testing.T) {
	st, _, _ := aiFixture(t)
	st.SetAccessMode(AccessMode{Enforce: true})
	if err := st.SetProjectRole("person:1", aiProject, "person:2", RoleLead, false, RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	run := aiRun(t, st, aiProject, "wf/a")
	propose := func(title string, owner int64, state string) int64 {
		t.Helper()
		note, err := st.InsertKnowledge(Knowledge{Type: "note", Title: "[Workflow] " + title, Body: "Text", Scope: scope.Axes{Project: aiProject}, Confidence: "staged", Status: "active", Origin: "distilled", Harness: "workflow", SessionRef: WorkflowRunRefPrefix + "1"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.RecordWorkflowResult(WorkflowResult{RunID: run.ID, Project: aiProject, Kind: "knowledge", State: state, NoteID: note, Payload: "{}", Owner: owner}); err != nil {
			t.Fatal(err)
		}
		return note
	}
	propose("offen", 0, ResultProposed)
	propose("privat", 1, ResultProposed)
	propose("privat angenommen", 1, ResultAccepted)

	owner, lead := st.Access(Principal{ID: "person:1"}), st.Access(Principal{ID: "person:2"})
	count := func(a *ProjectAccess) int {
		g, err := a.WorkflowProposalGroups(aiProject)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, grp := range g {
			n += len(grp.Items)
		}
		return n
	}
	if n := count(lead); n != 1 {
		t.Errorf("the lead sees %d proposals in the inbox, want 1 (not the private one)", n)
	}
	if n := count(owner); n != 2 {
		t.Errorf("the owner sees %d proposals, want 2", n)
	}
	open, err := st.OpenWorkflowResults(aiProject)
	if err != nil || len(open) != 1 {
		t.Fatalf("the queue reads %d proposals, want only the public one: %v", len(open), err)
	}
	stats, err := st.WorkflowProposalStats([]string{aiProject}, "")
	if err != nil || len(stats) != 1 || stats[0].Unread != 1 || stats[0].Accepted != 0 {
		t.Fatalf("statistics count private proposals: %+v %v", stats, err)
	}
}
