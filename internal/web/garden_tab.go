package web

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The Gardener tab of an organization or a person (REQ-624). It exists where
// the gardener is switched on and only for people who may review its
// proposals: the open proposals grouped by verdict, the latest runs with the
// next one, the automatic approvals with their undo, and a way to the
// settings. Guests and services never see it; the inbox has no gardener row
// any more.

// The catalog keys of the run states, rules and frequencies, spelled out so
// the catalog test finds them.
var (
	gardenRunKeys  = map[string]string{"running": "gardener.run.running", "done": "gardener.run.done", "failed": "gardener.run.failed", "budget": "gardener.run.budget"}
	gardenRuleKeys = map[string]string{store.GardenRuleProof: "gardener.rule.proof", store.GardenRuleDescription: "gardener.rule.description", store.GardenRuleTest: "gardener.rule.test", store.GardenRuleAll: "gardener.rule.all"}
	gardenHintKeys = map[string]string{store.GardenRuleProof: "gardener.rule_hint.proof", store.GardenRuleDescription: "gardener.rule_hint.description", store.GardenRuleTest: "gardener.rule_hint.test", store.GardenRuleAll: "gardener.rule_hint.all"}
	gardenFreqKeys = map[string]string{store.GardenDaily: "gardener.freq.daily", store.GardenWeekdays: "gardener.freq.weekdays", store.GardenWeekly: "gardener.freq.weekly"}
)

// gardenTabView is the content of the tab.
type gardenTabView struct {
	Rows     []rvRow
	Verdicts []gardenVerdictPill
	Repos    []gardenVerdictPill
	All      int
	Runs     []gardenRunRow
	Next     string
	Spent    string
	Budget   string
	Percent  int
	Auto     []gardenAutoRow
	// AutoAt is the offset of the page of Auto; Newer and Older lead to the
	// pages beside it, "" where there is none.
	AutoAt       int
	Newer, Older string
	// ShowBudget: only the owner sees the month's spending; it adds up the runs
	// of every repository of the namespace, also those another viewer has no role in.
	ShowBudget bool
	Settings   string
	Token      string
	Org        string
	// The gardener is a system workflow of the tab Workflows (REQ-837): this
	// tab keeps no run list of its own but leads there, narrowed to the system
	// workflows. WorkflowsHref is the list of the first repository the viewer
	// may see runs of; StateKey and Jobs say what the one switch runs.
	WorkflowsHref  string
	StateKey, Tone string
	Jobs           []string
	Warn           *wfReachWarn
}

type gardenVerdictPill struct {
	Label, Href string
	Count       int
	Current     bool
}

type gardenRunRow struct {
	// Href is the list of the gardener's runs of the repository in the tab
	// Workflows.
	Href                    string
	When, Repo, State, Cost string
	Proposals               int
	Tone                    string
}

type gardenAutoRow struct {
	ID                 int64
	Icon               string
	Rule, What, Before string
	After, When, Href  string
	Undone, CanUndo    bool
}

// gardenReviewer says whether the viewer may review the gardener's proposals
// in this namespace: its owner, or someone with lead, owner or the review
// right in one of its projects. Guests never.
func (a *app) gardenReviewer(r *http.Request, org store.Org) bool {
	if store.OrgRoleHas(org.Role, store.RightOrgAI) {
		return true
	}
	pa := a.access(r)
	for _, p := range a.orgProjects(r, org) {
		if reviews(pa.Role(p.Remote)) {
			return true
		}
	}
	return false
}

// reviews: the role may decide the gardener's proposals in its project.
func reviews(role store.RoleInfo) bool {
	return role.Has(store.RightKnowledgeVerify)
}

// gardenTabFor says whether the tab exists for this viewer, with the settings.
func (a *app) gardenTabFor(r *http.Request, org store.Org) (store.GardenSettings, bool) {
	g, _ := a.store.GardenSettingsFor(org.ID)
	if !g.Enabled || !a.gardenReviewer(r, org) {
		return g, false
	}
	return g, true
}

// gardenNotes are the open proposals of the gardener in the namespace's
// repositories the viewer may see.
func (a *app) gardenNotes(r *http.Request, org store.Org) []store.Knowledge {
	pa := a.access(r)
	var notes []store.Knowledge
	for _, p := range a.orgProjects(r, org) {
		pending, err := a.store.PendingKnowledge(p.Remote, a.overfetch(reviewShown), pa.Viewer())
		if err != nil {
			continue
		}
		for _, k := range pending {
			if k.Harness == gardenerHarness && pa.CanSeeKnowledge(k) {
				notes = append(notes, k)
			}
		}
	}
	return notes
}

// gardenTab fills the tab.
func (a *app) gardenTab(w http.ResponseWriter, r *http.Request, org store.Org) {
	g, ok := a.gardenTabFor(r, org)
	if !ok {
		http.NotFound(w, r)
		return
	}
	l := a.langFor(r)
	pa := a.access(r)
	base := "/ui/" + url.PathEscape(org.Slug) + "/gardener"
	v := &gardenTabView{Token: csrfOf(r), Org: org.Slug}
	if store.OrgRoleHas(org.Role, store.RightOrgAI) {
		v.ShowBudget = true
		v.Settings = "/ui/orgs?org=" + url.QueryEscape(org.Slug) + "#gardener"
	}
	notes := a.gardenNotes(r, org)
	block := a.gardenBlock(r, pa, "", notes)
	rows := reviewRows(l, block, nil)
	wantVerdict, wantRepo := r.URL.Query().Get("v"), r.URL.Query().Get("repo")
	verdicts, repos := map[string]int{}, map[string]int{}
	var order, repoOrder []string
	for i := range rows {
		rows[i].Next = "gardener:" + org.Slug
		if rows[i].Act != nil {
			rows[i].Act.Filter = ""
		}
		if verdicts[rows[i].Label] == 0 {
			order = append(order, rows[i].Label)
		}
		verdicts[rows[i].Label]++
		repo := lastSegment(notes[i].Scope.Project)
		if repos[repo] == 0 {
			repoOrder = append(repoOrder, repo)
		}
		repos[repo]++
	}
	v.All = len(rows)
	for i, row := range rows {
		if (wantVerdict == "" || row.Label == wantVerdict) && (wantRepo == "" || lastSegment(notes[i].Scope.Project) == wantRepo) {
			v.Rows = append(v.Rows, row)
		}
	}
	slices.SortStableFunc(order, func(x, y string) int { return verdicts[y] - verdicts[x] })
	for _, label := range order {
		q := url.Values{"v": {label}}
		if wantRepo != "" {
			q.Set("repo", wantRepo)
		}
		v.Verdicts = append(v.Verdicts, gardenVerdictPill{Label: label, Count: verdicts[label], Href: base + "?" + q.Encode(), Current: label == wantVerdict})
	}
	slices.Sort(repoOrder)
	for _, repo := range repoOrder {
		q := url.Values{"repo": {repo}}
		if wantVerdict != "" {
			q.Set("v", wantVerdict)
		}
		v.Repos = append(v.Repos, gardenVerdictPill{Label: repo, Count: repos[repo], Href: base + "?" + q.Encode(), Current: repo == wantRepo})
	}
	now := overviewNow().UTC()
	if next := store.NextGardenRun(g, now); !next.IsZero() {
		v.Next = clockText(l, next, overviewNow())
	}
	spent := a.store.GardenSpent(org.ID, now)
	v.Spent, v.Budget = fmt.Sprintf("%.2f $", spent), fmt.Sprintf("%.2f $", g.BudgetMon)
	if g.BudgetMon > 0 {
		v.Percent = min(100, int(spent*100/g.BudgetMon))
	}
	runs, _ := a.store.GardenRuns(org.ID, 30)
	seen := map[string]bool{}
	for _, run := range runs {
		if pa.Role(run.Project).Role == "" || seen[run.Project] {
			continue // a restricted repository stays unnamed; one row per repository
		}
		seen[run.Project] = true
		row := gardenRunRow{When: shortAge(l, now, parseTime(run.StartedAt)), Repo: lastSegment(run.Project), State: l.msg(gardenRunKeys[run.State]),
			Cost: fmt.Sprintf("%.2f $", run.CostUSD), Proposals: run.Proposals}
		if pa.CanSeeWorkflows(run.Project) {
			row.Href = wfListHref(repoHref(run.Project), store.WorkflowRunFilter{Workflow: store.GardenBlock})
			if v.WorkflowsHref == "" {
				v.WorkflowsHref = wfListHref(repoHref(run.Project), store.WorkflowRunFilter{System: true})
			}
		}
		if run.State == "failed" || run.State == "budget" {
			row.Tone = "warn"
		}
		v.Runs = append(v.Runs, row)
	}
	v.Jobs = []string{l.msg("wf.sys.job.ghosts"), l.msg("wf.sys.job.check"), l.msg("wf.sys.job.ledger"), l.msg("wf.sys.job.idle")}
	// The state is that of a repository the gardener covers (the first one the
	// viewer sees runs of); the link leads to the list of the first one seen.
	var covered string
	for _, p := range a.orgProjects(r, org) {
		if !pa.CanSeeWorkflows(p.Remote) {
			continue
		}
		if v.WorkflowsHref == "" {
			v.WorkflowsHref = wfListHref(repoHref(p.Remote), store.WorkflowRunFilter{System: true})
		}
		if covered == "" || (!wfGardenOn(g, covered) && wfGardenOn(g, p.Remote)) {
			covered = p.Remote
		}
	}
	if covered != "" {
		v.StateKey, v.Tone, v.Warn, _ = a.wfGardenState(l, r, org, covered, g)
	}
	// Only the projects the viewer has a role in, before the page is cut, so that
	// every approval stays within reach of its undo.
	var logged []string
	all, _ := a.store.GardenAutoProjects(org.ID)
	for _, p := range all {
		if pa.Role(p).Role != "" {
			logged = append(logged, p)
		}
	}
	v.AutoAt = gardenAutoOffset(r)
	log, total, _ := a.store.GardenAutoPage(org.ID, logged, gardenAutoPerPage, v.AutoAt)
	page := func(at int) string {
		q := url.Values{}
		for name, val := range map[string]string{"v": wantVerdict, "repo": wantRepo} {
			if val != "" {
				q.Set(name, val)
			}
		}
		if at > 0 {
			q.Set("auto", strconv.Itoa(at))
		}
		return base + "?" + q.Encode() + "#auto"
	}
	if v.AutoAt > 0 {
		v.Newer = page(max(0, v.AutoAt-gardenAutoPerPage))
	}
	if v.AutoAt+len(log) < total {
		v.Older = page(v.AutoAt + gardenAutoPerPage)
	}
	for _, e := range log {
		role := pa.Role(e.Project)
		if !a.mayReadLogged(pa, e) {
			e.Before, e.After = "", ""
		}
		rule, icon := l.msg(gardenRuleKeys[e.Rule]), "check"
		if e.TargetKind == store.GardenAutoClosed {
			rule, icon, e.After = l.msg("wf.result.closed"), "x", l.msg(applyFailureKeys[store.ApplyOutdated])
		}
		v.Auto = append(v.Auto, gardenAutoRow{ID: e.ID, Icon: icon, Rule: rule, What: lastSegment(e.Project) + " · " + e.TargetID,
			Before: e.Before, After: e.After, When: shortAge(l, now, parseTime(e.CreatedAt)), Href: "/ui/knowledge/" + strconv.FormatInt(e.NoteID, 10),
			Undone: e.UndoneAt != "", CanUndo: e.UndoneAt == "" && reviews(role)})
	}
	a.renderBrowser(w, r, "gardentab", pageData{Title: l.msg("ui.org.tab.gardener"), OrgName: org.Name, OrgBand: a.orgBandFor(r, org, "gardener"), GardenTabV: v})
}

// gardenAutoPerPage is how many automatic approvals the tab shows at once.
const gardenAutoPerPage = 30

// gardenAutoOffset is the page of the automatic approvals a request names.
func gardenAutoOffset(r *http.Request) int {
	n, err := strconv.Atoi(r.FormValue("auto"))
	if err != nil || n < 0 {
		return 0
	}
	return min(n, 1_000_000)
}

// gardenOpenCount is the number on the tab: the open proposals the viewer may
// see; -1 when the tab does not exist for the viewer.
func (a *app) gardenOpenCount(r *http.Request, org store.Org) int {
	if _, ok := a.gardenTabFor(r, org); !ok {
		return -1
	}
	return len(a.gardenNotes(r, org))
}

// gardenNextRe is the form of the "next" value of the rows on the tab.
var gardenNextRe = regexp.MustCompile(`^gardener:([a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?)$`)

// gardenBack is where a decision on the tab leads back to, "" when it came
// from elsewhere.
func gardenBack(r *http.Request, q url.Values) string {
	m := gardenNextRe.FindStringSubmatch(r.FormValue("next"))
	if m == nil {
		return ""
	}
	return "/ui/" + m[1] + "/gardener?" + q.Encode()
}

// ---------------------------------------------------------------- settings

// orgGardenSave stores the gardener settings from the settings page (owner,
// interactive session; the store checks the owner again).
func (a *app) orgGardenSave(w http.ResponseWriter, r *http.Request) {
	o, err := a.formOrg(r)
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	g, _ := a.store.GardenSettingsFor(o.ID)
	g.OrgID = o.ID
	g.Enabled = r.FormValue("enabled") == "1"
	g.Frequency = r.FormValue("frequency")
	if m, ok := store.ParseGardenTime(r.FormValue("at")); ok {
		g.AtMinute = m
	} else {
		a.orgFailure(w, r, store.ErrGardenSettings)
		return
	}
	g.Weekday, _ = strconv.Atoi(r.FormValue("weekday"))
	g.BudgetRun, err = strconv.ParseFloat(strings.TrimSpace(r.FormValue("budget_run")), 64)
	if err != nil {
		a.orgFailure(w, r, store.ErrGardenSettings)
		return
	}
	if g.BudgetMon, err = strconv.ParseFloat(strings.TrimSpace(r.FormValue("budget_month")), 64); err != nil {
		a.orgFailure(w, r, store.ErrGardenSettings)
		return
	}
	// A form without the field (one opened before it existed) keeps the cap.
	if raw := strings.TrimSpace(r.FormValue("auto_per_day")); raw != "" {
		if g.AutoPerDay, err = strconv.Atoi(raw); err != nil || g.AutoPerDay < 1 {
			a.orgFailure(w, r, store.ErrGardenSettings)
			return
		}
	}
	g.ModelAlias = strings.TrimSpace(r.FormValue("model_alias"))
	g.Distill = r.FormValue("distill") == "1"
	g.Repos, g.Rules = nil, nil
	if r.FormValue("repos_all") != "1" {
		g.Repos = r.Form["repo"]
	}
	for _, rule := range r.Form["rule"] {
		g.Rules = append(g.Rules, rule)
	}
	if err := a.store.SetGardenSettings(browserPrincipal(r).ID, g); err != nil {
		a.orgFailure(w, r, err)
		return
	}
	http.Redirect(w, r, "/ui/orgs?"+url.Values{"org": {o.Slug}, "notice": {"garden"}}.Encode()+"#gardener", http.StatusSeeOther)
}

// gardenSettingsView is the settings section on the settings page.
type gardenSettingsView struct {
	G                   store.GardenSettings
	At                  string
	Repos               []gardenRepoChoice
	AllRepos            bool
	Rules               []gardenRuleChoice
	Frequencies         []gardenChoice
	Weekdays            []gardenChoice
	Budget, Spent, Next string
	// Aliases are the model aliases the owner's runs can use (REQ-695).
	Aliases []gardenChoice
}

type gardenRepoChoice struct {
	Remote, Name string
	On           bool
}

type gardenRuleChoice struct {
	Key, Label, Hint string
	On               bool
}

type gardenChoice struct {
	Value, Label string
	On           bool
}

// gardenSettingsFor builds the settings section for the owner of a namespace.
func (a *app) gardenSettingsFor(r *http.Request, org store.Org) *gardenSettingsView {
	if !store.OrgRoleHas(org.Role, store.RightOrgAI) {
		return nil
	}
	l := a.langFor(r)
	g, _ := a.store.GardenSettingsFor(org.ID)
	v := &gardenSettingsView{G: g, At: store.FormatGardenTime(g.AtMinute), AllRepos: len(g.Repos) == 0}
	for _, p := range a.orgProjects(r, org) {
		v.Repos = append(v.Repos, gardenRepoChoice{Remote: p.Remote, Name: lastSegment(p.Remote), On: slices.Contains(g.Repos, p.Remote)})
	}
	for _, rule := range store.GardenRules {
		v.Rules = append(v.Rules, gardenRuleChoice{Key: rule, Label: l.msg(gardenRuleKeys[rule]), Hint: l.msg(gardenHintKeys[rule]), On: slices.Contains(g.Rules, rule)})
	}
	for _, f := range []string{store.GardenDaily, store.GardenWeekdays, store.GardenWeekly} {
		v.Frequencies = append(v.Frequencies, gardenChoice{Value: f, Label: l.msg(gardenFreqKeys[f]), On: g.Frequency == f})
	}
	for d := 1; d <= 7; d++ {
		wd := d % 7
		v.Weekdays = append(v.Weekdays, gardenChoice{Value: strconv.Itoa(wd), Label: l.weekdayName(time.Weekday(wd)), On: g.Weekday == wd})
	}
	seen := map[string]bool{}
	own, _ := a.store.AIAliasesFor(org.ID)
	server, _ := a.store.ServerAIAliases()
	for _, al := range slices.Concat(own, server) {
		if (al.Level == "owner" || al.Level == "server") && !seen[al.Alias] {
			seen[al.Alias] = true
			v.Aliases = append(v.Aliases, gardenChoice{Value: al.Alias, Label: al.Alias, On: g.ModelAlias == al.Alias})
		}
	}
	now := overviewNow().UTC()
	v.Spent = fmt.Sprintf("%.2f $", a.store.GardenSpent(org.ID, now))
	if next := store.NextGardenRun(g, now); !next.IsZero() {
		v.Next = clockText(l, next, overviewNow())
	}
	return v
}

// ---------------------------------------------------------------- automatic approvals

// gardenAutoUndo takes an automatic approval back (POST /ui/gardener/undo):
// whoever may review the gardener's proposals of that namespace, from an
// interactive session. What a person changed since is left alone.
func (a *app) gardenAutoUndo(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	e, err := a.store.GardenAutoByID(id)
	if err != nil || e.UndoneAt != "" {
		http.NotFound(w, r)
		return
	}
	org, ok := a.orgByID(r, e.OrgID)
	if !ok || !reviews(a.access(r).Role(e.Project)) {
		http.NotFound(w, r)
		return
	}
	if err := a.takeBackGardenAuto(e.ID, browserPrincipal(r).ID); err != nil {
		http.Error(w, "could not undo", http.StatusConflict)
		return
	}
	back := "/ui/" + url.PathEscape(org.Slug) + "/gardener"
	if at := gardenAutoOffset(r); at > 0 {
		back += "?auto=" + strconv.Itoa(at)
	}
	http.Redirect(w, r, back+"#auto", http.StatusSeeOther)
}

// orgByID finds an organization of the viewer by its number.
func (a *app) orgByID(r *http.Request, id int64) (store.Org, bool) {
	orgs, err := a.store.ListOrgs(browserPrincipal(r).ID)
	if err != nil {
		return store.Org{}, false
	}
	for _, o := range orgs {
		if o.ID == id && !o.Guest {
			return o, true
		}
	}
	return store.Org{}, false
}

// WithGardenAuto runs the automatic approvals every interval until ctx ends.
// The server switches it on; tests call applyGardenAuto themselves.
func WithGardenAuto(ctx context.Context, every time.Duration, logger *slog.Logger) Option {
	return func(a *app) {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-time.After(every):
				}
				all, err := a.store.GardenSettingsAll()
				if err != nil {
					logger.Error("garden_auto", "error", err.Error())
					continue
				}
				for _, g := range all {
					if n := a.applyGardenAuto(g); n > 0 {
						logger.Info("garden_auto", "org", g.OrgID, "approved", n)
					}
				}
			}
		}()
	}
}
