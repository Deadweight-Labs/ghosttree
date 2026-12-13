package store

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// Review of #354, 2: a proposal whose entry is held back (it came from a private
// context of its author) is in the inbox of its author only, not of a reviewer
// of the project, and the groups the inbox shows follow the review page's test.
func TestAHeldProposalIsListedForItsAuthorOnly(t *testing.T) {
	st, _, _ := aiFixture(t)
	st.SetAccessMode(AccessMode{Enforce: true})
	if err := st.SetProjectRole("person:1", aiProject, "person:2", RoleLead, false, RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	run := aiRun(t, st, aiProject, "wf/a")
	note, err := st.InsertKnowledge(Knowledge{Type: "note", Title: "Vorschlag", Body: "Text", Scope: scope.Axes{Project: aiProject}, Confidence: "staged", Status: "active", Origin: "distilled", Harness: "workflow", SessionRef: WorkflowRunRefPrefix + "1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordWorkflowResult(WorkflowResult{RunID: run.ID, Project: aiProject, Kind: "knowledge", State: ResultProposed, NoteID: note, Payload: "{}"}); err != nil {
		t.Fatal(err)
	}
	owner, lead := st.Access(Principal{ID: "person:1"}), st.Access(Principal{ID: "person:2"})
	if g, _ := lead.WorkflowProposalGroups(aiProject); len(g) != 1 || len(g[0].Items) != 1 {
		t.Fatalf("a lead sees the proposal: %+v", g)
	}
	if _, err := st.db.Exec(`INSERT INTO held_entries(kind, entry_id, project, author_id, held_at) VALUES('knowledge', ?, ?, 1, ?)`, note, aiProject, now()); err != nil {
		t.Fatal(err)
	}
	lead, owner = st.Access(Principal{ID: "person:2"}), st.Access(Principal{ID: "person:1"})
	if g, _ := lead.WorkflowProposalGroups(aiProject); len(g) != 0 {
		t.Fatalf("a held proposal listed for a reviewer who is not its author: %+v", g)
	}
	if g, _ := owner.WorkflowProposalGroups(aiProject); len(g) != 1 {
		t.Fatalf("a held proposal is not listed for its author: %+v", g)
	}
}
