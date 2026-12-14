package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/chronicle"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The chronicle of a repository and the ways to follow it (REQ-836). The page shows one
// branch at a time, newest first, with the chapters set apart; an owner edits an entry (every
// edit is a version). Following is the menu "Watch" in the band of the repository, a switch on
// single issues, packages and pull requests in their sidebar, and cards "Subscription" in the
// inbox. The cards are quiet ones: they ask nothing, and "done in bulk" may clear them.

// chronicleBranchTab is one branch of the switch.
type chronicleBranchTab struct {
	Name, Href string
	On         bool
}

// chronicleRef is a reference an entry names, as a link when the viewer may open it.
type chronicleRef struct{ Text, Href string }

// chronicleVersionView is one earlier text of an entry.
type chronicleVersionView struct {
	Rev      string
	By, Age  string
	AgeStamp string
	Headline string
	Body     string
	Open     []string
	AgeTitle string
	Current  bool
}

// chronicleEntryView is one entry or chapter on the page.
type chronicleEntryView struct {
	ID                int64
	Chapter, Auto     bool
	Headline, Body    string
	Open              []string
	Refs              []chronicleRef
	Age, AgeTitle     string
	AgeStamp          string
	Run, RunHref      string
	EditedBy          string
	Revision          int
	Versions          []chronicleVersionView
	CanEdit           bool
	OpenText, Back    string
	Token, FormAction string
	ConfirmAction     string
	WithdrawAction    string
}

// chronicleView is the page.
type chronicleView struct {
	Branches []chronicleBranchTab
	Branch   string
	Entries  []chronicleEntryView
	Feed     string
	Token    string
	// Err is the line after an edit that broke the limits.
	Err string
}

// chronicleBranchChoices are the branches the switch offers: main and dev, then every other
// branch that has entries, as far as the viewer sees them.
func chronicleBranchChoices(pa *store.ProjectAccess, project string, withEntries []string) []string {
	var out []string
	add := func(b string) {
		if b != "" && !slices.Contains(out, b) && pa.ChronicleBranchVisible(project, b) {
			out = append(out, b)
		}
	}
	add("main")
	add("dev")
	for _, b := range withEntries {
		add(b)
	}
	if len(out) == 0 {
		add(pa.DefaultBranch(project))
	}
	return out
}

// chroniclePage is /ui/{org}/{repo}/chronicle?branch=.
func (a *app) chroniclePage(w http.ResponseWriter, r *http.Request) {
	l := a.langFor(r)
	view := repoFrom(r)
	project := view.Project
	pa := a.access(r)
	if _, stop := a.gateList(w, r, pa, project, store.ResRequest); stop {
		return
	}
	if !pa.ChronicleReadable(project) {
		http.NotFound(w, r)
		return
	}
	with, _ := pa.ChronicleBranches(project)
	choices := chronicleBranchChoices(pa, project, with)
	branch := r.URL.Query().Get("branch")
	if !slices.Contains(choices, branch) {
		// main when there is a main, else the first branch there is a story for.
		branch = ""
		if len(choices) > 0 {
			branch = choices[0]
		}
		if len(with) > 0 && !slices.Contains(with, branch) {
			branch = with[0]
		}
	}
	base := view.Href + "/chronicle"
	v := &chronicleView{Branch: branch, Token: csrfOf(r), Feed: base + ".atom?branch=" + url.QueryEscape(branch)}
	if r.URL.Query().Get("edit") == "limits" {
		v.Err = l.msg("repo.chron.err.limits", store.ChronicleHeadlineMax, store.ChronicleSentenceMax, store.ChronicleOpenMax)
	}
	for _, b := range choices {
		v.Branches = append(v.Branches, chronicleBranchTab{Name: b, Href: base + "?branch=" + url.QueryEscape(b), On: b == branch})
	}
	list, err := pa.ChronicleList(project, store.ChronicleFilter{Branch: branch, Limit: 100})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	now := overviewNow().UTC()
	refOK := a.chronicleRefReader(pa, project, view.Href)
	canWorkflows := pa.CanSeeWorkflows(project)
	for _, e := range list {
		ev := chronicleEntryView{ID: e.ID, Chapter: e.Kind == store.ChronicleChapter, Auto: e.Auto, Headline: e.Headline, Body: e.Body, Open: e.OpenAfter,
			EditedBy: e.EditedBy, Revision: e.Revision, Token: v.Token, Back: base + "?branch=" + url.QueryEscape(branch)}
		ev.FormAction = "/ui/chronicle/" + strconv.FormatInt(e.ID, 10) + "/edit"
		ev.ConfirmAction = "/ui/chronicle/" + strconv.FormatInt(e.ID, 10) + "/confirm"
		ev.WithdrawAction = "/ui/chronicle/" + strconv.FormatInt(e.ID, 10) + "/withdraw"
		ev.OpenText = strings.Join(e.OpenAfter, "\n")
		ev.Age, ev.AgeTitle, ev.AgeStamp = ageParts(l, now, parseTime(e.CreatedAt))
		for _, ref := range e.Refs {
			if text, href, ok := refOK(ref); ok {
				ev.Refs = append(ev.Refs, chronicleRef{Text: text, Href: href})
			}
		}
		if e.RunID > 0 {
			ev.Run = l.msg("repo.chron.run", e.RunID)
			if canWorkflows {
				ev.RunHref = workflowRunHref(view.Href, e.RunID)
			}
		}
		ev.CanEdit = pa.CanEditChronicle(project) && fromSignIn(r)
		if !ev.CanEdit {
			// The history is for owners.
		} else if vs, err := pa.ChronicleVersions(e.ID); err == nil && len(vs) > 1 {
			for _, ver := range vs {
				text, title, stamp := ageParts(l, now, parseTime(ver.At))
				who := ver.By
				if who == "" {
					who = l.msg("repo.chron.by_run")
				}
				ev.Versions = append(ev.Versions, chronicleVersionView{Rev: l.msg("repo.chron.version", ver.Revision), By: who, Age: text, AgeTitle: title, AgeStamp: stamp,
					Headline: ver.Headline, Body: ver.Body, Open: ver.OpenAfter, Current: ver.Revision == e.Revision})
			}
		}
		v.Entries = append(v.Entries, ev)
	}
	a.renderBrowser(w, r, "chronicle", pageData{Title: l.msg("repo.tab.chronicle"), Project: project, ChronicleV: v})
}

// chronicleRefReader says for a reference of an entry what to show and where it leads, and
// whether the viewer may see it at all: a feature or package the viewer may not read is left
// out, so the story does not tell that it exists.
func (a *app) chronicleRefReader(pa *store.ProjectAccess, project, base string) func(ref string) (text, href string, ok bool) {
	var pkgs map[int64]bool
	return func(ref string) (string, string, bool) {
		n, err := strconv.ParseInt(strings.TrimLeft(ref, "FEATPKGR-#"), 10, 64)
		if err != nil || n <= 0 {
			return "", "", false
		}
		switch {
		case strings.HasPrefix(ref, "FEAT-"):
			f, err := pa.FeatureView(n)
			if err != nil || f.Project != project {
				return "", "", false
			}
			return f.Name, base + "/features/" + strconv.FormatInt(n, 10), true
		case strings.HasPrefix(ref, "PKG-"):
			if pkgs == nil {
				pkgs = map[int64]bool{}
				if list, err := pa.PackagesOfProject(project, ""); err == nil {
					for _, p := range list {
						pkgs[p.ID] = true
					}
				}
			}
			if !pkgs[n] {
				return "", "", false
			}
			return ref, base + "/packages/" + strconv.FormatInt(n, 10), true
		case strings.HasPrefix(ref, "PR#"):
			if _, err := pa.PullRequestView(project, n); err != nil {
				return "", "", false
			}
			return "#" + strconv.FormatInt(n, 10), base + "/pulls/" + strconv.FormatInt(n, 10), true
		}
		return "", "", false
	}
}

// chronicleFeed is /ui/{org}/{repo}/chronicle.atom?branch=: the page as an Atom feed, for the
// readers of the repository (a session of the browser). There is no public repository here,
// so there is no feed without a sign-in.
func (a *app) chronicleFeed(w http.ResponseWriter, r *http.Request, project string) {
	pa := a.access(r)
	if _, stop := a.gateList(w, r, pa, project, store.ResRequest); stop {
		return
	}
	if !pa.ChronicleReadable(project) {
		http.NotFound(w, r)
		return
	}
	branch := r.URL.Query().Get("branch")
	list, err := pa.ChronicleList(project, store.ChronicleFilter{Branch: branch, Limit: 50})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	base := repoHref(project)
	title := project
	if branch != "" {
		title += ": " + branch
	}
	self := base + "/chronicle.atom"
	if branch != "" {
		self += "?branch=" + url.QueryEscape(branch)
	}
	out, err := chronicle.Atom(chronicle.AtomInput{Title: title, Self: self, Page: base + "/chronicle?branch=" + url.QueryEscape(branch), ID: "urn:ghosttree:chronicle:" + project + ":" + branch,
		Link: func(e store.ChronicleEntryRow) string {
			return base + "/chronicle?branch=" + url.QueryEscape(e.Branch) + "#e" + strconv.FormatInt(e.ID, 10)
		}}, list)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(out)
}

// chronicleEdit is POST /ui/chronicle/{id}/edit: an owner changes the text; the entry gets
// a new version and no longer counts as unchecked.
func (a *app) chronicleEdit(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var open []string
	for _, line := range strings.Split(r.FormValue("open_after"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			open = append(open, line)
		}
	}
	pa := a.access(r)
	if !fromSignIn(r) {
		http.NotFound(w, r)
		return
	}
	err = pa.EditChronicle(id, r.FormValue("headline"), r.FormValue("body"), open)
	e, _ := pa.ChronicleEntry(id)
	back := a.chronicleBack(r, e)
	switch {
	case errors.Is(err, store.ErrChronicle):
		http.Redirect(w, r, back+"&edit=limits#e"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	case errors.Is(err, store.ErrChronicleNotFound):
		http.NotFound(w, r)
	case err != nil:
		a.accessDenied(w, r, err)
	default:
		http.Redirect(w, r, back+"#e"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	}
}

// chronicleConfirm is POST /ui/chronicle/{id}/confirm: an owner read an automatic entry and
// found it right.
func (a *app) chronicleConfirm(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 || !fromSignIn(r) {
		http.NotFound(w, r)
		return
	}
	pa := a.access(r)
	err = pa.ConfirmChronicle(id)
	e, _ := pa.ChronicleEntry(id)
	switch {
	case errors.Is(err, store.ErrChronicleNotFound):
		http.NotFound(w, r)
	case err != nil:
		a.accessDenied(w, r, err)
	default:
		http.Redirect(w, r, a.chronicleBack(r, e)+"#e"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	}
}

// chronicleWithdraw is POST /ui/chronicle/{id}/withdraw: an owner takes an entry back.
func (a *app) chronicleWithdraw(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 || !fromSignIn(r) {
		http.NotFound(w, r)
		return
	}
	pa := a.access(r)
	e, _ := pa.ChronicleEntry(id)
	err = pa.WithdrawChronicle(id)
	switch {
	case errors.Is(err, store.ErrChronicleNotFound):
		http.NotFound(w, r)
	case err != nil:
		a.accessDenied(w, r, err)
	default:
		http.Redirect(w, r, a.chronicleBack(r, e), http.StatusSeeOther)
	}
}

func (a *app) chronicleBack(_ *http.Request, e store.ChronicleEntryRow) string {
	if e.Project == "" {
		return "/ui/"
	}
	return repoHref(e.Project) + "/chronicle?branch=" + url.QueryEscape(e.Branch)
}

// ---- following: the menu of the repository

// watchLevelOpt is one level of the menu.
type watchLevelOpt struct {
	Key, Label string
	On         bool
}

// watchBranchOpt is one branch of the menu.
type watchBranchOpt struct {
	Name string
	On   bool
}

// watchMenu is the button "Watch" in the band of a repository and the form behind it.
type watchMenu struct {
	Project, Token, Back string
	Level, LevelLabel    string
	// Tip is the tooltip of the menu: what "Participating" delivers.
	Tip      string
	Levels   []watchLevelOpt
	Branches []watchBranchOpt
}

var watchLevelKeys = map[string]string{store.WatchParticipating: "repo.watch.participating", store.WatchBranches: "repo.watch.branches",
	store.WatchReleases: "repo.watch.releases", store.WatchOff: "repo.watch.off"}

// watchMenuFor builds the menu for the viewer of a repository; nil for a viewer without an
// account or without the right to read the repository.
func (a *app) watchMenuFor(r *http.Request, pa *store.ProjectAccess, remote string) *watchMenu {
	if r == nil || pa == nil {
		return nil
	}
	principal := browserPrincipal(r)
	if !strings.HasPrefix(principal.ID, "person:") || !pa.ChronicleReadable(remote) {
		return nil
	}
	cur, err := a.store.RepoWatchOf(principal.ID, remote)
	if err != nil {
		return nil
	}
	l := a.langFor(r)
	m := &watchMenu{Project: remote, Token: csrfOf(r), Back: r.URL.Path, Level: cur.Level, LevelLabel: l.msg(watchLevelKeys[cur.Level]), Tip: l.msg("repo.watch.tip.menu")}
	for _, lv := range store.WatchLevels {
		m.Levels = append(m.Levels, watchLevelOpt{Key: lv, Label: l.msg(watchLevelKeys[lv]), On: lv == cur.Level})
	}
	known, _ := a.store.ProjectBranches(remote)
	var names []string
	add := func(b string) {
		if b != "" && !slices.Contains(names, b) && pa.ChronicleBranchVisible(remote, b) {
			names = append(names, b)
		}
	}
	for _, b := range []string{"main", "dev"} {
		if slices.Contains(known, b) || slices.Contains(cur.Branches, b) {
			add(b)
		}
	}
	add(pa.DefaultBranch(remote))
	for _, b := range cur.Branches {
		add(b)
	}
	for _, b := range known {
		add(b)
	}
	if len(names) > 12 {
		names = names[:12]
	}
	for _, b := range names {
		m.Branches = append(m.Branches, watchBranchOpt{Name: b, On: slices.Contains(cur.Branches, b)})
	}
	return m
}

// backOr is the return address of a form: a path of the interface (uiBack), else the fallback.
func backOr(raw, fallback string) string {
	if back := uiBack(raw); back != "" {
		return back
	}
	return fallback
}

// uiBack accepts only a path that starts with a single "/ui/": no scheme, host,
// backslash, control character, "//" or ".." segment. The address is built anew
// from the parsed path, query and fragment, so nothing the request brought can
// name another site.
func uiBack(raw string) string {
	u, ok := cleanLocal(raw)
	if !ok || !strings.HasPrefix(u.Path, "/ui/") || strings.HasPrefix(u.Path, "/ui//") || strings.Contains(u.Path, "//") || u.Path == "/ui/language" || u.Path == "/ui/logout" {
		return ""
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." || seg == "." {
			return ""
		}
	}
	return (&url.URL{Path: u.Path, RawQuery: u.RawQuery, Fragment: u.Fragment}).String()
}

// watchSet is POST /ui/watch: the level for a repository and, for "Branches", the branches.
func (a *app) watchSet(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pa := a.access(r)
	project := strings.TrimSpace(r.FormValue("project"))
	if project == "" || !a.projectVisible(r, pa, project) || !pa.ChronicleReadable(project) {
		http.NotFound(w, r)
		return
	}
	var branches []string
	for _, b := range r.Form["branch"] {
		if pa.ChronicleBranchVisible(project, b) {
			branches = append(branches, b)
		}
	}
	back := backOr(r.FormValue("back"), repoHref(project))
	err := a.store.SetRepoWatch(browserPrincipal(r).ID, project, store.RepoWatch{Level: r.FormValue("level"), Branches: branches})
	switch {
	case errors.Is(err, store.ErrWatch):
		http.Redirect(w, r, back+watchSep(back)+"watch=branches", http.StatusSeeOther)
	case err != nil:
		http.Error(w, a.langFor(r).msg("adm.err.generic"), http.StatusInternalServerError)
	default:
		http.Redirect(w, r, back, http.StatusSeeOther)
	}
}

func watchSep(u string) string {
	if strings.Contains(u, "?") {
		return "&"
	}
	return "?"
}

// ---- following: one issue, package or pull request

// watchToggle is the switch in the sidebar of a detail page.
type watchToggle struct {
	Project, Kind, Token, Back string
	ID                         int64
	On                         bool
	Next                       string
	StateText, ButtonText      string
	// Tip says in a few words what a subscription delivers (a tooltip, no explanation).
	Tip string
}

// watchTipKeys say in a few words what the subscription of an object delivers.
var watchTipKeys = map[string]string{store.WatchRequest: "repo.watch.tip.request", store.WatchPackage: "repo.watch.tip.package", store.WatchPull: "repo.watch.tip.pull"}

var watchObjectKinds = map[string]bool{store.WatchRequest: true, store.WatchPackage: true, store.WatchPull: true}

// objectInProject says whether the viewer reads the object and it belongs to the project.
func (a *app) watchableObject(pa *store.ProjectAccess, project, kind string, id int64) bool {
	switch kind {
	case store.WatchRequest:
		ref, err := a.store.RequestRef(store.RefRequest, id)
		return err == nil && ref.Project == project && a.requestReadable(pa, id)
	case store.WatchPackage:
		p, err := a.store.PackageRef(id)
		if err != nil || p != project {
			return false
		}
		list, err := pa.PackagesOfProject(project, "")
		return err == nil && slices.ContainsFunc(list, func(s requestdomain.PackageSummary) bool { return s.ID == id })
	case store.WatchPull:
		_, err := pa.PullRequestView(project, id)
		return err == nil
	}
	return false
}

// watchSide puts the switch "Subscription" into the sidebar (sideBar.watch): subscribed or
// not, with the button for the other state. A viewer without an account gets none.
func (a *app) watchSide(r *http.Request, l lang, s *sideBar, pa *store.ProjectAccess, project, kind string, id int64) {
	if s == nil || r == nil || project == "" || id <= 0 {
		return
	}
	principal := browserPrincipal(r)
	if !strings.HasPrefix(principal.ID, "person:") || !pa.ChronicleReadable(project) {
		return
	}
	on := a.store.ObjectWatched(principal.ID, project, kind, id)
	t := &watchToggle{Project: project, Kind: kind, ID: id, On: on, Token: csrfOf(r), Back: r.URL.Path, Next: "1",
		StateText: l.msg("repo.watch.not"), ButtonText: l.msg("repo.watch.sub"), Tip: l.msg(watchTipKeys[kind])}
	if on {
		t.Next, t.StateText, t.ButtonText = "0", l.msg("repo.watch.on"), l.msg("repo.watch.unsub")
	}
	s.watch(l, []factItem{{Watch: t}})
}

// watchObject is POST /ui/watch/object: follow or unfollow one object.
func (a *app) watchObject(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pa := a.access(r)
	project, kind := strings.TrimSpace(r.FormValue("project")), r.FormValue("kind")
	id, err := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if err != nil || id <= 0 || !watchObjectKinds[kind] || !a.projectVisible(r, pa, project) || !pa.ChronicleReadable(project) || !a.watchableObject(pa, project, kind, id) {
		http.NotFound(w, r)
		return
	}
	if err := a.store.SetObjectWatch(browserPrincipal(r).ID, project, kind, id, r.FormValue("on") == "1"); err != nil {
		http.Error(w, a.langFor(r).msg("adm.err.generic"), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, backOr(r.FormValue("back"), repoHref(project)), http.StatusSeeOther)
}

// ---- the inbox

// inboxWatch turns the chronicle entries that are for the viewer by what they follow into the
// quiet cards "Subscription" of the inbox.
func (a *app) inboxWatch(r *http.Request, pa *store.ProjectAccess, l lang, project string, now time.Time) []forYouRow {
	list, err := pa.ChronicleInbox(inboxMentionDays, 60)
	if err != nil {
		return nil
	}
	var rows []forYouRow
	for _, e := range list {
		if project != "" && e.Project != project {
			continue
		}
		base := repoHref(e.Project)
		name := e.Project
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		at := parseTime(e.CreatedAt)
		row := forYouRow{Mark: "watch", Title: e.Headline, Lead: l.msg("inbox.watch.lead"), Rest: name + " · " + e.Branch,
			Action: l.msg("inbox.watch.open"), Href: base + "/chronicle?branch=" + url.QueryEscape(e.Branch) + "#e" + strconv.FormatInt(e.ID, 10),
			rank: rankWatch, at: at, chronicleID: e.ID}
		if !at.IsZero() {
			row.Age = longAge(l, now, at)
		}
		rows = append(rows, row)
	}
	return rows
}

// inboxChronicleSeen is POST /ui/inbox/chronicle-seen: one card is read.
func (a *app) inboxChronicleSeen(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id, err := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "entry is required", http.StatusBadRequest)
		return
	}
	if err := a.store.MarkChronicleSeen(browserPrincipal(r).ID, id); err != nil {
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/ui/inbox", http.StatusSeeOther)
}

func (a *app) registerChroniclePages(mux *http.ServeMux) {
	a.handle(mux, "POST /ui/watch", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.watchSet)))))
	a.handle(mux, "POST /ui/watch/object", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.watchObject)))))
	a.handle(mux, "POST /ui/inbox/chronicle-seen", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.inboxChronicleSeen)))))
	a.handle(mux, "POST /ui/chronicle/{id}/edit", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.chronicleEdit)))))
	a.handle(mux, "POST /ui/chronicle/{id}/confirm", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.chronicleConfirm)))))
	a.handle(mux, "POST /ui/chronicle/{id}/withdraw", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.chronicleWithdraw)))))
}
