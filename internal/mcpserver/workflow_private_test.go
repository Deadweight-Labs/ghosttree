package mcpserver

import (
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-833, AC-833.10: a proposal of a workflow that was taken from somebody's
// private session is read through MCP by its owner alone.
func TestMCPDoesNotShowAProposalFromAPrivateSessionToAnotherMember(t *testing.T) {
	w := newMachineWorld(t)
	const project = "github.com/dw/app"
	if _, err := w.st.ClaimProject("person:1", project, "dw"); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetProjectRole("person:1", project, "person:2", store.RoleMember, false, store.RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.SetWorkflowTriggerAsOperator(store.WorkflowTrigger{Project: project, Workflow: "ghosttree/echo", EventKind: store.EventIdeaCreated, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.st.RecordWorkflowEvent(store.WorkflowEventInput{Kind: store.EventIdeaCreated, Project: project, SubjectKind: "idea", SubjectID: "1",
		Origin: store.EventOrigin{Kind: store.OriginHuman, Person: "alice"}, DedupeKey: "idea.created:" + project + ":1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.DispatchWorkflowEvents(10); err != nil {
		t.Fatal(err)
	}
	run, _, ok, err := w.st.ClaimWorkflowRun()
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	note, err := w.st.InsertKnowledge(store.Knowledge{Type: "note", Title: "[Workflow] Idee? Gehaltsliste im Reiter", Body: "Belege:\n> Gehaltsliste im Reiter", Scope: scope.Axes{Project: project},
		Confidence: "staged", Status: "active", Origin: "distilled", Person: "alice", Harness: "workflow", SessionRef: store.WorkflowRunRefPrefix + strconv.FormatInt(run.ID, 10), AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.RecordWorkflowResult(store.WorkflowResult{RunID: run.ID, Project: project, Kind: "idea", State: store.ResultProposed, NoteID: note, Owner: 2}); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"knowledge_id": note}
	if got, _ := callTool(t, connect(t, w.alice), "context_search", args); strings.Contains(got, "Gehaltsliste") {
		t.Errorf("another member reads the private proposal through MCP: %s", got)
	}
	if got, _ := callTool(t, connect(t, w.alice), "context_search", map[string]any{"query": "Gehaltsliste im Reiter", "project": project}); strings.Contains(got, "Gehaltsliste") {
		t.Errorf("another member finds the private proposal through MCP search: %s", got)
	}
	if got := wireText(t, w.lena, "context_search", args); !strings.Contains(got, "Gehaltsliste im Reiter") {
		t.Errorf("the owner does not read it through MCP: %s", got)
	}
}
