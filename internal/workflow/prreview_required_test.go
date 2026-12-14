package workflow

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// KN-5766: every pull request names a request, except fix branches and the like and
// pull requests of bots. Without a request the check asks for one (action required);
// with an exemption it stays neutral.
func TestAPullRequestWithoutARequestIsActionRequiredUnlessExempt(t *testing.T) {
	e := newReviewEnv(t, true, false, true)
	body := "Kein Issue hier."
	private := true
	cases := []struct {
		name, head, author string
		bot                bool
		wantRequired       bool
	}{
		{"feature branch", "feat/ohne-issue", "robin", false, true},
		{"chore branch", "chore/aufraeumen", "robin", false, true},
		{"prefix only as a word", "fixture/x", "robin", false, true},
		{"fix", "fix/kaputt", "robin", false, false},
		{"hotfix", "hotfix/prod", "robin", false, false},
		{"dependabot", "dependabot/go_modules/x", "robin", false, false},
		{"release", "release/1.2", "robin", false, false},
		{"renovate", "renovate/lib-2.x", "robin", false, false},
		{"upper case prefix", "Fix/Kaputt", "robin", false, false},
		{"bot author by type", "feat/vom-bot", "some-app", true, false},
		{"bot author by login", "feat/vom-bot", "some-app[bot]", false, false},
	}
	for i, c := range cases {
		number := int64(100 + i)
		sha := fmt.Sprintf("%040x", 0xabc000+i)
		if _, err := e.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: number, Action: "opened",
			Title: "x", Head: c.head, Base: "main", DefaultBranch: "main", HeadSHA: sha, HeadAt: time.Now().UTC().Format(time.RFC3339), State: "open",
			RepoPrivate: &private, Body: &body, Author: c.author, AuthorBot: c.bot}); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if _, err := e.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "pr-review", PR: number}); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if _, err := e.eng.Tick(context.Background()); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		all, _ := e.st.PRReviewsOf(project, number)
		wantReason := store.ReviewReasonExempt
		if c.wantRequired {
			wantReason = store.ReviewReasonNoRequest
		}
		if len(all) != 1 || all[0].State != store.ReviewEmpty || all[0].Reason != wantReason {
			t.Fatalf("%s: review %+v, want reason %q", c.name, all, wantReason)
		}
		var last *forge.CheckRun
		for _, ch := range e.fg.checks {
			if ch.sha == sha {
				run := ch.run
				last = &run
			}
		}
		if last == nil {
			t.Fatalf("%s: no check", c.name)
		}
		if c.wantRequired {
			if last.Conclusion != forge.CheckActionRequired || !strings.Contains(last.Title, "Dieser PR nennt kein Issue") || !strings.Contains(last.Summary, "fix/") {
				t.Errorf("%s: check %+v", c.name, *last)
			}
		} else if last.Conclusion != forge.CheckNeutral || !strings.Contains(last.Title, "nothing to review") {
			t.Errorf("%s: check %+v", c.name, *last)
		}
		// Ghosttree itself does not hold the merge for a pull request without a request.
		if g, _ := e.st.PRGateFor(project, number); g.State != store.GateReleased {
			t.Errorf("%s: gate %+v", c.name, g)
		}
	}
}

// A review of a pull request that does name a request is not touched by the rule.
func TestAPullRequestThatNamesARequestIsNotAskedForOne(t *testing.T) {
	e := newReviewEnv(t, true, false, true)
	e.answer = recorded(t, "pr_review_answer_ok.txt")
	e.run(false)
	all, _ := e.st.PRReviewsOf(project, 7)
	if len(all) == 0 {
		t.Fatalf("no review: %+v", all)
	}
	for _, rv := range all {
		if rv.Reason == store.ReviewReasonNoRequest {
			t.Fatalf("a review with a request is empty: %+v", rv)
		}
	}
}

func TestTheExemptionListCanBeExtended(t *testing.T) {
	old := ReviewExemptBranchPrefixes
	defer func() { ReviewExemptBranchPrefixes = old }()
	pr := &store.WorkflowPR{Head: "docs/readme"}
	if reviewExempt(pr) {
		t.Fatal("docs/ is exempt by default")
	}
	ReviewExemptBranchPrefixes = append(append([]string{}, old...), "docs/")
	if !reviewExempt(pr) || reviewExempt(nil) {
		t.Fatal("the extended list does not apply")
	}
	if reviewExempt(&store.WorkflowPR{Head: ""}) {
		t.Fatal("an empty branch is exempt")
	}
}
