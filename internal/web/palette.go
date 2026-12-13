package web

import (
	"bytes"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/links"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The command palette (REQ-840): Ctrl+K and "/" open it, and what is typed asks
// /ui/palette for the rows. The server answers with groups of rows, in the order
// of the palette: the objects a number names (REQ-12, PKG-3, KN-7, #4), the pages
// (of the repository the page stands in, else the global ones), the repositories,
// the commands and, last, the search for the whole text. Without a text it is the
// pages, the repositories and the commands; the script puts what the person
// visited last above them, from the browser's own storage.
//
// Nothing here reads on its own: objects come through exactHits (the readers of the
// hover cards, so the rights are those of reading the object), repositories are the
// ones the viewer has a role in, and a page or command is offered only when the
// viewer may use it. What the viewer may not read is as unknown as what does not exist.

const (
	paletteObjectsMax = 4
	palettePagesMax   = 8
	palettePagesIdle  = 6
	paletteReposMax   = 6
	paletteReposIdle  = 5
)

// The palette asks on every key; one account may ask paletteRatePerSecond times a second,
// the rest is answered with 429 and an empty list (the script shows no rows).
const (
	paletteRatePerSecond = 10
	paletteRateMax       = 10000
)

type paletteLimiter struct {
	mu     sync.Mutex
	now    func() time.Time
	counts map[string]paletteCount
}

type paletteCount struct {
	second int64
	n      int
}

// allow counts a call of the account in the current second.
func (l *paletteLimiter) allow(account string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now
	if l.now != nil {
		now = l.now
	}
	sec := now().Unix()
	if l.counts == nil {
		l.counts = map[string]paletteCount{}
	}
	if len(l.counts) >= paletteRateMax {
		for k, c := range l.counts {
			if c.second != sec {
				delete(l.counts, k)
			}
		}
	}
	c := l.counts[account]
	if c.second != sec {
		c = paletteCount{second: sec}
	}
	c.n++
	l.counts[account] = c
	return c.n <= paletteRatePerSecond
}

// paletteRow is one line of the palette: where it leads, its icon, the number
// of an object (ID), the title and the quiet text behind it.
type paletteRow struct {
	Href, Title, Lead, Mark, ID string
}

type paletteGroup struct {
	Label string
	Rows  []paletteRow
}

type paletteView struct{ Groups []paletteGroup }

// palettePageDef is a page of a repository the palette offers by name.
type palettePageDef struct{ key, label, mark string }

var paletteRepoPages = []palettePageDef{
	// The tabs, in the order of the band, then the pages of the sidebars (see repoAreas).
	{"code", "repo.tab.code", "code"}, {"issues", "repo.tab.issues", "issue"}, {"pulls", "repo.tab.pulls", "pr"},
	{"knowledge", "repo.tab.knowledge", "book"}, {"workflows", "repo.tab.workflows", "sprout"}, {"insights", "repo.tab.insights", "chart"}, {"chronicle", "repo.tab.chronicle", "book"},
	{"settings", "repo.tab.settings", "gear"},
	{"commits", "repo.tab.commits", "commit"}, {"branches", "repo.tab.branches", "branch"},
	{"ideas", "repo.tab.ideas", "idea"}, {"pains", "repo.tab.pains", "pain"}, {"packages", "repo.tab.packages", "list"}, {"tasks", "repo.tab.tasks", "tasks"},
	{"review", "repo.tab.review", "check"}, {"context", "repo.tab.context", "bot"}, {"docs", "repo.tab.docs", "file"},
	{"features", "repo.tab.features", "star"}, {"runbooks", "repo.tab.runbooks", "play"}, {"sessions", "repo.tab.sessions", "term"}, {"rooms", "repo.tab.rooms", "chat"},
}

// paletteIDPrefix is how the number of an object of a kind of reference is written.
var paletteIDPrefix = map[string]string{
	"request": "REQ-", "idea": "IDEA-", "knowledge": "KN-", "task": "TASK-", "pain": "PAIN-", "decision": "DEC-", "pr": "#", "package": "PKG-",
}

// palettePackageRE reads PKG-7: the work package number, which links.ParseNumber does not know.
var palettePackageRE = regexp.MustCompile(`(?i)^pkg-(\d{1,15})$`)

// paletteMatch says whether every word of the line stands in the text, in any case.
func paletteMatch(words []string, text string) bool {
	text = strings.ToLower(text)
	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

// palette is GET /ui/palette?q=<line>&project=<remote>. project is the repository
// the page stands in; the viewer must have a role in it, else it counts as not given.
func (a *app) palette(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if !a.paletteRate.allow(browserPrincipal(r).ID) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	l := a.langFor(r)
	pa := a.access(r)
	base := a.shellBaseFor(r)
	guest := base.who.kind == viewerGuest

	line := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(line) > maxQueryRunes {
		line = string([]rune(line)[:maxQueryRunes])
	}
	// A leading ">" asks for the commands only.
	commandsOnly := strings.HasPrefix(line, ">")
	line = strings.TrimSpace(strings.TrimPrefix(line, ">"))
	words := strings.Fields(strings.ToLower(line))

	here := scopeRemote(r.URL.Query().Get("project"))
	if here != "" && !(repoAddressable(here) && slices.ContainsFunc(base.projects, func(o projectOption) bool { return o.Remote == here })) {
		here = ""
	}

	var groups []paletteGroup
	add := func(label string, rows []paletteRow) {
		if len(rows) > 0 {
			groups = append(groups, paletteGroup{Label: label, Rows: rows})
		}
	}
	if !commandsOnly {
		if line != "" {
			add(l.msg("shell.pal_objects"), a.paletteObjects(l, pa, line, guest))
		}
		add(l.msg("shell.pal_pages"), a.palettePages(r, l, pa, base, here, words))
		add(l.msg("shell.pal_repos"), a.paletteRepos(base, words))
	}
	add(l.msg("shell.pal_commands"), a.paletteCommands(r, l, pa, base, here, words))
	if !commandsOnly && utf8.RuneCountInString(line) >= minSearchRunes {
		groups = append(groups, paletteGroup{Rows: []paletteRow{{Href: "/ui/search?q=" + url.QueryEscape(line), Mark: "search", Title: l.msg("search.suggest_for", line)}}})
	}
	if len(groups) == 0 {
		return
	}
	var b bytes.Buffer
	if err := l.page().ExecuteTemplate(&b, "palettegroups", paletteView{Groups: groups}); err != nil {
		a.log().Error("palette", "error", err.Error())
		return
	}
	_, _ = w.Write(b.Bytes())
}

// scopeRemote is the remote a client names, normalized; "" for nothing.
func scopeRemote(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 300 {
		return ""
	}
	return scope.NormalizeRemote(s)
}

// paletteObjects are the objects the line names by their number.
func (a *app) paletteObjects(l lang, pa *store.ProjectAccess, line string, guest bool) []paletteRow {
	var out []paletteRow
	if m := palettePackageRE.FindStringSubmatch(line); m != nil {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil && n > 0 {
			if row, ok := a.palettePackage(l, pa, n); ok {
				out = append(out, row)
			}
		}
		return out
	}
	term, ok := links.ParseNumber(line)
	if !ok {
		return nil
	}
	kinds := []string{"requests", "ideas", "knowledge", "docs"}
	if !guest {
		kinds = append(kinds, "tasks", "pains")
	}
	for _, h := range a.exactHits(l, pa, term, "", kinds, overviewNow().UTC()) {
		if len(out) == paletteObjectsMax {
			break
		}
		out = append(out, paletteRow{Href: h.Href, Title: h.Title, Lead: h.Lead, Mark: h.Mark, ID: paletteIDPrefix[h.RefKind] + strconv.FormatInt(h.RefN, 10)})
	}
	return out
}

// palettePackage reads the work package n as the page of the package does: the
// project's request rights decide, and a package the viewer may not read is none.
func (a *app) palettePackage(l lang, pa *store.ProjectAccess, n int64) (paletteRow, bool) {
	project, err := a.store.PackageRef(n)
	if err != nil || !repoAddressable(project) || pa.Check(project, store.ResRequest, store.ActRead, store.Object{}) != nil {
		return paletteRow{}, false
	}
	d, err := a.store.PackageByID(n)
	if err != nil {
		return paletteRow{}, false
	}
	full := pa.PackageView(d, false)
	return paletteRow{Href: repoHref(project) + "/packages/" + strconv.FormatInt(n, 10), Title: packageName(l, full.Package), Lead: repoFullName(project), Mark: "list", ID: "PKG-" + strconv.FormatInt(n, 10)}, true
}

// palettePages are the pages of the repository the page stands in and the global
// pages. With no text it is a short list of the first; with text, what matches.
// A single word is looked for in the name of the page only; with more words the
// repository is part of what is looked at ("issues ghost").
func (a *app) palettePages(r *http.Request, l lang, pa *store.ProjectAccess, base shellBase, here string, words []string) []paletteRow {
	guest := base.who.kind == viewerGuest
	allLead := ""
	if here != "" {
		allLead = l.msg("shell.pal_all")
	}
	var rows []paletteRow
	// match is the repository the row belongs to (looked at with several words); lead is what is shown behind the title.
	offer := func(title, match, lead, href, mark string) {
		text := title
		if len(words) > 1 {
			text += " " + match
		}
		if paletteMatch(words, text) {
			rows = append(rows, paletteRow{Href: href, Title: title, Lead: lead, Mark: mark})
		}
	}
	if here != "" {
		repo, lead := repoHref(here), repoFullName(here)
		for _, p := range paletteRepoPages {
			switch p.key {
			case "workflows":
				if !pa.CanSeeWorkflows(here) {
					continue
				}
			case "rooms":
				if guest {
					continue
				}
			case "review", "context":
				if !base.who.reviewer {
					continue
				}
			case "insights", "chronicle":
				if pa.GateList(here, store.ResRequest, true) != nil {
					continue
				}
			case "docs":
				if a.docCount(pa, here) == 0 {
					continue
				}
			case "settings":
				if pa.Check(here, store.ResLabel, store.ActEdit, store.Object{}) != nil {
					continue
				}
			}
			offer(l.msg(p.label), lead, "", repoPageHref(repo, p.key), p.mark)
		}
	}
	offer(l.msg("nav.home"), "", "", "/ui/", "ghost")
	offer(l.msg("nav.inbox"), "", "", "/ui/inbox", "inbox")
	offer(l.msg("nav.requests"), "", allLead, "/ui/requests", "issue")
	if !guest {
		offer(l.msg("nav.agents"), "", "", "/ui/agents", "bot")
		offer(l.msg("nav.rooms"), "", "", "/ui/coord", "chat")
	} else {
		offer(l.msg("nav.sessions"), "", "", "/ui/sessions", "term")
	}
	offer(l.msg("nav.knowledge"), "", "", "/ui/knowledge", "book")
	if own := a.personHref(r); own != "" {
		offer(l.msg("shell.profile"), "", "", own, "people")
		offer(l.msg("shell.your_repos"), "", "", own+"/repositories", "repo")
	}
	offer(l.msg("shell.account_settings"), "", "", profileSettingsHref, "gear")
	if !guest {
		team := "/ui/orgs"
		if work := a.pickOrg(r, a.orgsOf(r)); work.ID != 0 {
			team = orgSettingsHref(work, "")
		}
		offer(l.msg("nav.team_settings"), "", "", team, "gear")
		offer(l.msg("nav.tab_devices"), "", "", "/ui/account/tokens", "term")
	}
	limit := palettePagesMax
	if len(words) == 0 {
		limit = palettePagesIdle
	}
	if len(rows) > limit {
		rows = rows[:limit]
	}
	return rows
}

// paletteRepos are the repositories the viewer has a role in, the most recently
// active first. With text, those whose name has every word.
func (a *app) paletteRepos(base shellBase, words []string) []paletteRow {
	var remotes []string
	for _, p := range base.projects {
		if repoAddressable(p.Remote) {
			remotes = append(remotes, p.Remote)
		}
	}
	activity, _ := a.store.ProjectActivity(remotes)
	slices.SortStableFunc(remotes, func(x, y string) int {
		if c := strings.Compare(activity[y], activity[x]); c != 0 {
			return c
		}
		return strings.Compare(x, y)
	})
	limit := paletteReposMax
	if len(words) == 0 {
		limit = paletteReposIdle
	}
	var rows []paletteRow
	for _, remote := range remotes {
		if len(rows) == limit {
			break
		}
		name := repoFullName(remote)
		if paletteMatch(words, name) {
			rows = append(rows, paletteRow{Href: repoHref(remote), Title: name, Mark: "repo"})
		}
	}
	return rows
}

// paletteCommands are the things the viewer can make. A new issue, idea or pain is
// made in the repository of the page; outside one the command leads to the page that
// asks which repository (newPickHref), never to one nobody chose.
func (a *app) paletteCommands(r *http.Request, l lang, pa *store.ProjectAccess, base shellBase, here string, words []string) []paletteRow {
	if base.who.kind == viewerGuest {
		return nil
	}
	var rows []paletteRow
	offer := func(title, lead, href, mark string) {
		if paletteMatch(words, title) {
			rows = append(rows, paletteRow{Href: href, Title: title, Lead: lead, Mark: mark})
		}
	}
	kinds := []struct{ kind, key, mark string }{
		{newKindIssue, "newissue.title_issue", "issue"}, {newKindIdea, "newissue.title_idea", "idea"}, {newKindPain, "newissue.title_pain", "pain"},
	}
	for _, k := range kinds {
		if here != "" {
			if pa.Allow(here, newKindResource(k.kind), store.ActCreate, store.Object{Own: true}) {
				offer(l.msg(k.key), repoFullName(here), newFormHref(repoHref(here), k.kind), k.mark)
			}
		} else if len(base.projects) > 0 {
			offer(l.msg(k.key), "", newPickHref(k.kind), k.mark)
		}
	}
	if work := a.pickOrg(r, a.orgsOf(r)); work.ID != 0 {
		offer(l.msg("org.new_repo"), "", orgSettingsHref(work, "#projects"), "repo")
	}
	if browserPrincipal(r).May(store.RightOrgCreate) {
		offer(l.msg("adm.org.new"), "", newOrgHref, "people")
	}
	return rows
}

// newKindTitle is the catalog key of the name of a new object of the kind.
var newKindTitle = map[string]string{newKindIssue: "newissue.title_issue", newKindIdea: "newissue.title_idea", newKindPain: "newissue.title_pain"}

// newKindResource is the kind of right a new object of the kind needs.
func newKindResource(kind string) store.Resource {
	switch kind {
	case newKindIdea:
		return store.ResIdea
	case newKindPain:
		return store.ResPain
	}
	return store.ResRequest
}

// newPickView is the page that asks for the repository of a new issue, idea or pain.
type newPickView struct {
	Title string
	Repos []paletteRow
}

// newPickPage is GET /ui/new?kind=issue|idea|pain: the repositories the viewer may
// make the thing in. With exactly one there is nothing to ask and the form opens.
// "+ New" outside a repository leads here instead of to a repository nobody chose.
func (a *app) newPickPage(w http.ResponseWriter, r *http.Request) {
	l := a.langFor(r)
	w.Header().Set("Cache-Control", "no-store")
	base := a.shellBaseFor(r)
	if base.who.kind == viewerGuest {
		http.NotFound(w, r)
		return
	}
	kind := newKind(r)
	pa := a.access(r)
	var remotes []string
	for _, p := range base.projects {
		if repoAddressable(p.Remote) && pa.Allow(p.Remote, newKindResource(kind), store.ActCreate, store.Object{Own: true}) {
			remotes = append(remotes, p.Remote)
		}
	}
	// What the form was asked to start with (title, body, ...) goes on to the repository's form.
	extra := r.URL.Query()
	extra.Del("kind")
	form := func(remote string) string {
		u, err := url.Parse(newFormHref(repoHref(remote), kind))
		if err != nil {
			return repoHref(remote)
		}
		q := u.Query()
		for k, vs := range extra {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		// Scheme and host stay empty: the address is a path on this site,
		// and what the request brought only goes into the query.
		return (&url.URL{Path: u.Path, RawQuery: q.Encode()}).String()
	}
	if len(remotes) == 1 {
		http.Redirect(w, r, form(remotes[0]), http.StatusFound)
		return
	}
	activity, _ := a.store.ProjectActivity(remotes)
	slices.SortStableFunc(remotes, func(x, y string) int {
		if c := strings.Compare(activity[y], activity[x]); c != 0 {
			return c
		}
		return strings.Compare(x, y)
	})
	v := &newPickView{Title: l.msg(newKindTitle[kind])}
	for _, remote := range remotes {
		v.Repos = append(v.Repos, paletteRow{Href: form(remote), Title: repoFullName(remote), Mark: "repo"})
	}
	a.renderBrowser(w, r, "newpick", pageData{Title: v.Title, NewPickV: v})
}
