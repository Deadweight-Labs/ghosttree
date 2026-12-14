package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// What ghosttree says about the merge of an open pull request (REQ-838): the
// state of its review at the head commit as a cell of the status line, the
// criteria that hold it, and, for an owner, the way to release it with a reason.
// The merge itself stays on GitHub, where the check run "ghosttree Review" is
// the required status; this page only reads the review and writes the override.

// pullGate is the cell of the line and the box below it.
type pullGate struct {
	Tone, Icon, Text string
	// Items are the criteria that hold the merge.
	Items []pullGateItem
	// Override is the line about an owner's override; Note the reason nothing is
	// on GitHub, when that is so.
	Override, Note string
	// Form is the override form, only for who may and only while the review blocks.
	Form *pullGateForm
}

type pullGateItem struct {
	Ref, Href, Text, Verdict string
}

type pullGateForm struct {
	Project, Token, Head string
	PR, Review           int64
}

var gateVerdictKeys = map[string]string{
	store.VerdictProven: "pulls.gate.v.proven", store.VerdictOpen: "pulls.gate.v.open", store.VerdictContradicted: "pulls.gate.v.contradicted", store.VerdictDone: "pulls.gate.v.done",
}

var gateNoteKeys = map[string]string{
	store.PublishNoApp: "pulls.gate.note.no_app", store.PublishNoPermission: "pulls.gate.note.no_permission",
	store.PublishCommitGone: "pulls.gate.note.commit_gone", store.PublishError: "pulls.gate.note.error",
}

// pullGateOf puts the gate into the status line of an open pull request. A pull
// request ghosttree never reviewed has no cell.
func (a *app) pullGateOf(l lang, r *http.Request, pa *store.ProjectAccess, view *repoView, remote string, n int64, st *pullStatus) {
	if st == nil {
		return
	}
	g, err := a.store.PRGateFor(remote, n)
	if err != nil || g.State == store.GateNone {
		return
	}
	gate := &pullGate{}
	switch g.State {
	case store.GatePending:
		gate.Tone, gate.Icon, gate.Text = "wait", "clock", l.msg("pulls.gate.pending")
	case store.GateReleased:
		gate.Tone, gate.Icon, gate.Text = "ok", "check", l.msg("pulls.gate.released")
	case store.GateOverridden:
		gate.Tone, gate.Icon, gate.Text = "warn", "tri", l.msg("pulls.gate.overridden")
	default:
		gate.Tone, gate.Icon = "bad", "drop"
		if len(g.Blocking) == 0 {
			gate.Text = l.msg("pulls.gate.blocked_none")
		} else if len(g.Blocking) == 1 {
			gate.Text = l.msg("pulls.gate.blocked_one")
		} else {
			gate.Text = l.msg("pulls.gate.blocked", len(g.Blocking))
		}
	}
	if g.State == store.GateBlocked || g.State == store.GateOverridden {
		for _, i := range g.Blocking {
			gate.Items = append(gate.Items, pullGateItem{Ref: i.Ref, Href: view.Href + "/issues/" + strconv.FormatInt(i.RequestID, 10),
				Text: i.Text, Verdict: l.msg(gateVerdictKeys[i.Verdict])})
		}
		if g.Review != nil && (g.Review.State == store.ReviewFailed || g.Review.State == store.ReviewSkipped) {
			text := l.msg("pulls.gate.failed")
			if g.Review.Reason != "" {
				text += " (" + g.Review.Reason + ")"
			}
			gate.Items = append(gate.Items, pullGateItem{Ref: "-", Text: text, Verdict: ""})
		}
	}
	if o := g.Override; o != nil {
		gate.Override = l.msg("pulls.gate.override_line", o.Person, o.Reason)
	}
	if g.Review != nil && g.Review.PublishNote != "" {
		gate.Note = l.msg(gateNoteKeys[g.Review.PublishNote])
	}
	// The form names the head commit and the review the page showed; an owner may
	// release a commit that is still pending (running, or not reviewed) as well.
	if (g.State == store.GateBlocked || g.State == store.GatePending) && pa.Can(remote, store.RightPRGateOverride) {
		f := &pullGateForm{Project: remote, PR: n, Token: csrfOf(r), Head: a.store.PRHeadSHA(remote, n)}
		if g.Review != nil {
			f.Review = g.Review.Rev
		}
		if f.Head != "" {
			gate.Form = f
		}
	}
	st.Gate = gate
}

// pullGateOverride is POST /ui/pulls/override: an owner releases the head
// commit of a blocked pull request with a reason, which is kept and shown.
func (a *app) pullGateOverride(w http.ResponseWriter, r *http.Request) {
	pa := a.access(r)
	project := strings.TrimSpace(r.FormValue("project"))
	n, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("pr")), 10, 64)
	if project == "" || err != nil || n <= 0 || !a.projectVisible(r, pa, project) {
		http.NotFound(w, r)
		return
	}
	back := repoHref(project) + "/pulls/" + strconv.FormatInt(n, 10)
	if _, err := pa.OverridePRGate(project, n, strings.TrimSpace(r.FormValue("head")), formInt(r.FormValue("review")), r.FormValue("reason")); err != nil {
		if errors.Is(err, store.ErrOverrideRefused) {
			http.Redirect(w, r, back+"?gate=refused", http.StatusSeeOther)
			return
		}
		a.accessDenied(w, r, err)
		return
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

func formInt(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}
