package store

import (
	"errors"
	"testing"
)

// REQ-613 AC-8: only the proof of the link flow sets "verified", and only a
// verified link finds an account for the sign-in with GitHub.
func TestOnlyTheProofOfTheLinkFlowVerifiesAGitHubLink(t *testing.T) {
	s := orgStore(t, "robin", "anna")
	// An administrator typed the number in (ctx account link-github).
	if err := s.SetAccountGitHub("person:1", "robin-gh", 42); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.AccountGitHub("person:1"); l.Verified {
		t.Fatalf("a typed-in number is not verified: %+v", l)
	}
	if _, ok := s.AccountByGitHubID(42); ok {
		t.Fatal("a link that was not proven by GitHub signs nobody in")
	}
	if err := s.SetAccountGitHubVerified("person:1", "robin-gh", 42); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.AccountGitHub("person:1"); !l.Verified {
		t.Fatalf("the proof verifies: %+v", l)
	}
	a, ok := s.AccountByGitHubID(42)
	if !ok || a.ID != "person:1" {
		t.Fatalf("sign-in by number: %+v %v", a, ok)
	}
	// A login name alone never finds an account, and neither does a missing number.
	if _, ok := s.AccountByGitHubID(0); ok {
		t.Fatal("number 0 finds nobody")
	}
	if err := s.SetAccountGitHubVerified("person:2", "anna-gh", 0); err == nil {
		t.Fatal("a verified link needs the number GitHub reported")
	}
	// Typing a number in again drops the proof: it is a different claim.
	if err := s.SetAccountGitHub("person:1", "robin-gh", 42); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.AccountByGitHubID(42); ok {
		t.Fatal("an administrator's re-link must not keep the proof")
	}
}

func TestAMovedGitHubNumberLeavesNoProofBehind(t *testing.T) {
	s := orgStore(t, "robin", "anna")
	if err := s.SetAccountGitHubVerified("person:1", "octo", 42); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAccountGitHubVerified("person:2", "octo", 42); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.AccountGitHub("person:1"); l.Verified || l.ID != 0 {
		t.Fatalf("the former holder is neither verified nor numbered: %+v", l)
	}
	a, ok := s.AccountByGitHubID(42)
	if !ok || a.ID != "person:2" {
		t.Fatalf("the number belongs to its new holder only: %+v %v", a, ok)
	}
}

func TestADisabledAccountDoesNotSignInWithGitHub(t *testing.T) {
	s := orgStore(t, "robin")
	if err := s.SetAccountGitHubVerified("person:1", "robin-gh", 42); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE persons SET state='disabled' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.AccountByGitHubID(42); ok {
		t.Fatal("a disabled account must not get a session")
	}
}

// The verified number is unique across accounts (index on github_id>0), and a
// database from before the column gets it without losing its links.
func TestVerifiedColumnIsAddedToAnOlderTable(t *testing.T) {
	s := orgStore(t, "robin")
	if err := s.SetAccountGitHub("person:1", "robin-gh", 42); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`ALTER TABLE account_github DROP COLUMN verified`); err != nil {
		t.Skipf("this SQLite cannot drop the column: %v", err)
	}
	if err := ensureGitHubIDUnique(s.db); err != nil {
		t.Fatal(err)
	}
	l, ok := s.AccountGitHub("person:1")
	if !ok || l.ID != 42 || l.Verified {
		t.Fatalf("an old link keeps its number and starts unverified: %+v %v", l, ok)
	}
}

// An entry of an administrator (ctx account link-github) never takes the proof
// away from an account GitHub verified.
func TestAnAdministratorsEntryDoesNotTakeAVerifiedLinkAway(t *testing.T) {
	s := orgStore(t, "robin", "anna")
	if err := s.SetAccountGitHubVerified("person:1", "octo", 42); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAccountGitHub("person:2", "other", 42); !errors.Is(err, ErrGitHubHeld) {
		t.Fatalf("the number: %v", err)
	}
	if err := s.SetAccountGitHub("person:2", "Octo", 77); !errors.Is(err, ErrGitHubHeld) {
		t.Fatalf("the login: %v", err)
	}
	l, _ := s.AccountGitHub("person:1")
	if !l.Verified || l.ID != 42 {
		t.Fatalf("the verified holder kept its link: %+v", l)
	}
	if _, ok := s.AccountByGitHubID(42); !ok {
		t.Fatal("and can still sign in")
	}
	if _, linked := s.AccountGitHub("person:2"); linked {
		t.Fatal("nothing was written for the other account")
	}
	// What nobody verified is still moved by an administrator.
	if err := s.SetAccountGitHub("person:2", "free", 99); err != nil {
		t.Fatal(err)
	}
}
