package store

import (
	"testing"
	"time"
)

// A password change ends the other sessions of the account in the same
// transaction; the own session, and those of other accounts, stay.
func TestSetPasswordAndDropSessions(t *testing.T) {
	s := openWebSessionStore(t)
	a, err := s.AddAccount("alice", "", false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.AddAccount("bob", "", false)
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(time.Hour)
	for id, acct := range map[string]string{"mine": a.ID, "stolen": a.ID, "bobs": b.ID} {
		if err := s.CreateWebSession(id, Principal{ID: acct, Label: "x"}, false, exp); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetPasswordAndDropSessions(a.ID, "hash-1", "mine"); err != nil {
		t.Fatal(err)
	}
	if s.PasswordHash(a.ID) != "hash-1" {
		t.Fatal("password not set")
	}
	if _, ok := s.WebSession("mine"); !ok {
		t.Fatal("the own session was ended")
	}
	if _, ok := s.WebSession("stolen"); ok {
		t.Fatal("another session of the account survived")
	}
	if _, ok := s.WebSession("bobs"); !ok {
		t.Fatal("a session of another account was ended")
	}
	if err := s.SetPasswordAndDropSessions(a.ID, "", "mine"); err == nil {
		t.Fatal("an empty hash was accepted")
	}
}

func TestWebSessionAlive(t *testing.T) {
	s := openWebSessionStore(t)
	if err := s.CreateWebSession("x", Principal{ID: "person:1"}, false, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !s.WebSessionAlive("x") || s.WebSessionAlive("y") {
		t.Fatal("alive lookup wrong")
	}
	if _, err := s.DB().Exec(`UPDATE web_sessions SET expires_at=?`, webTime(time.Now().Add(-time.Second))); err != nil {
		t.Fatal(err)
	}
	if s.WebSessionAlive("x") {
		t.Fatal("an ended session is alive")
	}
}
