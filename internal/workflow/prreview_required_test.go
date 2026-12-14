package workflow

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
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
		{"release without any package behind it", "release/1.2", "robin", false, true},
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

// KN-5766 (addition): a release pull request is no exception. Its scope is built from the
// pull requests merged into dev that it brings to main: their packages and requests, done ones
// shown as "already done". It is empty only if none of them has a package or request.
func TestAReleasePullRequestCarriesThePackagesOfTheMergedPullRequests(t *testing.T) {
	e := newReviewEnv(t, true, false, true)
	private := true
	at := time.Now().UTC().Format(time.RFC3339)
	body := "Release."
	shaOf := func(n int) string { return fmt.Sprintf("%040x", 0xdead00+n) }
	for _, p := range []struct {
		n      int64
		branch string
		req    int64
		pkg    bool
	}{{21, "feat/a", 1, true}, {22, "feat/b", 2, true}, {23, "feat/c", 0, false}} {
		if p.pkg {
			if _, err := e.st.CreatePackage(requestdomain.PackageInput{Project: project, Branch: p.branch, Members: []requestdomain.PackageMember{{RequestID: p.req}}}); err != nil {
				t.Fatal(err)
			}
		}
		for _, action := range []string{"opened", "closed"} {
			state, merge := "open", ""
			if action == "closed" {
				state, merge = "merged", shaOf(int(p.n))
			}
			if _, err := e.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: p.n, Action: action,
				Title: "x", Head: p.branch, Base: "dev", DefaultBranch: "main", MergeSHA: merge, HeadSHA: shaOf(int(p.n) + 100), HeadAt: at, State: state, RepoPrivate: &private, Body: &body}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The criterion of request 2 is settled in the ledger already.
	if err := e.st.SetCriterionState(4, "waived", requestdomain.Evidence{Kind: "session", Ref: "run:1", Person: "robin"}); err != nil {
		t.Fatal(err)
	}
	release := func(n int64, branch string, merges ...int) {
		t.Helper()
		if _, err := e.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: n, Action: "opened",
			Title: "Release", Head: branch, Base: "main", DefaultBranch: "main", HeadSHA: shaOf(int(n) + 100), HeadAt: at, State: "open", RepoPrivate: &private, Body: &body}); err != nil {
			t.Fatal(err)
		}
		var commits []store.PullCommit
		for _, m := range merges {
			commits = append(commits, store.PullCommit{SHA: shaOf(m), Title: "Merge", Message: "Merge"})
		}
		if _, err := e.st.RecordPullCommits(store.PullCommitsChange{InstallationID: 77, Remote: project, Number: n, Commits: commits}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "pr-review", PR: n}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.eng.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	release(30, "release/1.0", 21, 22)
	all, _ := e.st.PRReviewsOf(project, 30)
	if len(all) != 1 || all[0].Reason == store.ReviewReasonNoRequest {
		t.Fatalf("release review: %+v", all)
	}
	var fromFirst, doneFromSecond bool
	for _, it := range all[0].Items {
		fromFirst = fromFirst || it.RequestID == 1
		doneFromSecond = doneFromSecond || (it.RequestID == 2 && it.Verdict == store.VerdictDone)
	}
	if !fromFirst || !doneFromSecond {
		t.Fatalf("items: %+v", all[0].Items)
	}
	// Only a pull request without a package behind it: nothing to carry, so action required.
	release(31, "release/1.1", 23)
	all, _ = e.st.PRReviewsOf(project, 31)
	if len(all) != 1 || all[0].State != store.ReviewEmpty || all[0].Reason != store.ReviewReasonNoRequest {
		t.Fatalf("empty release review: %+v", all)
	}
}

// settledRelease sets up a release pull request (number 40) over one merged pull request (21) whose
// package holds request 1, with every criterion of requests 1 and 2 settled in the ledger, a huge
// diff and a model that would fail if it were asked, runs the review and returns it.
type releaseOpts struct {
	base       string // base of the release, default main
	headRemote string // head repository, default the same
	body       string // text of the release pull request
	extraOwn   bool   // a commit of its own
	settleAll  bool   // settle the third criterion of request 1 as well
}

func settledRelease(t *testing.T, o releaseOpts) (*reviewEnv, []store.PRReview) {
	t.Helper()
	e := newReviewEnv(t, true, false, true)
	private := true
	at := time.Now().UTC().Format(time.RFC3339)
	body := "Release."
	if o.body != "" {
		body = o.body
	}
	base := o.base
	if base == "" {
		base = "main"
	}
	headRemote := o.headRemote
	if headRemote == "" {
		headRemote = project
	}
	shaOf := func(n int) string { return fmt.Sprintf("%040x", 0xbeef00+n) }
	if _, err := e.st.CreatePackage(requestdomain.PackageInput{Project: project, Branch: "feat/a", Members: []requestdomain.PackageMember{{RequestID: 1}}}); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"opened", "closed"} {
		state, merge := "open", ""
		if action == "closed" {
			state, merge = "merged", shaOf(21)
		}
		if _, err := e.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: 21, Action: action,
			Title: "x", Head: "feat/a", Base: "dev", DefaultBranch: "main", MergeSHA: merge, HeadSHA: shaOf(121), HeadAt: at, State: state, RepoPrivate: &private, Body: &body}); err != nil {
			t.Fatal(err)
		}
	}
	settle := func(ids ...int64) {
		for _, id := range ids {
			if err := e.st.SetCriterionState(id, "met", requestdomain.Evidence{Kind: "session", Ref: "run:1", Person: "robin"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	settle(1, 2)
	if _, err := e.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: headRemote, Number: 40, Action: "opened",
		Title: "Release", Head: "release/2.0", Base: base, DefaultBranch: "main", HeadSHA: shaOf(140), HeadAt: at, State: "open", RepoPrivate: &private, Body: &body}); err != nil {
		t.Fatal(err)
	}
	commits := []store.PullCommit{{SHA: shaOf(21), Title: "Merge", Message: "Merge"}}
	if o.extraOwn {
		commits = append(commits, store.PullCommit{SHA: shaOf(99), Title: "own", Message: "own code", Parents: []string{shaOf(21)}})
	}
	if _, err := e.st.RecordPullCommits(store.PullCommitsChange{InstallationID: 77, Remote: project, Number: 40, Commits: commits}); err != nil {
		t.Fatal(err)
	}
	e.diff = "--- a/x.go (modified, +9 -0)\n@@ -1,0 +1,9 @@\n" + strings.Repeat("+line of a very large release diff\n", 60000)
	e.askErr = context.DeadlineExceeded
	review := func() {
		t.Helper()
		if _, err := e.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "pr-review", PR: 40}); err != nil {
			if o.headRemote != "" {
				// A fork is no pull request of the project: no run can even start for it.
				return
			}
			t.Fatal(err)
		}
		if _, err := e.eng.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if !o.settleAll {
		// One criterion is still open: the model is asked as before (and fails here), no pass.
		review()
		if open, _ := e.st.PRReviewsOf(project, 40); len(open) != 1 || open[0].State == store.ReviewPass {
			t.Fatalf("an open criterion passed without a model: %+v", open)
		}
	}
	settle(3)
	review()
	all, _ := e.st.PRReviewsOf(project, 40)
	return e, all
}

// A2: a release pull request whose scope holds only criteria the ledger has settled passes without
// a model call and without a look at its diff, however large or incomplete the diff is. An open
// criterion in the scope is judged as before.
func TestAReleaseOfSettledCriteriaPassesWithoutModelOrDiff(t *testing.T) {
	_, all := settledRelease(t, releaseOpts{})
	if len(all) != 1 || all[0].State != store.ReviewPass || len(all[0].Items) == 0 {
		t.Fatalf("settled release review: %+v", all)
	}
	for _, it := range all[0].Items {
		if it.Verdict != store.VerdictDone {
			t.Fatalf("item: %+v", it)
		}
	}
}

// The shortcut needs every condition: a repository of its own (no fork), the default branch as
// base, a scope from the merged pull requests only, and no commit of the release's own. Without
// one of them the normal review runs (here the model fails, so there is no pass).
func TestTheReleaseShortcutNeedsEveryCondition(t *testing.T) {
	for name, o := range map[string]releaseOpts{
		"wrong base":              {base: "dev"},
		"request named in text":   {body: "Siehe auch REQ-2, schon erledigt."},
		"commit of its own":       {extraOwn: true},
		"fork":                    {headRemote: "github.com/evil/app"},
		"request named in text 2": {body: "AC-2.1"},
	} {
		o.settleAll = true
		_, all := settledRelease(t, o)
		for _, rv := range all {
			if rv.State == store.ReviewPass {
				t.Errorf("%s: passed by the shortcut: %+v", name, rv)
			}
		}
	}
}

// A4: only the pull requests merged since the last release count, and only a bounded number.
func TestAReleaseReadsOnlyThePullsSinceTheLastRelease(t *testing.T) {
	e := newReviewEnv(t, true, false, true)
	private := true
	at := time.Now().UTC().Format(time.RFC3339)
	body := "x"
	shaOf := func(n int) string { return fmt.Sprintf("%040x", 0xfeed00+n) }
	merge := func(n int64, head, base string) {
		t.Helper()
		for _, action := range []string{"opened", "closed"} {
			state, ms := "open", ""
			if action == "closed" {
				state, ms = "merged", shaOf(int(n))
			}
			if _, err := e.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: n, Action: action,
				Title: "x", Head: head, Base: base, DefaultBranch: "main", MergeSHA: ms, HeadSHA: shaOf(int(n) + 500), HeadAt: at, State: state, RepoPrivate: &private, Body: &body}); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(1100 * time.Millisecond)
	}
	merge(51, "feat/old", "dev")
	merge(52, "release/1.0", "main")
	merge(53, "feat/new", "dev")
	if _, err := e.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: 54, Action: "opened",
		Title: "Release", Head: "release/1.1", Base: "main", DefaultBranch: "main", HeadSHA: shaOf(554), HeadAt: at, State: "open", RepoPrivate: &private, Body: &body}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.RecordPullCommits(store.PullCommitsChange{InstallationID: 77, Remote: project, Number: 54, Commits: []store.PullCommit{
		{SHA: shaOf(51), Title: "old", Message: "old"}, {SHA: shaOf(53), Title: "new", Message: "new"}}}); err != nil {
		t.Fatal(err)
	}
	got, err := e.st.PullsMergedInto(project, 54)
	if err != nil || len(got) != 1 || got[0] != 53 {
		t.Fatalf("pulls since the last release: %v %v", got, err)
	}
}
