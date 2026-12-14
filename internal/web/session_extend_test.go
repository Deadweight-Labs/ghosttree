package web

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func openSessionStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// A use writes the new end at most once an hour: a session that was moved on a
// few minutes ago keeps its stored end; an older one moves.
func TestSessionExtensionWritesAtMostHourly(t *testing.T) {
	st := openSessionStore(t)
	s := newSessions(st)
	id, err := s.create(store.Principal{ID: "person:1", Label: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	stored := func() time.Time {
		ws, ok := st.WebSession(id)
		if !ok {
			t.Fatal("session gone")
		}
		return ws.Expires
	}
	recent := time.Now().Add(sessionMaxAge - 10*time.Minute)
	if err := st.ExtendWebSession(id, recent); err != nil {
		t.Fatal(err)
	}
	before := stored()
	if _, ok := s.get(id); !ok {
		t.Fatal("get refused a live session")
	}
	if got := stored(); !got.Equal(before) {
		t.Fatalf("a use within the hour wrote the end: %v -> %v", before, got)
	}
	stale := time.Now().Add(sessionMaxAge - 2*time.Hour)
	if err := st.ExtendWebSession(id, stale); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.get(id); !ok {
		t.Fatal("get refused a live session")
	}
	if got := stored(); got.Sub(stale) < time.Hour {
		t.Fatalf("a use after an hour did not move the end: %v", got)
	}
}

// A session from a login link keeps its fixed end however it is used.
func TestLinkSessionIsNotExtended(t *testing.T) {
	st := openSessionStore(t)
	s := newSessions(st)
	id, err := s.createWith(store.Principal{ID: "person:1", Label: "alice"}, true)
	if err != nil {
		t.Fatal(err)
	}
	short := time.Now().Add(time.Hour)
	if err := st.ExtendWebSession(id, short); err != nil {
		t.Fatal(err)
	}
	v, ok := s.get(id)
	if !ok || !v.link {
		t.Fatalf("link session: %+v ok=%v", v, ok)
	}
	ws, _ := st.WebSession(id)
	if d := ws.Expires.Sub(short); d > time.Second || d < -time.Second {
		t.Fatalf("the link session was moved: %v, want about %v", ws.Expires, short)
	}
}

// A new sign-in whose old session cannot be ended gives out no cookie: the old
// session would stay valid next to the new one.
func TestSignInFailsWhenOldSessionCannotBeRemoved(t *testing.T) {
	r := newRestartable(t)
	token, _ := r.st.AddPerson("alice")
	client := login(t, r.srv, token)
	if _, err := r.st.DB().Exec(`CREATE TRIGGER web_sessions_nodelete BEFORE DELETE ON web_sessions BEGIN SELECT RAISE(ABORT, 'delete refused'); END`); err != nil {
		t.Fatal(err)
	}
	resp := sameOriginPostForm(t, client, r.srv.URL+"/ui/login", url.Values{"token": {token}, "next": {"/ui/requests"}})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", resp.StatusCode)
	}
	if len(resp.Cookies()) != 0 {
		t.Fatalf("a cookie was issued: %+v", resp.Cookies())
	}
}
