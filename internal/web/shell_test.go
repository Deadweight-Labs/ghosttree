package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

const (
	shellProject       = "github.com/x/shell"
	shellHiddenProject = "github.com/x/hidden"
)

// shellEnv ist eine Organisation mit Owner (alice), Member (anna), Guest
// (gina), Lead (lars) und Member mit Reviewer-Flag (rita). Das Projekt
// "hidden" hat nur alice.
type shellEnv struct {
	Base                                 string
	Srv                                  *httptest.Server
	St                                   *store.Store
	Owner, Member, Guest, Lead, Reviewer *http.Client
}

func shellWebAll(t *testing.T) shellEnv {
	t.Helper()
	srv, st, _ := testWeb(t)
	for _, n := range []string{"anna", "gina", "lars", "rita"} {
		if _, err := st.AddPerson(n); err != nil {
			t.Fatal(err)
		}
	}
	org, err := st.CreateOrg("person:1", "Alpha", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	for _, remote := range []string{shellProject, shellHiddenProject} {
		if _, err := st.ClaimProject("person:1", remote, "alpha"); err != nil {
			t.Fatal(err)
		}
	}
	for _, account := range []string{"person:2", "person:3", "person:4", "person:5"} {
		code, _, _ := st.CreateInvitation("person:1", org.ID, "", store.OrgMember, 0)
		if _, err := st.AcceptInvitation(account, code); err != nil {
			t.Fatal(err)
		}
	}
	for account, role := range map[string]string{"person:2": store.RoleMember, "person:3": store.RoleGuest, "person:4": store.RoleLead, "person:5": store.RoleMember} {
		if err := st.SetProjectRole("person:1", shellProject, account, role, account == "person:5", store.RoleViaCLI); err != nil {
			t.Fatal(err)
		}
	}
	return shellEnv{Base: srv.URL, Srv: srv, St: st,
		Owner: loginInteractive(t, srv, st, "alice"), Member: loginInteractive(t, srv, st, "anna"), Guest: loginInteractive(t, srv, st, "gina"),
		Lead: loginInteractive(t, srv, st, "lars"), Reviewer: loginInteractive(t, srv, st, "rita")}
}

func shellWeb(t *testing.T) (base string, owner, member, guest *http.Client) {
	t.Helper()
	e := shellWebAll(t)
	return e.Base, e.Owner, e.Member, e.Guest
}

func fetchPage(t *testing.T, c *http.Client, url string) (int, string) {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	if loc := resp.Header.Get("Location"); resp.StatusCode == http.StatusFound && strings.HasPrefix(loc, "/ui/coord?room=") && strings.Contains(url, "/ui/coord") && !strings.Contains(url, "room=") {
		// /ui/coord lands in the room with the latest event.
		resp.Body.Close()
		if resp, err = c.Get(url[:strings.Index(url, "/ui/")] + loc); err != nil {
			t.Fatal(err)
		}
	}
	// The old address of a request leads to its page in the repository.
	if loc := resp.Header.Get("Location"); (resp.StatusCode == http.StatusFound || resp.StatusCode == http.StatusSeeOther) && strings.HasPrefix(loc, "/ui/") && oldRequestAddress.MatchString(url) {
		resp.Body.Close()
		if resp, err = c.Get(url[:strings.Index(url, "/ui/")] + loc); err != nil {
			t.Fatal(err)
		}
	}
	status := resp.StatusCode
	return status, body(t, resp)
}

// oldRequestAddress is /ui/requests/{id}, /ui/knowledge/{id} and /ui/sessions/{id},
// which now redirect to the repository (decision #4331).
var oldRequestAddress = regexp.MustCompile(`/ui/(?:requests|knowledge)/\d+(?:\?.*)?$|/ui/sessions/[a-z0-9]+(?:\?.*)?$`)

var navKeyRE = regexp.MustCompile(`data-nav="([a-z-]+)"`)

func navKeys(page string) map[string]bool {
	out := map[string]bool{}
	for _, m := range navKeyRE.FindAllStringSubmatch(page, -1) {
		out[m[1]] = true
	}
	return out
}

func TestShellNavigationFollowsTheRole(t *testing.T) {
	base, owner, member, guest := shellWeb(t)
	workspace := []string{"agents"}
	for _, tc := range []struct {
		name   string
		client *http.Client
		want   []string
		absent []string
	}{
		{"owner", owner, workspace, []string{"sessions", "overview", "requests", "knowledge", "rooms"}},
		{"member", member, workspace, []string{"sessions", "overview", "requests", "knowledge", "rooms"}},
		{"guest", guest, []string{"sessions"}, []string{"agents", "rooms", "overview", "requests", "knowledge"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, page := fetchPage(t, tc.client, base+"/ui/inbox")
			if status != http.StatusOK {
				t.Fatalf("status=%d", status)
			}
			keys := navKeys(page)
			for _, k := range tc.want {
				if !keys[k] {
					t.Errorf("navigation lacks %q: %v", k, keys)
				}
			}
			for _, k := range tc.absent {
				if keys[k] {
					t.Errorf("navigation shows %q to a %s", k, tc.name)
				}
			}
		})
	}
}

func TestShellNavigationRevealsNothingToAGuest(t *testing.T) {
	base, _, _, guest := shellWeb(t)
	for _, path := range []string{"/ui/inbox", "/ui/knowledge"} {
		_, page := fetchPage(t, guest, base+path)
		for _, leak := range []string{
			`href="/ui/coord"`, `href="/ui/account/tokens"`,
			`href="/ui/review"`, `href="/ui/context"`,
			shellHiddenProject, // Projekt ohne Rolle des Gastes
		} {
			if strings.Contains(page, leak) {
				t.Errorf("GET %s shows a guest %q", path, leak)
			}
		}
		if strings.Contains(page, "nav-count") || regexp.MustCompile(`data-nav="[a-z-]+"[^>]*>[^<]*\d`).MatchString(page) {
			t.Errorf("GET %s navigation carries a counter", path)
		}
	}
}

func TestShellNavigationHasNoCounters(t *testing.T) {
	base, owner, _, _ := shellWeb(t)
	_, page := fetchPage(t, owner, base+"/ui/knowledge")
	nav := page[strings.Index(page, `<nav`):strings.Index(page, `</nav>`)]
	if regexp.MustCompile(`>\s*\d+\s*<`).MatchString(nav) {
		t.Fatalf("navigation shows a number: %s", nav)
	}
}

func TestShellProjectSelectionIsKept(t *testing.T) {
	base, owner, _, _ := shellWeb(t)
	_, page := fetchPage(t, owner, base+"/ui/overview?project="+shellProject)
	if selectedOption(page) != shellProject {
		t.Error("the header does not name the chosen project")
	}
}

func TestShellHeaderHasSearchAndAccountMenu(t *testing.T) {
	base, owner, _, guest := shellWeb(t)
	for name, c := range map[string]*http.Client{"owner": owner, "guest": guest} {
		_, page := fetchPage(t, c, base+"/ui/knowledge")
		for _, want := range []string{
			`role="search"`, `action="/ui/search"`, `name="q"`,
			`method="post" action="/ui/logout"`, `name="csrf_token"`,
			map[string]string{"owner": `data-account="team"`, "guest": `data-account="join"`}[name], // Team & Geräte, sonst Join with a code
		} {
			if !strings.Contains(page, want) {
				t.Errorf("%s header lacks %q", name, want)
			}
		}
	}
	_, page := fetchPage(t, owner, base+"/ui/knowledge")
	if !strings.Contains(page, "alice") {
		t.Error("account menu lacks the account name")
	}
}

func TestShellRoleLabels(t *testing.T) {
	base, owner, member, guest := shellWeb(t)
	for label, c := range map[string]*http.Client{"Owner": owner, "Member": member, "Guest": guest} {
		_, page := fetchPage(t, c, base+"/ui/knowledge")
		if !strings.Contains(page, `class="account-role">`+label+`<`) {
			t.Errorf("account menu lacks role %q", label)
		}
	}
}

func TestEveryBrowserPageUsesTheShell(t *testing.T) {
	base, owner, _, _ := shellWeb(t)
	for _, path := range []string{
		"/ui/inbox", "/ui/knowledge", "/ui/review", "/ui/sessions",
		"/ui/coord", "/ui/context", "/ui/orgs", "/ui/account/tokens", "/ui/device",
	} {
		status, page := fetchPage(t, owner, base+path)
		if status != http.StatusOK {
			t.Errorf("GET %s status=%d", path, status)
			continue
		}
		if !strings.Contains(page, `class="shell"`) || !strings.Contains(page, `class="shell-nav"`) {
			t.Errorf("GET %s is not inside the shell", path)
		}
		if strings.Count(page, "<main") != 1 || strings.Count(page, "</main>") != 1 {
			t.Errorf("GET %s has unbalanced main elements", path)
		}
		if strings.Count(page, "<div") != strings.Count(page, "</div>") {
			t.Errorf("GET %s has unbalanced div elements", path)
		}
	}
}

func TestShellMarksTheCurrentSection(t *testing.T) {
	base, owner, _, _ := shellWeb(t)
	for path, key := range map[string]string{"/ui/sessions": "agents"} {
		_, page := fetchPage(t, owner, base+path)
		if !strings.Contains(page, `data-nav="`+key+`" aria-current="page"`) {
			t.Errorf("GET %s does not mark %s current", path, key)
		}
		if n := len(regexp.MustCompile(`data-nav="[a-z-]+" aria-current="page"`).FindAllString(page, -1)); n != 1 {
			t.Errorf("GET %s marks %d navigation items current", path, n)
		}
	}
}

func TestKnowledgeReviewAndContextAreForReviewersLeadsAndOwnersOnly(t *testing.T) {
	e := shellWebAll(t)
	for name, c := range map[string]*http.Client{"owner": e.Owner, "lead": e.Lead, "reviewer": e.Reviewer} {
		_, page := fetchPage(t, c, e.Base+"/ui/review")
		if !strings.Contains(page, `data-seg="review"`) || !strings.Contains(page, `data-seg="context"`) {
			t.Errorf("%s lacks the review and agent context tabs", name)
		}
	}
	for name, c := range map[string]*http.Client{"member": e.Member, "guest": e.Guest} {
		_, page := fetchPage(t, c, e.Base+"/ui/knowledge")
		for _, k := range []string{"review", "context", "search"} {
			if strings.Contains(page, `data-seg="`+k+`"`) {
				t.Errorf("%s sees the %s tab", name, k)
			}
		}
	}
}

func TestAllProjectsIsTheDefaultAndNothingIsNarrowedWithoutAChoice(t *testing.T) {
	e := shellWebAll(t)
	for name, c := range map[string]*http.Client{"owner": e.Owner, "member": e.Member, "guest": e.Guest, "lead": e.Lead} {
		_, page := fetchPage(t, c, e.Base+"/ui/knowledge")
		if strings.Contains(page, "All projects") || selectedOption(page) != "" {
			t.Errorf("%s has %q preselected, want no filter", name, selectedOption(page))
		}
	}
}

func TestEveryShellPageHasLogoutWithCSRFAndMarksDetailPages(t *testing.T) {
	e := shellWebAll(t)
	detail, err := e.St.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "Nav", Scope: scope.Axes{Project: shellProject}}, Criteria: []string{"c"}})
	if err != nil {
		t.Fatal(err)
	}
	sid, err := e.St.UpsertSession(store.Session{Harness: "codex", ExternalID: "nav", Scope: scope.Axes{Project: shellProject}})
	if err != nil {
		t.Fatal(err)
	}
	navSession, _ := e.St.SessionByID(sid)
	_ = detail
	for path, key := range map[string]string{"/ui/sessions": "agents", "/ui/sessions/" + navSession.PublicID: "agents"} {
		_, page := fetchPage(t, e.Owner, e.Base+path)
		if !strings.Contains(page, `data-nav="`+key+`" aria-current="page"`) {
			t.Errorf("GET %s does not mark %s current", path, key)
		}
		if !regexp.MustCompile(`method="post" action="/ui/logout"><input type="hidden" name="csrf_token" value="[0-9a-f]{16,}"`).MatchString(page) {
			t.Errorf("GET %s lacks the logout form with a CSRF token", path)
		}
	}
}

func TestShellFooterShowsThePublicHostNotTheRequestHost(t *testing.T) {
	st := mustStore(t)
	if _, err := st.AddPerson("alice"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(st, WithPublicURL("https://gt.example.test")))
	defer srv.Close()
	c := loginInteractive(t, srv, st, "alice")
	_, page := fetchPage(t, c, srv.URL+"/ui/knowledge")
	if !strings.Contains(page, `<span class="shell-host">gt.example.test</span>`) {
		t.Errorf("footer does not show the public host: %s", page)
	}
	srv2, _, tok := testWeb(t)
	_, page = fetchPage(t, login(t, srv2, tok), srv2.URL+"/ui/knowledge")
	// Without a public URL the menu shows no host at all on a loopback address: 127.0.0.1 says nothing about the server (P49).
	if strings.Contains(page, `shell-host`) || strings.Contains(page, strings.TrimPrefix(srv2.URL, "http://")+`</span>`) {
		t.Error("the account menu shows the loopback address of the request")
	}
}

// The row of five entries under the header is gone (REQ-599, mock git-native-v2):
// the entries live in the account menu, the project choice stands where the
// breadcrumb stands, and on narrow screens the search is a button.
func TestOldMenuRowIsGoneAndEveryEntryIsStillReachableFromTheAccountMenu(t *testing.T) {
	e := shellWebAll(t)
	for name, c := range map[string]*http.Client{"owner": e.Owner, "member": e.Member, "guest": e.Guest} {
		_, page := fetchPage(t, c, e.Base+"/ui/inbox")
		for _, gone := range []string{`class="shell-collapsible"`, `data-shell-toggle`, `class="shell-link"`} {
			if strings.Contains(page, gone) {
				t.Errorf("%s: the old menu row is still there (%s)", name, gone)
			}
		}
		i := strings.Index(page, `class="pop r account-menu"`)
		j := strings.Index(page, `</header>`)
		if i < 0 || j < i {
			t.Fatalf("%s: no account menu in the header", name)
		}
		menu := page[i:j]
		if !strings.Contains(menu, `<nav class="shell-nav"`) {
			t.Errorf("%s: the entries are not in the account menu", name)
		}
		// Two groups: what is yours (profile, repositories, agents) and what is set.
		want := []string{`data-account="settings"`, `data-nav="agents"`}
		if name == "guest" {
			want[1] = `data-nav="sessions"`
		}
		for _, key := range want {
			if !strings.Contains(menu, key) {
				t.Errorf("%s: the account menu lacks %s", name, key)
			}
		}
		if n := strings.Count(menu, "<hr>"); n != 1 {
			t.Errorf("%s: the account menu has %d separators, want one between its two groups", name, n)
		}
		if regexp.MustCompile(`>\s*\d+\s*<`).MatchString(menu) {
			t.Errorf("%s: the account menu carries a number", name)
		}
		if strings.Count(page, `role="search"`) != 1 || strings.Contains(page, "hsearch-btn") {
			t.Errorf("%s: the header must have exactly one search field and no extra search button", name)
		}
		if strings.Count(page[:j], `<nav class="shell-nav"`) != 1 {
			t.Errorf("%s: the entries appear outside the account menu", name)
		}
	}
	_, org := fetchPage(t, e.Owner, e.Base+"/ui/knowledge")
	if !strings.Contains(org, `class="pop r account-menu"`) || !strings.Contains(org, "Switch organization") {
		t.Error("the account menu does not lead to the organizations")
	}
	resp, err := http.Get(e.Base + "/static/ui-shell.css")
	if err != nil {
		t.Fatal(err)
	}
	css := body(t, resp)
	if !strings.Contains(css, "@media (max-width: 767px)") || !strings.Contains(css, ".hsearch") {
		t.Error("ui-shell.css lacks the narrow-screen rules of the header")
	}
}

func TestStaticFilesAreNotCachedAsImmutable(t *testing.T) {
	srv, _, _ := testWeb(t)
	resp, err := http.Get(srv.URL + "/static/ui-shell.css")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Error("stylesheets must not be immutable")
	}
}

func TestRootRedirectsToTheApp(t *testing.T) {
	srv, _, _ := testWeb(t)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/ui/" {
		t.Fatalf("GET / = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, err = client.Get(srv.URL + "/nope")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /nope = %d, want 404", resp.StatusCode)
	}
}

func TestFaviconIsServed(t *testing.T) {
	srv, _, _ := testWeb(t)
	for _, path := range []string{"/favicon.ico", "/static/favicon.svg"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		ct := resp.Header.Get("Content-Type")
		text := body(t, resp)
		if resp.StatusCode != http.StatusOK || ct != "image/svg+xml" || !strings.Contains(text, "<svg") {
			t.Errorf("GET %s = %d %q", path, resp.StatusCode, ct)
		}
	}
}

func TestRoomsPathRedirectsToCoordination(t *testing.T) {
	base, owner, _, _ := shellWeb(t)
	owner.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := owner.Get(base + "/ui/rooms?room=x")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/ui/coord?room=x" {
		t.Fatalf("GET /ui/rooms = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestShellPagesCarryTheTokensAndNameNoForeignHost(t *testing.T) {
	base, owner, _, _ := shellWeb(t)
	_, page := fetchPage(t, owner, base+"/ui/knowledge")
	if !strings.Contains(page, `href="/static/bundle-base.css?v=`) || !slices.Contains(assetBundles["bundle-base.css"], "ui-tokens.css") || !strings.Contains(page, `rel="icon"`) {
		t.Error("shell lacks tokens stylesheet or favicon link")
	}
	// The footer links to the documentation; nothing else may leave the host.
	if i, j := strings.Index(page, `<footer class="gt-foot"`), strings.Index(page, `</footer>`); i >= 0 && j > i {
		page = page[:i] + page[j:]
	}
	if strings.Contains(page, "http://") || strings.Contains(page, "https://") {
		t.Error("shell references an external host")
	}
	// Nothing of the old surface is loaded: no Clay, no old base styles.
	for _, gone := range []string{"/static/clay/", "/static/app.css", "/static/legacy-base.css", "/static/theme.css", "data-clay-theme"} {
		if strings.Contains(page, gone) {
			t.Errorf("the page still carries %q", gone)
		}
	}
}

func mustStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/s.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// PAIN-83: on a page without a project (the inbox) the "+" menu took the first
// project in alphabetical order. A remote the repository pages cannot address
// (ai//opt/assistant sorts before github.com) made every entry a 404.
func TestTheNewMenuOutsideARepositoryLeadsToAFormThatExists(t *testing.T) {
	e := ovEnv(t)
	for _, odd := range []string{"ai//opt/assistant", "nurrobin/infra"} {
		if _, err := e.St.ClaimProject("person:1", odd, "alpha"); err != nil {
			t.Fatal(err)
		}
	}
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/inbox?project=")
	for _, kind := range []string{"idea", "issue", "pain"} {
		_, after, ok := strings.Cut(page, `data-new="`+kind+`" href="`)
		if !ok {
			t.Fatalf("no %s entry in the + menu", kind)
		}
		href, _, _ := strings.Cut(after, `"`)
		href = strings.ReplaceAll(href, "&amp;", "&")
		resp, err := e.Owner.Get(e.Base + href)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s: %s answers %d", kind, href, resp.StatusCode)
		}
	}
}

func TestRepoAddressable(t *testing.T) {
	for remote, want := range map[string]bool{
		"github.com/x/shell":          true,
		"gitlab.winehq.org/wine/wine": true,
		"github.com/inbox/thing":      true,
		// A project without a host has its own repository page since REQ-675:
		// /ui/-/nurrobin/infra.
		"nurrobin/infra": true,
		// Any other id is one escaped segment: /ui/~/ai~1~1opt~1assistant.
		"ai//opt/assistant":      true,
		"ai/opt/assistant":       true,
		"gitlab.com/group/sub/x": true,
		"user@box/~/work~1":      true,
		"word":                   false,
	} {
		if got := repoAddressable(remote); got != want {
			t.Errorf("%s: %v, want %v", remote, got, want)
		}
	}
}
