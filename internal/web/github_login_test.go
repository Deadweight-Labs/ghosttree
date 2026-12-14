package web

import (
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// scopelessProver is an identProver that also knows the scope-free address of the
// link and sign-in flows (forge.LinkAuthorizer).
type scopelessProver struct{ identProver }

func (p *scopelessProver) AuthorizeLinkURL(state, redirect string) string {
	return "https://forge.example/link?state=" + url.QueryEscape(state) + "&redirect_uri=" + url.QueryEscape(redirect)
}

type ghLoginEnv struct {
	base   string
	st     *store.Store
	app    *app
	prover *scopelessProver
	srv    *httptest.Server
}

func newGHLoginEnv(t *testing.T, on bool) *ghLoginEnv {
	t.Helper()
	st := mustStore(t)
	for _, n := range []string{"alice", "anna", "carl"} {
		if _, err := st.AddPerson(n); err != nil {
			t.Fatal(err)
		}
	}
	p := &scopelessProver{identProver{fakeProver: fakeProver{configured: true}, identity: forge.Identity{Login: "octocat", ID: 583231}}}
	h := New(st, WithSourceProver(p), WithGitHubLogin(on))
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &ghLoginEnv{base: srv.URL, st: st, app: h.(*appHandler).app, prover: p, srv: srv}
}

// browser is a client without a session that keeps cookies and follows nothing.
func (e *ghLoginEnv) browser(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// start is the click on "Continue with GitHub"; it returns the state.
func (e *ghLoginEnv) start(t *testing.T, c *http.Client) string {
	t.Helper()
	resp := sameOriginPostForm(t, c, e.base+"/ui/login/github", url.Values{})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("start: %d", resp.StatusCode)
	}
	u, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || u.Host != "forge.example" || u.Path != "/link" {
		t.Fatalf("the browser goes to the scope-free address of the forge: %q", resp.Header.Get("Location"))
	}
	if got := u.Query().Get("redirect_uri"); got != e.base+"/ui/login/github/callback" {
		t.Fatalf("the callback is the sign-in callback: %q", got)
	}
	return u.Query().Get("state")
}

func (e *ghLoginEnv) callback(t *testing.T, c *http.Client, query string) *http.Response {
	t.Helper()
	resp, err := c.Get(e.base + "/ui/login/github/callback?" + query)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func hasSession(resp *http.Response) bool {
	for _, c := range resp.Cookies() {
		if (c.Name == sessionCookie || c.Name == hostSessionCookie) && c.Value != "" && c.MaxAge >= 0 {
			return true
		}
	}
	return false
}

func TestGitHubSignInOpensTheSessionOfTheVerifiedLink(t *testing.T) {
	e := newGHLoginEnv(t, true)
	if err := e.st.SetAccountGitHubVerified("person:2", "octocat", 583231); err != nil {
		t.Fatal(err)
	}
	b := e.browser(t)
	state := e.start(t, b)
	resp := e.callback(t, b, "code=good&state="+state)
	if resp.StatusCode != http.StatusSeeOther || !hasSession(resp) {
		t.Fatalf("the verified link signs in: %d %v", resp.StatusCode, resp.Cookies())
	}
	// The session is anna's.
	req, _ := http.NewRequest(http.MethodGet, e.base+"/ui/settings", nil)
	page, err := b.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer page.Body.Close()
	if page.StatusCode != http.StatusOK {
		t.Fatalf("the signed-in session reads the profile: %d", page.StatusCode)
	}
	if got := e.prover.redirect; len(got) != 1 || got[0] != e.base+"/ui/login/github/callback" {
		t.Fatalf("the code is exchanged for the callback that started the flow: %v", got)
	}
}

func TestGitHubSignInIsOffUnlessSwitchedOn(t *testing.T) {
	e := newGHLoginEnv(t, false)
	if err := e.st.SetAccountGitHubVerified("person:2", "octocat", 583231); err != nil {
		t.Fatal(err)
	}
	b := e.browser(t)
	resp := sameOriginPostForm(t, b, e.base+"/ui/login/github", url.Values{})
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("start while off: %d", resp.StatusCode)
	}
	if r := e.callback(t, b, "code=good&state=x"); r.StatusCode != http.StatusNotFound || hasSession(r) {
		t.Fatalf("callback while off: %d", r.StatusCode)
	}
	_, page := fetchPage(t, b, e.base+"/ui/login")
	if strings.Contains(page, "/ui/login/github") {
		t.Fatal("the sign-in page offers no GitHub button while it is off")
	}
}

func TestSignInPageOffersGitHubOnlyWhenItWorks(t *testing.T) {
	on := newGHLoginEnv(t, true)
	if _, page := fetchPage(t, on.browser(t), on.base+"/ui/login"); !strings.Contains(page, `action="/ui/login/github"`) {
		t.Fatalf("the button is there when it is on: %s", page)
	}
	// Switched on, but the server has no GitHub credentials.
	st := mustStore(t)
	srv := httptest.NewServer(New(st, WithSourceProver(&identProver{}), WithGitHubLogin(true)))
	defer srv.Close()
	if _, page := fetchPage(t, http.DefaultClient, srv.URL+"/ui/login"); strings.Contains(page, "/ui/login/github") {
		t.Fatal("no button without credentials")
	}
}

// Account takeover: GitHub saying who somebody is does not give them an account
// and does not link one. Only a link made in a signed-in session counts.
func TestGitHubSignInNeverCreatesOrLinksAnAccount(t *testing.T) {
	e := newGHLoginEnv(t, true)
	before, _ := e.st.ListAccounts()

	// 1. Nobody linked this GitHub account.
	b := e.browser(t)
	state := e.start(t, b)
	resp := e.callback(t, b, "code=good&state="+state)
	if resp.StatusCode != http.StatusForbidden || hasSession(resp) {
		t.Fatalf("an unknown GitHub account gets no session: %d", resp.StatusCode)
	}
	if after, _ := e.st.ListAccounts(); len(after) != len(before) {
		t.Fatal("the sign-in created an account")
	}
	if _, linked := e.st.AccountGitHub("person:1"); linked {
		t.Fatal("the sign-in linked an account")
	}

	// 2. A number an administrator typed in is no proof.
	if err := e.st.SetAccountGitHub("person:3", "octocat", 583231); err != nil {
		t.Fatal(err)
	}
	b = e.browser(t)
	state = e.start(t, b)
	if resp := e.callback(t, b, "code=good&state="+state); resp.StatusCode != http.StatusForbidden || hasSession(resp) {
		t.Fatalf("an unverified link gets no session: %d", resp.StatusCode)
	}

	// 3. The login name is not the key: somebody else's link under the same name
	// does not open it for a different number.
	if err := e.st.SetAccountGitHubVerified("person:2", "octocat", 999); err != nil {
		t.Fatal(err)
	}
	b = e.browser(t)
	state = e.start(t, b)
	if resp := e.callback(t, b, "code=good&state="+state); resp.StatusCode != http.StatusForbidden || hasSession(resp) {
		t.Fatalf("the number decides, not the name: %d", resp.StatusCode)
	}
}

func TestGitHubSignInGivesASessionAndNoRole(t *testing.T) {
	e := newGHLoginEnv(t, true)
	org, err := e.st.CreateOrg("person:1", "Alpha", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetAccountGitHubVerified("person:3", "octocat", 583231); err != nil {
		t.Fatal(err)
	}
	members := func() int { l, _ := e.st.ListOrgMembers(org.ID); return len(l) }
	before := members()
	b := e.browser(t)
	state := e.start(t, b)
	if resp := e.callback(t, b, "code=good&state="+state); !hasSession(resp) {
		t.Fatalf("carl signs in: %d", resp.StatusCode)
	}
	if members() != before || e.st.OrgRole(org.ID, "person:3") != "" {
		t.Fatal("signing in with GitHub gave an organization role")
	}
}

func TestGitHubSignInFlowIsBoundToTheBrowserAndWorksOnce(t *testing.T) {
	e := newGHLoginEnv(t, true)
	if err := e.st.SetAccountGitHubVerified("person:2", "octocat", 583231); err != nil {
		t.Fatal(err)
	}
	victim, attacker := e.browser(t), e.browser(t)
	state := e.start(t, victim)
	// The attacker's browser carries the victim's state in the address but has no cookie.
	if r := e.callback(t, attacker, "code=good&state="+state); r.StatusCode != http.StatusBadRequest || hasSession(r) {
		t.Fatalf("another browser: %d", r.StatusCode)
	}
	// ... or a cookie of its own flow.
	own := e.start(t, attacker)
	if r := e.callback(t, attacker, "code=good&state="+state); hasSession(r) || r.StatusCode != http.StatusBadRequest {
		t.Fatalf("mixed state and cookie: %d", r.StatusCode)
	}
	_ = own
	if e.prover.identifyCalls() != 0 {
		t.Fatal("GitHub is not asked for a flow that is not this browser's")
	}
	if r := e.callback(t, victim, "code=good&state="+state); !hasSession(r) {
		t.Fatalf("the victim's own return: %d", r.StatusCode)
	}
	// Used once.
	if r := e.callback(t, victim, "code=good&state="+state); hasSession(r) || r.StatusCode != http.StatusBadRequest {
		t.Fatalf("replay: %d", r.StatusCode)
	}
	// Expired.
	late := e.browser(t)
	state = e.start(t, late)
	e.app.githubFlows.now = func() time.Time { return time.Now().Add(githubFlowTTL + time.Minute) }
	if r := e.callback(t, late, "code=good&state="+state); hasSession(r) || r.StatusCode != http.StatusBadRequest {
		t.Fatalf("expired: %d", r.StatusCode)
	}
	// A refusal at GitHub or a code that does not work gives no session.
	e.app.githubFlows.now = time.Now
	b := e.browser(t)
	state = e.start(t, b)
	if r := e.callback(t, b, "code=forged&state="+state); hasSession(r) || r.StatusCode != http.StatusBadGateway {
		t.Fatalf("bad code: %d", r.StatusCode)
	}
	b = e.browser(t)
	state = e.start(t, b)
	if r := e.callback(t, b, "error=access_denied&state="+state); hasSession(r) || r.StatusCode != http.StatusForbidden {
		t.Fatalf("denied: %d", r.StatusCode)
	}
}

func TestGitHubSignInStartNeedsTheSameOrigin(t *testing.T) {
	e := newGHLoginEnv(t, true)
	req, _ := http.NewRequest(http.MethodPost, e.base+"/ui/login/github", strings.NewReader(""))
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := e.browser(t).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a foreign origin starts nothing: %d", resp.StatusCode)
	}
}

// REQ-613 AC-8: the link flow asks GitHub without a scope; the organization flow
// of the OAuth app keeps its scope.
func TestTheProfileLinkAsksWithoutScopeAndStoresAVerifiedLink(t *testing.T) {
	p := &scopelessProver{identProver{fakeProver: fakeProver{configured: true}, identity: forge.Identity{Login: "octocat", ID: 583231}}}
	e := newLinkEnv(t, p)
	resp := e.post(t, e.alice, "/ui/profile/github/link", url.Values{})
	u, _ := url.Parse(resp.Header.Get("Location"))
	if u.Path != "/link" {
		t.Fatalf("the profile link asks at the scope-free address: %q", resp.Header.Get("Location"))
	}
	e.callback(t, e.alice, "code=good&state="+u.Query().Get("state"))
	l, ok := e.st.AccountGitHub("person:1")
	if !ok || !l.Verified || l.ID != 583231 {
		t.Fatalf("the proof of the flow verifies the link: %+v %v", l, ok)
	}
	// An administrator's number is not verified.
	if err := e.st.SetAccountGitHub("person:2", "someone", 77); err != nil {
		t.Fatal(err)
	}
	if l, _ := e.st.AccountGitHub("person:2"); l.Verified {
		t.Fatal("ctx account link-github does not verify")
	}
}

// REQ-613 AC-8, the three tests named in the criterion.
func TestAnOrganizationStateLinksNothingInTheLinkCallback(t *testing.T) {
	prover := &identProver{fakeProver: fakeProver{configured: true, accounts: []forge.Account{{Login: "alpha-gh"}}}, identity: forge.Identity{Login: "octocat", ID: 583231}}
	st := mustStore(t)
	if _, err := st.AddPerson("alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateOrg("person:1", "Alpha", "alpha"); err != nil {
		t.Fatal(err)
	}
	h := New(st, WithSourceProver(prover))
	srv := httptest.NewServer(h)
	defer srv.Close()
	alice := loginInteractive(t, srv, st, "alice")
	a := h.(*appHandler).app

	orgState, err := a.sourceFlows.start("person:1", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := alice.Get(srv.URL + "/ui/orgs/source/callback?code=good&state=" + orgState)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if _, linked := st.AccountGitHub("person:1"); linked {
		t.Fatal("an organization state linked the GitHub account")
	}
	if prover.identifyCalls() != 0 {
		t.Fatal("the organization flow asks who the person is never")
	}
}

func TestALinkStateAsPickConnectsNoOrganization(t *testing.T) {
	prover := &identProver{fakeProver: fakeProver{configured: true, accounts: []forge.Account{{Login: "alpha-gh"}}}, identity: forge.Identity{Login: "octocat", ID: 583231}}
	st := mustStore(t)
	if _, err := st.AddPerson("alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateOrg("person:1", "Alpha", "alpha"); err != nil {
		t.Fatal(err)
	}
	h := New(st, WithSourceProver(prover))
	srv := httptest.NewServer(h)
	defer srv.Close()
	alice := loginInteractive(t, srv, st, "alice")
	a := h.(*appHandler).app

	// A link flow whose record is made to look like it had proven an organization.
	state, err := a.sourceFlows.startLink("person:1")
	if err != nil {
		t.Fatal(err)
	}
	fl, _ := a.sourceFlows.get(state, "person:1")
	fl.org, fl.accounts = "alpha", []forge.Account{{Login: "alpha-gh", Repos: []string{"github.com/alpha-gh/x"}}}
	a.sourceFlows.put(state, fl)

	resp := postOrg(t, alice, srv.URL, "/ui/orgs/source/add", url.Values{"org": {"alpha"}, "pick": {state}, "login": {"alpha-gh"}})
	resp.Body.Close()
	if !strings.Contains(resp.Header.Get("Location"), "source_failed") {
		t.Fatalf("a link state is no pick: %q", resp.Header.Get("Location"))
	}
	org, _ := st.OrgByRef("alpha")
	if list, _ := st.ListSources("person:1", org.ID); len(list) != 0 {
		t.Fatalf("a link state connected an organization: %+v", list)
	}
}

func TestAnExpiredLinkStateIsRefused(t *testing.T) {
	e := newLinkEnv(t, configuredProver())
	state := e.start(t, e.alice)
	a := e.srv.Config.Handler.(*appHandler).app
	a.sourceFlows.now = func() time.Time { return time.Now().Add(sourceFlowTTL + time.Minute) }
	defer func() { a.sourceFlows.now = time.Now }()
	if loc := e.callback(t, e.alice, "code=good&state="+state); strings.Contains(loc, "github_linked") {
		t.Fatalf("an expired state linked: %q", loc)
	}
	if _, linked := e.st.AccountGitHub("person:1"); linked || e.prover.identifyCalls() != 0 {
		t.Fatalf("expired: linked=%v identify=%d", linked, e.prover.identifyCalls())
	}
}

// Where an identity provider is configured, GitHub is no way around it: the
// switch alone does nothing, a second explicit option adds it.
func TestGitHubSignInStaysOffBesideAnIdentityProviderUnlessAllowedTwice(t *testing.T) {
	for _, c := range []struct {
		name  string
		extra []Option
		want  bool
	}{
		{"switch only", nil, false},
		{"both switches", []Option{WithGitHubLoginAlongsideOIDC(true)}, true},
		{"only the second switch", []Option{WithGitHubLogin(false), WithGitHubLoginAlongsideOIDC(true)}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := mustStore(t)
			if _, err := st.AddPerson("anna"); err != nil {
				t.Fatal(err)
			}
			if err := st.SetAccountGitHubVerified("person:1", "octocat", 583231); err != nil {
				t.Fatal(err)
			}
			p := &scopelessProver{identProver{fakeProver: fakeProver{configured: true}, identity: forge.Identity{Login: "octocat", ID: 583231}}}
			opts := append([]Option{WithSourceProver(p), WithGitHubLogin(true)}, c.extra...)
			h := New(st, opts...)
			h.(*appHandler).app.oidc = &oidcClient{} // an identity provider is configured
			srv := httptest.NewServer(h)
			defer srv.Close()
			e := &ghLoginEnv{base: srv.URL, st: st, app: h.(*appHandler).app, prover: p, srv: srv}
			b := e.browser(t)
			if _, page := fetchPage(t, b, srv.URL+"/ui/login"); strings.Contains(page, `/ui/login/github`) != c.want {
				t.Fatalf("button offered = %v, want %v", !c.want, c.want)
			}
			resp := sameOriginPostForm(t, b, srv.URL+"/ui/login/github", url.Values{})
			resp.Body.Close()
			if c.want != (resp.StatusCode == http.StatusSeeOther) {
				t.Fatalf("start: %d, want open=%v", resp.StatusCode, c.want)
			}
			if !c.want {
				if r := e.callback(t, b, "code=good&state=x"); r.StatusCode != http.StatusNotFound || hasSession(r) {
					t.Fatalf("callback beside an identity provider: %d", r.StatusCode)
				}
			}
		})
	}
}

// A flood of started sign-ins takes no memory and pushes nobody out: the state is
// signed, and the one of a legitimate person still works afterwards.
func TestAFloodOfStartedSignInsDoesNotCrowdOutALegitimateOne(t *testing.T) {
	e := newGHLoginEnv(t, true)
	if err := e.st.SetAccountGitHubVerified("person:2", "octocat", 583231); err != nil {
		t.Fatal(err)
	}
	victim := e.browser(t)
	state := e.start(t, victim)
	for i := 0; i < 2000; i++ {
		if _, err := e.app.githubFlows.start(); err != nil {
			t.Fatal(err)
		}
	}
	if r := e.callback(t, victim, "code=good&state="+state); !hasSession(r) {
		t.Fatalf("the legitimate sign-in after a flood: %d", r.StatusCode)
	}
}

func TestAForgedOrAlteredGitHubStateIsRefused(t *testing.T) {
	e := newGHLoginEnv(t, true)
	if err := e.st.SetAccountGitHubVerified("person:2", "octocat", 583231); err != nil {
		t.Fatal(err)
	}
	foreign, _ := newGitHubLoginFlows().start() // another key: never signed by this server
	fp := strings.SplitN(foreign, ".", 3)
	good, _ := e.app.githubFlows.start()
	gp := strings.SplitN(good, ".", 3)
	cases := map[string]string{
		"foreign key":    foreign,
		"no signature":   fp[0] + "." + fp[1],
		"garbage":        "a.b.c",
		"altered expiry": "99999999999." + gp[1] + "." + gp[2],
	}
	for name, st := range cases {
		b := e.browser(t)
		// The browser carries exactly that state in its cookie, so only the signature can refuse it.
		u, _ := url.Parse(e.base)
		b.Jar.SetCookies(u, []*http.Cookie{{Name: githubFlowCookie, Value: st, Path: githubLoginPath}})
		if r := e.callback(t, b, "code=good&state="+url.QueryEscape(st)); r.StatusCode != http.StatusBadRequest || hasSession(r) {
			t.Errorf("%s: %d", name, r.StatusCode)
		}
	}
}
