package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func TestProfileSessionsBlockSwitchesTheSettingAndSharesExistingSessions(t *testing.T) {
	e := ovEnv(t)
	own := func(ext, project string) int64 {
		t.Helper()
		id, err := e.St.UpsertSession(store.Session{Harness: "claude-code", ExternalID: ext, AccountID: 2, Scope: scope.Axes{Project: project}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	vis := func(id int64) string {
		t.Helper()
		s, err := e.St.SessionByID(id)
		if err != nil {
			t.Fatal(err)
		}
		return s.Visibility
	}
	a, b := own("s-a", shellProject), own("s-b", shellProject)
	hidden := own("s-hidden", shellHiddenProject)

	_, page := fetchPage(t, e.Member, e.Base+"/ui/settings")
	mustContain(t, "profile", page, `id="sessions"`, "x/shell", "Share existing (2)", "all members of the repo can read your sessions there, guests included", "already shared shared")
	if strings.Contains(page, "x/hidden") || strings.Contains(page, shellHiddenProject) {
		t.Error("the block lists a repo the member has no part in")
	}

	// The switch.
	if resp := postForm(t, e, e.Member, "/ui/profile/session-sharing", url.Values{"project": {shellProject}, "on": {"1"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("switch on -> %d", resp.StatusCode)
	}
	if !e.St.SessionShareDefault("person:2", shellProject) {
		t.Fatal("the switch did not set the setting")
	}
	_, page = fetchPage(t, e.Member, e.Base+"/ui/settings")
	if !strings.Contains(page, `aria-checked="true"`) {
		t.Error("the switch does not show that it is on")
	}
	if vis(a) != store.VisPrivate {
		t.Error("the switch alone shared an existing session")
	}

	// The button: the question names the number, the post shares and says how many.
	if resp := postForm(t, e, e.Member, "/ui/profile/session-sharing/backfill", url.Values{"project": {shellProject}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("backfill -> %d", resp.StatusCode)
	}
	if vis(a) != store.VisProject || vis(b) != store.VisProject {
		t.Error("the backfill did not share the sessions")
	}
	_, page = fetchPage(t, e.Member, e.Base+"/ui/settings?notice=sessions_shared&n=2")
	mustContain(t, "notice", page, "2 sessions shared.")
	if strings.Contains(page, "Share existing") {
		t.Error("nothing is left to share, the button stays")
	}

	// Another repo, another person, no token.
	if resp := postForm(t, e, e.Member, "/ui/profile/session-sharing", url.Values{"project": {shellHiddenProject}, "on": {"1"}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a repo the member has no part in -> %d, want 404", resp.StatusCode)
	}
	if resp := postForm(t, e, e.Member, "/ui/profile/session-sharing/backfill", url.Values{"project": {shellHiddenProject}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("backfill in a repo without part -> %d, want 404", resp.StatusCode)
	}
	if vis(hidden) != store.VisPrivate || e.St.SessionShareDefault("person:2", shellHiddenProject) {
		t.Error("a refused post changed something")
	}
	if e.St.SessionShareDefault("person:1", shellProject) {
		t.Error("the member's switch is the owner's")
	}
	form := url.Values{"project": {shellProject}, "on": {"0"}}
	resp := sameOriginPostForm(t, e.Member, e.Base+"/ui/profile/session-sharing", form)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusBadRequest {
		t.Errorf("without the CSRF token -> %d", resp.StatusCode)
	}
	if !e.St.SessionShareDefault("person:2", shellProject) {
		t.Error("a post without the token switched the setting off")
	}
	// Off keeps what is shared.
	postForm(t, e, e.Member, "/ui/profile/session-sharing", url.Values{"project": {shellProject}, "on": {"0"}})
	if e.St.SessionShareDefault("person:2", shellProject) || vis(a) != store.VisProject {
		t.Error("switching off must keep shared sessions shared")
	}
}
