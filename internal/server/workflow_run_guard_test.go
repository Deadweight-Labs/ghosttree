package server

import (
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The read-only token of a gardener session (bound to one project) never
// starts a run, even though the account behind it holds the lead role there;
// the account's own token passes authorisation and meets the rules of the
// route: a negative number is 400, a switched-off workflow is 409.
func TestAReadOnlyProjectTokenCannotStartAWorkflowRun(t *testing.T) {
	f := gardenerAPI(t)
	if err := f.st.SetProjectRole("person:1", accProject, "person:7", store.RoleLead, false, store.RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	gs := store.DefaultGardenSettings(1)
	gs.Enabled, gs.Repos = true, []string{accProject}
	if err := f.st.SetGardenSettings("person:1", gs); err != nil {
		t.Fatal(err)
	}
	out := f.expect(t, "gardener", 201, "POST", "/api/garden/session-token", map[string]string{"project": accProject})
	if f.tok["session"] = extractToken(out); f.tok["session"] == "" {
		t.Fatalf("answer: %s", out)
	}
	if _, err := f.st.SetWorkflowTriggerAsOperator(store.WorkflowTrigger{Project: accProject, Workflow: "ghosttree/echo", EventKind: store.EventSchedule, EveryMinutes: 60, Enabled: false}); err != nil {
		t.Fatal(err)
	}
	path := "/api/workflows/ghosttree%2Fecho/run"
	body := map[string]any{"project": accProject, "dry_run": true}
	if code, raw := f.call(t, "session", "POST", path, body); code != 403 || !strings.Contains(raw, "bound to one project and to reading") {
		t.Fatalf("session token: %d %s", code, raw)
	}
	f.expect(t, "gardener", 409, "POST", path, body)
	f.expect(t, "gardener", 400, "POST", path, map[string]any{"project": accProject, "pr": -1})
	if runs, _ := f.st.WorkflowRunsIn(accProject, store.WorkflowRunFilter{}); len(runs) != 0 {
		t.Fatalf("runs: %+v", runs)
	}
}
