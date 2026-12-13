package workflow

import (
	"strings"
	"testing"
)

// REQ-837 AC-6: a template for pr.merged names the default and the
// development branch; other events and texts that name branches stay as they
// are, and the result still parses.
func TestWithBranchesProposesDefaultAndDevelopmentBranch(t *testing.T) {
	if got := BranchesFor("main", []string{"main", "dev", "feat/x"}); strings.Join(got, ",") != "main,dev" {
		t.Fatalf("main and dev: %v", got)
	}
	if got := BranchesFor("main", []string{"main", "feat/x"}); strings.Join(got, ",") != "main" {
		t.Fatalf("only main: %v", got)
	}
	if got := BranchesFor("dev", []string{"dev"}); strings.Join(got, ",") != "dev" {
		t.Fatalf("dev is the default: %v", got)
	}
	for _, name := range []string{"wissen-nach-merge", "wuensche-im-pr"} {
		tpl, _ := TemplateByName(name)
		text := WithBranches(tpl.Text, []string{"main", "dev"})
		if !strings.Contains(text, "on: pr.merged\nbranches: [main, dev]\n") {
			t.Fatalf("%s: %s", name, text)
		}
		d, _ := Parse(text)
		if strings.Join(d.Branches, ",") != "main,dev" || d.On != "pr.merged" {
			t.Fatalf("%s parses to %+v", name, d)
		}
		if WithBranches(text, []string{"x"}) != text {
			t.Fatalf("%s: a text with branches changed", name)
		}
	}
	idea, _ := TemplateByName("idee-abgleich")
	if WithBranches(idea.Text, []string{"main", "dev"}) != idea.Text {
		t.Fatal("branches belong to pr.merged only")
	}
}
