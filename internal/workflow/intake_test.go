package workflow

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func TestMentionsMatchesWholeReferencesOnly(t *testing.T) {
	text := "REQ-12 Titel\n  AC-12.3 [open] Text\nIDEA-4 Idee"
	for ref, want := range map[string]bool{
		"REQ-12": true, "REQ-1": false, "AC-12.3": true, "AC-12.30": false, "AC-1.3": false, "IDEA-4": true, "IDEA-40": false, "KN-4": false,
	} {
		if got := mentions(text, ref); got != want {
			t.Errorf("mentions(%q) = %v, want %v", ref, got, want)
		}
	}
	if _, ok := refOf("ac-12.3", text); !ok {
		t.Error("a reference is read in any case")
	}
	if _, ok := refOf("AC-99.1", text); ok {
		t.Error("a reference no input names is invented")
	}
	if _, ok := refOf("hier steht Prosa", text); ok {
		t.Error("prose is no reference")
	}
	if requestOf("AC-12.3") != 12 || requestOf("REQ-7") != 7 || requestOf("IDEA-3") != 0 {
		t.Error("the issue of a reference")
	}
}

// AC-833.5: the old name runs the intake; AC-833.7: pr.pushed is an event a
// workflow can be set on, and the intake serves it.
func TestPRWishesIsTheIntakeUnderItsOldName(t *testing.T) {
	c := DefaultCatalog()
	old, ok := c.Lookup("ghosttree/pr-wishes@v1")
	if !ok || old.Alias != IntakeName || old.Run == nil {
		t.Fatalf("pr-wishes: %+v %v", old, ok)
	}
	in, ok := c.Lookup("ghosttree/intake@v1")
	if !ok || in.Alias != "" || in.Run == nil {
		t.Fatalf("intake: %+v %v", in, ok)
	}
	for _, kind := range []string{ResultIssue, ResultIdea, ResultPain, ResultCriterion} {
		found := false
		for _, k := range in.Results {
			found = found || k == kind
		}
		if !found {
			t.Errorf("the intake does not offer %s", kind)
		}
	}
	for _, def := range []string{
		"---\non: pr.merged\nuses: ghosttree/pr-wishes\nmodel: mittel\nresults:\n  issue: 5\n---\n",
		"---\non: pr.pushed\nuses: ghosttree/intake@v1\nmodel: mittel\nresults:\n  idea: 3\n  pain: 3\n  issue: 2\n  criterion: 2\n---\n",
	} {
		if _, rep := Check(def, Env{Catalog: c}); !rep.OK() {
			t.Errorf("%q: %+v", def, rep.Errors)
		}
	}
	// A kind the block does not offer is still refused.
	if _, rep := Check("---\non: pr.merged\nuses: ghosttree/intake@v1\nmodel: mittel\nresults:\n  knowledge: 1\n---\n", Env{Catalog: c}); rep.OK() {
		t.Error("the intake does not write knowledge")
	}
	if !contains(store.WorkflowAutoKinds, ResultIdea) || !contains(store.WorkflowAutoKinds, ResultPain) {
		t.Error("an owner may switch on the automatic approval of ideas and pains")
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
