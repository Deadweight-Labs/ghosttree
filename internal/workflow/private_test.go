package workflow

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-833, AC-833.10: a result belongs to the owner of the private session it
// was taken from, whether it names the session or only quotes it; a quote that
// a shared text holds as well is nobody's in particular. A result from a
// private session is never applied by the automatic approval.
func TestAResultBelongsToTheOwnerOfThePrivateSessionItCameFrom(t *testing.T) {
	g := Gate{
		Policy:  store.WorkflowPolicy{AutoKinds: []string{"idea"}},
		Sources: map[string]string{"priv": "ich will die Gehaltsliste im Reiter sehen", "pub": "wir brauchen einen CSV-Export der Läufe"},
		Owners:  map[string]int64{"priv": 7},
		Shared:  "wir brauchen einen CSV-Export der Läufe",
		Trusted: "wir brauchen einen CSV-Export der Läufe ich will die Gehaltsliste im Reiter sehen",
	}
	named := Result{Kind: ResultIdea, Title: "Gehaltsliste", Session: "priv", Evidence: []string{"die Gehaltsliste im Reiter sehen"}}
	quoted := Result{Kind: ResultIdea, Title: "Gehaltsliste", Evidence: []string{"die Gehaltsliste im Reiter sehen"}}
	shared := Result{Kind: ResultIdea, Title: "CSV", Session: "pub", Evidence: []string{"einen CSV-Export der Läufe"}}
	sharedQuoted := Result{Kind: ResultIdea, Title: "CSV", Evidence: []string{"einen CSV-Export der Läufe"}}
	for name, tc := range map[string]struct {
		r    Result
		want int64
	}{"named": {named, 7}, "quoted only": {quoted, 7}, "shared session": {shared, 0}, "shared quote": {sharedQuoted, 0}} {
		if got := g.ownerOf(tc.r); got != tc.want {
			t.Errorf("%s: owner %d, want %d", name, got, tc.want)
		}
	}
	// With the owner's approval switched on, the shared result may apply at once, the private one waits.
	g.Inputs = g.Trusted
	if !g.autoApplies(shared) {
		t.Error("the owner's automatic approval no longer applies a result of a shared session")
	}
	if g.autoApplies(named) || g.autoApplies(quoted) {
		t.Error("a result from a private session was applied without its owner")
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
