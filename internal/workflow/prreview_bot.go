package workflow

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// lockOf is the lock of one pull request: a run that ends and the sweep that
// catches up must not both write its comment and its review. The state is read
// again under the lock, so that the second one sees what the first one wrote.
func (p *ReviewPublisher) lockOf(project string, pr int64) *sync.Mutex {
	m, _ := p.locks.LoadOrStore(fmt.Sprintf("%s#%d", project, pr), &sync.Mutex{})
	return m.(*sync.Mutex)
}

// bot writes the comment and the review of the bot, only for a review whose
// workflow asked for them. A refusal (the App has no right to write pull
// requests) is not an error: the check run stands alone. The App never approves,
// since an approval could satisfy a required review of the branch protection: it
// asks for changes while the review blocks, takes that back when the commit
// passes or an owner releases it, and otherwise only comments.
func (p *ReviewPublisher) bot(ctx context.Context, inst int64, rv store.PRReview, private, overridden bool) {
	key := restKey("pulls", inst)
	if p.resting(key) {
		return
	}
	st, err := p.Store.PRBot(rv.Project, rv.PR)
	if err != nil {
		p.report(err)
		return
	}
	// What was written is remembered at once, also when a later call fails, so
	// that the next run updates the comment instead of adding another.
	save := func() {
		if err := p.Store.SetPRBot(rv.Project, rv.PR, st); err != nil {
			p.report(err)
		}
	}
	handle := func(err error) bool {
		var rl *forge.RateLimitError
		switch {
		case err == nil:
			return false
		case errors.Is(err, forge.ErrPermissionMissing):
			p.rest(key, p.now().Add(reviewRetryNoRight))
		case errors.As(err, &rl):
			until := rl.Reset
			if min := p.now().Add(reviewRateFallback); until.Before(min) {
				until = min
			}
			p.rest(key, until)
		default:
			p.report(fmt.Errorf("review comment of %s#%d: %w", rv.Project, rv.PR, err))
		}
		return true
	}
	body := renderReviewBody(rv, private, overridden, p.link(rv.Project, rv.RunID, rv.PR))
	id, err := p.Forge.UpsertPullComment(ctx, inst, rv.Project, rv.PR, body, st.CommentID)
	if handle(err) {
		return
	}
	st.CommentID = id
	cleared := rv.State == store.ReviewPass || rv.State == store.ReviewEmpty || overridden
	if st.ChangesReviewID > 0 && cleared {
		err := p.Forge.DismissPullReview(ctx, inst, rv.Project, rv.PR, st.ChangesReviewID, "ghosttree: this commit is released, what the review asked for is cleared")
		if errors.Is(err, forge.ErrPermissionMissing) || isRate(err) {
			save()
			handle(err)
			return
		}
		if err != nil {
			// A review that is gone or not standing any more cannot be dismissed;
			// do not ask again for ever.
			p.report(fmt.Errorf("dismiss review of %s#%d: %w", rv.Project, rv.PR, err))
		}
		st.ChangesReviewID = 0
	}
	if st.ReviewedHead != rv.HeadSHA && (rv.State == store.ReviewBlock || rv.State == store.ReviewPass) {
		verdict := forge.ReviewComment
		if rv.State == store.ReviewBlock && !overridden {
			verdict = forge.ReviewRequestChanges
		}
		rid, err := p.Forge.SubmitPullReview(ctx, inst, rv.Project, rv.PR, rv.HeadSHA, verdict, reviewHeadline(rv, private, overridden))
		if handle(err) {
			save()
			return
		}
		st.ReviewedHead = rv.HeadSHA
		if verdict == forge.ReviewRequestChanges {
			st.ChangesReviewID = rid
		}
	}
	save()
}

func isRate(err error) bool {
	var rl *forge.RateLimitError
	return errors.As(err, &rl)
}
