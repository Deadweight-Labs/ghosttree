package web

import (
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"strconv"
)

// The note of the wish intake on a pull request (REQ-833, AC-833.7): one line
// in the Checks tab that every check-in carries forward ("recorded x, open y"),
// with a link to the run that wrote it last. Nothing is written to GitHub. The
// numbers count what the viewer may read: a proposal from somebody's private
// session is counted for its owner only.
func (a *app) pullIntakeCheck(l lang, pa *store.ProjectAccess, remote string, n int64, base string) *pullCheck {
	if !pa.CanSeeWorkflows(remote) {
		return nil
	}
	c, ok := a.store.WorkflowCheckinOf(remote, store.CheckinPR, strconv.FormatInt(n, 10), pa.ViewerAccount())
	if !ok {
		return nil
	}
	row := &pullCheck{Tone: "ok", Icon: "done", Label: l.msg("pulls.chk.intake"), Text: l.msg("pulls.chk.intake_n", c.Captured+c.Done, c.Open, c.Checkins)}
	if c.Open > 0 {
		row.Tone, row.Icon = "warn", "tri"
	}
	if c.LastRun > 0 {
		row.LinkLabel, row.LinkHref = l.msg("pulls.chk.intake_link"), workflowRunHref(base, c.LastRun)
	}
	return row
}
