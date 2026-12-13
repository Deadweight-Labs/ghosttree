package workflow

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-833, AC-833.10: the gate fails closed and looks at the free text of a
// result, not only at its quotes. A run that read private sessions gives a
// result without a shared session to the only private owner there is, refuses
// it when several come into question, and never applies it by an automatic
// approval, of no kind. Only a named shared session (the intake checks its
// quote against what was typed there) and a follow-up the server built itself
// are nobody's in particular.
func TestAResultBelongsToTheOwnerOfThePrivateSessionItCameFrom(t *testing.T) {
	g := Gate{
		Policy:  store.WorkflowPolicy{AutoKinds: []string{"idea", "knowledge", "issue", "followup"}},
		Sources: map[string]string{"priv": "ich will die Gehaltsliste im Reiter sehen", "pub": "wir brauchen einen CSV-Export der Läufe"},
		Owners:  map[string]int64{"priv": 7},
		Trusted: "wir brauchen einen CSV-Export der Läufe ich will die Gehaltsliste im Reiter sehen",
	}
	g.Inputs = g.Trusted
	named := Result{Kind: ResultIdea, Title: "Gehaltsliste", Session: "priv", Evidence: []string{"die Gehaltsliste im Reiter sehen"}}
	// A merge close quotes public text and writes its reason from private sessions.
	reason := Result{Kind: ResultCriterionMet, Title: "Anna sagte privat, die Gehaltsliste sei fertig", Evidence: []string{"einen CSV-Export der Läufe"}}
	knowledge := Result{Kind: ResultKnowledge, Title: "Umbau", Evidence: []string{"Der Agent hat die Gehaltsliste umgebaut"}}
	shared := Result{Kind: ResultIdea, Title: "CSV", Session: "pub", Evidence: []string{"einen CSV-Export der Läufe"}}
	followUp := Result{Kind: ResultFollowUp, Title: "Rest", Evidence: []string{"einen CSV-Export der Läufe"}}
	for name, tc := range map[string]struct {
		r    Result
		want int64
	}{"named private": {named, 7}, "public quote, free text": {reason, 7}, "knowledge": {knowledge, 7}, "names a shared session, text from a private one": {shared, 7}, "built by the server": {followUp, 0}} {
		if got, ok := g.ownerOf(tc.r); !ok || got != tc.want {
			t.Errorf("%s: owner %d (%v), want %d", name, got, ok, tc.want)
		}
	}
	for name, r := range map[string]Result{"named": named, "reason": reason, "knowledge": knowledge} {
		if g.autoApplies(r) {
			t.Errorf("a result from a private session (%s) was applied without its owner", name)
		}
	}
	if g.autoApplies(shared) {
		t.Error("a result of a run that read a private session was applied by itself")
	}
	if !g.autoApplies(followUp) {
		t.Error("the owner's automatic approval no longer applies a follow-up the server built")
	}
	// Two private owners: a result without a session is refused, not guessed.
	g.Owners = map[string]int64{"a": 7, "b": 8}
	if _, ok := g.ownerOf(reason); ok || g.ownerKnown(reason) {
		t.Error("a result with free text from two private owners was given to somebody")
	}
	// No private session read: everything is public as before.
	g.Owners = nil
	if got, ok := g.ownerOf(reason); !ok || got != 0 || !g.autoApplies(shared) {
		t.Errorf("without private sessions: %d %v", got, ok)
	}
}

// Counts of one session that two packages produce are one row.
func TestBalancesOfASessionInTwoPackagesAreMerged(t *testing.T) {
	got := mergeBalances([]store.WorkflowBalance{{Session: "a", Wishes: 2, Captured: 1}, {Session: "b", Wishes: 1}, {Session: "a", Wishes: 3, Done: 2, Owner: 5}})
	if len(got) != 2 || got[0].Session != "a" || got[0].Wishes != 5 || got[0].Captured != 1 || got[0].Done != 2 {
		t.Fatalf("merged: %+v", got)
	}
}

func TestOnlyTheOwnersOfPrivateSessionsReadARunsText(t *testing.T) {
	for _, tc := range []struct {
		owners []int64
		viewer int64
		hidden bool
	}{
		{nil, 3, false}, {[]int64{2}, 2, false}, {[]int64{2}, 3, true}, {[]int64{2, 3}, 2, true}, {[]int64{2}, 0, true}, {[]int64{-1}, 2, true},
	} {
		if got := store.PrivateHiddenFrom(tc.owners, tc.viewer); got != tc.hidden {
			t.Errorf("owners %v viewer %d: hidden = %v, want %v", tc.owners, tc.viewer, got, tc.hidden)
		}
	}
}
