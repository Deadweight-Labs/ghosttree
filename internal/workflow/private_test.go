package workflow

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-833, AC-833.10: a result belongs to the owner of the private session it
// was taken from. The gate fails closed: a run that read private sessions makes
// a result public only when the session it names was shared or every quote
// stands in text no private session contributed; otherwise it is the owner's,
// or refused where several owners come into question. A result from a private
// session is never applied by the automatic approval, of no kind.
func TestAResultBelongsToTheOwnerOfThePrivateSessionItCameFrom(t *testing.T) {
	g := Gate{
		Policy:      store.WorkflowPolicy{AutoKinds: []string{"idea", "knowledge", "issue"}},
		Sources:     map[string]string{"priv": "ich will die Gehaltsliste im Reiter sehen", "pub": "wir brauchen einen CSV-Export der Läufe"},
		Owners:      map[string]int64{"priv": 7},
		PrivateText: map[string]string{"priv": "ich will die Gehaltsliste im Reiter sehen\nDer Agent hat die Gehaltsliste umgebaut\nedit /work/gehalt.go"},
		Shared:      "wir brauchen einen CSV-Export der Läufe\nREQ-1 Anmeldung per Link",
		Trusted:     "wir brauchen einen CSV-Export der Läufe ich will die Gehaltsliste im Reiter sehen",
	}
	g.Inputs = g.Trusted
	named := Result{Kind: ResultIdea, Title: "Gehaltsliste", Session: "priv", Evidence: []string{"die Gehaltsliste im Reiter sehen"}}
	quoted := Result{Kind: ResultIdea, Title: "Gehaltsliste", Evidence: []string{"die Gehaltsliste im Reiter sehen"}}
	fromAgent := Result{Kind: ResultKnowledge, Title: "Umbau", Evidence: []string{"Der Agent hat die Gehaltsliste umgebaut"}}
	reworded := Result{Kind: ResultIdea, Title: "Gehaltsliste", Evidence: []string{"eine Gehaltsübersicht im Tab zeigen lassen"}}
	shared := Result{Kind: ResultIdea, Title: "CSV", Session: "pub", Evidence: []string{"einen CSV-Export der Läufe"}}
	sharedQuoted := Result{Kind: ResultIdea, Title: "CSV", Evidence: []string{"einen CSV-Export der Läufe"}}
	mixed := Result{Kind: ResultIdea, Title: "Beides", Evidence: []string{"einen CSV-Export der Läufe", "die Gehaltsliste im Reiter sehen"}}
	for name, tc := range map[string]struct {
		r    Result
		want int64
	}{
		"named": {named, 7}, "quoted only": {quoted, 7}, "quote from what the agent did": {fromAgent, 7}, "reworded quote, one private owner": {reworded, 7},
		"shared session": {shared, 0}, "shared quote": {sharedQuoted, 0}, "one quote public, one private": {mixed, 7},
	} {
		got, ok := g.ownerOf(tc.r)
		if !ok || got != tc.want {
			t.Errorf("%s: owner %d (%v), want %d", name, got, ok, tc.want)
		}
	}
	// With the owner's approval switched on for every kind, only the shared result applies at once.
	if !g.autoApplies(shared) {
		t.Error("the owner's automatic approval no longer applies a result of a shared session")
	}
	for name, r := range map[string]Result{"named": named, "quoted": quoted, "knowledge": fromAgent, "reworded": reworded} {
		if g.autoApplies(r) {
			t.Errorf("a result from a private session (%s) was applied without its owner", name)
		}
	}

	// Two private owners: the one whose text holds the quote owns it; a quote that stands in neither is refused.
	g.Owners = map[string]int64{"a": 7, "b": 8}
	g.PrivateText = map[string]string{"a": "Gehaltsliste im Reiter", "b": "Dark Mode für alles"}
	if got, ok := g.ownerOf(Result{Kind: ResultIdea, Evidence: []string{"Dark Mode für alles"}}); !ok || got != 8 {
		t.Errorf("the owner of the session that holds the quote: %d %v", got, ok)
	}
	if _, ok := g.ownerOf(Result{Kind: ResultIdea, Evidence: []string{"etwas ganz anderes umformuliert"}}); ok {
		t.Error("a quote found nowhere, with two private owners, was given to somebody")
	}
	if _, ok := g.ownerOf(Result{Kind: ResultIdea, Evidence: []string{"Gehaltsliste im Reiter", "Dark Mode für alles"}}); ok {
		t.Error("a result from two private owners was given to one")
	}
	if g.ownerKnown(Result{Kind: ResultIdea, Evidence: []string{"umformuliert und nirgends zu finden"}}) {
		t.Error("the gate would let a result of unknown origin pass")
	}
	// No private session read: everything is public as before.
	g.Owners = nil
	if got, ok := g.ownerOf(named); !ok || got != 0 {
		t.Errorf("without private sessions: %d %v", got, ok)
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
