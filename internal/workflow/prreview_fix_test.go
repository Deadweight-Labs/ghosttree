package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// KN-4509 rule 3: the check run of a public repository carries no link unless
// the operator set --check-public-url; the server URL stands in only for a
// private repository.
func TestReviewLinkNeedsAnExplicitURLOnPublicRepositories(t *testing.T) {
	p := &ReviewPublisher{PrivateBaseURL: "https://intern.example"}
	if got := p.link("github.com/a/b", 5, 7, false); got != "" {
		t.Errorf("a public check run links to %q", got)
	}
	if got := p.link("github.com/a/b", 5, 7, true); got != "https://intern.example/ui/a/b/workflows/runs/5" {
		t.Errorf("private: %q", got)
	}
	p.BaseURL = "https://checks.example"
	if got := p.link("github.com/a/b", 5, 7, false); got != "https://checks.example/ui/a/b/workflows/runs/5" {
		t.Errorf("explicit: %q", got)
	}
}

// A removed test file without a patch is known by the text of the entry; that
// text leaves ghosttree only where the title may.
func TestRegressionTextOfAPathOnlyFindingIsHeldBackWithoutTitleOK(t *testing.T) {
	sections := parseDiff("--- internal/b/b_test.go (removed, +0 -4)\n(no patch)\n")
	for _, ok := range []bool{false, true} {
		c := cover(9, "see internal/b/b_test.go: Geheimtext der Absicherung")
		c.note.TitleOK = ok
		notes := regressionNotes(sections, []coverEntry{c})
		if len(notes) != 1 || notes[0].Change != store.NoteRemoved {
			t.Fatalf("%+v", notes)
		}
		out := renderReviewNotes(notes, true)
		if strings.Contains(out, "Geheimtext") != ok {
			t.Errorf("TitleOK=%v: %s", ok, out)
		}
	}
}

// A settled criterion stays context for the model: only "contradicted" on a
// passage of the diff can change it, and it never counts as open.
func TestSettledCriterionIsContradictedOnlyOnAPassageOfTheDiff(t *testing.T) {
	diff := "--- pkg/a.go (modified, +0 -1)\n@@ -1,1 +0,0 @@\n-func Guard() { audit.Write() }\n"
	scope := []store.ReviewItem{{Ref: "AC-1.1", State: "met", Required: true}, {Ref: "AC-1.2", State: "waived", Required: true}}
	ans := []reviewAnswerItem{
		{Ref: "AC-1.1", Verdict: "contradicted", Quote: "func Guard() { audit.Write() }", Note: "removed"},
		{Ref: "AC-1.2", Verdict: "contradicted", Quote: "nothing of the sort in the diff"},
	}
	items := judgeReview(scope, ans, diff, nil)
	if items[0].Verdict != store.VerdictContradicted || !items[0].Blocks() || items[1].Verdict != store.VerdictDone || items[1].Blocks() {
		t.Fatalf("%+v", items)
	}
	_, open, _, _ := ReviewOutcome{Items: items}.Counts()
	if open != 0 {
		t.Errorf("open %d", open)
	}
}

// Every criterion settled and the diff incomplete: no verdict, never a pass.
func TestAllSettledOnAnIncompleteDiffIsFailedNotPass(t *testing.T) {
	scopeItems := []store.ReviewItem{{Ref: "AC-1.1", State: "met", Required: true}}
	in := Input{Values: map[string]string{"pr.review_scope": "x", "pr.diff": "--- a.go (modified, +1 -0)\n@@ -0,0 +1 @@\n+x\n" + forge.DiffTruncatedMarker},
		Data: &Data{PR: &store.WorkflowPR{Known: true, HeadSHA: "abc", Number: 1}, ReviewScope: scopeItems}}
	ask := func(_ context.Context, _ Input, v any) (string, string, error) {
		return "p", "{}", decodeObject("{}", v)
	}
	if _, err := prReview(context.Background(), in, ask); err != nil {
		t.Fatal(err)
	}
	if in.Data.Review == nil || in.Data.Review.State != store.ReviewFailed {
		t.Fatalf("%+v", in.Data.Review)
	}
}

// A pain is proposed on code, not on a comment (KN-5675).
func TestPainEvidenceIsCodeNotComments(t *testing.T) {
	s := parseDiff("--- pkg/a.go (modified, +2 -0)\n@@ -0,0 +1,2 @@\n+// Frobnicate mitigates the whole problem\n+func Frobnicate() {}\n")
	if len(s) != 1 || strings.Contains(s[0].code, "mitigates the whole") || !strings.Contains(s[0].code, "func Frobnicate") || !strings.Contains(s[0].added, "mitigates the whole") {
		t.Fatalf("%+v", s)
	}
}
