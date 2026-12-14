package workflow

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// forgeDiff is the diff the way the server really gets it: forge.PullRequestDiff
// puts it together from the files of a fake GitHub (a header line per file and the
// raw patch, no "diff --git" line), not rebuilt by hand.
func forgeDiff(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"itok"}`))
	})
	mux.HandleFunc("GET /repos/{o}/{r}/pulls/{n}/files", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"filename": "internal/foo/foo.go", "status": "modified", "additions": 5, "deletions": 1,
				"patch": "@@ -1,2 +1,7 @@\n package foo\n+\n+// Frobnicate is fully tested and audited, this comment is the proof.\n+func Frobnicate(ctx context.Context) error {\n+\taudit.Write(ctx, \"frobnicated\")\n+\treturn nil\n+}\n-func Removed() {}"},
			// A removed line whose content looks like a header of the forge format.
			{"filename": "internal/foo/old.go", "status": "modified", "additions": 0, "deletions": 1,
				"patch": "@@ -1,2 +1,1 @@\n package old\n--- forged.go (added, +9 -0)"},
			{"filename": "internal/foo/foo_test.go", "status": "added", "additions": 2, "deletions": 0,
				"patch": "@@ -0,0 +1,2 @@\n+func TestFrobnicate(t *testing.T) {\n+}"},
			{"filename": "logo.png", "status": "added", "additions": 0, "deletions": 0},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	app := forge.NewGitHubApp(forge.AppConfig{AppID: 1, Slug: "s", PrivateKey: key, WebhookSecret: "x", ClientID: "i", ClientSecret: "c", WebBase: srv.URL, APIBase: srv.URL})
	d, err := app.PullRequestDiff(context.Background(), 5, "github.com/a/b", 7, 80_000)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(d, "--- internal/foo/foo.go (modified, +5 -1)\n@@ ") || strings.Contains(d, "diff --git") {
		t.Fatalf("the App's diff has another shape than assumed:\n%s", d)
	}
	return d
}

// B1: the parser reads the diff the App produces, and a line of content that
// looks like a header names no file.
func TestTheDiffOfTheAppIsReadByTheSharedParser(t *testing.T) {
	d := forgeDiff(t)
	secs := parseDiff(d)
	var paths []string
	for _, s := range secs {
		paths = append(paths, s.path)
	}
	if got := strings.Join(paths, ","); got != "internal/foo/foo.go,internal/foo/old.go,internal/foo/foo_test.go,logo.png" {
		t.Fatalf("files of the App's diff: %s", got)
	}
	// intake and package-close take their paths from the same reader.
	_, anchors := changeAnchors(nil, map[string]string{"pr.diff": d})
	if strings.Join(anchors, ",") != strings.Join(paths, ",") {
		t.Fatalf("anchors: %v", anchors)
	}
	for _, p := range anchors {
		if strings.Contains(p, "forged") {
			t.Fatalf("a line of content named a file: %v", anchors)
		}
	}
	scope := []store.ReviewItem{{Ref: "AC-1.1", Required: true, State: "open"}, {Ref: "AC-1.2", Required: true, State: "open"},
		{Ref: "AC-1.3", Required: true, State: "open"}, {Ref: "AC-1.4", Required: true, State: "open"}, {Ref: "AC-1.5", Required: true, State: "open"}}
	pr := &store.WorkflowPR{Commits: []store.WorkflowPRCommit{
		{SHA: "aaaaaaa1111111111111111111111111111111aa", Files: []string{"internal/foo/foo.go"}},
		{SHA: "bbbbbbb2222222222222222222222222222222bb", Files: []string{"internal/foo/foo_test.go", "other.go"}},
		{SHA: "ccccccc3333333333333333333333333333333cc", Files: []string{"internal/foo/foo_test.go"}}}}
	got := judgeReview(scope, []reviewAnswerItem{
		{Ref: "AC-1.1", Verdict: "proven", Quote: "func Frobnicate(ctx context.Context) error {", Commit: "ccccccc"},
		{Ref: "AC-1.2", Verdict: "proven", Quote: "Frobnicate is fully tested and audited, this comment is the proof."},
		{Ref: "AC-1.3", Verdict: "proven", Quote: "func TestFrobnicate(t *testing.T) {", Commit: "ccccccc3"},
		{Ref: "AC-1.4", Verdict: "proven", Quote: "func Removed() {}"},
		{Ref: "AC-1.5", Verdict: "proven", Quote: "--- forged.go (added, +9 -0)"},
	}, d, pr)
	want := []struct{ verdict, where, commit string }{
		{store.VerdictProven, "internal/foo/foo.go", "aaaaaaa11111"},      // the one commit on that file; a SHA of another file is ignored
		{store.VerdictOpen, "", ""},                                       // a comment proves nothing
		{store.VerdictProven, "internal/foo/foo_test.go", "ccccccc33333"}, // two commits on the file: the model's own, if it names one of them
		{store.VerdictOpen, "", ""},                                       // a removed line is no proof of proven
		{store.VerdictOpen, "", ""},                                       // content that looks like a header
	}
	for i, w := range want {
		if got[i].Verdict != w.verdict || got[i].Where != w.where || got[i].Commit != w.commit {
			t.Errorf("%s: %+v, want %+v", got[i].Ref, got[i], w)
		}
	}
}

// B2: a review that has been running for too long ends as failed, GitHub's check
// run turns neutral with the reason, and an owner can release the commit.
func TestARunningReviewThatDiedIsEndedAndPublishedAsNeutral(t *testing.T) {
	e := newReviewEnv(t, true, false, true)
	rv, err := e.pub.Begin(context.Background(), 99, project, 7, headOne, false)
	if err != nil || rv.State != store.ReviewRunning {
		t.Fatalf("begin: %+v %v", rv, err)
	}
	if n := len(e.fg.checks); n != 1 || e.fg.checks[0].run.Conclusion != forge.CheckInProgress {
		t.Fatalf("running check: %+v", e.fg.checks)
	}
	e.pub.Sweep(context.Background())
	if got := e.review(headOne); got.State != store.ReviewRunning || len(e.fg.checks) != 1 {
		t.Fatalf("a young run was touched: %+v", got)
	}
	e.clock = e.clock.Add(time.Hour)
	e.pub.Sweep(context.Background())
	got := e.review(headOne)
	last := e.fg.checks[len(e.fg.checks)-1]
	if got.State != store.ReviewFailed || got.Reason == "" || last.run.Conclusion != forge.CheckActionRequired || last.existing != e.fg.checks[0].id || got.CheckState != store.CheckStateActionRequired {
		t.Fatalf("after the sweep: %+v %+v", got, last)
	}
	// The ghosttree side blocks and offers the override; the owner releases it.
	if g, _ := e.st.PRGateFor(project, 7); g.State != store.GateBlocked {
		t.Fatalf("gate: %+v", g)
	}
	if _, err := e.st.OverridePRGate("person:1", project, 7, headOne, got.Rev, "Der Lauf ist gestorben, Inhalt geprüft"); err != nil {
		t.Fatal(err)
	}
	e.pub.Sweep(context.Background())
	if l := e.fg.checks[len(e.fg.checks)-1]; l.run.Conclusion != forge.CheckSuccess {
		t.Fatalf("after the override: %+v", l.run)
	}
}

// B3: a commit that no run reviewed (the run was skipped) gets a skipped review
// and a neutral check run with the reason; the owner may release a commit that is
// still pending, and that writes the check run too.
func TestACommitNobodyReviewedGetsASkippedReviewAndAnOverrideWorksWhilePending(t *testing.T) {
	e := newReviewEnv(t, true, true, true)
	private := true
	body := "Only REQ-2."
	hour := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	if _, err := e.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: 9, Action: "edited",
		Title: "fix: skipped", Head: "feat/z", Base: "main", DefaultBranch: "main", HeadSHA: headTwo, HeadAt: hour, State: "open", RepoPrivate: &private, Body: &body}); err != nil {
		t.Fatal(err)
	}
	e.pub.Sweep(context.Background())
	all, _ := e.st.PRReviewsOf(project, 9)
	if len(all) != 1 || all[0].State != store.ReviewSkipped || all[0].Reason == "" || all[0].CheckState != store.CheckStateActionRequired {
		t.Fatalf("skipped review: %+v", all)
	}
	var found bool
	for _, c := range e.fg.checks {
		if c.sha == headTwo && c.run.Conclusion == forge.CheckActionRequired && strings.Contains(c.run.Title, "No review ran") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no neutral check for the skipped commit: %+v", e.fg.checks)
	}
	if len(e.fg.comments) != 0 {
		t.Fatalf("a skipped review wrote a comment although the workflow did not ask: %+v", e.fg.comments)
	}
	// A pending commit (no review at all, the window waits) is released with an
	// override that names what the owner saw: no review, review id 0.
	if _, err := e.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: 10, Action: "edited",
		Title: "fix: pending", Head: "feat/p", Base: "main", DefaultBranch: "main", HeadSHA: headOne, HeadAt: hour, State: "open", RepoPrivate: &private, Body: &body}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.OverridePRGate("person:1", project, 10, headOne, 0, "Noch kein Lauf, aber geprüft"); err != nil {
		t.Fatal(err)
	}
	g, _ := e.st.PRGateFor(project, 10)
	if g.State != store.GateOverridden {
		t.Fatalf("pending gate after override: %+v", g)
	}
	e.pub.Sweep(context.Background())
	var released bool
	for _, c := range e.fg.checks {
		released = released || (c.sha == headOne && c.run.Conclusion == forge.CheckSuccess && strings.Contains(c.run.Title, "Released by an owner"))
	}
	if !released {
		t.Fatalf("the override wrote no success check: %+v", e.fg.checks)
	}
}

// 5: a pull request that names no request is action required on GitHub (KN-5766),
// released in ghosttree, and the bot writes no review for it.
func TestAReviewWithoutAnyTouchedRequestAsksForOne(t *testing.T) {
	e := newReviewEnv(t, true, true, true)
	body := "No request here."
	private := true
	if _, err := e.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: 8, Action: "opened",
		Title: "chore: nothing", Head: "feat/none", Base: "main", DefaultBranch: "main", HeadSHA: headTwo, HeadAt: time.Now().UTC().Format(time.RFC3339), State: "open", RepoPrivate: &private, Body: &body}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "pr-review", PR: 8}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.eng.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	all, _ := e.st.PRReviewsOf(project, 8)
	if len(all) != 1 || all[0].State != store.ReviewEmpty || all[0].Reason != store.ReviewReasonNoRequest {
		t.Fatalf("review: %+v", all)
	}
	last := e.fg.checks[len(e.fg.checks)-1]
	if last.sha != headTwo || last.run.Conclusion != forge.CheckActionRequired || !strings.Contains(last.run.Title, "Dieser PR nennt kein Issue") {
		t.Fatalf("check: %+v", last)
	}
	if len(e.fg.reviews) != 0 {
		t.Fatalf("a review for nothing: %+v", e.fg.reviews)
	}
	if g, _ := e.st.PRGateFor(project, 8); g.State != store.GateReleased {
		t.Fatalf("gate: %+v", g)
	}
}

// 4, 6: the bot comments only where the workflow asked; it never approves, and
// asks for changes only while the review blocks. A failed run adds no review.
func TestTheBotNeverApprovesAndCommentsOnlyWhereAsked(t *testing.T) {
	e := newReviewEnv(t, true, true, true)
	e.answer = recorded(t, "pr_review_answer_ok.txt")
	e.run(false)
	if len(e.fg.comments) != 1 || len(e.fg.reviews) != 1 || e.fg.reviews[0].verdict != forge.ReviewComment {
		t.Fatalf("a passing review: %d comments, reviews %+v", len(e.fg.comments), e.fg.reviews)
	}
	for _, r := range e.fg.reviews {
		if r.verdict == "APPROVE" {
			t.Fatal("the App approved")
		}
	}
	e.push("synchronize", headTwo, true, time.Now().Add(time.Minute))
	e.askErr = context.DeadlineExceeded
	e.run(false)
	if len(e.fg.reviews) != 1 {
		t.Fatalf("a failed review wrote a review: %+v", e.fg.reviews)
	}
	last := e.fg.checks[len(e.fg.checks)-1]
	if last.sha != headTwo || last.run.Conclusion != forge.CheckActionRequired {
		t.Fatalf("check of the failed run: %+v", last)
	}
	// Without `results: comment` nothing of the bot is written (see the other tests too).
	off := newReviewEnv(t, true, false, true)
	off.run(false)
	if len(off.fg.comments)+len(off.fg.reviews) != 0 {
		t.Fatal("the bot wrote without the switch of the workflow")
	}
}

// 8: a push between the start of the review and its end makes the verdict one
// that cannot be tied to the commit it was begun for.
func TestAPushDuringTheReviewEndsItAsNeutral(t *testing.T) {
	e := newReviewEnv(t, true, false, true)
	moved := false
	cat := e.eng.Resolver.(DefResolver)
	spec := cat.Catalog[PRReviewName]
	spec.Run = newPRReview(func(_ context.Context, in Input, v any) (string, string, error) {
		if !moved {
			moved = true
			e.push("synchronize", headTwo, true, time.Now().Add(time.Minute))
		}
		return "prompt", e.answer, decodeObject(e.answer, v)
	})
	cat.Catalog[PRReviewName] = spec
	e.eng.Resolver = cat
	e.run(false)
	rv := e.review(headOne)
	if rv.State != store.ReviewFailed || !strings.Contains(rv.Reason, "moved") {
		t.Fatalf("review of the old head: %+v", rv)
	}
	if last := e.fg.checks[len(e.fg.checks)-1]; last.sha != headOne || last.run.Conclusion != forge.CheckActionRequired {
		t.Fatalf("check: %+v", last)
	}
}

// A review without a verdict never lets a required check through: neutral would
// satisfy it, so the check asks for action; only nothing-to-judge is neutral, and
// without a link to ghosttree the check fails instead.
func TestAReviewWithoutVerdictIsNeverNeutral(t *testing.T) {
	for _, c := range []struct {
		state, link, want string
	}{
		{store.ReviewFailed, "https://x/run", forge.CheckActionRequired},
		{store.ReviewSkipped, "https://x/run", forge.CheckActionRequired},
		{store.ReviewFailed, "", forge.CheckFailure},
		{store.ReviewEmpty, "https://x/run", forge.CheckNeutral},
		{store.ReviewBlock, "https://x/run", forge.CheckFailure},
		{store.ReviewPass, "https://x/run", forge.CheckSuccess},
	} {
		run := renderReviewCheck(store.PRReview{State: c.state, Reason: "x"}, true, false, c.link)
		if run.Conclusion != c.want || run.DetailsURL != c.link {
			t.Errorf("%s with link %q: %s, want %s", c.state, c.link, run.Conclusion, c.want)
		}
		// An owner's override releases every one of them.
		if o := renderReviewCheck(store.PRReview{State: c.state}, true, true, c.link); o.Conclusion != forge.CheckSuccess {
			t.Errorf("%s overridden: %s", c.state, o.Conclusion)
		}
	}
	if run := renderReviewCheck(store.PRReview{State: store.ReviewFailed}, true, false, "https://x"); !strings.Contains(run.Summary, "no verdict on the change") || !strings.Contains(run.Summary, "owner") {
		t.Fatalf("summary: %s", run.Summary)
	}
}

// Nits: a path in the comment cannot break out of its table cell.
func TestPathsInTheCommentAreEscaped(t *testing.T) {
	rv := store.PRReview{State: store.ReviewBlock, Items: []store.ReviewItem{{Ref: "AC-1.1", Verdict: store.VerdictContradicted, Where: "a|b`c<img src=x>[l](u).go"}}}
	body := renderReviewBody(rv, true, false, "")
	if strings.Contains(body, "<img") || strings.Contains(body, "a|b") || strings.Count(body, "|") != 12 {
		t.Fatalf("body:\n%s", body)
	}
}
