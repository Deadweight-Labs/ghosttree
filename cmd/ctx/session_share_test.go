package main

import (
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-833: the command line can switch sharing off and count, but switching on
// and sharing existing sessions are for the web page; it prints the address.
func TestSessionShareCommandsNeverSwitchOnOrShare(t *testing.T) {
	st, _ := openFixture(t)
	id, err := st.UpsertSession(store.Session{Harness: "claude-code", ExternalID: "old-1", AccountID: 1, Scope: scope.Axes{Project: cliHere}})
	if err != nil {
		t.Fatal(err)
	}
	vis := func() string {
		s, err := st.SessionByID(id)
		if err != nil {
			t.Fatal(err)
		}
		return s.Visibility
	}

	// Usage errors exit 2 and change nothing.
	for _, args := range [][]string{
		{"session", "share", "--default", "maybe", "--project", cliHere},
		{"session", "share", "--default", "on", "--backfill", "--project", cliHere},
		{"session", "share", "5", "--default", "on"},
		{"session", "share", "--project", cliHere},
		{"session", "share", "--default"},
		{"session", "share", "--backfill", "--yes", "--project", cliHere},
	} {
		if code, _ := painTaskRun(t, args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}

	for _, args := range [][]string{
		{"session", "share", "--default", "on", "--project", cliHere},
		{"session", "share", "--backfill", "--project", cliHere},
	} {
		code, out := painTaskRun(t, args...)
		if code == 0 || !strings.Contains(out, "/ui/settings#sessions") {
			t.Errorf("%v: exit %d, %s", args, code, out)
		}
		if strings.Contains(strings.Join(args, " "), "backfill") && !strings.Contains(out, "1 of your private sessions") {
			t.Errorf("the backfill does not count: %s", out)
		}
	}
	if st.SessionShareDefault("person:1", cliHere) || vis() != store.VisPrivate {
		t.Fatal("the command line switched on or shared")
	}

	// Off works, and leaves what is shared shared.
	if err := st.SetSessionShareDefault("person:1", cliHere, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ShareOwnSessions("person:1", cliHere); err != nil {
		t.Fatal(err)
	}
	code, out := painTaskRun(t, "session", "share", "--default", "off", "--project", cliHere)
	if code != 0 || !strings.Contains(out, "stay shared") || st.SessionShareDefault("person:1", cliHere) || vis() != store.VisProject {
		t.Errorf("default off: %d %s", code, out)
	}
	if code, out := painTaskRun(t, "session", "share", "--default", "off", "--project", "github.com/nobody/else"); code == 0 {
		t.Errorf("foreign project accepted: %s", out)
	}
}
