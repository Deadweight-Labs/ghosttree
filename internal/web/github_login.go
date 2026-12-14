package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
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
//   - It is off unless the operator switches it on (WithGitHubLogin), it stays
//     off where an identity provider is configured unless a second option allows
//     it next to the provider, and it needs the callback address registered with
//     the GitHub App.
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
)

// WithGitHubLogin switches the sign-in with GitHub on. It stays unavailable
// until the server also has GitHub credentials that can say who somebody is.
// Where an identity provider (OIDC) is configured it stays off all the same: the
// provider is where the operator's access policy lives (second factor, who may
// sign in at all, offboarding), and a second way in beside it would go around
// that. Only WithGitHubLoginAlongsideOIDC adds it to the provider.
func WithGitHubLogin(on bool) Option { return func(a *app) { a.githubLogin = on } }

// WithGitHubLoginAlongsideOIDC is the explicit second switch that lets the
// sign-in with GitHub exist next to an identity provider.
func WithGitHubLoginAlongsideOIDC(on bool) Option { return func(a *app) { a.githubWithOIDC = on } }

// githubLoginReady: switched on, the prover can identify a person, and no
// identity provider stands in the way (or the operator said so, twice).
func (a *app) githubLoginReady() bool {
	_, ok := a.prover.(forge.Identifier)
	return a.githubLogin && ok && a.sourceReady() && (a.oidc == nil || a.githubWithOIDC)
}

// githubLoginFlows makes and checks the states of started sign-ins. A state is
// signed, not stored: it carries its expiry and a random part, and an HMAC with
// a key that lives in this process. Starting a flow therefore takes no memory, and
// a flood of starts cannot push a legitimate sign-in out. The state is also in
// the cookie of the browser that started it, and the callback needs both to be
// the same. Only the states that were used are remembered, until they expire.
type githubLoginFlows struct {
	key  []byte
	used *usedStates
	now  func() time.Time
}

func newGitHubLoginFlows() *githubLoginFlows {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic("web: no randomness for the GitHub sign-in")
	}
	return &githubLoginFlows{key: key, used: newUsedStates(), now: time.Now}
}

func (f *githubLoginFlows) sign(payload string) string {
	m := hmac.New(sha256.New, f.key)
	m.Write([]byte("ghosttree github login v1|" + payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (f *githubLoginFlows) start() (string, error) {
	nonce, err := randomToken()
	if err != nil {
		return "", err
	}
	payload := strconv.FormatInt(f.now().Add(githubFlowTTL).Unix(), 10) + "." + nonce
	return payload + "." + f.sign(payload), nil
}

// take uses a state up: true once, and only for a state this server signed that
// has not expired.
func (f *githubLoginFlows) take(state string) bool {
	i := strings.LastIndexByte(state, '.')
	if i < 0 || len(state) > 128 {
		return false
	}
	payload, sig := state[:i], state[i+1:]
	if subtle.ConstantTimeCompare([]byte(sig), []byte(f.sign(payload))) != 1 {
		return false
	}
	exp, _, ok := strings.Cut(payload, ".")
	unix, err := strconv.ParseInt(exp, 10, 64)
	if !ok || err != nil {
		return false
	}
	expires := time.Unix(unix, 0)
	now := f.now()
	if now.After(expires) {
		return false
	}
	return f.used.use(state, now, expires)
}

func (a *app) githubFlowCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	// Secure unless this very request is known to be plain HTTP (a local
	// development server without TLS or a trusted proxy): the page is served over
	// HTTPS everywhere else.
	c := &http.Cookie{Name: githubFlowCookie, Value: value, Path: githubLoginPath, HttpOnly: true,
		Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: maxAge}
	if !a.secureCookies(r) {
		c.Secure = false
	}
	return c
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
