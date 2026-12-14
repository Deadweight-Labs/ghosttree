package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/humantask"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// paletteAnswer is what /ui/palette sends for a line typed on a page of the repository.
func paletteAnswer(t *testing.T, e shellEnv, c *http.Client, q, project string) string {
	t.Helper()
	u := "/ui/palette?q=" + url.QueryEscape(q)
	if project != "" {
		u += "&project=" + url.QueryEscape(project)
	}
	status, page := fetchPage(t, c, e.Base+u)
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d", u, status)
	}
	return page
}

var paletteHrefRE = regexp.MustCompile(`<a class="pal-a" href="([^"]*)"`)

func paletteHrefs(page string) []string {
	var out []string
	for _, m := range paletteHrefRE.FindAllStringSubmatch(page, -1) {
		out = append(out, strings.ReplaceAll(m[1], "&amp;", "&"))
	}
	return out
}

// REQ-840 AC-1: an object named by its number (REQ-n, PKG-n, KN-n, IDEA-n, PAIN-n, TASK-n, #n)
// is found through the readers of its page, so a repository the viewer has no role in is as
// unknown as a number that does not exist.
func TestPaletteResolvesIdentifiersWithTheRightsOfReading(t *testing.T) {
	e := ovEnv(t)
	seen := rqMake(t, e.St, rqSpec{Title: "Visible palette request"})
	secret := rqMake(t, e.St, rqSpec{Title: "SECRET palette request", Project: shellHiddenProject})
	pkgSeen, err := e.St.CreatePackage(requestdomain.PackageInput{Project: shellProject, Branch: "feat/seen", Name: "Visible palette package", Person: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	pkgSecret, err := e.St.CreatePackage(requestdomain.PackageInput{Project: shellHiddenProject, Branch: "feat/secret", Name: "SECRET palette package", Person: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	knSeen := knInsert(t, e.St, store.Knowledge{Type: "note", Title: "Visible palette lesson", Confidence: "trusted"})
	knSecret := knInsert(t, e.St, store.Knowledge{Type: "note", Title: "SECRET palette lesson", Confidence: "trusted", Scope: scope.Axes{Project: shellHiddenProject}})

	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	type probe struct {
		line, title, href string
	}
	visible := []probe{
		{"REQ-" + id(seen.Request.ID), "Visible palette request", "/ui/requests/" + id(seen.Request.ID)},
		{"req-" + id(seen.Request.ID), "Visible palette request", "/ui/requests/" + id(seen.Request.ID)},
		{"PKG-" + id(pkgSeen.ID), "Visible palette package", "/ui/x/shell/packages/" + id(pkgSeen.ID)},
		{"KN-" + id(knSeen), "Visible palette lesson", "/ui/x/shell/knowledge/" + id(knSeen)},
		{"#" + id(seen.Request.ID), "Visible palette request", "/ui/requests/" + id(seen.Request.ID)},
	}
	hidden := []probe{
		{"REQ-" + id(secret.Request.ID), "SECRET palette request", "/ui/requests/" + id(secret.Request.ID)},
		{"PKG-" + id(pkgSecret.ID), "SECRET palette package", "/ui/x/hidden/packages/" + id(pkgSecret.ID)},
		{"KN-" + id(knSecret), "SECRET palette lesson", "/ui/x/hidden/knowledge/" + id(knSecret)},
		{"#" + id(secret.Request.ID), "SECRET palette request", "/ui/requests/" + id(secret.Request.ID)},
	}
	for _, p := range visible {
		page := paletteAnswer(t, e, e.Member, p.line, "")
		if !strings.Contains(page, p.title) || !strings.Contains(strings.Join(paletteHrefs(page), " "), p.href) {
			t.Errorf("member: %q does not lead to %s:\n%s", p.line, p.href, page)
		}
	}
	for _, p := range hidden {
		// The owner has a role in both repositories and finds it.
		page := paletteAnswer(t, e, e.Owner, p.line, "")
		if !strings.Contains(page, p.title) || !strings.Contains(strings.Join(paletteHrefs(page), " "), p.href) {
			t.Errorf("owner: %q does not lead to %s:\n%s", p.line, p.href, page)
		}
		// The member has none: no title, no address, no group of objects, not even the number.
		page = paletteAnswer(t, e, e.Member, p.line, "")
		for _, leak := range []string{"SECRET", "/ui/x/hidden", `aria-label="Objects"`, `href="/ui/requests/` + id(secret.Request.ID) + `"`} {
			if strings.Contains(page, leak) {
				t.Errorf("member: %q leaks %q:\n%s", p.line, leak, page)
			}
		}
	}
	// The short address of a request leads to its page in the repository, and only for who reads it.
	short, err := e.Member.Get(e.Base + "/ui/requests/" + id(seen.Request.ID))
	if err != nil {
		t.Fatal(err)
	}
	short.Body.Close()
	if loc := short.Header.Get("Location"); short.StatusCode != http.StatusFound || loc != "/ui/x/shell/issues/"+id(seen.Request.ID) {
		t.Errorf("the short address of the visible request answers %d %q", short.StatusCode, loc)
	}
	// A number that names nothing is only a search.
	if page := paletteAnswer(t, e, e.Owner, "REQ-987654", ""); strings.Contains(page, `aria-label="Objects"`) {
		t.Errorf("an unknown number gives objects:\n%s", page)
	}
}

// REQ-840 AC-1: without a text the pages, repositories and commands; with one, what matches; the
// search for the whole text is the last row; a repository the viewer has no role in does not appear.
func TestPaletteOffersPagesReposAndCommandsAndSearchesLast(t *testing.T) {
	e := ovEnv(t)

	idle := paletteAnswer(t, e, e.Owner, "", shellProject)
	hrefs := paletteHrefs(idle)
	for _, want := range []string{"/ui/x/shell", "/ui/x/shell/issues", "/ui/x/shell/pulls", "/ui/x/shell/issues/new", "/ui/x/shell/issues/new?kind=idea", "/ui/x/shell/issues/new?kind=pain"} {
		if !contains(hrefs, want) {
			t.Errorf("idle palette lacks %s: %v", want, hrefs)
		}
	}
	for _, group := range []string{"Pages", "Repositories", "Commands"} {
		if !strings.Contains(idle, `aria-label="`+group+`"`) {
			t.Errorf("idle palette lacks the group %s", group)
		}
	}
	if contains(hrefs, "/ui/search?q=") || strings.Contains(idle, "/ui/search?q=") {
		t.Error("the palette offers a search without a text")
	}

	typed := paletteAnswer(t, e, e.Owner, "issues", shellProject)
	hrefs = paletteHrefs(typed)
	if len(hrefs) == 0 || hrefs[len(hrefs)-1] != "/ui/search?q=issues" {
		t.Errorf("the search is not the last row: %v", hrefs)
	}
	if !contains(hrefs, "/ui/x/shell/issues") {
		t.Errorf("issues does not lead to the issues of the repository: %v", hrefs)
	}
	if contains(hrefs, "/ui/x/shell/pulls") {
		t.Errorf("issues matches the pull requests: %v", hrefs)
	}

	// A repository is found by a part of its name; the one without a role is not offered.
	repos := paletteAnswer(t, e, e.Owner, "hidd", "")
	if !contains(paletteHrefs(repos), "/ui/x/hidden") {
		t.Errorf("the owner does not find the repository hidden: %v", paletteHrefs(repos))
	}
	for name, c := range map[string]*http.Client{"member": e.Member, "guest": e.Guest} {
		for _, q := range []string{"hidd", "", "x/"} {
			if page := paletteAnswer(t, e, c, q, shellHiddenProject); strings.Contains(page, "/ui/x/hidden") || strings.Contains(page, ">x/hidden<") {
				t.Errorf("%s: q=%q offers the repository without a role:\n%s", name, q, page)
			}
		}
	}

	// ">" asks for the commands only; nothing to type for them.
	cmds := paletteHrefs(paletteAnswer(t, e, e.Owner, ">", shellProject))
	for _, h := range cmds {
		if !strings.Contains(h, "issues/new") && !strings.Contains(h, "/ui/orgs") {
			t.Errorf("a command palette row leads to %s", h)
		}
	}

	// A guest makes nothing and has no rooms.
	guest := paletteAnswer(t, e, e.Guest, "", shellProject)
	if strings.Contains(guest, "issues/new") || strings.Contains(guest, `aria-label="Commands"`) {
		t.Errorf("a guest is offered commands:\n%s", guest)
	}
	if strings.Contains(guest, "/ui/coord") || strings.Contains(guest, "/rooms") {
		t.Errorf("a guest is offered rooms:\n%s", guest)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// REQ-840 AC-2: "New" makes the thing in the repository the page stands in; outside a repository it
// asks which one and never takes one by itself, least of all ".github".
func TestNewMenuCreatesInTheCurrentRepoAndAsksOutsideOne(t *testing.T) {
	e := ovEnv(t)
	if _, err := e.St.ClaimProject("person:1", "github.com/alpha/.github", "alpha"); err != nil {
		t.Fatal(err)
	}
	newEntry := func(page, kind string) string {
		_, after, ok := strings.Cut(page, `data-new="`+kind+`" href="`)
		if !ok {
			t.Fatalf("no %s entry in the + menu", kind)
		}
		href, _, _ := strings.Cut(after, `"`)
		return strings.ReplaceAll(href, "&amp;", "&")
	}

	// In a repository: its own form, whichever repository sorts first.
	_, in := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/issues")
	for kind, want := range map[string]string{"issue": "/ui/x/shell/issues/new", "idea": "/ui/x/shell/issues/new?kind=idea", "pain": "/ui/x/shell/issues/new?kind=pain"} {
		if got := newEntry(in, kind); got != want {
			t.Errorf("in the repository: %s -> %s, want %s", kind, got, want)
		}
	}
	// The same on a global page narrowed to the repository (the name behind the page name).
	_, scoped := fetchPage(t, e.Owner, e.Base+"/ui/knowledge?project="+url.QueryEscape(shellProject))
	if got := newEntry(scoped, "issue"); got != "/ui/x/shell/issues/new" {
		t.Errorf("on a page narrowed to the repository: %s", got)
	}

	// Outside a repository: the page that asks.
	_, out := fetchPage(t, e.Owner, e.Base+"/ui/inbox?project=")
	for kind, want := range map[string]string{"issue": "/ui/new", "idea": "/ui/new?kind=idea", "pain": "/ui/new?kind=pain"} {
		if got := newEntry(out, kind); got != want {
			t.Errorf("outside a repository: %s -> %s, want %s", kind, got, want)
		}
		if strings.Contains(newEntry(out, kind), ".github") {
			t.Errorf("outside a repository %s leads to .github", kind)
		}
	}
	for kind, path := range map[string]string{"issue": "/ui/new", "idea": "/ui/new?kind=idea", "pain": "/ui/new?kind=pain"} {
		status, page := fetchPage(t, e.Owner, e.Base+path)
		if status != http.StatusOK {
			t.Fatalf("GET %s = %d", path, status)
		}
		for _, remote := range []string{"/ui/x/shell", "/ui/x/hidden", "/ui/alpha/.github"} {
			want := remote + "/issues/new"
			if kind != "issue" {
				want += "?kind=" + kind
			}
			if !strings.Contains(page, `href="`+want+`"`) {
				t.Errorf("%s does not offer %s:\n%s", path, want, page)
			}
		}
	}

	// The page that asks stands in no repository: no scope behind the page name, even with a remembered choice.
	fetchPage(t, e.Owner, e.Base+"/ui/knowledge?project="+url.QueryEscape(shellProject))
	if _, ask := fetchPage(t, e.Owner, e.Base+"/ui/new"); strings.Contains(ask, `class="scope"`) {
		t.Errorf("the page that asks names a repository in its header")
	}
	// A member with one repository has nothing to choose: the form opens. A guest makes nothing.
	noFollow := &http.Client{Jar: e.Member.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(e.Base + "/ui/new?kind=idea")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/ui/x/shell/issues/new?kind=idea" {
		t.Errorf("a member with one repository: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if status, _ := fetchPage(t, e.Guest, e.Base+"/ui/new"); status != http.StatusNotFound {
		t.Errorf("a guest on the page that asks: %d", status)
	}
	// The pick page never lists a repository the viewer has no role in.
	if _, page := fetchPage(t, e.Member, e.Base+"/ui/new"); strings.Contains(page, "/ui/x/hidden") {
		t.Errorf("the page that asks lists a repository without a role:\n%s", page)
	}
}

var headerNumberRE = regexp.MustCompile(`>\s*(\d+)\s*<`)

// REQ-840 AC-3: the account menu has two groups and no work number; a number stands at most once in
// the header.
func TestAccountMenuHasTwoGroupsAndEveryNumberStandsOnceInTheHeader(t *testing.T) {
	e := ovEnv(t)
	req := rqMake(t, e.St, rqSpec{Title: "Ship it"})
	for i := 0; i < 3; i++ {
		tpTask(t, e, shellProject, req.Request.ID, humantask.CreateInput{Title: "Task " + strconv.Itoa(i)})
	}
	for name, c := range map[string]*http.Client{"owner": e.Owner, "member": e.Member, "guest": e.Guest} {
		for _, path := range []string{"/ui/inbox", "/ui/x/shell/issues", "/ui/knowledge"} {
			_, page := fetchPage(t, c, e.Base+path)
			end := strings.Index(page, `</header>`)
			start := strings.Index(page, `class="pop r account-menu"`)
			if start < 0 || end < start {
				t.Fatalf("%s %s: no account menu in the header", name, path)
			}
			menu := page[start:end]
			if n := strings.Count(menu, "<hr>"); n != 1 {
				t.Errorf("%s %s: %d separators, want one between the two groups", name, path, n)
			}
			if headerNumberRE.MatchString(menu) {
				t.Errorf("%s %s: the account menu carries a number: %v", name, path, headerNumberRE.FindAllString(menu, -1))
			}
			// The bell may show a number; no other number stands beside it in the header, and no
			// number stands twice.
			seen := map[string]int{}
			for _, m := range headerNumberRE.FindAllStringSubmatch(page[:end], -1) {
				seen[m[1]]++
			}
			for n, times := range seen {
				if times > 1 {
					t.Errorf("%s %s: the number %s stands %d times in the header", name, path, n, times)
				}
			}
			// The first group is yours: profile (when there is a person page), repositories, agents.
			if name != "guest" && !strings.Contains(menu, `data-nav="agents"`) {
				t.Errorf("%s %s: the menu lacks the agents", name, path)
			}
			for _, gone := range []string{`data-nav="requests"`, `data-nav="knowledge"`, `data-nav="rooms"`, `data-nav="overview"`} {
				if strings.Contains(menu, gone) {
					t.Errorf("%s %s: the menu still carries %s", name, path, gone)
				}
			}
			if !strings.Contains(menu, `data-account="settings"`) || !strings.Contains(menu, `action="/ui/logout"`) {
				t.Errorf("%s %s: the second group lacks the settings or the sign out", name, path)
			}
			// Settings and sign out come after the separator, the agents before it.
			sep := strings.Index(menu, "<hr>")
			if strings.Index(menu, `data-nav=`) > sep || strings.Index(menu, `data-account="settings"`) < sep || strings.Index(menu, `action="/ui/logout"`) < sep {
				t.Errorf("%s %s: the groups are in the wrong order", name, path)
			}
		}
	}
}

// The palette is on every page, hidden until the script opens it, and the header field is still a
// plain search without the script.
func TestPaletteIsOnThePageAndTheHeaderFieldStaysASearch(t *testing.T) {
	e := ovEnv(t)
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/issues")
	for _, want := range []string{`id="pal"`, `data-palette="/ui/palette"`, `data-project="` + shellProject + `"`, `role="dialog"`, `aria-modal="true"`, `role="combobox"`, `role="listbox"`, `aria-controls="pal-list"`, `class="pal" id="pal"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if !regexp.MustCompile(`<div class="pal"[^>]* hidden>`).MatchString(page) {
		t.Error("the palette is not hidden before the script opens it")
	}
	if !strings.Contains(page, `role="search" method="get" action="/ui/search"`) || !strings.Contains(page, `name="q"`) {
		t.Error("the header search form is gone")
	}
	_, out := fetchPage(t, e.Owner, e.Base+"/ui/inbox?project=")
	if strings.Contains(out, `data-palette="/ui/palette" data-recent`) && strings.Contains(strings.SplitN(out, `id="pal"`, 2)[1][:300], "data-project=") {
		t.Error("a page outside a repository names one for the palette")
	}
}

// The query of the old "new issue" address (title, body, ...) reaches the form, also when the
// page that asks is passed through and when only one repository is left to choose.
func TestNewIssueQuerySurvivesThePageThatAsks(t *testing.T) {
	e := ovEnv(t)
	hop := func(c *http.Client, path string) string {
		nf := &http.Client{Jar: c.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := nf.Get(e.Base + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.Header.Get("Location")
	}
	q := "title=" + url.QueryEscape("Fix & go") + "&body=text"
	// Member: one repository, two hops straight to the form.
	loc := hop(e.Member, "/ui/requests/new?"+q)
	if loc != "/ui/new?"+q {
		t.Fatalf("first hop: %q", loc)
	}
	if got := hop(e.Member, loc); got != "/ui/x/shell/issues/new?body=text&title="+url.QueryEscape("Fix & go") {
		t.Errorf("one repository: the form lost the query: %q", got)
	}
	// Owner: two repositories, the page lists forms that carry the query.
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/new?kind=idea&"+q)
	if !strings.Contains(page, `href="/ui/x/shell/issues/new?body=text&amp;kind=idea&amp;title=Fix&#43;%26&#43;go"`) {
		t.Errorf("the list drops the query:\n%s", page)
	}
}

func TestPaletteIsLimitedPerAccount(t *testing.T) {
	e := ovEnv(t)
	limited := 0
	for i := 0; i < 40; i++ {
		resp, err := e.Owner.Get(e.Base + "/ui/palette?q=a")
		if err != nil {
			t.Fatal(err)
		}
		b := body(t, resp)
		if resp.StatusCode == http.StatusTooManyRequests {
			limited++
			if strings.TrimSpace(b) != "" {
				t.Errorf("a limited answer carries rows: %q", b)
			}
		}
	}
	if limited == 0 {
		t.Error("40 calls in a row were never limited")
	}
	// Another account has its own count.
	if status, _ := fetchPage(t, e.Member, e.Base+"/ui/palette?q=a"); status != http.StatusOK {
		t.Errorf("the limit of one account hit another: %d", status)
	}
}
