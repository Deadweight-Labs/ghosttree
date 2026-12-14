package web

import (
	"strconv"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The review a run of ghosttree/pr-review left (REQ-838), on the page of the
// run: the verdict per criterion with its place in the diff, and, where GitHub
// shows nothing of it, the reason, so that a missing check run is never a silent
// failure. A dry run stored no review, so its page has none.

type wfReviewView struct {
	StateKey, Tone      string
	Proven, Open, Bad   int
	Blocked             int
	Head                string
	PullHref            string
	Note                string
	Rows                []wfReviewRow
	CheckKey, CheckTone string
}

type wfReviewRow struct {
	Ref, Href, Verdict, Tone, Where, Note string
	Holds                                 bool
}

var wfReviewStates = map[string]struct{ key, tone string }{
	store.ReviewRunning: {"wf.review.running", "wait"}, store.ReviewPass: {"wf.review.pass", "ok"},
	store.ReviewBlock: {"wf.review.block", "bad"}, store.ReviewFailed: {"wf.review.failed", "bad"},
	store.ReviewSkipped: {"wf.review.skipped", "wait"}, store.ReviewEmpty: {"wf.review.empty", "ok"},
}

var wfCheckStates = map[string]struct{ key, tone string }{
	store.CheckStateInProgress: {"wf.review.check_running", "wait"}, store.CheckStateSuccess: {"wf.review.check_success", "ok"},
	store.CheckStateFailure: {"wf.review.check_failure", "bad"}, store.CheckStateNeutral: {"wf.review.check_neutral", "wait"}, store.CheckStateActionRequired: {"wf.review.check_action", "bad"},
}

func (a *app) wfReviewOf(l lang, remote string, runID int64) *wfReviewView {
	rv, ok, err := a.store.PRReviewOfRun(runID)
	if err != nil || !ok {
		return nil
	}
	look := wfReviewStates[rv.State]
	if rv.State == store.ReviewEmpty && rv.Reason == store.ReviewReasonNoRequest {
		look = struct{ key, tone string }{"wf.review.norequest", "bad"}
	}
	base := repoHref(remote)
	v := &wfReviewView{StateKey: look.key, Tone: look.tone, Proven: rv.Proven, Open: rv.Open, Bad: rv.Contradicted, Blocked: rv.Blocked,
		PullHref: base + "/pulls/" + strconv.FormatInt(rv.PR, 10)}
	if len(rv.HeadSHA) >= 10 {
		v.Head = rv.HeadSHA[:10]
	}
	if c, ok := wfCheckStates[rv.CheckState]; ok {
		v.CheckKey, v.CheckTone = c.key, c.tone
	}
	if rv.PublishNote != "" {
		v.Note = l.msg(gateNoteKeys[rv.PublishNote])
	}
	for _, i := range rv.Items {
		row := wfReviewRow{Ref: i.Ref, Href: base + "/issues/" + strconv.FormatInt(i.RequestID, 10), Verdict: l.msg(gateVerdictKeys[i.Verdict]),
			Where: i.Where, Note: i.Note, Holds: i.Blocks()}
		switch i.Verdict {
		case store.VerdictProven, store.VerdictDone:
			row.Tone = "ok"
		case store.VerdictContradicted:
			row.Tone = "bad"
		default:
			row.Tone = "wait"
		}
		v.Rows = append(v.Rows, row)
	}
	return v
}
