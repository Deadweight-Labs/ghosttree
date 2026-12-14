package web

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// The proposals and the hints of workflows in the inbox (REQ-847, KN-5670).
// What a run of a workflow proposes stands as ONE entry, with every proposal
// under it, and is accepted or rejected in a batch: several in one action. The
// decision is the review page's, by the same checks and the same settle
// (planDecision, settleWorkflowProposal): the inbox only gathers it. A hint is
// a note that asks for nothing; it leaves when it is read. Nothing here accepts
// by itself, and nothing declares anything done.

// inboxProps is the body of a row of proposals: what waits, and what the queue
// set aside.
type inboxProps struct {
	Token string
	// Project and Filter are the repo and the chip the form returns to.
	Project, Filter string
	Items           []inboxPropItem
	Parked          []inboxPropItem
}

// inboxPropItem is one proposal: Kind and Why are words, Bundle the object the
// proposal queue found several proposals about, shown once above the first of them.
type inboxPropItem struct {
	ResultID    int64
	Kind, Title string
	Href        string
	Bundle      string
	BundleHead  bool
	Why         string
}

// parkWhyKeys are the words for why the queue set a proposal aside.
var parkWhyKeys = map[string]string{
	store.ParkIssueClosed: "inbox.props.why.issue_closed", store.ParkPRDropped: "inbox.props.why.pr_dropped",
	store.ParkFileGone: "inbox.props.why.file_gone", store.ParkEntryGone: "inbox.props.why.entry_gone", store.ParkOld: "inbox.props.why.old",
}

// inboxWorkflowRows are the rows of what waits for the viewer from workflows:
// one per run with proposals. Only what the viewer may verify is listed.
func (a *app) inboxWorkflowRows(r *http.Request, project string, now time.Time) []inboxRow {
	pa := a.access(r)
	groups, err := pa.WorkflowProposalGroups(project)
	if err != nil {
		return nil
	}
	l := a.langFor(r)
	token, forms := csrfOf(r), browserPrincipal(r).May(store.RightDecideHuman)
	var rows []inboxRow
	for _, g := range groups {
		if len(g.Items) == 0 && len(g.Parked) == 0 {
			continue
		}
		at := parseTime(g.At)
		props := &inboxProps{Token: token, Project: project, Filter: inboxFilter(r), Items: a.propItems(l, g.Items), Parked: a.propItems(l, g.Parked)}
		row := inboxRow{Mark: "proposals", Props: props, Forms: forms, Token: token, Lead: g.Workflow, Cats: []string{"workflows"}, at: at,
			Rest: l.msg("inbox.props.run", g.RunID), Age: longAge(l, now, at), AgeOld: now.Sub(at) >= reviewOldAfter,
			Href: workflowRunHref(repoHref(g.Project), g.RunID)}
		switch n := len(g.Items); {
		case n == 0:
			row.Title = l.msg("inbox.props.title_parked", len(g.Parked))
		default:
			row.Title = l.msg("inbox.props.title", n)
		}
		if g.Project != "" && project == "" {
			row.Rest += " · " + lastSegment(g.Project)
		}
		if !forms {
			props.Items, props.Parked = nil, nil
			row.Props = nil
			row.Actions = []inboxAction{{Label: l.msg("home.act.check"), Href: "/ui/review", Primary: true}}
		}
		rows = append(rows, row)
	}
	return rows
}

func (a *app) propItems(l lang, in []store.ProposalItem) []inboxPropItem {
	out := make([]inboxPropItem, 0, len(in))
	last := ""
	for _, p := range in {
		it := inboxPropItem{ResultID: p.ResultID, Kind: label(l, wfKindKeys, p.Kind), Title: p.Title, Href: "/ui/knowledge/" + strconv.FormatInt(p.NoteID, 10), Bundle: p.Bundle}
		if p.Bundle != "" && p.Bundle != last {
			it.BundleHead = true
		}
		last = p.Bundle
		if p.ParkReason != "" {
			it.Why = label(l, parkWhyKeys, p.ParkReason)
		}
		out = append(out, it)
	}
	return out
}

// inboxHintRows are the hints for the viewer, newest first, as rows of what was
// said to them; they leave with "Read" or after two weeks.
func (a *app) inboxHintRows(r *http.Request, project string) []inboxRow {
	me := a.accountNumber(r)
	if me <= 0 {
		return nil
	}
	hints, err := a.store.InboxHintsOf(me, 100)
	if err != nil {
		return nil
	}
	l := a.langFor(r)
	pa := a.access(r)
	visible := map[string]bool{}
	for _, p := range pa.Projects() {
		visible[p] = true
	}
	now := overviewNow().UTC()
	token := csrfOf(r)
	var rows []inboxRow
	for _, h := range hints {
		if h.Project != "" && (!visible[h.Project] || (project != "" && h.Project != project)) {
			continue
		}
		at := parseTime(h.CreatedAt)
		row := inboxRow{Mark: "hint", Mention: true, Cats: []string{"workflows"}, at: at, Age: longAge(l, now, at), Token: token,
			Title: h.Title, Full: h.Body, Lead: hintSource(l, h)}
		if key, ok := hintKeys[h.Code]; ok {
			row.Title = l.msg(key, anyStrings(h.Args)...)
		} else if h.Title == "" {
			continue
		}
		switch {
		case strings.HasPrefix(h.Subject, "REQ-") && h.Project != "":
			// A hint about work: it leads to the issue.
			row.Href = repoHref(h.Project) + "/issues/" + strings.TrimPrefix(h.Subject, "REQ-")
		case h.Subject != "" && h.Project != "":
			row.Href = workflowHref(h.Project, h.Subject)
		case h.Code == "cap80" || h.Code == "cap80_workflow":
			row.Href = "/ui/ai"
		case h.Project != "":
			row.Href = repoHref(h.Project) + "/workflows"
		}
		row.Actions = []inboxAction{{Label: l.msg("inbox.act.read"), Short: l.msg("inbox.short.read"), HintID: h.ID, Token: token}}
		rows = append(rows, row)
	}
	return rows
}

// hintKeys are the texts of the hints the server writes itself, by code.
var hintKeys = map[string]string{
	"queue_parked": "inbox.hint.queue_parked", "cap80": "inbox.hint.cap80",
	"cap80_workflow": "inbox.hint.cap80_workflow", "rate_low": "inbox.hint.rate_low",
	"merge_budget":        "inbox.hint.merge_budget",
	"release_done":        "inbox.hint.release_done",
	"gardener_check_done": "inbox.hint.gardener_check_done",
	"watch_question":      "inbox.hint.watch_question", "watch_task": "inbox.hint.watch_task", "watch_stuck": "inbox.hint.watch_stuck",
	"tidy_package_dropped": "inbox.hint.tidy_package_dropped", "tidy_package_merged": "inbox.hint.tidy_package_merged", "tidy_task": "inbox.hint.tidy_task",
	"resurface_date": "inbox.hint.resurface_date", "resurface_words": "inbox.hint.resurface_words",
}

// propDoneKeys are the lines after a batch, by verdict.
var propDoneKeys = map[string]string{
	"approve": "inbox.props.done_approve", "reject": "inbox.props.done_reject", "restore": "inbox.props.done_restore",
}

func hintSource(l lang, h store.InboxHint) string {
	// Only the server writes a hint with a code; a workflow cannot make its note
	// look like the server's by choosing its name.
	if h.Code != "" {
		return l.msg("inbox.hint.system")
	}
	if h.Source == "" {
		return "?"
	}
	return h.Source
}

func anyStrings(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

// waitingWorkflowProposal says whether a staged entry stands for a proposal of
// a workflow that waits for a decision.
func (a *app) waitingWorkflowProposal(k store.Knowledge) bool {
	if k.Harness != workflow.Harness {
		return false
	}
	_, err := a.store.WorkflowResultOfNote(k.ID)
	return err == nil
}

// inboxProposalsDecide is POST /ui/inbox/proposals: accept or reject several
// proposals of a run at once, or bring parked ones back. Each proposal is
// decided on its own, with the check and the settle the review page uses: one
// that changed since the run made it, or that somebody decided meanwhile, is
// counted and left, and does not hold back the others. The viewer decides;
// nothing is accepted without this request.
func (a *app) inboxProposalsDecide(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	verdict := r.FormValue("verdict")
	if verdict != "approve" && verdict != "reject" && verdict != "restore" {
		http.NotFound(w, r)
		return
	}
	var ids []int64
	seen := map[int64]bool{}
	for _, raw := range r.Form["result"] {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) > bulkMax {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	pa := a.access(r)
	person := personOf(r)
	done, failed := 0, 0
	for _, id := range ids {
		res, err := a.store.WorkflowResultByID(id)
		if err != nil || res.State != store.ResultProposed || res.NoteID == 0 {
			failed++
			continue
		}
		k, err := a.store.KnowledgeByID(res.NoteID)
		if errors.Is(err, sql.ErrNoRows) || err != nil || !pa.CanSeeKnowledge(k) {
			// What the viewer may not read answers like what is not there.
			pa.Filtered()
			failed++
			continue
		}
		if verdict == "restore" {
			if res.ParkedAt == "" {
				// Not parked: nothing to bring back, and nothing went wrong.
				continue
			}
			if pa.CheckKnowledge(k, store.ActVerify) != nil || a.store.RestoreWorkflowResult(id) != nil {
				failed++
				continue
			}
			done++
			continue
		}
		plan := planDecision(pa, k, verdict, person, "")
		if pa.CheckKnowledge(k, plan.act) != nil || plan.conflict {
			failed++
			continue
		}
		if err := a.settleWorkflowProposal(r, k, plan); err != nil {
			failed++
			continue
		}
		if err := a.store.UpdateKnowledgeFromWeb(k.ID, plan.patch, person); err != nil {
			failed++
			continue
		}
		done++
	}
	q := url.Values{}
	if p := strings.TrimSpace(r.FormValue("project")); p != "" {
		q.Set("project", p)
	}
	if f := r.FormValue("f"); f != "" && inboxFilterKnown(f) && f != "alle" {
		q.Set("f", f)
	}
	q.Set("pdone", verdict)
	q.Set("pn", strconv.Itoa(done))
	q.Set("pfail", strconv.Itoa(failed))
	http.Redirect(w, r, "/ui/inbox?"+q.Encode(), http.StatusSeeOther)
}

// inboxProposalsResult is the line after a batch: how many were decided, and how
// many were left because they changed or were decided meanwhile.
func inboxProposalsResult(l lang, q url.Values) *requestResult {
	key, ok := propDoneKeys[q.Get("pdone")]
	if !ok {
		return nil
	}
	n, err := strconv.Atoi(q.Get("pn"))
	if err != nil || n < 0 {
		return nil
	}
	failed, _ := strconv.Atoi(q.Get("pfail"))
	text := l.msg(key, n)
	if failed > 0 {
		text += " " + l.msg("inbox.props.left", failed)
	}
	if n == 0 && failed == 0 {
		text = l.msg("inbox.props.none")
	}
	kind := "done"
	if n == 0 {
		kind = "failed"
	}
	return &requestResult{Text: text, Kind: kind, Fail: n == 0}
}

// inboxHintRead is POST /ui/inbox/hint-read: a hint is read and leaves the inbox.
func (a *app) inboxHintRead(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "hint is required", http.StatusBadRequest)
		return
	}
	if err := a.store.ReadInboxHint(a.accountNumber(r), id); err != nil && !errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/ui/inbox", http.StatusSeeOther)
}
