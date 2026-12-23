package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// The workflows themselves in the tab "Workflows" (REQ-695, stage E2): the
// list with on/off and the last run, the page of one workflow with its text,
// its versions (each with a diff to the one before) and its runs, and the form
// that creates or changes one. The form saves through workflow.SaveDef, the
// same check and the same version as the MCP tool. Members read, leads and
// owners change (ResWorkflow, until IDEA-46 cuts the right finer).

const maxWorkflowForm = 80 << 10

// workflowNew is the address segment of the form for a new workflow; the
// store refuses it as a name.
const workflowNew = "new"

// wfViaKeys word where a version came from.
var wfViaKeys = map[string]string{store.WorkflowViaWeb: "wf.via.web", store.WorkflowViaMCP: "wf.via.mcp", store.WorkflowViaAPI: "wf.via.api"}

// wfDefRow is one workflow in the list.
type wfDefRow struct {
	Name, Href, Summary, Uses, EventKey string
	Version                             int
	Enabled                             bool
	// Blocked is the first problem of the check when the stored file no longer
	// passes it (a policy or an alias changed since saving): the switch says On,
	// but runs do not happen.
	Blocked string
	Last    *wfRunRow
	// Reach says, before the workflow is switched on, that its runs would not
	// reach a model (no connection, no alias); nil when they would.
	Reach *wfReachWarn
	// Model is the alias the workflow asks for, "" for a block without a model.
	Model string
}

// wfVersionRow is one saved version.
type wfVersionRow struct {
	N               int
	Href, DiffHref  string
	Author, At, Via string
	Note            string
	Current, Shown  bool
}

type workflowDefView struct {
	Name, Project, Base, Href string
	Text, Summary, Uses       string
	EventKey                  string
	Branches                  string
	Version, Shown            int
	Old                       bool
	Author, At                string
	Enabled, CanEdit          bool
	Blocked                   string
	EditHref, Token           string
	Versions                  []wfVersionRow
	Diff                      *docDiffView
	Runs                      []wfRunRow
	Result                    *requestResult
	CmpFrom, CmpTo            int
	Visual                    *wfVisualView
	// Need: see workflowsView.Need.
	Need string
	// Start is the form of a run by hand (REQ-832); nil without the right.
	Start *wfStartView
	// Reach warns, switched on or not, that a run would not reach a model.
	Reach *wfReachWarn
	// BranchWarn says a trigger for pr.merged has no branches because the
	// default branch is not known.
	BranchWarn *wfReachWarn
}

type workflowFormView struct {
	New                 bool
	Project, Name, Text string
	Note, Token, Cancel string
	Base                int
	Errors, Warnings    []workflow.Problem
	ErrorKey            string
	Blocks              []string
	Visual              *wfVisualView
}

// workflowStarter is the text a new workflow starts with: a block that needs
// no model, on the default branch.
const workflowStarter = `---
description:
on: pr.merged
inputs: [pr.title]
uses: ghosttree/echo
---
`

func workflowHref(remote, name string) string {
	return repoHref(remote) + "/workflows/" + url.PathEscape(name)
}

func (a *app) accountName(id int64) string {
	if id <= 0 {
		return ""
	}
	acc, err := a.store.AccountByPrincipalID(fmt.Sprintf("person:%d", id))
	if err != nil {
		return ""
	}
	return acc.Name
}

// workflowBlocked is the first error of the check of a stored file, or "".
func workflowBlocked(text string, env workflow.Env) string {
	if _, rep := workflow.Check(text, env); len(rep.Errors) > 0 {
		return rep.Errors[0].String()
	}
	return ""
}

// workflowDefRows lists the workflows of a project with their last runs.
func (a *app) workflowDefRows(l lang, r *http.Request, pa *store.ProjectAccess, base, remote string) []wfDefRow {
	defs, err := pa.WorkflowDefs(remote)
	if err != nil {
		return nil
	}
	last, _ := a.store.LastWorkflowRuns(remote)
	env := workflow.EnvFor(a.store, remote)
	var out []wfDefRow
	for _, d := range defs {
		row := wfDefRow{Name: d.Name, Href: workflowHref(remote, d.Name), Summary: d.Summary, Uses: d.Uses, EventKey: wfEventKeys[d.Event],
			Version: d.Version, Enabled: d.Enabled}
		if d.Enabled {
			row.Blocked = workflowBlocked(d.Text, env)
		}
		if parsed, _ := workflow.Parse(d.Text); parsed.Model != "" {
			row.Model = parsed.Model
			row.Reach = a.wfReachFor(l, r, remote, parsed.Model, d.Name)
		}
		if run, ok := last[d.Name]; ok {
			r := a.wfRow(l, base, run)
			row.Last = &r
		}
		out = append(out, row)
	}
	return out
}

// workflowDefPage is GET /ui/{org}/{repo}/workflows/{name}: the text of the
// newest version (?v=N an older one), the versions, a diff (?from=&to=) and
// the runs of the workflow; ?edit=1 is the form.
func (a *app) workflowDefPage(w http.ResponseWriter, r *http.Request, remote, name string) {
	l := a.langFor(r)
	pa := a.access(r)
	def, err := pa.WorkflowDef(remote, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Get("edit") == "1" {
		a.workflowEditPage(w, r, pa, def)
		return
	}
	versions, err := pa.WorkflowDefVersions(remote, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	href := workflowHref(remote, name)
	v := &workflowDefView{Name: def.Name, Project: remote, Base: repoHref(remote) + "/workflows", Href: href, Version: def.Version, Shown: def.Version,
		Enabled: def.Enabled, CanEdit: pa.CanEditWorkflows(remote), Token: csrfOf(r), CmpFrom: max(1, def.Version-1), CmpTo: def.Version}
	if def.Enabled {
		v.Blocked = workflowBlocked(def.Text, workflow.EnvFor(a.store, remote))
	}
	if v.CanEdit {
		v.EditHref = href + "?edit=1"
		v.Start = a.wfStartFor(pa, r, remote, name, def.Text)
	} else {
		v.Need = roleNeededShort(l, roleNeededOf(pa.Check(remote, store.ResWorkflow, store.ActEdit, store.Object{})))
	}
	byN := map[int]store.WorkflowDefVersion{}
	for _, ver := range versions {
		byN[ver.Version] = ver
	}
	if n, err := strconv.Atoi(q.Get("v")); err == nil {
		if _, ok := byN[n]; !ok {
			http.NotFound(w, r)
			return
		}
		v.Shown, v.Old = n, n != def.Version
	}
	shown := byN[v.Shown]
	v.Text, v.Author, v.At = shown.Text, a.accountName(shown.Author), shown.CreatedAt
	parsed, _ := workflow.Parse(shown.Text)
	v.Summary, v.Uses, v.EventKey, v.Branches = parsed.Description, parsed.Uses, wfEventKeys[parsed.On], strings.Join(parsed.Branches, ", ")
	if cur, _ := workflow.Parse(def.Text); cur.Model != "" {
		v.Reach = a.wfReachFor(l, r, remote, cur.Model, name)
	}
	if from, to := q.Get("from"), q.Get("to"); from != "" {
		f, errF := strconv.Atoi(from)
		t, errT := strconv.Atoi(to)
		if to == "" {
			t, errT = def.Version, nil
		}
		fv, okF := byN[f]
		tv, okT := byN[t]
		if errF != nil || errT != nil || !okF || !okT {
			http.NotFound(w, r)
			return
		}
		if f > t {
			fv, tv, f, t = tv, fv, t, f
		}
		lines, added, removed := docLineDiff(fv.Text, tv.Text)
		v.Diff = &docDiffView{From: f, To: t, Lines: lines, Added: added, Removed: removed}
		v.CmpFrom, v.CmpTo = f, t
	}
	for _, ver := range versions {
		row := wfVersionRow{N: ver.Version, Href: href + "?v=" + strconv.Itoa(ver.Version), Author: a.accountName(ver.Author), At: ver.CreatedAt,
			Via: l.msg(wfViaKeys[ver.Via]), Note: ver.Note, Current: ver.Version == def.Version, Shown: ver.Version == v.Shown && v.Diff == nil}
		if ver.Version > 1 {
			row.DiffHref = fmt.Sprintf("%s?from=%d&to=%d", href, ver.Version-1, ver.Version)
		}
		v.Versions = append(v.Versions, row)
	}
	if v.Diff == nil {
		v.Visual = a.wfVisualFor(l, remote, v.Text, false)
	}
	r2, view := a.repoDetailRequest(r, pa, remote, "workflows")
	if runs, err := pa.WorkflowRuns(remote, store.WorkflowRunFilter{Workflow: name, Limit: 50}); err == nil {
		for _, run := range runs {
			v.Runs = append(v.Runs, a.wfRow(l, view.Href, run))
		}
	}
	switch q.Get("done") {
	case "saved":
		v.Result = &requestResult{Text: l.msg("wf.def.saved", def.Version), Kind: "done"}
	case "created":
		v.Result = &requestResult{Text: l.msg("wf.def.created"), Kind: "done"}
	case "unchanged":
		v.Result = &requestResult{Text: l.msg("wf.def.unchanged"), Kind: "done"}
	}
	if q.Get("branches") == "unknown" && parsed.On == store.EventPRMerged && len(parsed.Branches) == 0 {
		v.BranchWarn = &wfReachWarn{Text: l.msg("wf.branches.unknown")}
	}
	switch q.Get("start") {
	case "rate":
		v.Result = &requestResult{Text: l.msg("wf.start.rate"), Kind: "fail", Fail: true}
	case "off":
		v.Result = &requestResult{Text: l.msg("wf.start.off"), Kind: "fail", Fail: true}
	case "subject":
		v.Result = &requestResult{Text: l.msg("wf.start.subject"), Kind: "fail", Fail: true}
	}
	a.renderBrowser(w, r2, "workflowdef", pageData{Title: def.Name, Project: remote, WorkflowDefV: v})
}

// workflowNewPage is GET /ui/{org}/{repo}/workflows/new.
func (a *app) workflowNewPage(w http.ResponseWriter, r *http.Request, remote string) {
	pa := a.access(r)
	if a.accessDenied(w, r, pa.Check(remote, store.ResWorkflow, store.ActEdit, store.Object{})) {
		return
	}
	a.renderWorkflowForm(w, r, &workflowFormView{New: true, Project: remote, Text: workflowStarter}, http.StatusOK)
}

func (a *app) workflowEditPage(w http.ResponseWriter, r *http.Request, pa *store.ProjectAccess, def store.WorkflowDef) {
	if a.accessDenied(w, r, pa.Check(def.Project, store.ResWorkflow, store.ActEdit, store.Object{})) {
		return
	}
	a.renderWorkflowForm(w, r, &workflowFormView{Project: def.Project, Name: def.Name, Text: def.Text, Base: def.Version}, http.StatusOK)
}

func (a *app) renderWorkflowForm(w http.ResponseWriter, r *http.Request, v *workflowFormView, status int) {
	l := a.langFor(r)
	v.Token = csrfOf(r)
	v.Blocks = workflow.DefaultCatalog().Names()
	v.Visual = a.wfVisualFor(l, v.Project, v.Text, true)
	v.Cancel = repoHref(v.Project) + "/workflows"
	title := l.msg("wf.def.new")
	if !v.New {
		v.Cancel = workflowHref(v.Project, v.Name)
		title = l.msg("wf.def.edit", v.Name)
	}
	r = a.withRepoBand(r, v.Project, "workflows")
	w.WriteHeader(status)
	a.renderBrowser(w, r, "workflowform", pageData{Title: title, Project: v.Project, WorkflowFormV: v})
}

// workflowSave is POST /ui/workflows/save: a new workflow or a new version.
// A text that does not pass the check comes back in the form with the
// problems, nothing typed is lost.
func (a *app) workflowSave(w http.ResponseWriter, r *http.Request) {
	pa := a.access(r)
	project := strings.TrimSpace(r.FormValue("project"))
	if project == "" || !a.projectVisible(r, pa, project) || !pa.CanSeeWorkflows(project) {
		http.NotFound(w, r)
		return
	}
	if a.accessDenied(w, r, pa.Check(project, store.ResWorkflow, store.ActEdit, store.Object{})) {
		return
	}
	v := &workflowFormView{New: r.FormValue("mode") == "new", Project: project, Name: strings.TrimSpace(r.FormValue("name")),
		Text: strings.ReplaceAll(r.FormValue("text"), "\r\n", "\n"), Note: r.FormValue("note")}
	if !v.New {
		v.Base, _ = strconv.Atoi(r.FormValue("base_version"))
		if v.Base <= 0 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
	}
	saved, rep, err := workflow.SaveDef(a.store, browserPrincipal(r).ID, project, v.Name, v.Text, v.Note, store.WorkflowViaWeb, v.Base)
	switch {
	case errors.Is(err, workflow.ErrCheck):
		v.Errors, v.Warnings = rep.Errors, rep.Warnings
		a.renderWorkflowForm(w, r, v, http.StatusUnprocessableEntity)
		return
	case errors.Is(err, store.ErrWorkflowDefName):
		v.ErrorKey = "wf.def.err.name"
	case errors.Is(err, store.ErrWorkflowDefExists):
		v.ErrorKey = "wf.def.err.exists"
	case errors.Is(err, store.ErrWorkflowDefConflict):
		v.ErrorKey = "wf.def.err.changed"
	case errors.Is(err, store.ErrAccessForbidden):
		a.accessDenied(w, r, err)
		return
	case err != nil:
		v.ErrorKey = "wf.def.err.failed"
	}
	if v.ErrorKey != "" {
		a.renderWorkflowForm(w, r, v, http.StatusConflict)
		return
	}
	done := "saved"
	switch {
	case saved.Created:
		done = "created"
	case !saved.Changed:
		done = "unchanged"
	}
	http.Redirect(w, r, workflowHref(project, saved.Def.Name)+"?done="+done, http.StatusSeeOther)
}

// workflowFromTemplate is POST /ui/workflows/template: one click creates a
// workflow from a template (REQ-696), named like the template, with a number
// when that name is taken. When the text does not pass the check here (the
// alias "mittel" is not set up, the owner forbids a kind), the form opens with
// the text and the problems, so the person fixes it there.
func (a *app) workflowFromTemplate(w http.ResponseWriter, r *http.Request) {
	pa := a.access(r)
	project := strings.TrimSpace(r.FormValue("project"))
	if project == "" || !a.projectVisible(r, pa, project) || !pa.CanSeeWorkflows(project) {
		http.NotFound(w, r)
		return
	}
	if a.accessDenied(w, r, pa.Check(project, store.ResWorkflow, store.ActEdit, store.Object{})) {
		return
	}
	tpl, ok := workflow.TemplateByName(r.FormValue("template"))
	if !ok {
		http.Error(w, "unknown template", http.StatusBadRequest)
		return
	}
	name := tpl.Name
	for n := 2; n < 100; n++ {
		if _, err := a.store.WorkflowDefByName(project, name); errors.Is(err, store.ErrWorkflowDefMissing) {
			break
		}
		name = fmt.Sprintf("%s-%d", tpl.Name, n)
	}
	// A trigger without branches fires on the default branch only; merges go to
	// the development branch first (KN-5614): the text names both.
	branches, known := a.wfDefaultBranches(project)
	text := workflow.WithBranches(tpl.Text, branches)
	unknownDefault := false
	if parsed, _ := workflow.Parse(tpl.Text); parsed.On == store.EventPRMerged && !known {
		unknownDefault = true
	}
	saved, rep, err := workflow.SaveDef(a.store, browserPrincipal(r).ID, project, name, text, "", store.WorkflowViaWeb, 0)
	switch {
	case errors.Is(err, workflow.ErrCheck):
		a.renderWorkflowForm(w, r, &workflowFormView{New: true, Project: project, Name: name, Text: text, Errors: rep.Errors, Warnings: rep.Warnings}, http.StatusUnprocessableEntity)
		return
	case errors.Is(err, store.ErrAccessForbidden):
		a.accessDenied(w, r, err)
		return
	case err != nil:
		a.renderWorkflowForm(w, r, &workflowFormView{New: true, Project: project, Name: name, Text: text, ErrorKey: "wf.def.err.failed"}, http.StatusConflict)
		return
	}
	to := workflowHref(project, saved.Def.Name) + "?done=created"
	if unknownDefault {
		to += "&branches=unknown"
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// workflowEnable is POST /ui/workflows/enabled: switch a workflow on or off.
func (a *app) workflowEnable(w http.ResponseWriter, r *http.Request) {
	pa := a.access(r)
	project, name := strings.TrimSpace(r.FormValue("project")), strings.TrimSpace(r.FormValue("name"))
	if project == "" || !a.projectVisible(r, pa, project) || !pa.CanSeeWorkflows(project) {
		http.NotFound(w, r)
		return
	}
	err := a.store.SetWorkflowDefEnabled(browserPrincipal(r).ID, project, name, r.FormValue("enabled") == "1")
	switch {
	case errors.Is(err, store.ErrWorkflowDefMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		a.accessDenied(w, r, err)
		return
	}
	back := workflowHref(project, name)
	switch r.FormValue("next") {
	case "list":
		back = repoHref(project) + "/workflows"
	case "filter":
		back = repoHref(project) + "/workflows?workflow=" + url.QueryEscape(name)
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// settleWorkflowProposal makes the proposal of a workflow run effective when a
// person approves its staged entry on the review page (REQ-695), before the
// entry is confirmed: the issue, criterion or relation it stands for is
// written, and the run's record says who accepted it. A rejected entry marks
// the proposal rejected, and restoring one that was closed as outdated opens its
// proposal again. Entries that are no waiting proposal pass unchanged.
func (a *app) settleWorkflowProposal(r *http.Request, k store.Knowledge, plan reviewPlan) error {
	if plan.done == "restored" {
		return a.reopenClosed(r, k)
	}
	// What the gardener and the distiller filed is a result of their run; the
	// decision on the entry is the decision on it (REQ-837).
	if k.Harness == store.GardenerHarness || (k.Origin == "distilled" && k.Harness != workflow.Harness && strings.HasPrefix(k.SessionRef, "session:")) {
		switch plan.done {
		case "approved":
			_ = a.store.SettleSystemResultOfNote(k.ID, store.ResultProposed, store.ResultAccepted, a.accountNumber(r))
		case "rejected", "retired":
			_ = a.store.SettleSystemResultOfNote(k.ID, store.ResultProposed, store.ResultRejected, a.accountNumber(r))
		}
		return nil
	}
	if k.Harness != workflow.Harness || !store.ReservedForWorkflowRun(k.SessionRef) {
		return nil
	}
	by := a.accountNumber(r)
	switch plan.done {
	case "released":
		// The owner of the private session shows the proposal to the reviewers.
		if res, err := a.store.WorkflowResultOfNote(k.ID); err == nil && res.Owner == by {
			return a.store.ReleaseWorkflowResult(res.ID)
		}
	case "approved":
		_, err := workflow.AcceptProposal(a.store, k.ID, by)
		if errors.Is(err, workflow.ErrNotProposal) {
			return nil
		}
		return err
	case "rejected", "retired":
		if res, err := a.store.WorkflowResultOfNote(k.ID); err == nil {
			_ = a.store.SettleWorkflowResult(res.ID, store.ResultProposed, store.ResultRejected, "", by)
		}
	}
	return nil
}

var wfResultStates = map[string]struct{ key, tone string }{
	store.ResultProposed: {"wf.result.proposed", "neu"},
	store.ResultAccepted: {"wf.result.accepted", "ok"},
	store.ResultAuto:     {"wf.result.auto", "ok"},
	store.ResultRejected: {"wf.result.rejected", "out"},
	store.ResultUndone:   {"wf.result.undone", "out"},
}

var wfResultReasons = map[string]string{
	store.ResultNotDeclared: "wf.result.why.not_declared",
	store.ResultOverMax:     "wf.result.why.over_max",
	store.ResultNoEvidence:  "wf.result.why.no_evidence",
	store.ResultPolicy:      "wf.result.why.policy",
	store.ResultBadTarget:   "wf.result.why.bad_target",
	store.ResultInvalid:     "wf.result.why.invalid",
	store.ResultExists:      "wf.result.why.exists",
	// On a result that applied by itself, not a refusal.
	store.ResultForeignEvidence: "wf.result.why.foreign_evidence",
	"":                          "wf.result.why.declined",
}

// wfResultRows are the results of a run for its page.
func (a *app) wfResultRows(r *http.Request, pa *store.ProjectAccess, remote string, runID int64) []wfResultRow {
	results, err := a.store.WorkflowResultsOf(runID)
	if err != nil {
		return nil
	}
	canUndo := reviews(pa.Role(remote))
	var out []wfResultRow
	for _, res := range results {
		if !pa.SeesOwned(res.Owner) {
			// From a private session of somebody else: theirs alone until accepted (REQ-833).
			continue
		}
		st := wfResultStates[res.State]
		row := wfResultRow{ID: res.ID, KindKey: wfKindKeys[res.Kind], StateKey: st.key, Tone: st.tone, Ref: res.Ref}
		if row.KindKey == "" {
			row.KindKey = "wf.kind.other"
		}
		if res.State == store.ResultRejected && res.Reason == store.ResultExists {
			// Not refused: the wish points to the issue that carries it.
			row.StateKey, row.Tone = "wf.result.linked", "ok"
		}
		if res.State == store.ResultRejected {
			row.ReasonKey = wfResultReasons[res.Reason]
			if row.ReasonKey == "" {
				row.ReasonKey = "wf.result.why.invalid"
			}
		}
		if res.ClosedAsOutdated() {
			row.StateKey, row.ReasonKey = "wf.result.closed", applyFailureKeys[res.Reason]
		}
		if res.State == store.ResultAuto && res.Reason != "" {
			row.ReasonKey = wfResultReasons[res.Reason]
		}
		if res.State == store.ResultProposed && res.NoteID > 0 {
			row.ReasonKey = applyFailureKeys[a.store.ApplyFailure(res.NoteID)]
		}
		switch {
		case strings.HasPrefix(res.Ref, "KN-"):
			row.RefHref = repoHref(remote) + "/knowledge/" + strings.TrimPrefix(res.Ref, "KN-")
		case strings.HasPrefix(res.Ref, "REQ-"):
			n, _, _ := strings.Cut(strings.TrimPrefix(res.Ref, "REQ-"), "#")
			row.RefHref = repoHref(remote) + "/issues/" + n
		case strings.HasPrefix(res.Ref, "IDEA-"):
			// IDEA-n#m is a comment on the idea.
			row.Ref, _, _ = strings.Cut(res.Ref, "#")
			row.RefHref = repoHref(remote) + "/ideas/" + strings.TrimPrefix(row.Ref, "IDEA-")
		case strings.HasPrefix(res.Ref, "PAIN-"):
			row.RefHref = repoHref(remote) + "/pains/" + strings.TrimPrefix(res.Ref, "PAIN-")
		case strings.HasPrefix(res.Ref, "FEAT-"):
			row.RefHref = repoHref(remote) + "/features/" + strings.TrimPrefix(res.Ref, "FEAT-")
		}
		if strings.HasPrefix(res.Ref, "relation:") || res.Kind == workflow.ResultHint {
			row.Ref = ""
		}
		row.CanUndo = canUndo && res.Ref != "hint" && (res.State == store.ResultAuto || res.ClosedAsOutdated() || (res.State == store.ResultAccepted && (res.Kind == workflow.ResultKnowledgeRetire || res.Kind == workflow.ResultKnowledgePromote)))
		row.Waiting = res.State == store.ResultProposed
		row.State = res.State
		if rec, ok := a.store.GardenerCheckOfNote(res.NoteID); ok && res.NoteID > 0 {
			// Taken over by the machine check: say which check held and which quote.
			row.Machine = a.langFor(r).msg("wf.result.machine", rec.Check, rec.Quote)
		}
		if res.State == store.ResultRejected && res.Reason == store.ResultExists {
			row.State = "linked"
		}
		out = append(out, row)
	}
	return out
}

var wfKindKeys = map[string]string{
	workflow.ResultKnowledge: "wf.kind.knowledge", workflow.ResultIssue: "wf.kind.issue", workflow.ResultCriterion: "wf.kind.criterion", workflow.ResultIdea: "wf.kind.idea", workflow.ResultPain: "wf.kind.pain",
	workflow.ResultFollowUp: "wf.kind.followup", workflow.ResultCriterionMet: "wf.kind.criterion_met", workflow.ResultPainClose: "wf.kind.pain_close",
	workflow.ResultRelation: "wf.kind.relation", workflow.ResultDescription: "wf.kind.description",
	workflow.ResultRequirement: "wf.kind.requirement", workflow.ResultComment: "wf.kind.comment", workflow.ResultReview: "wf.kind.review",
	workflow.ResultKnowledgeRetire: "wf.kind.knowledge_retire", workflow.ResultKnowledgePromote: "wf.kind.knowledge_promote", workflow.ResultChronicle: "wf.kind.chronicle",
	workflow.ResultHint: "wf.kind.hint",
}

// workflowUndo is POST /ui/workflows/undo: take back an automatic approval of
// a workflow. Whoever may review the project's proposals may, as with the
// gardener's automatic approvals.
func (a *app) workflowUndo(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	res, err := a.store.WorkflowResultByID(id)
	pa := a.access(r)
	if err != nil || !pa.CanSeeWorkflows(res.Project) || !reviews(pa.Role(res.Project)) {
		http.NotFound(w, r)
		return
	}
	// A proposal of the gardener the machine check took over (KN-5767) is taken
	// back by the store, which knows what it wrote.
	if rec, ok := a.store.GardenerCheckOfNote(res.NoteID); ok && res.State == store.ResultAuto && res.NoteID > 0 {
		if rec.UndoneAt != "" || workflow.UndoByCheck(a.store, res.NoteID, a.accountNumber(r)) != nil {
			http.Error(w, "could not undo", http.StatusConflict)
			return
		}
		http.Redirect(w, r, workflowRunHref(repoHref(res.Project), res.RunID), http.StatusSeeOther)
		return
	}
	// An automatic approval of the gardener's rules is taken back the way the
	// gardener's tab does it.
	if e, ok := a.store.SystemResultAuto(res); ok && (res.State == store.ResultAuto || res.ClosedAsOutdated()) {
		if e.UndoneAt != "" || a.takeBackGardenAuto(e.ID, browserPrincipal(r).ID) != nil {
			http.Error(w, "could not undo", http.StatusConflict)
			return
		}
		http.Redirect(w, r, workflowRunHref(repoHref(res.Project), res.RunID), http.StatusSeeOther)
		return
	}
	a.autoApply.Lock()
	err = workflow.UndoAuto(a.store, id, a.accountNumber(r), personOf(r))
	a.autoApply.Unlock()
	if err != nil {
		http.Error(w, "could not undo", http.StatusConflict)
		return
	}
	http.Redirect(w, r, workflowRunHref(repoHref(res.Project), res.RunID), http.StatusSeeOther)
}

// wfCheckKeys are the texts of the kinds the machine check may take over.
var wfCheckKeys = map[string]string{
	store.CheckKindDescription: "wf.policy.check.description",
	store.CheckKindTest:        "wf.policy.check.test",
	store.CheckKindStale:       "wf.policy.check.stale",
}

// wfCheckChoice is one kind of proposal of the gardener in the owner's policy.
type wfCheckChoice struct {
	Kind, Key string
	On        bool
}

// wfPolicyView is the owner's policy in the settings of a namespace, each
// choice with the workflows it concerns.
type wfPolicyView struct {
	DenyInstruction, DenyPrompt, DenyResearch bool
	// ReleaseKnowledge: the knowledge release may change what it judges.
	ReleaseKnowledge bool
	// CheckGardener: which kinds of proposal of the gardener the machine check
	// may take over (KN-5767).
	CheckGardener []wfCheckChoice
	// CheckAlias, CheckRequired (one per line) and CheckBranches (lines of
	// "repository=branch") are the rest of the owner's choices for the check.
	CheckAlias, CheckRequired, CheckBranches string
	// Affects name the workflows that use what the choice is about.
	AffectsInstruction, AffectsPrompt, AffectsResearch string
	Kinds                                              []wfPolicyKind
	// AnyAuto: some kind applies without review.
	AnyAuto bool
}

type wfPolicyKind struct {
	Kind, Key           string
	Deny, Auto, CanAuto bool
	// Always: results of the kind apply without a switch.
	Always  bool
	Affects string
}

// wfPolicyUse is which workflows of a namespace use what a policy can forbid.
type wfPolicyUse struct {
	instruction, prompt, research []string
	kinds                         map[string][]string
}

// wfPolicyUseOf reads the workflows of the namespace's repositories.
func (a *app) wfPolicyUseOf(r *http.Request, org store.Org) wfPolicyUse {
	use := wfPolicyUse{kinds: map[string][]string{}}
	type repoDefs struct {
		remote string
		defs   []store.WorkflowDef
	}
	var all []repoDefs
	for _, p := range a.orgProjects(r, org) {
		if defs, _ := a.store.WorkflowDefsIn(p.Remote); len(defs) > 0 {
			all = append(all, repoDefs{p.Remote, defs})
		}
	}
	for _, rd := range all {
		for _, d := range rd.defs {
			def, _ := workflow.Parse(d.Text)
			name := d.Name
			if len(all) > 1 {
				// Workflows of several repositories: say which one.
				name = lastSegment(rd.remote) + "/" + name
			}
			switch def.Stage() {
			case workflow.StageInstruction:
				use.instruction = append(use.instruction, name)
			case workflow.StagePrompt:
				use.prompt = append(use.prompt, name)
			}
			if def.Research {
				use.research = append(use.research, name)
			}
			for _, rl := range def.Results {
				if rl.Max > 0 {
					use.kinds[rl.Kind] = append(use.kinds[rl.Kind], name)
				}
			}
		}
	}
	return use
}

// wfAffects words a list of workflow names ("affects: a, b, c and 2 more").
func wfAffects(l lang, names []string) string {
	if len(names) == 0 {
		return ""
	}
	shown := names
	if len(shown) > 4 {
		shown = shown[:4]
	}
	text := strings.Join(shown, ", ")
	if len(names) > len(shown) {
		text += " +" + strconv.Itoa(len(names)-len(shown))
	}
	return l.msg("wf.policy.affects", text)
}

func (a *app) wfPolicyViewOf(r *http.Request, org store.Org, p store.WorkflowPolicy) *wfPolicyView {
	l := a.langFor(r)
	use := a.wfPolicyUseOf(r, org)
	v := &wfPolicyView{DenyInstruction: p.DenyInstruction, DenyPrompt: p.DenyPrompt, DenyResearch: p.DenyResearch,
		AffectsInstruction: wfAffects(l, use.instruction), AffectsPrompt: wfAffects(l, use.prompt), AffectsResearch: wfAffects(l, use.research),
		AnyAuto: len(p.AutoKinds) > 0 || p.ReleaseKnowledge || len(p.CheckGardener) > 0, ReleaseKnowledge: p.ReleaseKnowledge}
	v.CheckAlias, v.CheckRequired = p.CheckJudgeAlias, strings.Join(p.CheckRequired, "\n")
	for _, project := range slices.Sorted(func(yield func(string) bool) {
		for k := range p.CheckBranches {
			if !yield(k) {
				return
			}
		}
	}) {
		v.CheckBranches += project + "=" + p.CheckBranches[project] + "\n"
	}
	for _, k := range store.GardenerCheckKinds {
		v.CheckGardener = append(v.CheckGardener, wfCheckChoice{Kind: k, Key: wfCheckKeys[k], On: p.CheckKind(k)})
	}
	for _, k := range workflow.ResultKinds {
		release, _ := workflow.ReleaseOf(k)
		v.Kinds = append(v.Kinds, wfPolicyKind{Kind: k, Always: release.Release == workflow.ReleaseAlways, Key: wfKindKeys[k], Deny: slices.Contains(p.DenyKinds, k), Auto: p.Auto(k),
			// No block produces a description, and an own prompt may not (check.go);
			// no block makes a follow-up any more. A switch for them would do nothing.
			CanAuto: slices.Contains(store.WorkflowAutoKinds, k) && k != workflow.ResultDescription && k != workflow.ResultFollowUp, Affects: wfAffects(l, use.kinds[k])})
	}
	return v
}

// orgWorkflowPolicySave stores the owner's policy for the workflows of a
// namespace (POST /ui/orgs/workflow-policy); only its owner may.
func (a *app) orgWorkflowPolicySave(w http.ResponseWriter, r *http.Request) {
	o, err := a.formOrg(r)
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	p := store.WorkflowPolicy{DenyInstruction: r.FormValue("deny_instruction") == "1", DenyPrompt: r.FormValue("deny_prompt") == "1",
		DenyResearch: r.FormValue("deny_research") == "1", ReleaseKnowledge: r.FormValue("release_knowledge") == "1"}
	for _, k := range r.Form["deny_kind"] {
		if slices.Contains(workflow.ResultKinds, k) && !slices.Contains(p.DenyKinds, k) {
			p.DenyKinds = append(p.DenyKinds, k)
		}
	}
	p.CheckJudgeAlias = strings.TrimSpace(r.FormValue("check_alias"))
	for _, line := range strings.Split(r.FormValue("check_required"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			p.CheckRequired = append(p.CheckRequired, line)
		}
	}
	for _, line := range strings.Split(r.FormValue("check_branches"), "\n") {
		if project, branch, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			if p.CheckBranches == nil {
				p.CheckBranches = map[string]string{}
			}
			p.CheckBranches[strings.ToLower(strings.TrimSpace(project))] = strings.TrimSpace(branch)
		}
	}
	for _, k := range r.Form["check_gardener"] {
		if slices.Contains(store.GardenerCheckKinds, k) && !slices.Contains(p.CheckGardener, k) {
			p.CheckGardener = append(p.CheckGardener, k)
		}
	}
	for _, k := range r.Form["auto_kind"] {
		if slices.Contains(store.WorkflowAutoKinds, k) && !slices.Contains(p.AutoKinds, k) {
			p.AutoKinds = append(p.AutoKinds, k)
		}
	}
	if err := a.store.SetWorkflowPolicy(browserPrincipal(r).ID, o.ID, p); err != nil {
		a.orgFailure(w, r, err)
		return
	}
	orgRedirect(w, r, o.Slug, "workflow_policy")
}

// orgModelsSave stores whether the operator's language model may read the texts
// of an organization (POST /ui/orgs/models); only its owner may.
func (a *app) orgModelsSave(w http.ResponseWriter, r *http.Request) {
	o, err := a.formOrg(r)
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	if err := a.store.SetExternalModels(browserPrincipal(r).ID, o.ID, r.FormValue("external_models") == "1"); err != nil {
		a.orgFailure(w, r, err)
		return
	}
	orgRedirect(w, r, o.Slug, "models")
}
