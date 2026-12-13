package web

import (
	"context"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The repository pages live at /ui/{org}/{repo}[/{tab}[/{id}]]: org and repo are
// the owner and name of the project's normalized remote without "github.com/".
// A project on another host puts the host first (/ui/gitlab.com/{org}/{repo}).
// Every fixed route (/ui/requests, /ui/orgs, …) wins over these wildcards, so an
// owner named like a fixed route is reached through the host form instead
// (repoHref). Etappe A renders the existing pages with the project set; the
// repository head above them is the same for every tab.

const (
	repoHost = "github.com"
)

type repoCtxKey struct{}

// repoView is the head of a repository page: breadcrumb and tab row.
type repoView struct {
	Org, Name, Initials string
	OrgHref, Href       string
	// External is the page of the project on its host, for github.com only.
	External string
	Project  string
	Tabs     []repoTab
	// Side is the sidebar of the open area (REQ-841): the pages of the tab that are not tabs themselves. Empty
	// when the area has only one page.
	Side []sideItem
	// Waiting are the people the open tasks of the repository wait for; the band
	// shows them as one stack that leads to the task list.
	Waiting []string
	// Watch is the menu "Watch" at the right end of the band (REQ-836); nil without an account.
	Watch *watchMenu
}

type repoTab struct {
	Key, Label, Href string
	// Count is shown beside the label, "" shows nothing.
	Count   string
	Current bool
	// Attention marks a tab with something in its sidebar that waits for the viewer (an unread mention, a task that
	// waits for someone). It shows as a dot, never as a number.
	Attention template.HTML
}

// MentionKey is the catalog key of the tooltip of the mention count.
func (s sideItem) MentionKey() string {
	if s.Mentions == 1 {
		return "ui.band.mentions_one"
	}
	return "ui.band.mentions"
}

// sideItem is one page of the sidebar of a tab.
type sideItem struct {
	Key, Label, Href, Icon string
	// Count is the number of open things, "" shows nothing. A total never stands here (it stands in the list head).
	Count   string
	Current bool
	// Mentions is the number of unread mentions for the viewer behind the entry.
	Mentions int
	Waiting  []string
}

// repoTabIcons names the icon of each tab of the band.
var repoTabIcons = map[string]string{"code": "code", "issues": "issue", "pulls": "pr", "knowledge": "book", "docs": "file", "runbooks": "play", "workflows": "sprout", "rooms": "chat", "sessions": "term", "commits": "commit", "tasks": "tasks", "packages": "list", "insights": "chart", "chronicle": "book", "settings": "gear", "ideas": "idea", "pains": "pain", "branches": "branch", "features": "star", "review": "check", "context": "bot"}

// Band is the tab band under the header: one row of at most seven tabs in a fixed order.
func (v *repoView) Band() *bandView {
	b := &bandView{Label: "repo.tabs", Waiting: v.Waiting, Watch: v.Watch}
	for _, t := range v.Tabs {
		b.Tabs = append(b.Tabs, bandTab{Key: t.Key, Label: t.Label, Href: t.Href, Icon: repoTabIcons[t.Key], Count: t.Count, Dot: t.Attention, Current: t.Current})
	}
	return b
}

func repoFrom(r *http.Request) *repoView {
	v, _ := r.Context().Value(repoCtxKey{}).(*repoView)
	return v
}

var (
	reservedOnce sync.Once
	reservedSegs map[string]bool
)

// reservedSegment: the first path segment of a fixed route under /ui/. A
// repository owner with such a name cannot be reached at /ui/{owner}/{repo}.
func reservedSegment(seg string) bool {
	reservedOnce.Do(func() {
		reservedSegs = map[string]bool{}
		for pattern := range webRoutes {
			_, path, _ := strings.Cut(pattern, " ")
			rest, ok := strings.CutPrefix(path, "/ui/")
			if !ok {
				continue
			}
			first, _, _ := strings.Cut(rest, "/")
			if first != "" && !strings.HasPrefix(first, "{") {
				reservedSegs[first] = true
			}
		}
	})
	return reservedSegs[seg]
}

// repoHref is the address of a project's code page. The host is left out for
// github.com unless the owner collides with a fixed route.
func repoHref(remote string) string {
	remote = scope.NormalizeRemote(remote)
	if scope.IsNamedProject(remote) {
		// A project without a host ("acme/infra", made in the browser or by a
		// remote without a host) has no github.com/acme/infra in front of it. It gets
		// its own marker so that it never competes with a repository of the same
		// owner and name on GitHub.
		return "/ui/" + repoHostless + "/" + pathEscapeAll(remote)
	}
	rest, ok := strings.CutPrefix(remote, repoHost+"/")
	if !ok || reservedSegment(strings.SplitN(rest, "/", 2)[0]) {
		return "/ui/" + pathEscapeAll(remote)
	}
	return "/ui/" + pathEscapeAll(rest)
}

// repoAddressable says whether the repository pages answer for this project:
// its address has to lead back to the same remote. A remote without a host
// (nurrobin/infra) or with a different depth (ai//opt/assistant) does not.
func repoAddressable(remote string) bool {
	rest, ok := strings.CutPrefix(repoHref(remote), "/ui/")
	if !ok {
		return false
	}
	segs := strings.Split(rest, "/")
	for i, s := range segs {
		u, err := url.PathUnescape(s)
		if err != nil || u == "" {
			return false
		}
		segs[i] = u
	}
	back, tail, ok := parseRepoPath(segs)
	return ok && len(tail) == 0 && back == scope.NormalizeRemote(remote)
}

func pathEscapeAll(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// parseRepoPath reads the segments after /ui/: the project's remote and what
// follows it. ok is false when there are too few segments.
func parseRepoPath(segs []string) (remote string, rest []string, ok bool) {
	if len(segs) >= 3 && segs[0] == repoHostless {
		return scope.NormalizeRemote(segs[1] + "/" + segs[2]), segs[3:], true
	}
	if len(segs) >= 3 && strings.Contains(segs[0], ".") {
		return scope.NormalizeRemote(strings.Join(segs[:3], "/")), segs[3:], true
	}
	if len(segs) >= 2 {
		return scope.NormalizeRemote(repoHost + "/" + segs[0] + "/" + segs[1]), segs[2:], true
	}
	return "", nil, false
}

// repoHostless marks the address of a project that has no host: /ui/-/{org}/{name}.
// No owner and no organization can be called "-", so the marker is free.
const repoHostless = "-"

// hostlessFallback is the project "{a}/{b}" without a host for the short address
// /ui/{a}/{b}, which reads as github.com/{a}/{b} first. It lets a link typed by
// hand, or an old one, reach a project of an organization; "" when the two
// segments cannot name one.
func hostlessFallback(segs []string) string {
	if len(segs) < 2 || strings.Contains(segs[0], ".") || segs[0] == repoHostless {
		return ""
	}
	id := scope.NormalizeRemote(segs[0] + "/" + segs[1])
	if scope.IsNamedProject(id) {
		return id
	}
	return ""
}

func (a *app) registerRepoPages(mux *http.ServeMux) {
	a.handle(mux, "GET /ui/{a}", a.requirePerson(http.HandlerFunc(a.orgRoute)))
	for _, pattern := range []string{"GET /ui/{a}/{b}", "GET /ui/{a}/{b}/{c}", "GET /ui/{a}/{b}/{c}/{d}"} {
		a.handle(mux, pattern, a.requirePerson(http.HandlerFunc(a.repoRoute)))
	}
	// Folders and files below a branch: any depth (…/tree/{branch}/{path…}).
	a.handle(mux, "GET /ui/{a}/{b}/{c}/{d}/{rest...}", a.requirePerson(http.HandlerFunc(a.repoRoute)))
}

// orgRoute is /ui/{org}. The organization page itself belongs to the sharing
// work (REQ-596); until it moves here the address leads to the team page. An
// organization the viewer is not in is as unknown as one that does not exist.
func (a *app) orgRoute(w http.ResponseWriter, r *http.Request) {
	slug := strings.ToLower(r.PathValue("a"))
	if orgs, err := a.store.ListOrgs(browserPrincipal(r).ID); err == nil {
		for _, o := range orgs {
			if strings.ToLower(o.Slug) != slug {
				continue
			}
			if o.Guest {
				// A guest sees its project, not the organization (14 A, #4376).
				http.NotFound(w, r)
				return
			}
			a.orgPage(w, r, o, orgDefaultTab(o))
			return
		}
	}
	if a.redirectMovedOrg(w, r, slug, "") {
		return
	}
	// The owner segment of a project the viewer can see counts as the
	// organization too: that is what the breadcrumb of a repository links to.
	pa := a.access(r)
	opts, _ := a.projectOptions(r, pa)
	for _, o := range opts {
		if rest, ok := strings.CutPrefix(o.Remote, repoHost+"/"); ok && strings.SplitN(rest, "/", 2)[0] == slug {
			http.Redirect(w, r, "/ui/orgs", http.StatusFound)
			return
		}
	}
	http.NotFound(w, r)
}

// repoRoute answers every address below /ui/{org}/{repo}. A project the viewer
// has no role in answers 404, exactly as one that does not exist.
func (a *app) repoRoute(w http.ResponseWriter, r *http.Request) {
	if a.machineInOrg(w, r) || a.orgTab(w, r) {
		return
	}
	var segs []string
	for _, k := range []string{"a", "b", "c", "d"} {
		if v := r.PathValue(k); v != "" {
			segs = append(segs, v)
		}
	}
	// Below tree/ and blob/ the path has any depth: the wildcard of the longest
	// address carries the rest.
	if deep := r.PathValue("rest"); deep != "" {
		segs = append(segs, strings.Split(deep, "/")...)
	}
	remote, rest, ok := parseRepoPath(segs)
	isCode := ok && len(rest) > 0 && (rest[0] == "tree" || rest[0] == "blob")
	// The page of a run: /ui/{org}/{repo}/workflows/runs/{n}.
	isRun := ok && len(rest) == 3 && rest[0] == "workflows" && rest[1] == "runs"
	if !ok || (len(rest) > 2 && !isCode && !isRun) {
		http.NotFound(w, r)
		return
	}
	pa := a.access(r)
	opts, _ := a.projectOptions(r, pa)
	visible := func(id string) bool {
		return slices.ContainsFunc(opts, func(o projectOption) bool { return o.Remote == id })
	}
	if !visible(remote) {
		// The short address of a project without a host: /ui/{org}/{name}.
		if id := hostlessFallback(segs); id != "" && visible(id) {
			remote = id
		} else {
			// A project the viewer has no role in answers 404 like an unknown one; the
			// page writer turns that into 403 for a member of its own organization.
			http.NotFound(w, r)
			return
		}
	}
	tab := "code"
	if len(rest) > 0 {
		tab = rest[0]
	}
	var cp *codePath
	if isCode {
		if cp, ok = a.resolveCodePath(w, r, pa, remote, rest[0], rest[1:]); !ok {
			return
		}
		tab = "code"
	}
	switch {
	case isRun:
		a.workflowRunPage(w, r, remote, rest[2])
		return
	case tab == "ablaeufe" || tab == "abläufe":
		// The runbooks were called "Abläufe" before REQ-695; their German
		// address leads to the runbooks.
		target := repoHref(remote) + "/runbooks"
		if len(rest) == 2 {
			target += "/" + url.PathEscape(rest[1])
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	case tab == "chronicle.atom" && len(rest) == 1:
		a.chronicleFeed(w, r, remote)
		return
	case len(rest) == 2 && tab != "code":
		a.repoDetail(w, r, remote, tab, rest[1])
		return
	case tab == "pains" || tab == "ideas":
		// Pains and ideas are segments of the issue list since decision #4315. The old address leads there
		// and takes its own query along (q, label, state, ...).
		http.Redirect(w, r, segmentHref(repoHref(remote), strings.TrimSuffix(tab, "s"), r.URL.Query()), http.StatusFound)
		return
	case tab == "rooms":
		if a.viewerOf(r, pa).kind == viewerGuest {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/ui/coord?room="+url.QueryEscape(store.RoomKeyForProject(remote)), http.StatusFound)
		return
	}
	var h http.HandlerFunc
	switch tab {
	case "code":
		h = a.repoCode
	case "issues":
		h = a.issuesPage
	case "pulls":
		h = a.pullsPage
	case "commits":
		h = a.commitsPage
	case "branches":
		// The list of branches is a page of the Code tab: the tab stays open.
		h = a.branchesPage
	case "runbooks":
		h = a.runbooksPage
	case "workflows":
		h = a.workflowsPage
	case "tasks":
		h = a.repoTasksPage
	case "packages":
		h = a.repoPackagesPage
	case "insights":
		h = a.insightsPage
	case "chronicle":
		h = a.chroniclePage
	case "features":
		h = a.featuresPage
	case "knowledge":
		h = a.knowledgePage
	case "docs":
		h = a.docsPage
	case "review", "context":
		// Pages of the knowledge tab: the tab stays open in the band.
		h = a.reviewPage
		if tab == "context" {
			h = a.contextPage
		}
	case "sessions":
		h = a.sessionsPage
	case "settings":
		h = a.repoSettings
	default:
		http.NotFound(w, r)
		return
	}
	// The existing page reads its project from ?project=; the repository in the
	// address is the one project, whatever the query says. This has to happen
	// before the first look at the shell: its project choice is read once.
	q := r.URL.Query()
	q.Set("project", remote)
	r2 := r.Clone(r.Context())
	r2.URL.RawQuery = q.Encode()
	view := a.repoViewFor(r2, pa, a.shellBaseFor(r2).who.kind, remote, tab)
	ctx := context.WithValue(r2.Context(), repoCtxKey{}, view)
	if cp != nil {
		ctx = context.WithValue(ctx, codePathKey{}, cp)
	}
	h(w, r2.WithContext(ctx))
}

// repoDetail leads /ui/{org}/{repo}/{tab}/{id} to the page of that object. The
// pages behind check access themselves.
func (a *app) repoDetail(w http.ResponseWriter, r *http.Request, remote, tab, id string) {
	var target string
	switch tab {
	case "issues":
		if id == "new" {
			a.issueNew(w, r, remote)
			return
		}
		a.issueDetail(w, r, remote, id)
		return
	case "workflows":
		if id == workflowNew {
			a.workflowNewPage(w, r, remote)
			return
		}
		a.workflowDefPage(w, r, remote, id)
		return
	case "runbooks":
		if id == runbookNew {
			a.runbookNewPage(w, r, remote)
			return
		}
		a.runbookPage(w, r, remote, id)
		return
	case "tasks":
		a.taskDetail(w, r, remote, id)
		return
	case "packages":
		a.packageDetail(w, r, remote, id)
		return
	case "features":
		a.featureDetail(w, r, remote, id)
		return
	case "pulls":
		a.pullDetail(w, r, remote, id)
		return
	case "commits":
		a.commitDetail(w, r, remote, id)
		return
	case "pains":
		a.painInRepo(w, r, remote, id)
		return
	case "ideas":
		a.ideaInRepo(w, r, remote, id)
		return
	case "decisions":
		a.decisionInRepo(w, r, remote, id)
		return
	case "knowledge":
		a.knowledgeInRepo(w, r, remote, id)
		return
	case "docs":
		a.docPage(w, r, remote, id)
		return
	case "sessions":
		a.sessionInRepo(w, r, remote, id)
		return
	case "rooms":
		target = "/ui/coord/thread/"
	default:
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, target+url.PathEscape(id), http.StatusFound)
}

// holdingOrg is the team organization the viewer sees the project in: the one that holds it, when they are a
// member of it (a guest of an organization, and a project of a personal namespace, give none). r may be nil.
func (a *app) holdingOrg(r *http.Request, remote string) (store.Org, bool) {
	if r == nil {
		return store.Org{}, false
	}
	list, err := a.store.ListProjects(browserPrincipal(r).ID, 0)
	if err != nil {
		return store.Org{}, false
	}
	for _, p := range list {
		if p.Remote != remote || p.OrgKind != "org" {
			continue
		}
		for _, o := range a.orgsOf(r) {
			if o.ID == p.OrgID && o.Name != "" && o.Slug != "" {
				return o, true
			}
		}
	}
	return store.Org{}, false
}

// repoViewFor builds the head for one project: the breadcrumb and the tabs with
// their counts. A guest has no rooms; the counts are the ones the viewer's own
// lists show.
func (a *app) repoViewFor(r *http.Request, pa *store.ProjectAccess, kind viewerKind, remote, current string) *repoView {
	owner, name := remote, remote
	if i := strings.LastIndex(remote, "/"); i >= 0 {
		name = remote[i+1:]
		owner = remote[:i]
	}
	external := ""
	if rest, ok := strings.CutPrefix(owner, repoHost+"/"); ok {
		owner = rest
		external = "https://" + remote
	}
	base := repoHref(remote)
	v := &repoView{Org: owner, Name: name, Initials: initialsOf(owner), Href: base, OrgHref: "/ui/" + pathEscapeAll(owner), External: external, Project: remote}
	// The head names the organization the project belongs to, as the viewer knows it, and not the owner the remote
	// happens to have on its host ("nurrobin / deploy-hook" in the organization "Werkstatt Keller").
	if org, ok := a.holdingOrg(r, remote); ok {
		v.Org, v.Initials, v.OrgHref = org.Name, initialsOf(org.Name), "/ui/"+pathEscapeAll(org.Slug)
	}
	v.Watch = a.watchMenuFor(r, pa, remote)
	return a.fillRepoTabs(r, v, pa, kind, remote, current)
}

// repoAreas groups the pages of a repository under the seven tabs of its band (REQ-841). The first page of an
// area is the page its tab opens; the others stand in the sidebar of that tab. A page that is not listed is a tab
// of its own (pulls, workflows, insights, settings).
var repoAreas = []struct {
	Tab   string
	Pages []string
}{
	{"code", []string{"code", "commits", "branches"}},
	{"issues", []string{"issues", "ideas", "pains", "packages", "tasks"}},
	{"knowledge", []string{"knowledge", "review", "context", "docs", "features", "runbooks", "sessions", "rooms"}},
	{"insights", []string{"insights", "chronicle"}},
}

// repoPageLabels are the catalog keys of the names of the pages of a repository.
var repoPageLabels = map[string]string{
	"code": "repo.tab.code", "issues": "repo.tab.issues", "pulls": "repo.tab.pulls", "knowledge": "repo.tab.knowledge",
	"workflows": "repo.tab.workflows", "insights": "repo.tab.insights", "chronicle": "repo.tab.chronicle", "settings": "repo.tab.settings",
	"commits": "repo.tab.commits", "branches": "repo.tab.branches", "ideas": "repo.tab.ideas", "pains": "repo.tab.pains",
	"packages": "repo.tab.packages", "tasks": "repo.tab.tasks", "review": "repo.tab.review", "context": "repo.tab.context",
	"docs": "repo.tab.docs", "features": "repo.tab.features", "runbooks": "repo.tab.runbooks", "sessions": "repo.tab.sessions", "rooms": "repo.tab.rooms",
}

// tabHolding is the tab that holds a page.
func tabHolding(page string) string {
	for _, ar := range repoAreas {
		if slices.Contains(ar.Pages, page) {
			return ar.Tab
		}
	}
	return page
}

// repoPageHref is the address of a page of the repository with the given base address. Ideas and pains are
// segments of the issue list; the address /ideas and /pains still works but redirects there.
func repoPageHref(base, page string) string {
	switch page {
	case "code":
		return base
	case "ideas":
		return base + "/issues?q=" + url.QueryEscape("is:idea is:open")
	case "pains":
		return base + "/issues?q=" + url.QueryEscape("is:pain is:open")
	}
	return base + "/" + page
}

// segmentHref is the address of the issue list for the segment "idea" or "pain" with the query of an old address:
// its search text stays, label and state become qualifiers, anything else is kept. Without a state the list shows
// the open entries.
func segmentHref(base, seg string, in url.Values) string {
	q := url.Values{}
	for k, vs := range in {
		if k != "project" && k != "state" && k != "label" && k != "q" {
			q[k] = vs
		}
	}
	line := strings.TrimSpace(in.Get("q"))
	for _, extra := range []string{"label:" + in.Get("label"), "is:" + in.Get("state")} {
		if _, val, _ := strings.Cut(extra, ":"); val != "" && !strings.Contains(" "+line+" ", " "+extra+" ") {
			line = strings.TrimSpace(line + " " + extra)
		}
	}
	if !strings.Contains(" "+line+" ", " is:"+seg+" ") {
		line = strings.TrimSpace("is:" + seg + " " + line)
	}
	if in.Get("state") == "" && !hasStateQualifier(line) {
		line += " is:open"
	}
	q.Set("q", line)
	return base + "/issues?" + q.Encode()
}

// hasStateQualifier says whether the search line names a state (is:open, is:closed, is:accepted, ...).
func hasStateQualifier(line string) bool {
	for _, tok := range strings.Fields(line) {
		if v, ok := strings.CutPrefix(strings.ToLower(tok), "is:"); ok && v != segIssue && v != segIdea && v != segPain {
			return true
		}
	}
	return false
}

// repoPage is the page the request stands on, finer than the tab: an idea or a pain stands in the issue area, but
// it is the entry Ideas or Pains that is open, not Issues.
func repoPage(r *http.Request, current string) string {
	if r == nil || current != "issues" {
		return current
	}
	if strings.Contains(r.URL.Path, "/ideas/") {
		return "ideas"
	}
	if strings.Contains(r.URL.Path, "/pains/") {
		return "pains"
	}
	if strings.HasSuffix(r.URL.Path, "/issues") {
		switch parseIssueQuery(r.URL.Query().Get("q")).Segment {
		case segIdea:
			return "ideas"
		case segPain:
			return "pains"
		}
	}
	return current
}

// fillRepoTabs sets the tabs and the sidebar of the open area. At most seven tabs stand in a fixed order, and a
// tab whose feature is not on for the viewer is missing, as on GitHub. Only the tabs of issues and pull requests
// carry a number, and that number counts what is open.
func (a *app) fillRepoTabs(r *http.Request, v *repoView, pa *store.ProjectAccess, kind viewerKind, remote, current string) *repoView {
	base := v.Href
	hrefOf := func(page string) string { return repoPageHref(base, page) }
	page := repoPage(r, current)
	open := tabHolding(page)
	tasks := a.repoOpenTasks(pa, remote)
	v.Waiting = waitersOf(tasks)
	tab := func(key, count string, dot template.HTML) {
		v.Tabs = append(v.Tabs, repoTab{Key: key, Label: repoPageLabels[key], Href: hrefOf(key), Count: count, Current: key == open, Attention: dot})
	}
	mentions := 0
	if r != nil && kind != viewerGuest && open == "knowledge" {
		mentions = a.roomMentions(r, remote)
	}
	var l lang
	if r != nil {
		l = a.langFor(r)
	}
	var knowledgeDot template.HTML
	if mentions > 0 {
		key := "ui.band.mentions"
		if mentions == 1 {
			key = "ui.band.mentions_one"
		}
		tip := html.EscapeString(l.msg(key, mentions))
		knowledgeDot = template.HTML(`<span class="band-wait" role="img" title="` + tip + `" aria-label="` + tip + `"><span class="wdot"></span></span>`)
	}
	var issuesDot template.HTML
	if len(v.Waiting) > 0 {
		issuesDot = waitDot(l, v.Waiting)
	}
	tab("code", "", "")
	tab("issues", a.openIssues(pa, remote), issuesDot)
	tab("pulls", a.pullCount(pa, remote), "")
	tab("knowledge", "", knowledgeDot)
	if pa.CanSeeWorkflows(remote) {
		tab("workflows", "", "")
	}
	if pa == nil || pa.GateList(remote, store.ResRequest, true) == nil {
		tab("insights", "", "")
	}
	if pa != nil && pa.Check(remote, store.ResLabel, store.ActEdit, store.Object{}) == nil {
		tab("settings", "", "")
	}

	// The sidebar of the open area.
	var pages []string
	for _, ar := range repoAreas {
		if ar.Tab == open {
			pages = ar.Pages
		}
	}
	reviewer := r != nil && a.shellBaseFor(r).who.reviewer
	has := func(p string) bool {
		switch p {
		case "review", "context":
			return reviewer
		case "rooms":
			return kind != viewerGuest
		case "docs":
			return a.docCount(pa, remote) > 0 || page == "docs"
		}
		return true
	}
	var segs map[string]string
	if open == "issues" {
		segs = a.issueSegmentCounts(pa, remote)
	}
	for _, p := range pages {
		if !has(p) {
			continue
		}
		it := sideItem{Key: p, Label: repoPageLabels[p], Href: hrefOf(p), Icon: repoTabIcons[p], Current: p == page}
		switch p {
		case "issues":
			it.Count = zeroless(segs[segIssue])
		case "ideas":
			it.Count = zeroless(segs[segIdea])
		case "pains":
			it.Count = zeroless(segs[segPain])
		case "packages":
			it.Count = a.packageCount(pa, remote)
		case "tasks":
			it.Count, it.Waiting = scanCount(len(tasks), scanTasks), v.Waiting
		case "review":
			if n, ok := a.pendingCount(pa, remote); ok {
				it.Count = countText(n)
			}
		case "rooms":
			it.Mentions = mentions
		}
		v.Side = append(v.Side, it)
	}
	if len(v.Side) < 2 {
		v.Side = nil
	}
	return v
}

// packageCount is the number of open work packages the viewer can list.
func (a *app) packageCount(pa *store.ProjectAccess, remote string) string {
	if pa == nil {
		return ""
	}
	list, err := pa.PackagesOfProject(remote, requestdomain.PackageOpen)
	if err != nil {
		return ""
	}
	return countText(len(list))
}

// roomMentions is the number of unread mentions of the viewer in the room of the
// project: the number the inbox shows for that room, nothing else.
func (a *app) roomMentions(r *http.Request, remote string) int {
	summaries, err := a.browserCoord(r).RoomSummaries()
	if err != nil {
		return 0
	}
	n := 0
	for _, s := range summaries {
		if s.Room.Key == store.RoomKeyForProject(remote) {
			n += int(s.MentionUnread)
		}
	}
	return n
}

func initialsOf(s string) string {
	var out []rune
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, unicode.ToUpper(r))
		}
		if len(out) == 2 {
			break
		}
	}
	return string(out)
}

// countText is the number beside a tab or a sidebar entry: only what is open, in full, and nothing for zero.
func countText(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// How many rows each store call returns at most. A count made from a scan that came back full is not the real
// number, so it is left out: a number that is shown is exact, and "n+" does not exist.
const (
	scanTasks     = 500
	scanIdeas     = 500
	scanPains     = 200
	scanFeatures  = 500
	scanKnowledge = 400
)

// scanCount is countText for a count made from a scan of at most limit rows; "" when the scan came back full.
func scanCount(n, limit int) string {
	if n >= limit {
		return ""
	}
	return countText(n)
}

// headCount is the number in a list head: "0" for nothing, "" (no number) when the scan came back full.
func headCount(n, limit int) string {
	if n >= limit {
		return ""
	}
	return strconv.Itoa(n)
}

// openIssueCount counts the open issues the viewer can list, in full. It asks the list's own query: the store's counter reads the branch axis of a
// request differently and misses requests that have a branch.
func (a *app) openIssueCount(pa *store.ProjectAccess, remote string) int {
	n, err := pa.CountRequests(scope.Axes{Project: remote}, "open")
	if err != nil {
		return 0
	}
	return n
}

func (a *app) openIssues(pa *store.ProjectAccess, remote string) string {
	return countText(a.openIssueCount(pa, remote))
}

// zeroless drops the "0" of a head count: a sidebar entry shows only what is open.
func zeroless(s string) string {
	if s == "0" {
		return ""
	}
	return s
}

func (a *app) knowledgeCount(pa *store.ProjectAccess, remote string) string {
	pa.Filtered()
	// The tab counts what the entry list behind it shows (knowledgePage), proposals
	// waiting for review included: the same read and the same test.
	return a.knowledgeCountText(pa, remote)
}
