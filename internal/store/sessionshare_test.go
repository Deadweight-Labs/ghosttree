package store

import (
	"errors"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

func shareSession(t *testing.T, st *Store, account int64, ext, project string) int64 {
	t.Helper()
	id, err := st.UpsertSession(Session{Harness: "claude-code", ExternalID: ext, AccountID: account, Scope: scope.Axes{Project: project}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func visOf(t *testing.T, st *Store, id int64) string {
	t.Helper()
	s, err := st.SessionByID(id)
	if err != nil {
		t.Fatal(err)
	}
	return s.Visibility
}

func TestSessionShareSettingNeedsMembershipAndIsPerAccountAndProject(t *testing.T) {
	st := accessFixture(t)
	// mia (3) is a member of the project; nora (6) is not in the organization.
	if err := st.SetSessionShareDefault("person:3", roleProject, true); err != nil {
		t.Fatal(err)
	}
	if !st.SessionShareDefault("person:3", roleProject) || st.SessionShareDefault("person:2", roleProject) {
		t.Error("the setting is not per account")
	}
	if err := st.SetSessionShareDefault("person:6", roleProject, true); !errors.Is(err, ErrProjectNotFound) {
		t.Errorf("a non-member sets it: %v", err)
	}
	if err := st.SetSessionShareDefault("person:3", "github.com/dw/unknown", true); !errors.Is(err, ErrProjectNotFound) {
		t.Errorf("unknown project: %v", err)
	}
	if _, err := st.ShareOwnSessions("person:6", roleProject); !errors.Is(err, ErrProjectNotFound) {
		t.Errorf("a non-member backfills: %v", err)
	}
	if _, err := st.CountOwnPrivateSessions("person:6", roleProject); !errors.Is(err, ErrProjectNotFound) {
		t.Errorf("a non-member previews: %v", err)
	}
	if err := st.SetSessionShareDefault("robin", roleProject, true); err == nil {
		t.Error("a name instead of a principal is accepted")
	}
	// Switching off removes the row and nothing else.
	own := shareSession(t, st, 3, "mia-a", roleProject)
	if visOf(t, st, own) != VisProject {
		t.Fatal("setup: the new session is not shared")
	}
	if err := st.SetSessionShareDefault("person:3", roleProject, false); err != nil {
		t.Fatal(err)
	}
	if st.SessionShareDefault("person:3", roleProject) || visOf(t, st, own) != VisProject {
		t.Error("turning off must keep shared sessions shared")
	}
	if v := visOf(t, st, shareSession(t, st, 3, "mia-b", roleProject)); v != VisPrivate {
		t.Errorf("after turning off, a new session = %q", v)
	}
}

func TestSessionShareBackfillIsAuditedAndTouchesOnlyOwnPrivateSessionsOfTheProject(t *testing.T) {
	st := accessFixture(t)
	mine1 := shareSession(t, st, 3, "m1", roleProject)
	mine2 := shareSession(t, st, 3, "m2", roleProject)
	legacy := shareSession(t, st, 3, "legacy", roleProject)
	// An old row: shared=1 without a level already counts as shared.
	if _, err := st.db.Exec(`UPDATE sessions SET shared=1, visibility='' WHERE id=?`, legacy); err != nil {
		t.Fatal(err)
	}
	guests := shareSession(t, st, 3, "g", roleProject)
	if err := st.setVisibility(guests, VisGuests, "person:3"); err != nil {
		t.Fatal(err)
	}
	foreign := shareSession(t, st, 4, "rex", roleProject)
	elsewhere := shareSession(t, st, 3, "else", "github.com/dw/q")
	loose := shareSession(t, st, 3, "loose", "")

	if n, err := st.CountOwnPrivateSessions("person:3", roleProject); err != nil || n != 2 {
		t.Fatalf("preview = %d, %v, want 2", n, err)
	}
	if n, err := st.ShareOwnSessions("person:3", roleProject); err != nil || n != 2 {
		t.Fatalf("backfill = %d, %v, want 2", n, err)
	}
	for _, id := range []int64{mine1, mine2} {
		s, _ := st.SessionByID(id)
		if s.Visibility != VisProject || !s.Shared {
			t.Errorf("session %d = %q shared=%t", id, s.Visibility, s.Shared)
		}
	}
	if visOf(t, st, guests) != VisGuests {
		t.Error("the level guests was lowered")
	}
	for name, id := range map[string]int64{"foreign": foreign, "elsewhere": elsewhere, "loose": loose} {
		if v := visOf(t, st, id); v != VisPrivate {
			t.Errorf("%s = %q, want private", name, v)
		}
	}
	var events int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM session_share_events WHERE actor='person:3' AND old_level='private' AND new_level='project' AND session_id IN (?,?)`, mine1, mine2).Scan(&events); err != nil || events != 2 {
		t.Errorf("audit events = %d, %v", events, err)
	}
	if n, _ := st.ShareOwnSessions("person:3", roleProject); n != 0 {
		t.Errorf("second backfill = %d", n)
	}
}

func TestSessionShareSettingsListOnlyOwnProjectsWithCounts(t *testing.T) {
	st := accessFixture(t)
	shareSession(t, st, 3, "a", roleProject)
	shareSession(t, st, 3, "b", roleProject)
	shareSession(t, st, 3, "x", "github.com/dw/q") // a project mia has no role in
	if err := st.SetSessionShareDefault("person:3", roleProject, true); err != nil {
		t.Fatal(err)
	}
	shareSession(t, st, 3, "c", roleProject)
	rows, err := st.SessionShareSettings("person:3")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Project != roleProject || !rows[0].Default || rows[0].Mine != 3 || rows[0].Private != 2 {
		t.Errorf("settings = %+v", rows)
	}
}
