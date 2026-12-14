package web

import (
	"context"
	"crypto/subtle"
	"net/http"
	"sync"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
)

// Sign-in with GitHub (REQ-613 AC-5), a second way in next to the identity
// provider, mostly for people from outside. It signs in an account that
// already linked its GitHub account in the profile, and nothing else:
//
//   - The account is found by the number GitHub reports, and only through a
//     link that GitHub proved in a signed-in web session (store.AccountByGitHubID,
//     verified). A link an administrator typed in does not count.
//   - Nothing is created and nothing is linked here. Whoever GitHub names and no
//     account knows gets a message that says to sign in another way and link
//     GitHub in the profile. An e-mail address of GitHub, verified or not, never
//     picks an account (account takeover through a foreign address).
//   - The sign-in gives a session and no right: GitHub membership in an
//     organization changes no role (the member comparison only shows).
//   - It is off unless the operator switches it on (WithGitHubLogin), and it
//     needs the callback address registered with the GitHub App.
//
// The flow is bound to the browser that started it: the state is kept in the
// server's memory and in a cookie of this browser, must match in both, and works
// once. The access token of the person is revoked at GitHub as soon as the
// callback has read who they are (forge.Identify).

// GitHubLoginPath and GitHubLoginCallback are the routes of the flow. The
// callback address is the one to register at GitHub next to the others.
const (
	githubLoginPath     = "/ui/login/github"
	githubLoginCallback = githubLoginPath + "/callback"
	githubFlowCookie    = "gt_gh_flow"
	githubFlowTTL       = 10 * time.Minute
	maxGitHubLoginFlows = 500
)

// WithGitHubLogin switches the sign-in with GitHub on. It stays unavailable
// until the server also has GitHub credentials that can say who somebody is.
func WithGitHubLogin(on bool) Option { return func(a *app) { a.githubLogin = on } }

// githubLoginReady: switched on, and the prover can identify a person.
func (a *app) githubLoginReady() bool {
	_, ok := a.prover.(forge.Identifier)
	return a.githubLogin && ok && a.sourceReady()
}

// githubLoginFlows holds the states of started sign-ins.
type githubLoginFlows struct {
	mu    sync.Mutex
	until map[string]time.Time
	now   func() time.Time
}

func newGitHubLoginFlows() *githubLoginFlows {
	return &githubLoginFlows{until: map[string]time.Time{}, now: time.Now}
}

func (f *githubLoginFlows) start() (string, error) {
	state, err := randomToken()
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	for k, t := range f.until {
		if now.After(t) {
			delete(f.until, k)
		}
	}
	// A full table drops the oldest entry: nobody can push the others out for good.
	for len(f.until) >= maxGitHubLoginFlows {
		oldest, first := "", time.Time{}
		for k, t := range f.until {
			if oldest == "" || t.Before(first) {
				oldest, first = k, t
			}
		}
		delete(f.until, oldest)
	}
	f.until[state] = now.Add(githubFlowTTL)
	return state, nil
}

// take uses a state up: true once, and only before it expires.
func (f *githubLoginFlows) take(state string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.until[state]
	if !ok {
		return false
	}
	delete(f.until, state)
	return !f.now().After(t)
}

func (a *app) githubFlowCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: githubFlowCookie, Value: value, Path: githubLoginPath, HttpOnly: true,
		Secure: a.secureCookies(r), SameSite: http.SameSiteLaxMode, MaxAge: maxAge}
}

// githubLoginStart sends the browser to GitHub. POST with the same-origin
// check, like the sign-in with the identity provider: a foreign link cannot
// start a flow in somebody's browser.
func (a *app) githubLoginStart(w http.ResponseWriter, r *http.Request) {
	if !a.githubLoginReady() {
		http.NotFound(w, r)
		return
	}
	if !parseLoginForm(w, r) {
		return
	}
	l := a.langFor(r)
	state, err := a.githubFlows.start()
	if err != nil {
		http.Error(w, "could not create secure flow", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, a.githubFlowCookie(r, state, int(githubFlowTTL.Seconds())))
	target := a.linkAuthorizeURL(state, a.joinBase(r)+githubLoginCallback)
	if target == "" {
		a.loginMessage(l, w, http.StatusBadGateway, "auth.github_failed.title", "auth.github_failed.text")
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// githubLoginCallback finishes the flow: state in the address, in the cookie
// and in the server's memory must agree, and the flow works once.
func (a *app) githubLoginCallback(w http.ResponseWriter, r *http.Request) {
	if !a.githubLoginReady() {
		http.NotFound(w, r)
		return
	}
	l := a.langFor(r)
	cookie, cookieErr := r.Cookie(githubFlowCookie)
	http.SetCookie(w, a.githubFlowCookie(r, "", -1))
	state := r.URL.Query().Get("state")
	if cookieErr != nil || state == "" || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(state)) != 1 || !a.githubFlows.take(state) {
		a.loginMessage(l, w, http.StatusBadRequest, "auth.not_verified.title", "auth.not_verified.text")
		return
	}
	code := r.URL.Query().Get("code")
	if r.URL.Query().Get("error") != "" || code == "" {
		a.loginMessage(l, w, http.StatusForbidden, "auth.github_failed.title", "auth.github_failed.text")
		return
	}
	ident, _ := a.prover.(forge.Identifier)
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	who, err := ident.Identify(ctx, code, a.joinBase(r)+githubLoginCallback)
	if err != nil || who.ID <= 0 {
		a.loginMessage(l, w, http.StatusBadGateway, "auth.github_failed.title", "auth.github_failed.text")
		return
	}
	account, ok := a.store.AccountByGitHubID(who.ID)
	if !ok {
		// Unknown, not verified or disabled look the same from outside.
		a.loginMessage(l, w, http.StatusForbidden, "auth.github_unknown.title", "auth.github_unknown.text")
		return
	}
	a.finishLogin(w, r, account)
}
