package workflow

import (
	"slices"
	"strings"
	"testing"
)

// REQ-837 AC-6: a template for pr.merged names the default and the
// development branch; other events and texts that name branches stay as they
// are, and the result still parses and passes the check.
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
	// An unknown default branch is not guessed.
	if got := BranchesFor("", []string{"dev", "main"}); got != nil {
		t.Fatalf("unknown default: %v", got)
	}
	env := Env{Catalog: DefaultCatalog(), Alias: func(string) bool { return true }}
	for _, name := range []string{"wissen-nach-merge", "wuensche-im-pr"} {
		tpl, _ := TemplateByName(name)
		text := WithBranches(tpl.Text, []string{"main", "dev"})
		if !strings.Contains(text, "on: pr.merged\nbranches: [main, dev]\n") {
			t.Fatalf("%s: %s", name, text)
		}
		d, rep := Check(text, env)
		if !rep.OK() || strings.Join(d.Branches, ",") != "main,dev" || d.On != "pr.merged" {
			t.Fatalf("%s checks to %+v %+v", name, d, rep.Errors)
		}
		if WithBranches(text, []string{"x"}) != text {
			t.Fatalf("%s: a text with branches changed", name)
		}
		if WithBranches(tpl.Text, nil) != tpl.Text {
			t.Fatalf("%s: no branches, no line", name)
		}
	}
	idea, _ := TemplateByName("idee-abgleich")
	if WithBranches(idea.Text, []string{"main", "dev"}) != idea.Text {
		t.Fatal("branches belong to pr.merged only")
	}
}

// Branch names with characters that are syntax in the file are quoted and come
// back unchanged; a name the inline list cannot carry is left out.
func TestWithBranchesQuotesWhatNeedsQuotes(t *testing.T) {
	tpl, _ := TemplateByName("wissen-nach-merge")
	env := Env{Catalog: DefaultCatalog(), Alias: func(string) bool { return true }}
	names := []string{"release/1.2", "fix#12", "a]b", "it's", `q"x`, "-lead", "komma,rein", "a[b", "with space"}
	text := WithBranches(tpl.Text, names)
	d, rep := Check(text, env)
	if !rep.OK() {
		t.Fatalf("the text does not pass the check: %+v\n%s", rep.Errors, text)
	}
	want := []string{"release/1.2", "fix#12", "a]b", "it's", `q"x`, "-lead"}
	if !slices.Equal(d.Branches, want) {
		t.Fatalf("branches = %q, want %q\n%s", d.Branches, want, text)
	}
}
