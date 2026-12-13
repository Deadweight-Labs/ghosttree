package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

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

// wfReachFor says why a model cannot be reached for an alias in a project, nil
// when it can.
func (a *app) wfReachFor(l lang, r *http.Request, remote, alias string) *wfReachWarn {
	reach := a.store.AliasReach(remote, alias)
	key, bad := wfReachKeys[reach]
	if !bad {
		return nil
	}
	w := &wfReachWarn{Alias: alias}
	if reach != store.ReachNoConnection {
		w.Text = l.msg(key, alias)
	} else {
		w.Text = l.msg(key)
	}
	if org, ok := a.orgOfProject(r, remote); ok && org.Slug != "" {
		w.Href = orgSettingsHref(org, "#ai")
	}
	return w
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
	for _, e := range []string{store.EventPRMerged, store.EventPRPushed, store.EventIdeaCreated, store.EventIdeaDiscussionClosed, store.EventSchedule} {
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
	org, hasOrg := a.orgOfProject(r, remote)
	for _, k := range []string{wfSysGarden, wfSysDistill} {
		it := wfSideItem{Name: k, Label: l.msg(wfSystemKeys[k]), System: true, Current: f.Workflow == k,
			Href: wfListHref(base, store.WorkflowRunFilter{Workflow: k})}
		if run, ok := last[k]; ok {
			look := wfStateLook[run.State]
			it.Icon, it.Tone = look.icon, look.tone
		}
		if k == wfSysGarden && hasOrg {
			g, _ := a.store.GardenSettingsFor(org.ID)
			it.Off = !wfGardenOn(g, remote)
			if !it.Off {
				if w := a.wfReachFor(l, r, remote, g.ModelAlias); w != nil {
					it.Warn = w.Text
				}
			}
		}
		out = append(out, it)
	}
	return out
}

// wfSystemHead builds the head of a chosen system workflow.
func (a *app) wfSystemHead(l lang, r *http.Request, remote, key string) *wfSystemView {
	v := &wfSystemView{Key: key, Label: l.msg(wfSystemKeys[key]), Desc: l.msg(wfSystemDescKeys[key])}
	org, ok := a.orgOfProject(r, remote)
	switch key {
	case wfSysGarden:
		v.Jobs = []string{l.msg("wf.sys.job.ghosts"), l.msg("wf.sys.job.check"), l.msg("wf.sys.job.ledger"), l.msg("wf.sys.job.idle")}
		if !ok {
			return v
		}
		g, _ := a.store.GardenSettingsFor(org.ID)
		switch {
		case !wfGardenOn(g, remote):
			v.StateKey, v.Tone = "wf.sys.state.off", "out"
		default:
			v.StateKey, v.Tone = "wf.sys.state.on", "ok"
			v.Warn = a.wfReachFor(l, r, remote, g.ModelAlias)
			if v.Warn != nil {
				v.StateKey, v.Tone = "wf.sys.state.blocked", "warn"
			}
			if next := store.NextGardenRun(g, overviewNow().UTC()); !next.IsZero() {
				v.Next = l.dateTime(next.Local())
			}
		}
		if store.OrgRoleHas(org.Role, store.RightOrgAI) {
			v.SettingsHref = orgSettingsHref(org, "#gardener")
		} else {
			v.Need = l.msg("wf.sys.owner_only")
		}
	case wfSysDistill:
		v.StateKey, v.Tone = "wf.sys.state.own", "out"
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

// wfDefaultBranches are the branches a template for pr.merged proposes.
func (a *app) wfDefaultBranches(pa *store.ProjectAccess, remote string) []string {
	known, _ := a.store.ProjectBranches(remote)
	reported, bases := a.store.PullRequestBranches(remote)
	def := pa.DefaultBranch(remote)
	if reported != "" {
		def = reported
	}
	return workflow.BranchesFor(def, slices.Concat(known, bases))
}
