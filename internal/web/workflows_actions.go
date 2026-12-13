package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// The tab Workflows built like Actions on GitHub (REQ-837): the workflows on
// the left, system workflows pinned on top and marked, the runs of the one
// chosen (or all) on the right, narrowed by workflow, status, trigger and
// branch. The filters are parameters of the address, so a link from the
// gardener's tab leads to the same list, narrowed to the system workflows.

// System workflows are blocks the server runs for the whole namespace. Their
// runs carry the block's name.
const (
	wfSysGarden  = store.GardenBlock
	wfSysDistill = store.DistillBlock
)

// wfSystemKeys word the system workflows by their block name.
var wfSystemKeys = map[string]string{wfSysGarden: "wf.sys.garden", wfSysDistill: "wf.sys.distill"}

// wfSystemDescKeys describe them.
var wfSystemDescKeys = map[string]string{wfSysGarden: "wf.sys.garden.desc", wfSysDistill: "wf.sys.distill.desc"}

// wfReachKeys word what keeps a run from reaching a model.
var wfReachKeys = map[store.Reach]string{
	store.ReachNoConnection: "wf.reach.no_connection",
	store.ReachNoAlias:      "wf.reach.no_alias",
	store.ReachNotUsable:    "wf.reach.not_usable",
	store.ReachBudget:       "wf.reach.budget",
}

// wfReachWarn is the warning shown before a workflow is switched on, when its
// runs would fail for want of a connection or an alias (KN-5614).
type wfReachWarn struct {
	Text, Href string
	// Alias is the alias that was asked for, "" when only connections count.
	Alias string
}

// wfOrgOf is the organization of a project, only when the viewer is a member
// of it. Unlike orgOfProject it never falls back to another organization of the
// viewer: a project of an unknown organization has no gardener state to show.
func (a *app) wfOrgOf(r *http.Request, remote string) (store.Org, bool) {
	p, ok := a.store.ProjectByRemote(remote)
	if !ok {
		return store.Org{}, false
	}
	orgs, err := a.store.ListOrgs(browserPrincipal(r).ID)
	if err != nil {
		return store.Org{}, false
	}
	for _, o := range orgs {
		if o.ID == p.OrgID && !o.Guest {
			return o, true
		}
	}
	return store.Org{}, false
}

// wfOwnerOf says whether the viewer manages the AI settings of the project's
// organization: only then the page names what is missing and where to set it.
func (a *app) wfOwnerOf(r *http.Request, remote string) (store.Org, bool) {
	org, ok := a.wfOrgOf(r, remote)
	return org, ok && store.OrgRoleHas(org.Role, store.RightOrgAI)
}

// wfReachFor says why a model cannot be reached for what a workflow asks for
// (an alias, "connection/model" or a model name) in a project, nil when it can.
// Only someone who manages the AI settings gets the cause and the link to them;
// everyone else reads that the workflow cannot run.
func (a *app) wfReachFor(l lang, r *http.Request, remote, model, workflowName string) *wfReachWarn {
	reach := a.store.AliasReach(remote, model, workflowName)
	key, bad := wfReachKeys[reach]
	if !bad {
		return nil
	}
	org, owner := a.wfOwnerOf(r, remote)
	if !owner {
		return &wfReachWarn{Text: l.msg("wf.reach.neutral"), Alias: model}
	}
	w := &wfReachWarn{Alias: model, Href: orgSettingsHref(org, "#ai")}
	if reach != store.ReachNoConnection {
		w.Text = l.msg(key, model)
	} else {
		w.Text = l.msg(key)
	}
	return w
}

// wfGardenReach is wfReachFor for the gardener: its runner falls back to the
// key in llm.json when the server's proxy gives no way to a model, so a
// server that has that connection raises no warning.
func (a *app) wfGardenReach(l lang, r *http.Request, remote string, g store.GardenSettings) *wfReachWarn {
	if a.store.GardenFallback() {
		return nil
	}
	return a.wfReachFor(l, r, remote, g.ModelAlias, "")
}

// wfGardenWindow is how far back a recorded gardener run counts as "running".
const wfGardenWindow = 48 * time.Hour

// wfGardenState is what the gardener does in a project, as far as it is
// recorded: the switch alone does not prove a run. Running needs a recorded run
// in the last 48 hours; work of the gardener's harness outside any recorded
// run means it runs by a path the settings do not govern.
func (a *app) wfGardenState(l lang, r *http.Request, org store.Org, remote string, g store.GardenSettings) (key, tone string, warn *wfReachWarn, outside int) {
	on := wfGardenOn(g, remote)
	recorded, outside := a.store.GardenActivity(org.ID, overviewNow().UTC().Add(-wfGardenWindow))
	switch {
	case outside > 0 && (!on || !recorded):
		return "wf.sys.state.outside", "warn", nil, outside
	case !on:
		return "wf.sys.state.off", "out", nil, 0
	}
	key, tone = "wf.sys.state.idle", "out"
	if recorded {
		key, tone = "wf.sys.state.on", "ok"
	}
	if warn = a.wfGardenReach(l, r, remote, g); warn != nil {
		key, tone = "wf.sys.state.blocked", "warn"
	}
	return key, tone, warn, 0
}

// wfDistillOn says whether the namespace the project belongs to switched the
// distiller on.
func (a *app) wfDistillOn(remote string) bool {
	p, ok := a.store.ProjectByRemote(remote)
	if !ok {
		return false
	}
	g, _ := a.store.GardenSettingsFor(p.OrgID)
	return g.Distill
}

// wfDistillRecent says whether a run of the distiller is recorded in the project
// within the window the gardener's state uses.
func (a *app) wfDistillRecent(r *http.Request, remote string) bool {
	runs, err := a.access(r).WorkflowRuns(remote, store.WorkflowRunFilter{Workflow: wfSysDistill, System: true, Limit: 1})
	if err != nil || len(runs) == 0 {
		return false
	}
	at, err := time.Parse(time.RFC3339, runs[0].CreatedAt)
	return err == nil && overviewNow().UTC().Sub(at) <= wfGardenWindow
}

// wfSideItem is one entry of the list of workflows.
type wfSideItem struct {
	Name, Label, Href string
	System, Current   bool
	// Icon and Tone are the state of its last run, "" without one.
	Icon, Tone string
	// Off: switched off. Warn: it is on but would fail (check or connection).
	Off  bool
	Warn string
}

// wfOption is one choice of a menu of the filter.
type wfOption struct {
	Value, Label string
	On           bool
}

// wfFilterView is the bar above the runs.
type wfFilterView struct {
	Workflows, States, Events, Branches []wfOption
	Active                              bool
	ClearHref                           string
	// Query keeps the filter that the form does not show (the system group).
	System bool
}

// wfSystemView is the head of the page of a chosen system workflow.
type wfSystemView struct {
	Key, Label, Desc string
	// State is how it stands: StateKey the word, Tone its colour.
	StateKey, Tone string
	// Jobs are what the switch runs, with the word for each.
	Jobs               []string
	Next               string
	Warn               *wfReachWarn
	SettingsHref, Need string
	// Note says, beside the state, what the record shows that the switch does
	// not explain.
	Note string
}

// wfSelectedView is the head of a chosen workflow of the project: its switch
// and the way to its file.
type wfSelectedView struct {
	Def     wfDefRow
	Warn    *wfReachWarn
	Blocked string
}

// wfListParams reads the filter of the address; unknown values narrow
// nothing but are not kept.
func wfListParams(pa *store.ProjectAccess, remote string, q url.Values) store.WorkflowRunFilter {
	f := store.WorkflowRunFilter{Limit: 200, Workflow: strings.TrimSpace(q.Get("workflow")), System: q.Get("system") == "1"}
	if _, ok := wfStateLook[q.Get("state")]; ok {
		f.State = q.Get("state")
	}
	if _, ok := wfEventKeys[q.Get("event")]; ok {
		f.Event = q.Get("event")
	}
	if b := q.Get("branch"); b != "" && pa.BranchView(remote, b) == b {
		f.Branch = b
	}
	if len(f.Workflow) > 200 {
		f.Workflow = ""
	}
	return f
}

// wfListHref is the address of the list with a filter.
func wfListHref(base string, f store.WorkflowRunFilter) string {
	q := url.Values{}
	if f.Workflow != "" {
		q.Set("workflow", f.Workflow)
	}
	if f.System {
		q.Set("system", "1")
	}
	if f.State != "" {
		q.Set("state", f.State)
	}
	if f.Event != "" {
		q.Set("event", f.Event)
	}
	if f.Branch != "" {
		q.Set("branch", f.Branch)
	}
	if len(q) == 0 {
		return base + "/workflows"
	}
	return base + "/workflows?" + q.Encode()
}

// wfLabel is the name a run or workflow shows: the word for a system workflow,
// the name otherwise.
func wfLabel(l lang, name string) string {
	if key, ok := wfSystemKeys[name]; ok {
		return l.msg(key)
	}
	return name
}

// wfFilterFor builds the menus of the bar from the project's workflows and
// from the branches its runs named.
func (a *app) wfFilterFor(l lang, pa *store.ProjectAccess, base, remote string, f store.WorkflowRunFilter, defs []wfDefRow) wfFilterView {
	v := wfFilterView{System: f.System, Active: f.Workflow != "" || f.System || f.State != "" || f.Event != "" || f.Branch != ""}
	v.ClearHref = base + "/workflows"
	v.Workflows = append(v.Workflows, wfOption{Value: "", Label: l.msg("wf.filter.all_workflows"), On: f.Workflow == ""})
	for _, k := range []string{wfSysGarden, wfSysDistill} {
		v.Workflows = append(v.Workflows, wfOption{Value: k, Label: l.msg(wfSystemKeys[k]) + " · " + l.msg("wf.sys.badge"), On: f.Workflow == k})
	}
	for _, d := range defs {
		v.Workflows = append(v.Workflows, wfOption{Value: d.Name, Label: d.Name, On: f.Workflow == d.Name})
	}
	v.States = append(v.States, wfOption{Value: "", Label: l.msg("wf.filter.all_states"), On: f.State == ""})
	for _, s := range []string{store.RunQueued, store.RunRunning, store.RunDone, store.RunFailed, store.RunBudget, store.RunSkipped} {
		v.States = append(v.States, wfOption{Value: s, Label: l.msg(wfStateLook[s].key), On: f.State == s})
	}
	v.Events = append(v.Events, wfOption{Value: "", Label: l.msg("wf.filter.all_events"), On: f.Event == ""})
	for _, e := range []string{store.EventPRMerged, store.EventPRPushed, store.EventIdeaCreated, store.EventIdeaDiscussionClosed, store.EventSchedule, store.EventSessionEnded, store.EventSessionIdle} {
		v.Events = append(v.Events, wfOption{Value: e, Label: l.msg(wfEventKeys[e]), On: f.Event == e})
	}
	v.Branches = append(v.Branches, wfOption{Value: "", Label: l.msg("wf.filter.all_branches"), On: f.Branch == ""})
	var seen []string
	if runs, err := pa.WorkflowRuns(remote, store.WorkflowRunFilter{Limit: 500}); err == nil {
		for _, run := range runs {
			if b := pa.BranchView(remote, run.Branch); b != "" && !slices.Contains(seen, b) {
				seen = append(seen, b)
			}
		}
	}
	if f.Branch != "" && !slices.Contains(seen, f.Branch) {
		seen = append(seen, f.Branch)
	}
	slices.Sort(seen)
	for _, b := range seen {
		v.Branches = append(v.Branches, wfOption{Value: b, Label: b, On: f.Branch == b})
	}
	return v
}

// wfGardenOn says whether the gardener works in a project: the one switch of
// its namespace is on and the project is among those it covers.
func wfGardenOn(g store.GardenSettings, remote string) bool {
	return g.Enabled && (len(g.Repos) == 0 || slices.Contains(g.Repos, remote))
}

// wfSystemSide lists the system workflows for the side, with what they do now.
func (a *app) wfSystemSide(l lang, r *http.Request, base, remote string, f store.WorkflowRunFilter, last map[string]store.WorkflowRun) []wfSideItem {
	var out []wfSideItem
	org, hasOrg := a.wfOrgOf(r, remote)
	for _, k := range []string{wfSysGarden, wfSysDistill} {
		it := wfSideItem{Name: k, Label: l.msg(wfSystemKeys[k]), System: true, Current: f.Workflow == k,
			Href: wfListHref(base, store.WorkflowRunFilter{Workflow: k})}
		if run, ok := last[k]; ok {
			look := wfStateLook[run.State]
			it.Icon, it.Tone = look.icon, look.tone
		}
		if k == wfSysGarden && hasOrg {
			g, _ := a.store.GardenSettingsFor(org.ID)
			key, _, warn, _ := a.wfGardenState(l, r, org, remote, g)
			it.Off = key == "wf.sys.state.off"
			switch {
			case warn != nil:
				it.Warn = warn.Text
			case key == "wf.sys.state.outside":
				it.Warn = l.msg(key)
			}
		}
		if k == wfSysDistill {
			it.Off = !a.wfDistillOn(remote)
		}
		out = append(out, it)
	}
	return out
}

// wfSystemHead builds the head of a chosen system workflow.
func (a *app) wfSystemHead(l lang, r *http.Request, remote, key string) *wfSystemView {
	v := &wfSystemView{Key: key, Label: l.msg(wfSystemKeys[key]), Desc: l.msg(wfSystemDescKeys[key])}
	switch key {
	case wfSysGarden:
		v.Jobs = []string{l.msg("wf.sys.job.ghosts"), l.msg("wf.sys.job.check"), l.msg("wf.sys.job.ledger"), l.msg("wf.sys.job.idle")}
		org, ok := a.wfOrgOf(r, remote)
		if !ok {
			return v
		}
		g, _ := a.store.GardenSettingsFor(org.ID)
		var outside int
		v.StateKey, v.Tone, v.Warn, outside = a.wfGardenState(l, r, org, remote, g)
		if outside > 0 {
			v.Note = l.msg("wf.sys.outside_note", outside)
		}
		if wfGardenOn(g, remote) {
			if next := store.NextGardenRun(g, overviewNow().UTC()); !next.IsZero() {
				v.Next = clockText(l, next, overviewNow())
			}
		}
		if store.OrgRoleHas(org.Role, store.RightOrgAI) {
			v.SettingsHref = orgSettingsHref(org, "#gardener")
		} else {
			v.Need = l.msg("wf.sys.owner_only")
		}
	case wfSysDistill:
		v.Jobs = []string{l.msg("wf.sys.job.sessions")}
		v.StateKey, v.Tone = "wf.sys.state.off", "out"
		// The switch belongs to the namespace of the project, whoever looks.
		if a.wfDistillOn(remote) {
			v.StateKey = "wf.sys.state.idle"
			if a.wfDistillRecent(r, remote) {
				v.StateKey, v.Tone = "wf.sys.state.on", "ok"
			}
		}
		org, ok := a.wfOrgOf(r, remote)
		if !ok {
			return v
		}
		if store.OrgRoleHas(org.Role, store.RightOrgAI) {
			v.SettingsHref = orgSettingsHref(org, "#gardener")
		} else {
			v.Need = l.msg("wf.sys.owner_only")
		}
	}
	return v
}

// wfSideDefs lists the workflows of the project for the side.
func (a *app) wfSideDefs(l lang, r *http.Request, base string, f store.WorkflowRunFilter, defs []wfDefRow) []wfSideItem {
	var out []wfSideItem
	for _, d := range defs {
		it := wfSideItem{Name: d.Name, Label: d.Name, Current: f.Workflow == d.Name, Href: wfListHref(base, store.WorkflowRunFilter{Workflow: d.Name}),
			Off: !d.Enabled, Warn: d.Blocked}
		if it.Warn == "" && d.Reach != nil {
			it.Warn = d.Reach.Text
		}
		if d.Last != nil {
			it.Icon, it.Tone = d.Last.Icon, d.Last.Tone
		}
		out = append(out, it)
	}
	return out
}

// wfDefaultBranches are the branches a template for pr.merged proposes, and
// whether the default branch is known. It is known only when GitHub reported
// it with a pull request; nothing is guessed (the list is empty otherwise).
func (a *app) wfDefaultBranches(remote string) ([]string, bool) {
	known, _ := a.store.ProjectBranches(remote)
	reported, bases := a.store.PullRequestBranches(remote)
	if reported == "" {
		return nil, false
	}
	return workflow.BranchesFor(reported, slices.Concat(known, bases)), true
}

// wfTemplateWarns are the warnings before "From template": what keeps the
// aliases of the templates from being reached, each text once.
func (a *app) wfTemplateWarns(l lang, r *http.Request, remote string) []*wfReachWarn {
	var out []*wfReachWarn
	seen := map[string]bool{}
	for _, name := range workflow.TemplateNames {
		tpl, ok := workflow.TemplateByName(name)
		if !ok {
			continue
		}
		parsed, _ := workflow.Parse(tpl.Text)
		if parsed.Model == "" {
			continue
		}
		if w := a.wfReachFor(l, r, remote, parsed.Model, ""); w != nil && !seen[w.Text] {
			seen[w.Text] = true
			out = append(out, w)
		}
	}
	return out
}
