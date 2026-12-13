package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// restartable is a server on a database file that can be stopped and started
// again on the same file, like a rollout.
type restartable struct {
	t    *testing.T
	path string
	st   *store.Store
	srv  *httptest.Server
}

func newRestartable(t *testing.T) *restartable {
	t.Helper()
	r := &restartable{t: t, path: filepath.Join(t.TempDir(), "restart.db")}
	r.start()
	t.Cleanup(r.stop)
	return r
}

func (r *restartable) start() {
	r.t.Helper()
	st, err := store.Open(r.path)
	if err != nil {
		r.t.Fatal(err)
	}
	r.st = st
	r.srv = httptest.NewServer(New(st, testWebOptions...))
}

func (r *restartable) stop() {
	if r.srv != nil {
		r.srv.Close()
		r.srv = nil
	}
	if r.st != nil {
		_ = r.st.Close()
		r.st = nil
	}
}

func (r *restartable) restart() { r.stop(); r.start() }

func (r *restartable) status(c *http.Client, path string) int {
	r.t.Helper()
	resp := getURL(r.t, c, r.srv.URL+path)
	resp.Body.Close()
	return resp.StatusCode
}

// A session survives a restart of the server until it ends; it is stored as a
// hash, not as the cookie.
func TestSessionSurvivesServerRestart(t *testing.T) {
	r := newRestartable(t)
	token, err := r.st.AddPerson("alice")
	if err != nil {
		t.Fatal(err)
	}
	client := login(t, r.srv, token)
	cookie := client.Jar.Cookies(nil)[0]
	if got := r.status(client, "/ui/inbox"); got != http.StatusOK {
		t.Fatalf("before the restart: %d", got)
	}
	r.restart()
	if got := r.status(client, "/ui/inbox"); got != http.StatusOK {
		t.Fatalf("after the restart the session is gone: %d", got)
	}
	var plain int
	if err := r.st.DB().QueryRow(`SELECT count(*) FROM web_sessions WHERE id_hash=? OR principal LIKE '%'||?||'%'`, cookie.Value, cookie.Value).Scan(&plain); err != nil || plain != 0 {
		t.Fatalf("the cookie value is stored in plain text (rows %d, err %v)", plain, err)
	}
	var rows int
	if err := r.st.DB().QueryRow(`SELECT count(*) FROM web_sessions`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("stored sessions = %d, err %v", rows, err)
	}
}

// Signing out stays in force after a restart.
func TestSignOutHoldsAfterRestart(t *testing.T) {
	r := newRestartable(t)
	token, _ := r.st.AddPerson("alice")
	client := login(t, r.srv, token)
	csrf := csrfFor(client.Jar.Cookies(nil)[0].Value)
	resp := sameOriginPostForm(t, client, r.srv.URL+"/ui/logout", url.Values{"csrf_token": {csrf}})
	resp.Body.Close()
	if got := r.status(client, "/ui/inbox"); got != http.StatusSeeOther {
		t.Fatalf("after sign-out: %d", got)
	}
	r.restart()
	if got := r.status(client, "/ui/inbox"); got != http.StatusSeeOther {
		t.Fatalf("after sign-out and restart the old cookie works again: %d", got)
	}
}

// Revoking the token or every session of an account works at once and after a
// restart; a disabled account ends its sessions too.
func TestRevocationHoldsAcrossRestart(t *testing.T) {
	r := newRestartable(t)
	token, _ := r.st.AddPerson("alice")
	revoked := login(t, r.srv, token)
	r.restart()
	infos, err := r.st.ListTokens("alice")
	if err != nil || len(infos) == 0 {
		t.Fatalf("tokens %v, err %v", infos, err)
	}
	if got := r.status(revoked, "/ui/inbox"); got != http.StatusOK {
		t.Fatalf("session after the restart: %d", got)
	}
	for _, info := range infos {
		if err := r.st.RevokeToken(info.ID); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.status(revoked, "/ui/inbox"); got != http.StatusSeeOther {
		t.Fatalf("revoked token still signs in: %d", got)
	}
	r.restart()
	if got := r.status(revoked, "/ui/inbox"); got != http.StatusSeeOther {
		t.Fatalf("revoked token signs in after a restart: %d", got)
	}

	// Every session of the account.
	r2 := newRestartable(t)
	token, _ = r2.st.AddPerson("alice")
	dropped := login(t, r2.srv, token)
	other := login(t, r2.srv, token)
	if err := newSessions(r2.st).dropAccountExcept("person:1", client0(other)); err != nil {
		t.Fatal(err)
	}
	r2.restart()
	if got := r2.status(dropped, "/ui/inbox"); got != http.StatusSeeOther {
		t.Fatalf("a revoked session survives a restart: %d", got)
	}
	if got := r2.status(other, "/ui/inbox"); got != http.StatusOK {
		t.Fatalf("the kept session is gone after a restart: %d", got)
	}
	if err := newSessions(r2.st).dropAccount("person:1"); err != nil {
		t.Fatal(err)
	}
	if got := r2.status(other, "/ui/inbox"); got != http.StatusSeeOther {
		t.Fatalf("revoke of all sessions did not act at once: %d", got)
	}

	// A disabled account.
	r3 := newRestartable(t)
	token, _ = r3.st.AddPerson("alice")
	disabled := login(t, r3.srv, token)
	r3.restart()
	if _, err := r3.st.DB().Exec(`UPDATE persons SET state='disabled' WHERE name='alice'`); err != nil {
		t.Fatal(err)
	}
	if got := r3.status(disabled, "/ui/inbox"); got != http.StatusSeeOther {
		t.Fatalf("a disabled account keeps its session: %d", got)
	}
}

func client0(c *http.Client) string { return c.Jar.Cookies(nil)[0].Value }

// A session that ended is refused, also after a restart.
func TestExpiredSessionIsRefused(t *testing.T) {
	r := newRestartable(t)
	token, _ := r.st.AddPerson("alice")
	client := login(t, r.srv, token)
	if _, err := r.st.DB().Exec(`UPDATE web_sessions SET expires_at=?`, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if got := r.status(client, "/ui/inbox"); got != http.StatusSeeOther {
		t.Fatalf("expired session: %d", got)
	}
	r.restart()
	if got := r.status(client, "/ui/inbox"); got != http.StatusSeeOther {
		t.Fatalf("expired session after a restart: %d", got)
	}
}

// A session from a link of ctx web keeps its limits and its fixed end after a
// restart: it refuses a route that needs a real sign-in.
func TestLinkSessionStaysRestrictedAfterRestart(t *testing.T) {
	r := newRestartable(t)
	token, _ := r.st.AddPerson("alice")
	org, _ := r.st.CreateOrg("person:1", "Alpha", "alpha")
	jonas, _ := r.st.AddAccount("jonas", "", false)
	invite, _, _ := r.st.CreateInvitation("person:1", org.ID, "", store.OrgMember, time.Hour)
	if _, err := r.st.AcceptInvitation(jonas.ID, invite); err != nil {
		t.Fatal(err)
	}
	_ = token
	code, _, err := r.st.IssueMemberLoginLink("person:1", org.ID, jonas.ID)
	if err != nil {
		t.Fatal(err)
	}
	client := noRedirect()
	resp := sameOriginPostForm(t, client, r.srv.URL+"/ui/login/code", url.Values{"code": {code}})
	resp.Body.Close()
	client.Jar = cookieJar{cookies: resp.Cookies()}
	r.restart()
	csrf := csrfFor(client0(client))
	proofRoute := ""
	for pattern, rule := range linkRules {
		method, path, _ := strings.Cut(pattern, " ")
		if method == http.MethodPost && rule == linkProof && !strings.Contains(path, "{") {
			proofRoute = path
			break
		}
	}
	if proofRoute == "" {
		t.Fatal("no proof route")
	}
	resp = sameOriginPostForm(t, client, r.srv.URL+proofRoute, url.Values{"csrf_token": {csrf}})
	page := body(t, resp)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(page, `href="/ui/login?relogin=1`) {
		t.Fatalf("link session after a restart on %s: %d, want 403 with a way to sign in again", proofRoute, resp.StatusCode)
	}
	ws, ok := r.st.WebSession(client0(client))
	if !ok || !ws.Link {
		t.Fatalf("stored session: %+v, found %v", ws, ok)
	}
	if left := time.Until(ws.Expires); left > linkSessionMaxAge || left < linkSessionMaxAge-time.Minute {
		t.Fatalf("a link session lasts %v, want about %v", left, linkSessionMaxAge)
	}
}
