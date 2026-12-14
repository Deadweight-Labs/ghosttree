package mcpserver

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-833: an agent can read the state but cannot switch sharing on or share
// the person's private transcripts; that is the person's decision.
func TestSessionShareToolOnlyReads(t *testing.T) {
	w := newMachineWorld(t)
	const project = "github.com/dw/app"
	if _, err := w.st.ClaimProject("person:1", project, "dw"); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetProjectRole("person:1", project, "person:2", store.RoleMember, false, store.RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	old, err := w.st.UpsertSession(store.Session{Harness: "claude-code", ExternalID: "lena-old", AccountID: 2, Scope: scope.Axes{Project: project}})
	if err != nil {
		t.Fatal(err)
	}

	got := wireText(t, w.lena, "context_get", map[string]any{"action": "session_share", "project": project})
	mustHave(t, "state", got, project+" | new sessions shared: false | 1 sessions, 1 private", "/ui/settings#sessions", "ctx session share")

	// The write arguments of an earlier shape do nothing, through the core tool or directly.
	for _, name := range []string{"session_share", "context_get"} {
		args := map[string]any{"project": project, "share_new": true, "backfill": true, "confirm": true}
		if name == "context_get" {
			args["action"] = "session_share"
		}
		callTool(t, connect(t, w.lena), name, args)
	}
	if w.st.SessionShareDefault("person:2", project) {
		t.Error("an agent switched the setting on")
	}
	if s, _ := w.st.SessionByID(old); s.Visibility != store.VisPrivate {
		t.Errorf("an agent shared a private session: %q", s.Visibility)
	}
	// No write action under the old name.
	if _, failed := callTool(t, connect(t, w.lena), "context_remember", map[string]any{"action": "share_sessions", "project": project, "share_new": true}); !failed {
		t.Error("context_remember still knows share_sessions")
	}
	if w.st.SessionShareDefault("person:2", project) {
		t.Error("share_sessions switched the setting on")
	}
}
