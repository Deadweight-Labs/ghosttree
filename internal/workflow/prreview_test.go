package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

const (
	headOne = "1111111111111111111111111111111111111111"
	headTwo = "2222222222222222222222222222222222222222"
)

const reviewDiff = `diff --git a/internal/foo/foo.go b/internal/foo/foo.go
index 0000000..1111111 100644
--- a/internal/foo/foo.go
+++ b/internal/foo/foo.go
@@ -1,3 +1,9 @@
 package foo
+
+func Frobnicate(ctx context.Context) error {
+	audit.Write(ctx, "frobnicated")
+	return nil
+}
-func Removed() {}
diff --git a/internal/foo/foo_test.go b/internal/foo/foo_test.go
new file mode 100644
--- /dev/null
+++ b/internal/foo/foo_test.go
@@ -0,0 +1,3 @@
+func TestFrobnicate(t *testing.T) {
+}
`

// fakeReviewForge is GitHub as far as the review needs it: it records every
// call and answers with ids, or with the error a test sets.
type fakeReviewForge struct {
	mu       sync.Mutex
	checks   []fakeCheck
	comments []fakeComment
	reviews  []fakeReview
	checkErr error
	nextID   int64
	// dismissed are the ids of the reviews taken back.
	dismissed []int64
}

type fakeCheck struct {
	sha      string
	run      forge.CheckRun
	existing int64
	id       int64
}

type fakeComment struct {
	pr       int64
	body     string
	existing int64
	id       int64
}

type fakeReview struct {
	pr                 int64
	sha, verdict, body string
}

func (f *fakeReviewForge) PublishCheckRun(_ context.Context, _ int64, _, sha string, run forge.CheckRun, existing int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.checkErr != nil {
		return 0, f.checkErr
	}
	id := existing
	if id == 0 {
		f.nextID++
		id = 100 + f.nextID
	}
	f.checks = append(f.checks, fakeCheck{sha, run, existing, id})
	return id, nil
}

func (f *fakeReviewForge) UpsertPullComment(_ context.Context, _ int64, _ string, pr int64, body string, existing int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := existing
	if id == 0 {
		f.nextID++
		id = 500 + f.nextID
	}
	f.comments = append(f.comments, fakeComment{pr, body, existing, id})
	return id, nil
}

func (f *fakeReviewForge) SubmitPullReview(_ context.Context, _ int64, _ string, pr int64, sha, verdict, body string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reviews = append(f.reviews, fakeReview{pr, sha, verdict, body})
	return int64(len(f.reviews)), nil
}

func (f *fakeReviewForge) DismissPullReview(_ context.Context, _ int64, _ string, pr, reviewID int64, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dismissed = append(f.dismissed, reviewID)
	return nil
}

func (f *fakeReviewForge) created() (comments int) {
	for _, c := range f.comments {
		if c.existing == 0 {
			comments++
		}
	}
	return
}

type reviewEnv struct {
	t      *testing.T
	st     *store.Store
	fg     *fakeReviewForge
	pub    *ReviewPublisher
	eng    *Engine
	answer string
	askErr error
	clock  time.Time
	// diff is what the App returns for the pull request.
	diff string
}

func recorded(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// newReviewEnv is a server with a project, a GitHub installation, two requests
// (REQ-1 in the work package of the pull request, mandatory; REQ-2 only named in
// its text), the pull request #7 and the workflow pr-review whose model is the
// recorded answer in env.answer.
func newReviewEnv(t *testing.T, private, bot, withForge bool) *reviewEnv {
	t.Helper()
	st, err := store.OpenRuntime(filepath.Join(t.TempDir(), "wf.db"), store.DefaultWriterConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.AddPerson("robin"); err != nil {
		t.Fatal(err)
	}
	org, err := st.CreateOrg("person:1", "Alpha", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimProject("person:1", project, "alpha"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ConnectSourceWithInstallation("person:1", org.ID, "github", "alpha", 77, nil); err != nil {
		t.Fatal(err)
	}
	mk := func(title string, criteria ...string) int64 {
		d, err := st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: title, Scope: scope.Axes{Project: project}, Person: "robin"}, Criteria: criteria, AuthorID: 1})
		if err != nil {
			t.Fatal(err)
		}
		return d.Request.ID
	}
	reqA := mk("Frobnicate einfuehren", "Kriterium Alpha geheim", "Kriterium Beta geheim", "Kriterium Gamma geheim")
	reqB := mk("Nebenbei erwaehnt", "Kriterium Delta geheim")
	if reqA != 1 || reqB != 2 {
		t.Fatalf("request numbers %d %d", reqA, reqB)
	}
	if _, err := st.CreatePackage(requestdomain.PackageInput{Project: project, Branch: "feat/x", Members: []requestdomain.PackageMember{{RequestID: reqA}}}); err != nil {
		t.Fatal(err)
	}
	env := &reviewEnv{t: t, st: st, fg: &fakeReviewForge{}, answer: recorded(t, "pr_review_answer.txt"), clock: time.Now(), diff: reviewDiff}
	env.push("opened", headOne, private, time.Now())
	var fg ReviewForge
	if withForge {
		fg = env.fg
	}
	env.pub = &ReviewPublisher{Store: st, Forge: fg, BaseURL: "https://gt.example", Now: func() time.Time { return env.clock }, OnError: func(err error) { t.Log("publisher:", err) }}
	cat := DefaultCatalog()
	spec := cat[PRReviewName]
	spec.Run = newPRReview(func(_ context.Context, in Input, v any) (string, string, error) {
		if env.askErr != nil {
			return "prompt", "", env.askErr
		}
		return "prompt", env.answer, decodeObject(env.answer, v)
	})
	cat[PRReviewName] = spec
	env.eng = &Engine{Store: st, Resolver: DefResolver{Store: st, Catalog: cat, Review: env.pub,
		PRDiff: func(context.Context, string, int64) (string, error) { return env.diff, nil }}}
	tpl, _ := TemplateByName("pr-review")
	text := tpl.Text
	if bot {
		// The comment and the review of the bot are on per workflow.
		text = strings.Replace(text, "  review: 1\n", "  review: 1\n  comment: 1\n", 1)
	}
	saveDefAs(t, st, "pr-review", text, 0)
	return env
}

func (e *reviewEnv) push(action, sha string, private bool, at time.Time) {
	e.t.Helper()
	body := "Implements REQ-1, see also REQ-2. Commit message says: Frobnicate is covered by tests in the commit message of the author"
	if _, err := e.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: 7, Action: action,
		Title: "feat: Frobnicate", Head: "feat/x", Base: "main", DefaultBranch: "main", HeadSHA: sha, HeadAt: at.UTC().Format(time.RFC3339), State: "open",
		RepoPrivate: &private, Body: &body}); err != nil {
		e.t.Fatal(err)
	}
}

// run starts the workflow by hand on pull request 7 and lets the engine work.
func (e *reviewEnv) run(dry bool) store.WorkflowRun {
	e.t.Helper()
	r, err := e.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "pr-review", PR: 7, DryRun: dry})
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.eng.Tick(context.Background()); err != nil {
		e.t.Fatal(err)
	}
	got, _, err := e.st.WorkflowRunByID(r.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

func (e *reviewEnv) review(head string) store.PRReview {
	e.t.Helper()
	all, err := e.st.PRReviewsOf(project, 7)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, r := range all {
		if r.HeadSHA == head {
			return r
		}
	}
	e.t.Fatalf("no review of %s among %+v", head, all)
	return store.PRReview{}
}

// AC-838.2 and AC-838.3, private repository: a run by hand reviews the pull
// request. The criteria come from the package, from REQ-n in the text of the
// pull request; a verdict stands only on a passage of the diff (the one backed
// by a commit message is thrown away, and so is a criterion nobody named). The
// review is stored, no criterion is met, and the check run is in_progress while
// the run works, then failure at the same commit with the link to the run.
func TestAReviewIsStoredNeverMeetsACriterionAndShowsAsOneCheckRun(t *testing.T) {
	e := newReviewEnv(t, true, false, true)
	run := e.run(false)
	if run.State != store.RunDone || !strings.Contains(run.Result, "4 criteria: 2 proven, 2 open, 0 contradicted; blocks the merge (2)") {
		t.Fatalf("run: %+v", run)
	}
	rv := e.review(headOne)
	if rv.State != store.ReviewBlock || rv.Proven != 2 || rv.Open != 2 || rv.Blocked != 2 || rv.RunID != run.ID {
		t.Fatalf("review: %+v", rv)
	}
	by := map[string]store.ReviewItem{}
	for _, i := range rv.Items {
		by[i.Ref] = i
	}
	if i := by["AC-1.1"]; i.Verdict != store.VerdictProven || i.Where != "internal/foo/foo.go" || !i.Required || i.Source != "package" {
		t.Fatalf("AC-1.1: %+v", i)
	}
	if i := by["AC-1.2"]; i.Verdict != store.VerdictOpen || i.Quote != "" || i.Commit != "" {
		t.Fatalf("a quote of the commit message proved a criterion: %+v", i)
	}
	if i := by["AC-2.1"]; i.Verdict != store.VerdictProven || i.Required || i.Source != "text" {
		t.Fatalf("a request named in the text: %+v", i)
	}
	if _, ok := by["AC-9.9"]; ok {
		t.Fatal("a criterion nobody named got a verdict")
	}
	// Nothing was met.
	for _, id := range []int64{1, 2} {
		d, err := e.st.RequestByID(id)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range d.Criteria {
			if c.State != "open" {
				t.Fatalf("a review met %d.%d", id, c.Number)
			}
		}
	}
	// The check run: running first, then the verdict on the same run.
	if len(e.fg.checks) != 2 {
		t.Fatalf("check calls: %+v", e.fg.checks)
	}
	first, last := e.fg.checks[0], e.fg.checks[1]
	if first.run.Conclusion != forge.CheckInProgress || first.run.Name != ReviewCheckName || first.sha != headOne || first.existing != 0 {
		t.Fatalf("first call: %+v", first)
	}
	if last.run.Conclusion != forge.CheckFailure || last.sha != headOne || last.existing != first.id {
		t.Fatalf("last call: %+v", last)
	}
	if want := fmt.Sprintf("https://gt.example/ui/alpha/app/workflows/runs/%d", run.ID); last.run.DetailsURL != want || first.run.DetailsURL != want {
		t.Fatalf("link %q, want %q", last.run.DetailsURL, want)
	}
	// A private repository gets references and files, never a criterion's text or a quote.
	for _, want := range []string{"AC-1.2", "internal/foo/foo.go", "holds the merge"} {
		if !strings.Contains(last.run.Summary, want) {
			t.Errorf("summary lacks %q:\n%s", want, last.run.Summary)
		}
	}
	for _, secret := range []string{"geheim", "Frobnicate", "Frobnicate einfuehren"} {
		if strings.Contains(last.run.Summary+last.run.Title, secret) {
			t.Errorf("the check run leaks %q:\n%s", secret, last.run.Summary)
		}
	}
	if rv.CheckState != store.CheckStateFailure || rv.CheckRunID != last.id || rv.PublishNote != "" {
		t.Fatalf("what GitHub shows: %+v", rv)
	}
	g, _ := e.st.PRGateFor(project, 7)
	if g.State != store.GateBlocked || len(g.Blocking) != 2 {
		t.Fatalf("gate: %+v", g)
	}
}

// AC-838.3, KN-4509: in a public repository the check run has numbers only.
func TestAPublicRepositoryGetsNumbersOnly(t *testing.T) {
	e := newReviewEnv(t, false, true, true)
	e.run(false)
	last := e.fg.checks[len(e.fg.checks)-1]
	if last.run.Conclusion != forge.CheckFailure || !strings.Contains(last.run.Summary, "2 proven, 2 open, 0 contradicted; 2 hold the merge") {
		t.Fatalf("public check: %+v", last.run)
	}
	for _, leak := range []string{"AC-", "REQ-", "foo.go", "Frobnicate", "geheim"} {
		if strings.Contains(last.run.Summary+last.run.Title, leak) {
			t.Errorf("a public check run shows %q:\n%s", leak, last.run.Summary)
		}
	}
	// The comment of the bot is as public as the check run.
	if len(e.fg.comments) != 1 {
		t.Fatalf("comments: %+v", e.fg.comments)
	}
	for _, leak := range []string{"AC-", "foo.go", "Frobnicate"} {
		if strings.Contains(e.fg.comments[0].body, leak) {
			t.Errorf("a public comment shows %q:\n%s", leak, e.fg.comments[0].body)
		}
	}
}

// AC-838.4: with the bot the review writes one comment that later pushes update,
// and a review per head commit: request changes while it blocks, approve when
// it passes. Without the bot nothing of that is written.
func TestTheBotWritesOneCommentThatLaterPushesUpdate(t *testing.T) {
	e := newReviewEnv(t, true, true, true)
	e.run(false)
	if len(e.fg.reviews) != 1 || e.fg.reviews[0].verdict != forge.ReviewRequestChanges || e.fg.reviews[0].sha != headOne {
		t.Fatalf("first review: %+v", e.fg.reviews)
	}
	if len(e.fg.comments) != 1 || !strings.Contains(e.fg.comments[0].body, "AC-1.2") {
		t.Fatalf("first comment: %+v", e.fg.comments)
	}
	firstID := e.fg.comments[0].id
	// A new commit, reviewed again and now fine.
	e.push("synchronize", headTwo, true, time.Now().Add(time.Minute))
	e.answer = recorded(t, "pr_review_answer_ok.txt")
	e.run(false)
	if e.fg.created() != 1 {
		t.Fatalf("a push made a new comment: %+v", e.fg.comments)
	}
	lastComment := e.fg.comments[len(e.fg.comments)-1]
	if lastComment.existing != firstID || lastComment.id != firstID || !strings.Contains(lastComment.body, "3 of 4 criteria proven") {
		t.Fatalf("the comment was not carried on: %+v", lastComment)
	}
	if n := len(e.fg.reviews); n != 2 || e.fg.reviews[1].verdict != forge.ReviewComment || e.fg.reviews[1].sha != headTwo {
		t.Fatalf("second review: %+v", e.fg.reviews)
	}
	last := e.fg.checks[len(e.fg.checks)-1]
	if last.sha != headTwo || last.run.Conclusion != forge.CheckSuccess {
		t.Fatalf("check at the new head: %+v", last)
	}
	if g, _ := e.st.PRGateFor(project, 7); g.State != store.GateReleased {
		t.Fatalf("gate: %+v", g)
	}
	// The same head reviewed again does not review it a second time.
	e.run(false)
	if len(e.fg.reviews) != 2 || e.fg.created() != 1 {
		t.Fatalf("a rerun at the same head: %d reviews, %d comments created", len(e.fg.reviews), e.fg.created())
	}

	off := newReviewEnv(t, true, false, true)
	off.run(false)
	if len(off.fg.comments) != 0 || len(off.fg.reviews) != 0 || len(off.fg.checks) != 2 {
		t.Fatalf("without the bot: %d comments, %d reviews, %d checks", len(off.fg.comments), len(off.fg.reviews), len(off.fg.checks))
	}
}

// AC-838.3: without the right Checks: write the run says why instead of failing
// silently, keeps the verdict, and the sweep writes it once the right is there.
func TestWithoutTheRightTheRunSaysWhyAndTheSweepCatchesUp(t *testing.T) {
	e := newReviewEnv(t, true, true, true)
	e.fg.checkErr = forge.ErrPermissionMissing
	run := e.run(false)
	if run.State != store.RunDone || !strings.Contains(run.Result, "Checks: write") {
		t.Fatalf("run: %+v", run)
	}
	rv := e.review(headOne)
	if rv.State != store.ReviewBlock || rv.PublishNote != store.PublishNoPermission || rv.CheckState != "" {
		t.Fatalf("review: %+v", rv)
	}
	if len(e.fg.comments) != 0 {
		t.Fatal("the bot wrote although the check run could not be")
	}
	// Inside the rest nothing is tried again.
	e.fg.checkErr = nil
	e.pub.Sweep(context.Background())
	if len(e.fg.checks) != 0 {
		t.Fatalf("the sweep tried inside the rest: %+v", e.fg.checks)
	}
	e.clock = e.clock.Add(2 * time.Hour)
	e.pub.Sweep(context.Background())
	rv = e.review(headOne)
	if rv.CheckState != store.CheckStateFailure || rv.PublishNote != "" || len(e.fg.checks) != 1 || e.fg.checks[0].run.Conclusion != forge.CheckFailure {
		t.Fatalf("after the sweep: %+v %+v", rv, e.fg.checks)
	}
	e.pub.Sweep(context.Background())
	if len(e.fg.checks) != 1 {
		t.Fatalf("the sweep wrote a published review again: %d", len(e.fg.checks))
	}

	// No App at all: stored, and the run says so.
	none := newReviewEnv(t, true, false, false)
	run = none.run(false)
	if !strings.Contains(run.Result, "no GitHub App") || none.review(headOne).PublishNote != store.PublishNoApp {
		t.Fatalf("without an app: %+v", run)
	}
}

// AC-838.6 (dry run): a dry run writes no check run, no comment, no review and
// no review row, and notes what it would have stored as its result.
func TestADryRunWritesNoCheckRunAndNoReview(t *testing.T) {
	e := newReviewEnv(t, true, true, true)
	run := e.run(true)
	if run.State != store.RunDone || !run.DryRun || !strings.Contains(run.Result, "dry run: no review stored, no check run written") {
		t.Fatalf("run: %+v", run)
	}
	if len(e.fg.checks)+len(e.fg.comments)+len(e.fg.reviews) != 0 {
		t.Fatalf("a dry run wrote to GitHub: %+v %+v %+v", e.fg.checks, e.fg.comments, e.fg.reviews)
	}
	if all, _ := e.st.PRReviewsOf(project, 7); len(all) != 0 {
		t.Fatalf("a dry run stored a review: %+v", all)
	}
	if g, _ := e.st.PRGateFor(project, 7); g.State != store.GateNone {
		t.Fatalf("a dry run moved the gate: %+v", g)
	}
	dry, err := e.st.WorkflowDryResultsOf(run.ID)
	if err != nil || len(dry) != 1 || dry[0].Kind != ResultReview || !strings.Contains(dry[0].Payload, "blocks the merge") {
		t.Fatalf("dry results: %+v %v", dry, err)
	}
	// A real run by hand afterwards does write (handstart).
	if r := e.run(false); r.State != store.RunDone || len(e.fg.checks) != 2 {
		t.Fatalf("the run by hand: %+v, %d checks", r, len(e.fg.checks))
	}
}

// A review that ends without a verdict (the model failed) is neutral on GitHub
// with the reason, never a failure of the change, and ghosttree holds the merge.
func TestAFailedReviewEndsTheCheckRunAsNeutral(t *testing.T) {
	e := newReviewEnv(t, true, false, true)
	e.askErr = errors.New("the model is down")
	run := e.run(false)
	if run.State != store.RunFailed {
		t.Fatalf("run: %+v", run)
	}
	rv := e.review(headOne)
	last := e.fg.checks[len(e.fg.checks)-1]
	if rv.State != store.ReviewFailed || last.run.Conclusion != forge.CheckActionRequired || !strings.Contains(last.run.Title, "did not run to its end") || !strings.Contains(last.run.Summary, "no verdict on the change") {
		t.Fatalf("review %+v, check %+v", rv, last.run)
	}
	if g, _ := e.st.PRGateFor(project, 7); g.State != store.GateBlocked {
		t.Fatalf("gate: %+v", g)
	}
}

// AC-838.5: an owner's override with a reason releases the head commit in
// ghosttree and turns the check run on GitHub to success; it is shown at the
// pull request and logged on the request of the package.
func TestAnOverrideReleasesTheGateAndTheCheckRun(t *testing.T) {
	e := newReviewEnv(t, true, true, true)
	e.run(false)
	if _, err := e.st.OverridePRGate("person:1", project, 7, headOne, e.review(headOne).Rev, "Hotfix, die Kriterien folgen im naechsten PR"); err != nil {
		t.Fatal(err)
	}
	g, _ := e.st.PRGateFor(project, 7)
	if g.State != store.GateOverridden || g.Override == nil || g.Override.Person != "robin" {
		t.Fatalf("gate: %+v", g)
	}
	before := len(e.fg.checks)
	e.pub.Sweep(context.Background())
	if len(e.fg.checks) != before+1 {
		t.Fatalf("the sweep wrote %d check runs", len(e.fg.checks)-before)
	}
	last := e.fg.checks[len(e.fg.checks)-1]
	if last.run.Conclusion != forge.CheckSuccess || !strings.Contains(last.run.Title, "Released by an owner") || last.existing == 0 {
		t.Fatalf("check after the override: %+v", last)
	}
	if strings.Contains(last.run.Summary, "Hotfix") {
		t.Fatalf("the reason went to GitHub: %s", last.run.Summary)
	}
	if e.review(headOne).CheckState != store.CheckStateSuccess {
		t.Fatal("the stored state of the check run is not success")
	}
	e.pub.Sweep(context.Background())
	if len(e.fg.checks) != before+1 {
		t.Fatal("the sweep wrote the override twice")
	}
	d, err := e.st.RequestByID(1)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range d.Activity {
		found = found || (a.Kind == "gate.overridden" && strings.Contains(a.Data, "Hotfix"))
	}
	if !found {
		t.Fatalf("no activity of the override: %+v", d.Activity)
	}
}

// AC-838.1/2: a push to an open pull request is an event that the workflow
// answers on its own, with the review of the head commit at that moment.
func TestAPushRunsTheReviewOnItsOwn(t *testing.T) {
	e := newReviewEnv(t, true, false, true)
	// The opening of #7 came first: a push inside its window waits and starts no run.
	e.push("synchronize", headTwo, true, time.Now().Add(time.Minute))
	if _, err := e.eng.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if all, _ := e.st.PRReviewsOf(project, 7); len(all) != 0 || len(e.fg.checks) != 0 {
		t.Fatalf("a push inside the window ran at once: %+v", all)
	}
	// Pull request #8 has no event yet: its first push is the event, the next
	// tick makes the run, and the run reviews the head commit it finds.
	body := "Only REQ-2 is touched here."
	private := true
	if _, err := e.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: 8, Action: "synchronize",
		Title: "fix: other", Head: "feat/y", Base: "main", DefaultBranch: "main", HeadSHA: headTwo, HeadAt: time.Now().UTC().Format(time.RFC3339), State: "open",
		RepoPrivate: &private, Body: &body}); err != nil {
		t.Fatal(err)
	}
	rep, err := e.eng.Tick(context.Background())
	if err != nil || rep.Events != 1 || rep.Queued != 1 || rep.Executed != 1 {
		t.Fatalf("tick: %+v %v", rep, err)
	}
	all, err := e.st.PRReviewsOf(project, 8)
	if err != nil || len(all) != 1 || all[0].HeadSHA != headTwo || all[0].State != store.ReviewPass {
		t.Fatalf("review of #8: %+v %v", all, err)
	}
	if n := len(e.fg.checks); n != 2 || e.fg.checks[0].run.Conclusion != forge.CheckInProgress || e.fg.checks[1].run.Conclusion != forge.CheckSuccess {
		t.Fatalf("checks: %+v", e.fg.checks)
	}
}

// Both templates pass the check; the block only runs on a pull request that is
// still open.
func TestTheReviewTemplatesPassTheCheck(t *testing.T) {
	for _, name := range []string{"pr-review", "pr-review-opened"} {
		tpl, ok := TemplateByName(name)
		if !ok {
			t.Fatal(name)
		}
		d, rep := Check(tpl.Text, Env{Alias: func(n string) bool { return n == "mittel" }})
		if !rep.OK() || d.RunUSD != 0.30 || d.MonthUSD <= 0 || d.MonthUSD > 10 || d.MaxOf(ResultReview) != 1 {
			t.Fatalf("%s: %+v %+v", name, d, rep.Errors)
		}
	}
	if _, rep := Check("---\non: pr.merged\nuses: ghosttree/pr-review@v1\nmodel: mittel\nresults:\n  review: 1\n---\n", Env{}); rep.OK() {
		t.Fatal("the review runs on a merged pull request")
	}
	if _, rep := Check("---\non: pr.opened\nuses: ghosttree/pr-review@v1\nmodel: mittel\nresults:\n  knowledge: 1\n---\n", Env{}); rep.OK() {
		t.Fatal("the review writes knowledge")
	}
}

// Evidence of a review comes from the diff only: a passage of a commit message,
// of the text of the pull request, a removed line, or a SHA a message claims
// proves nothing, and the place is the file of the diff that holds the passage.
func TestForgedEvidenceFromCommitMessagesIsThrownAway(t *testing.T) {
	pr := &store.WorkflowPR{Commits: []store.WorkflowPRCommit{{SHA: "1234567890abcdef1234567890abcdef12345678",
		Message: "commit deadbeefdeadbeef\nFrobnicate is covered by tests in the commit message of the author", Files: []string{"internal/foo/foo_test.go"}}}}
	scope := []store.ReviewItem{
		{Ref: "AC-1.1", Required: true, State: "open"}, {Ref: "AC-1.2", Required: true, State: "open"}, {Ref: "AC-1.3", Required: true, State: "open"},
		{Ref: "AC-1.4", Required: true, State: "open"}, {Ref: "AC-1.5", Required: false, State: "open"},
	}
	got := judgeReview(scope, []reviewAnswerItem{
		{Ref: "AC-1.1", Verdict: "proven", Where: "evil.go", Quote: "Frobnicate is covered by tests in the commit message of the author", Commit: "deadbeefdeadbeef"},
		{Ref: "AC-1.2", Verdict: "proven", Where: "x.go", Quote: "func Removed() {}"},
		{Ref: "AC-1.3", Verdict: "proven", Where: "evil.go", Quote: "func Frobnicate(ctx context.Context) error {", Commit: "deadbeefdeadbeef"},
		{Ref: "AC-1.4", Verdict: "proven", Where: "foo.go", Quote: "+func TestFrobnicate(t *testing.T) {", Commit: "1234567890ab"},
		{Ref: "AC-1.5", Verdict: "contradicted", Where: "x.go", Quote: "func Removed() {}"},
	}, reviewDiff, pr)
	want := []struct{ verdict, where, commit string }{
		{store.VerdictOpen, "", ""},
		{store.VerdictOpen, "", ""},
		{store.VerdictProven, "internal/foo/foo.go", ""},
		{store.VerdictProven, "internal/foo/foo_test.go", "1234567890ab"},
		{store.VerdictContradicted, "internal/foo/foo.go", ""},
	}
	for i, w := range want {
		if got[i].Verdict != w.verdict || got[i].Where != w.where || got[i].Commit != w.commit {
			t.Errorf("%s: %+v, want %+v", got[i].Ref, got[i], w)
		}
	}
	// Without a diff nothing can be proven.
	if r := judgeReview(scope[:1], []reviewAnswerItem{{Ref: "AC-1.1", Verdict: "proven", Quote: "func Frobnicate(ctx context.Context) error {"}}, "(no diff available; changed files)\nfoo.go", pr); r[0].Verdict != store.VerdictOpen {
		t.Fatalf("proven without a diff: %+v", r[0])
	}
	// A criterion the model does not mention is open, and the answer's own
	// words about a criterion nobody named are not kept.
	if r := judgeReview(scope[:1], nil, reviewDiff, pr); r[0].Verdict != store.VerdictOpen || r[0].Note != "no verdict" {
		t.Fatalf("no verdict: %+v", r[0])
	}
	// A line "diff --git" inside a hunk is content, not a file header.
	tricky := "diff --git a/a.go b/a.go\n@@ -1 +1,2 @@\n+diff --git a/forged.go b/forged.go\n+func Real() {}\n"
	secs := parseDiff(tricky)
	if len(secs) != 1 || secs[0].path != "a.go" {
		t.Fatalf("sections of a forged header: %+v", secs)
	}
}
