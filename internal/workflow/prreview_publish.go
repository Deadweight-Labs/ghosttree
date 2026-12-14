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
	DismissPullReview(ctx context.Context, installationID int64, repo string, number, reviewID int64, message string) error
}

// ReviewPublisher writes reviews to GitHub. A nil Forge keeps the reviews in
// ghosttree only (and says so on the run). The comment and the review of the
// bot are written only for a review whose workflow declares `results: comment`
// (PRReview.Bot), and only where the App holds "Pull requests: write".
type ReviewPublisher struct {
	Store *store.Store
	Forge ReviewForge
	// BaseURL is the address the links of the check run lead to; empty writes
	// no links, as for the check run of the requirements list.
	BaseURL string
	// PrivateBaseURL is the address used only for a private repository when
	// BaseURL is empty: the check run of a public repository is readable by
	// everyone, so the host, the project path and the run number stay out of it
	// unless the operator set BaseURL on purpose (KN-4509).
	PrivateBaseURL string
	Now            func() time.Time
	// OnError is told about errors that nobody else sees.
	OnError func(error)

	mu     sync.Mutex
	rested map[string]time.Time
	// locks hold one lock per pull request (lockOf).
	locks map[string]*prLock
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

func (p *ReviewPublisher) link(project string, runID, pr int64, private bool) string {
	root := p.BaseURL
	if root == "" && private {
		root = p.PrivateBaseURL
	}
	if root == "" {
		return ""
	}
	base := fmt.Sprintf("%s/ui/%s", strings.TrimRight(root, "/"), strings.TrimPrefix(project, "github.com/"))
	if runID > 0 {
		return fmt.Sprintf("%s/workflows/runs/%d", base, runID)
	}
	// A commit no run reviewed has no run page: the pull request page says why and
	// offers the release.
	return fmt.Sprintf("%s/pulls/%d", base, pr)
}

// Begin stores a review of a head commit as running and shows it as running on
// GitHub.
func (p *ReviewPublisher) Begin(ctx context.Context, runID int64, project string, pr int64, head string, bot bool) (store.PRReview, error) {
	rv, err := p.Store.BeginPRReview(project, pr, head, runID, bot)
	if err != nil {
		return rv, err
	}
	return p.publish(ctx, rv)
}

// Finish stores the verdict and shows it. A nil outcome means the run ended
// without one, with the reason.
func (p *ReviewPublisher) Finish(ctx context.Context, id int64, o *ReviewOutcome, reason string) (store.PRReview, error) {
	state, items := store.ReviewFailed, []store.ReviewItem(nil)
	if o != nil {
		state, items, reason = o.State, o.Items, o.Reason
	}
	rv, err := p.Store.FinishPRReview(id, state, items, reason)
	if err != nil {
		return rv, err
	}
	if o != nil && len(o.Notes) > 0 {
		// Written before the check run is, so that the check run shows them.
		if err := p.Store.SetPRReviewNotes(id, o.Notes); err != nil {
			return rv, err
		}
	}
	return p.publish(ctx, rv)
}

// reviewStale is how long a review may stay running before it counts as dead.
const reviewStale = 30 * time.Minute

// reviewQuiet is how long a head commit without a review waits before the sweep
// writes a skipped one for it: long enough for its run to be made and to finish.
const reviewQuiet = 3 * time.Minute

// Sweep ends the reviews that run for too long, writes a skipped review for a
// head commit no run reviewed, and writes what GitHub does not show yet: a
// verdict that could not be written (no right at the time, a rate limit), the
// override of an owner.
func (p *ReviewPublisher) Sweep(ctx context.Context) {
	if _, err := p.Store.FailStalePRReviews(p.now().Add(-reviewStale)); err != nil {
		p.report(fmt.Errorf("stale reviews: %w", err))
	}
	if _, err := p.Store.SkipOrphanPRReviews(reviewQuiet, 50); err != nil {
		p.report(fmt.Errorf("skipped reviews: %w", err))
	}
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
	// At the start too: runs that died with the last process are ended at once.
	p.Sweep(ctx)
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
	release := p.lock(rv.Project, rv.PR)
	defer release()
	// Read again under the lock: a run and the sweep may have been here first.
	if fresh, err := p.Store.PRReviewByID(rv.ID); err == nil {
		rv = fresh
	}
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
	run := renderReviewCheck(rv, private, overridden, p.link(rv.Project, rv.RunID, rv.PR, private))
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
	case forge.CheckNeutral:
		state = store.CheckStateNeutral
	case forge.CheckActionRequired:
		state = store.CheckStateActionRequired
	}
	rv, err = note(id, state, "")
	// Comment and review of the bot only where the workflow asked for them.
	if err != nil || rv.State == store.ReviewRunning || !rv.Bot {
		return rv, err
	}
	p.bot(ctx, inst, rv, private, overridden)
	return rv, nil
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
	case overridden && rv.State != store.ReviewPass && rv.State != store.ReviewEmpty:
		return "Released by an owner although the review blocks"
	case rv.State == store.ReviewFailed:
		return "The review did not run to its end"
	case rv.State == store.ReviewSkipped:
		return "No review ran for this commit"
	case rv.State == store.ReviewEmpty && total == 0 && rv.Reason == store.ReviewReasonNoRequest:
		return "Dieser PR nennt kein Issue"
	case rv.State == store.ReviewEmpty && total == 0:
		return "The pull request touches no request, nothing to review"
	case rv.State == store.ReviewEmpty:
		return fmt.Sprintf("No mandatory request and 0 of %s proven, nothing holds the merge", plural(total, "criterion", "criteria"))
	case rv.State == store.ReviewPass && rv.Done > 0:
		return fmt.Sprintf("%d of %s proven, %d already done, none holds the merge", rv.Proven, plural(total-rv.Done, "criterion", "criteria"), rv.Done)
	case rv.State == store.ReviewPass:
		return fmt.Sprintf("%d of %s proven, none holds the merge", rv.Proven, plural(total, "criterion", "criteria"))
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
	case overridden:
		run.Conclusion = forge.CheckSuccess
	case rv.State == store.ReviewPass:
		run.Conclusion = forge.CheckSuccess
	case rv.State == store.ReviewBlock:
		run.Conclusion = forge.CheckFailure
	case rv.State == store.ReviewEmpty && rv.Reason == store.ReviewReasonNoRequest && len(rv.Items) == 0:
		// No request and no exemption: the check asks for one (KN-5766). The text
		// says what to do, so no link is needed for it to be actionable.
		run.Conclusion = forge.CheckActionRequired
	case rv.State == store.ReviewEmpty:
		// Nothing to judge: neutral is right, there is nothing to hold.
		run.Conclusion = forge.CheckNeutral
	default:
		// No verdict (failed, skipped, a run that died): neutral would satisfy a
		// required check and let the pull request through unreviewed, so the check
		// asks for action, with the link to the run in ghosttree. Without a link
		// (no public address set) it fails instead of asking. The text says that
		// this is no verdict on the change.
		run.Conclusion = forge.CheckFailure
		if link != "" {
			run.Conclusion = forge.CheckActionRequired
		}
	}
	run.Summary = renderReviewBody(rv, private, overridden, link)
	return run
}

// renderReviewBody is the text of the check run and of the comment: numbers
// for a public repository, references and files for a private one.
func renderReviewBody(rv store.PRReview, private, overridden bool, link string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**\n\n", reviewHeadline(rv, private, overridden))
	switch rv.State {
	case store.ReviewPass, store.ReviewBlock:
		settledNote := ""
		if rv.Done > 0 {
			settledNote = fmt.Sprintf(", %d already done", rv.Done)
		}
		fmt.Fprintf(&b, "Criteria: %d proven, %d open, %d contradicted%s; %d hold the merge.\n", rv.Proven, rv.Open, rv.Contradicted, settledNote, rv.Blocked)
	case store.ReviewEmpty:
		if rv.Reason == store.ReviewReasonNoRequest {
			b.WriteString("Dieser PR nennt kein Issue und sein Paket in ghosttree enthält keins. Nenne im PR-Text ein Issue (REQ-n) oder lege ein Issue an und binde es an das Paket des PR. Ein Release-PR trägt die Pakete der PRs, die er nach main bringt.\n\nAusgenommen sind Branches mit dem Präfix fix/, hotfix/, dependabot/ und renovate/ sowie PRs von Bots. Ein Owner kann den Stand in ghosttree freigeben.\n")
		}
	case store.ReviewFailed, store.ReviewSkipped:
		// The reason may name a model or a rate; a private repository only reads it.
		if private && rv.Reason != "" {
			fmt.Fprintf(&b, "Reason: %s.\n", mdText(rv.Reason))
		}
		b.WriteString("This is no verdict on the change. An owner of the project can release the commit in ghosttree (the pull request page), or a new run gives a verdict.\n")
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
			where := "-"
			if i.Where != "" {
				where = mdCode(i.Where)
			}
			fmt.Fprintf(&b, "| %s | %s%s | %s |\n", i.Ref, i.Verdict, mark, where)
		}
	}
	b.WriteString(renderReviewNotes(rv.Notes, private))
	if link != "" {
		fmt.Fprintf(&b, "\nThe criteria and the passages are in [ghosttree](%s); you need access to the repository there to read them.\n", link)
	} else if !private {
		b.WriteString("\nThe details are in ghosttree.\n")
	}
	return b.String()
}

// renderReviewNotes is the part of the check run that the memory of the project
// adds (REQ-849): a public repository gets entry numbers and a fixed word for
// what happened to the test, nothing else; a private one gets titles too, except
// for entries that come from a private session (KN-4509, KN-5676).
func renderReviewNotes(notes []store.ReviewNote, private bool) string {
	var regressions, anchors []store.ReviewNote
	for _, n := range notes {
		switch n.Kind {
		case store.NoteRegression:
			regressions = append(regressions, n)
		case store.NoteAnchor:
			anchors = append(anchors, n)
		}
	}
	var b strings.Builder
	title := func(n store.ReviewNote) string {
		if private && n.TitleOK && n.Title != "" {
			return ": " + mdText(n.Title)
		}
		return ""
	}
	if len(regressions) > 0 {
		b.WriteString("\n**A test that covers a fix is changed**\n\n")
		for _, n := range regressions {
			if private && n.TitleOK && n.Test != "" && n.File != "" {
				fmt.Fprintf(&b, "- KN-%d%s (%s %s in %s)\n", n.KnowledgeID, title(n), n.Change, mdCode(cut(oneLine(n.Test), 80)), mdCode(n.File))
				continue
			}
			fmt.Fprintf(&b, "- KN-%d (a covering test is %s)\n", n.KnowledgeID, n.Change)
		}
	}
	if len(anchors) > 0 {
		b.WriteString("\n**Pitfalls and decisions on the files of this change**\n\n")
		for _, n := range anchors {
			kind := ""
			if private {
				kind = " " + mdText(n.Type)
			}
			fmt.Fprintf(&b, "- KN-%d%s%s\n", n.KnowledgeID, kind, title(n))
		}
	}
	return b.String()
}

// mdCode writes a path as inline code that cannot break out of a table cell or
// the comment: backticks, pipes, newlines and angle brackets (a file name is
// text of the author of the change) are replaced.
func mdCode(s string) string {
	r := strings.NewReplacer("`", "", "|", "/", "\n", " ", "\r", " ", "<", "", ">", "", "[", "(", "]", ")")
	return "`" + r.Replace(s) + "`"
}

// mdText writes text of unknown origin so that Markdown shows it as it is.
func mdText(s string) string {
	r := strings.NewReplacer("\\", "\\\\", "`", "\\`", "|", "\\|", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]", "<", "\\<", ">", "\\>", "\n", " ", "\r", " ")
	return r.Replace(s)
}
