package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// reviewPublishTimeout bounds what the end of a run writes to GitHub; the run's
// own context may be over by then (timeout, shutdown), and the check run must
// not stay "running" because of it.
const reviewPublishTimeout = 30 * time.Second

// publishNotes word what the run says when GitHub shows nothing of the review.
var publishNotes = map[string]string{
	store.PublishNoApp:        "not shown on GitHub: no GitHub App is set up for this server or project",
	store.PublishNoPermission: "not shown on GitHub: the App lacks the right Checks: write",
	store.PublishCommitGone:   "not shown on GitHub: GitHub does not know the commit any more",
	store.PublishError:        "not shown on GitHub: writing the check run failed, it is tried again",
}

// beginReview starts the review of a run of the block ghosttree/pr-review and
// returns what the run calls when the block is done. A run of another block, a
// dry run and a definition that does not declare (or whose owner forbids) the
// kind review store and show nothing: the dry run notes what it would have
// stored, as its results.
func (r DefResolver) beginReview(ctx context.Context, run store.WorkflowRun, d *Def, spec BlockSpec, policy store.WorkflowPolicy, asm *assembler) func(context.Context, error, *store.WorkflowRunOutcome) {
	noop := func(context.Context, error, *store.WorkflowRunOutcome) {}
	if spec.Name != PRReviewName || d.MaxOf(ResultReview) == 0 || slices.Contains(policy.DenyKinds, ResultReview) {
		return noop
	}
	if run.DryRun {
		return func(ctx context.Context, err error, out *store.WorkflowRunOutcome) {
			o := asm.data.Review
			if err != nil || o == nil || ctx.Err() != nil {
				return
			}
			o.Notes = asm.reviewNotes()
			res := reviewResult(*o)
			payload, _ := json.Marshal(res)
			_, _ = r.Store.RecordWorkflowDryResult(store.WorkflowDryResult{RunID: run.ID, Project: run.Project, Kind: ResultReview, Outcome: store.DryWouldApply,
				EvidenceOK: true, Payload: string(payload)})
			out.Result += "; dry run: no review stored, no check run written"
		}
	}
	pr := asm.pr()
	if pr == nil || !pr.Known || pr.HeadSHA == "" || pr.State != "open" {
		return noop
	}
	pub := r.Review
	if pub == nil {
		pub = &ReviewPublisher{Store: r.Store}
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reviewPublishTimeout)
	// The comment and the review of the bot are on only where the definition
	// declares `results: comment`.
	rv, err := pub.Begin(pctx, run.ID, run.Project, pr.Number, pr.HeadSHA, d.MaxOf(ResultComment) > 0)
	cancel()
	if err != nil {
		return func(_ context.Context, _ error, out *store.WorkflowRunOutcome) {
			out.Result += "; review not stored: " + err.Error()
		}
	}
	return func(ctx context.Context, runErr error, out *store.WorkflowRunOutcome) {
		var o *ReviewOutcome
		reason := "the run ended without a verdict"
		switch {
		case runErr != nil || ctx.Err() != nil:
			reason = "the run failed or ran out of time or budget"
		case asm.data.Review == nil:
		case r.Store.PRHeadSHA(run.Project, pr.Number) != pr.HeadSHA:
			// The diff is read from GitHub when the block runs, the head commit
			// from ghosttree when it begins: a push in between makes the verdict
			// one on a diff nobody can tie to this commit. The new commit is
			// reviewed on its own.
			reason = "the pull request moved during the review"
		default:
			o = asm.data.Review
			// The findings that need no model, from everything the server read.
			o.Notes = asm.reviewNotes()
		}
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reviewPublishTimeout)
		defer cancel()
		done, ferr := pub.Finish(fctx, rv.ID, o, reason)
		switch {
		case ferr != nil:
			out.Result += "; review not stored: " + ferr.Error()
		case done.PublishNote != "":
			out.Result += "; " + publishNotes[done.PublishNote]
		}
	}
}

// reviewResult words a review as a result for the page of a dry run.
func reviewResult(o ReviewOutcome) Result {
	proven, open, contradicted, blocking := o.Counts()
	var b strings.Builder
	for _, i := range o.Items {
		mark := ""
		if i.Blocks() {
			mark = " (holds the merge)"
		}
		fmt.Fprintf(&b, "%s: %s%s", i.Ref, i.Verdict, mark)
		if i.Where != "" {
			b.WriteString(" in " + i.Where)
		}
		if i.Note != "" {
			b.WriteString(" - " + i.Note)
		}
		b.WriteString("\n")
	}
	verdict := "releases the merge"
	if blocking > 0 {
		verdict = "blocks the merge"
	}
	var quotes []string
	for _, i := range o.Items {
		if i.Quote != "" {
			quotes = append(quotes, i.Quote)
		}
	}
	for _, n := range o.Notes {
		fmt.Fprintf(&b, "KN-%d: %s %s %s %s\n", n.KnowledgeID, n.Kind, n.Change, n.Test, n.File)
	}
	return Result{Kind: ResultReview, Title: fmt.Sprintf("Review: %d proven, %d open, %d contradicted, %s", proven, open, contradicted, verdict),
		Body: strings.TrimSpace(b.String()), Evidence: quotes}
}
