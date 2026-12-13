package store

import (
	"testing"
	"time"
)

func openWebSessionStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func webSessionRows(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.DB().QueryRow(`SELECT count(*) FROM web_sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Ended sessions are removed by the prune, without a create or a sign-in.
func TestPruneWebSessionsRemovesEndedRows(t *testing.T) {
	s := openWebSessionStore(t)
	p := Principal{ID: "person:1", Label: "alice"}
	if err := s.CreateWebSession("live", p, false, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateWebSession("gone", p, false, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`UPDATE web_sessions SET expires_at=? WHERE id_hash=?`, webTime(time.Now().Add(-time.Minute)), webSessionHash("gone")); err != nil {
		t.Fatal(err)
	}
	if got := webSessionRows(t, s); got != 2 {
		t.Fatalf("rows before = %d", got)
	}
	if err := s.PruneWebSessions(); err != nil {
		t.Fatal(err)
	}
	if got := webSessionRows(t, s); got != 1 {
		t.Fatalf("rows after the prune = %d", got)
	}
	if _, ok := s.WebSession("live"); !ok {
		t.Fatal("the live session was pruned")
	}
}

// The stored end has a fixed width, so the text comparison of the prune and of
// the lookup agrees with the time, also for a time on a whole second.
func TestWebTimeIsFixedWidthAndSorts(t *testing.T) {
	whole := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	frac := whole.Add(time.Nanosecond * 1000)
	a, b := webTime(whole), webTime(frac)
	if len(a) != len(b) {
		t.Fatalf("widths differ: %q %q", a, b)
	}
	if !(a < b) {
		t.Fatalf("%q does not sort before %q", a, b)
	}
}

func TestRelabelWebSessions(t *testing.T) {
	s := openWebSessionStore(t)
	exp := time.Now().Add(time.Hour)
	if err := s.CreateWebSession("a1", Principal{ID: "person:1", Label: "old"}, false, exp); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateWebSession("a2", Principal{ID: "person:1", Label: "old"}, false, exp); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateWebSession("b1", Principal{ID: "person:2", Label: "bob"}, false, exp); err != nil {
		t.Fatal(err)
	}
	if err := s.RelabelWebSessions("person:1", "new"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a1", "a2"} {
		ws, ok := s.WebSession(id)
		if !ok || ws.Principal.Label != "new" || ws.Principal.ID != "person:1" {
			t.Fatalf("%s: %+v ok=%v", id, ws, ok)
		}
	}
	if ws, _ := s.WebSession("b1"); ws.Principal.Label != "bob" {
		t.Fatalf("another account was relabelled: %+v", ws)
	}
}
