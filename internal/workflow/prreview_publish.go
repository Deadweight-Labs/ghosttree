package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// What the review shows on GitHub (REQ-838): the check run "ghosttree Review"
// at the head commit (running while the run works, then success or failure),
// and, where the App has the right "Pull requests: write", one comment per pull
// request that every review updates and a review that approves or requests
// changes. The check run and the comment are readable by everyone who reads the
// pull request, so a public repository gets numbers only (KN-4509); a private
// one gets the references and the files, never the text of a criterion or a
// quote. A dry run writes nothing of this.

// ReviewCheckName is the name of the check run.
const ReviewCheckName = "ghosttree Review"

const (
	// reviewRetryNoRight: so long an installation without the right is left alone.
	reviewRetryNoRight = time.Hour
	// reviewRateFallback: the rest after a rate limit whose reset is unknown.
	reviewRateFallback = time.Minute
	maxReviewRows      = 50
)

// ReviewForge is what the publisher needs from GitHub; forge.GitHubApp has it.
type ReviewForge interface {
	PublishCheckRun(ctx context.Context, installationID int64, repo, headSHA string, run forge.CheckRun, existingID int64) (int64, error)
	UpsertPullComment(ctx context.Context, installationID int64, repo string, number int64, body string, existingID int64) (int64, error)
	SubmitPullReview(ctx context.Context, installationID int64, repo string, number int64, headSHA, verdict, body string) (int64, error)
}

// ReviewPublisher writes reviews to GitHub. A nil Forge keeps the reviews in
// ghosttree only (and says so on the run); Bot says the App holds "Pull
// requests: write".
type ReviewPublisher struct {
	Store *store.Store
	Forge ReviewForge
	// BaseURL is the address the links of the check run lead to; empty writes
	// no links, as for the check run of the requirements list.
	BaseURL string
	// Bot: write the comment and the review of the bot as well.
	Bot bool
	Now func() time.Time
	// OnError is told about errors that nobody else sees.
	OnError func(error)

	mu     sync.Mutex
	rested map[string]time.Time
}

func (p *ReviewPublisher) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *ReviewPublisher) report(err error) {
	if p.OnError != nil && err != nil {
		p.OnError(err)
	}
}

func (p *ReviewPublisher) resting(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	until, ok := p.rested[key]
	if !ok {
		return false
	}
	if !p.now().Before(until) {
		delete(p.rested, key)
		return false
	}
	return true
}

func (p *ReviewPublisher) rest(key string, until time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rested == nil {
		p.rested = map[string]time.Time{}
	}
	if cur, ok := p.rested[key]; !ok || until.After(cur) {
		p.rested[key] = until
	}
}

func restKey(kind string, installation int64) string { return fmt.Sprintf("%s:%d", kind, installation) }

func (p *ReviewPublisher) link(project string, runID int64) string {
	if p.BaseURL == "" || runID <= 0 {
		return ""
	}
	return fmt.Sprintf("%s/ui/%s/workflows/runs/%d", strings.TrimRight(p.BaseURL, "/"), strings.TrimPrefix(project, "github.com/"), runID)
}

// Begin stores a review of a head commit as running and shows it as running on
// GitHub.
func (p *ReviewPublisher) Begin(ctx context.Context, runID int64, project string, pr int64, head string) (store.PRReview, error) {
	rv, err := p.Store.BeginPRReview(project, pr, head, runID)
	if err != nil {
		return rv, err
	}
	return p.publish(ctx, rv)
}

// Finish stores the verdict and shows it. A nil outcome means the run ended
// without one.
func (p *ReviewPublisher) Finish(ctx context.Context, id int64, o *ReviewOutcome) (store.PRReview, error) {
	state, items := store.ReviewFailed, []store.ReviewItem(nil)
	if o != nil {
		state, items = o.State, o.Items
	}
	rv, err := p.Store.FinishPRReview(id, state, items)
	if err != nil {
		return rv, err
	}
	return p.publish(ctx, rv)
}

// Sweep writes what GitHub does not show yet: a verdict that could not be
// written (no right at the time, a rate limit), and the override of an owner.
func (p *ReviewPublisher) Sweep(ctx context.Context) {
	list, err := p.Store.PRReviewsToSync(50)
	if err != nil {
		p.report(fmt.Errorf("review sync: %w", err))
		return
	}
	for _, rv := range list {
		if ctx.Err() != nil {
			return
		}
		if _, err := p.publish(ctx, rv); err != nil {
			p.report(fmt.Errorf("review of %s#%d: %w", rv.Project, rv.PR, err))
		}
	}
}

// Loop calls Sweep every interval until ctx ends.
func (p *ReviewPublisher) Loop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.Sweep(ctx)
		}
	}
}

// publish writes the state of a review to GitHub and records what came of it.
func (p *ReviewPublisher) publish(ctx context.Context, rv store.PRReview) (store.PRReview, error) {
	note := func(checkRun int64, state, why string) (store.PRReview, error) {
		if err := p.Store.SetPRReviewPublished(rv.ID, checkRun, state, why); err != nil {
			return rv, err
		}
		return p.Store.PRReviewByID(rv.ID)
	}
	inst, ok := p.Store.ProjectInstallation(rv.Project)
	if p.Forge == nil || !ok {
		return note(0, "", store.PublishNoApp)
	}
	if p.resting(restKey("checks", inst)) {
		return note(0, rv.CheckState, store.PublishNoPermission)
	}
	private, err := p.Store.RepoPrivate(rv.Project)
	if err != nil {
		return rv, err
	}
	overridden := p.Store.PRReviewOverridden(rv.Project, rv.PR, rv.HeadSHA)
	run := renderReviewCheck(rv, private, overridden, p.link(rv.Project, rv.RunID))
	id, err := p.Forge.PublishCheckRun(ctx, inst, rv.Project, rv.HeadSHA, run, rv.CheckRunID)
	var rl *forge.RateLimitError
	switch {
	case errors.Is(err, forge.ErrPermissionMissing):
		p.rest(restKey("checks", inst), p.now().Add(reviewRetryNoRight))
		return note(0, rv.CheckState, store.PublishNoPermission)
	case errors.Is(err, forge.ErrCommitUnavailable):
		return note(0, "", store.PublishCommitGone)
	case errors.As(err, &rl):
		until := rl.Reset
		if min := p.now().Add(reviewRateFallback); until.Before(min) {
			until = min
		}
		p.rest(restKey("checks", inst), until)
		return note(0, rv.CheckState, store.PublishError)
	case err != nil:
		_, _ = note(0, rv.CheckState, store.PublishError)
		return rv, err
	}
	state := store.CheckStateInProgress
	switch run.Conclusion {
	case forge.CheckSuccess:
		state = store.CheckStateSuccess
	case forge.CheckFailure:
		state = store.CheckStateFailure
	}
	rv, err = note(id, state, "")
	if err != nil || rv.State == store.ReviewRunning || !p.Bot {
		return rv, err
	}
	p.bot(ctx, inst, rv, private, overridden)
	return rv, nil
}

// bot writes the comment and the review of the bot. A refusal (the App has no
// right to write pull requests) is not an error: the check run stands alone.
func (p *ReviewPublisher) bot(ctx context.Context, inst int64, rv store.PRReview, private, overridden bool) {
	key := restKey("pulls", inst)
	if p.resting(key) {
		return
	}
	commentID, reviewed, err := p.Store.PRReviewComment(rv.Project, rv.PR)
	if err != nil {
		p.report(err)
		return
	}
	handle := func(err error) bool {
		var rl *forge.RateLimitError
		switch {
		case err == nil:
			return false
		case errors.Is(err, forge.ErrPermissionMissing):
			p.rest(key, p.now().Add(reviewRetryNoRight))
		case errors.As(err, &rl):
			p.rest(key, rl.Reset)
		default:
			p.report(fmt.Errorf("review comment of %s#%d: %w", rv.Project, rv.PR, err))
		}
		return true
	}
	body := renderReviewBody(rv, private, overridden, p.link(rv.Project, rv.RunID))
	id, err := p.Forge.UpsertPullComment(ctx, inst, rv.Project, rv.PR, body, commentID)
	if handle(err) {
		return
	}
	if reviewed != rv.HeadSHA {
		verdict := forge.ReviewRequestChanges
		if rv.Passed() || overridden {
			verdict = forge.ReviewApprove
		}
		if _, err := p.Forge.SubmitPullReview(ctx, inst, rv.Project, rv.PR, rv.HeadSHA, verdict, reviewHeadline(rv, private, overridden)); handle(err) {
			return
		}
		reviewed = rv.HeadSHA
	}
	if err := p.Store.SetPRReviewComment(rv.Project, rv.PR, id, reviewed); err != nil {
		p.report(err)
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// reviewHeadline is the one-line state of a review.
func reviewHeadline(rv store.PRReview, private, overridden bool) string {
	blocking := 0
	for _, i := range rv.Items {
		if i.Blocks() {
			blocking++
		}
	}
	total := len(rv.Items)
	switch {
	case rv.State == store.ReviewRunning:
		return "Review is running"
	case overridden && rv.State != store.ReviewPass:
		return "Released by an owner although the review blocks"
	case rv.State == store.ReviewFailed:
		return "The review did not run to its end"
	case rv.State == store.ReviewPass && total == 0:
		return "No criterion of a request is touched"
	case rv.State == store.ReviewPass:
		return fmt.Sprintf("All %s checked, none blocks the merge", plural(total, "criterion", "criteria"))
	}
	return fmt.Sprintf("%d of %s hold the merge", blocking, plural(total, "criterion", "criteria"))
}

// renderReviewCheck makes the check run of a review.
func renderReviewCheck(rv store.PRReview, private, overridden bool, link string) forge.CheckRun {
	run := forge.CheckRun{Name: ReviewCheckName, DetailsURL: link, Title: reviewHeadline(rv, private, overridden)}
	switch {
	case rv.State == store.ReviewRunning:
		run.Conclusion = forge.CheckInProgress
		run.Summary = "ghosttree reads the change against the requests this pull request touches."
		return run
	case rv.State == store.ReviewPass || overridden:
		run.Conclusion = forge.CheckSuccess
	default:
		run.Conclusion = forge.CheckFailure
	}
	run.Summary = renderReviewBody(rv, private, overridden, link)
	return run
}

// renderReviewBody is the text of the check run and of the comment: numbers
// for a public repository, references and files for a private one.
func renderReviewBody(rv store.PRReview, private, overridden bool, link string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**\n\n", reviewHeadline(rv, private, overridden))
	if rv.State != store.ReviewFailed {
		fmt.Fprintf(&b, "Criteria: %d proven, %d open, %d contradicted; %d hold the merge.\n", rv.Proven, rv.Open, rv.Contradicted, rv.Blocked)
	}
	if overridden && rv.State != store.ReviewPass {
		b.WriteString("\nAn owner released this commit with a reason that is recorded in ghosttree.\n")
	}
	if private && len(rv.Items) > 0 {
		b.WriteString("\n| Criterion | Verdict | Place |\n|---|---|---|\n")
		for n, i := range rv.Items {
			if n == maxReviewRows {
				fmt.Fprintf(&b, "| … | | %d more |\n", len(rv.Items)-maxReviewRows)
				break
			}
			mark := ""
			if i.Blocks() {
				mark = " (holds the merge)"
			}
			where := i.Where
			if where == "" {
				where = "-"
			}
			fmt.Fprintf(&b, "| %s | %s%s | %s |\n", i.Ref, i.Verdict, mark, strings.ReplaceAll(where, "|", "\\|"))
		}
	}
	if link != "" {
		fmt.Fprintf(&b, "\nThe criteria and the passages are in [ghosttree](%s); you need access to the repository there to read them.\n", link)
	} else if !private {
		b.WriteString("\nThe details are in ghosttree.\n")
	}
	return b.String()
}
