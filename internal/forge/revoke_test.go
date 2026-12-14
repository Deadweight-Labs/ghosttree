package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// revokeGitHub is a GitHub that records the revocations of user tokens.
type revokeGitHub struct {
	srv     *httptest.Server
	mu      sync.Mutex
	revoked []string
	asUser  string
	asPass  string
	scopes  []string
}

func newRevokeGitHub(t *testing.T) *revokeGitHub {
	t.Helper()
	f := &revokeGitHub{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("code") != "good" {
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "bad_verification_code"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "utok"})
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"login":"octocat","id":583231}`))
	})
	mux.HandleFunc("GET /user/memberships/orgs", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	})
	mux.HandleFunc("GET /user/installations", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"installations":[]}`))
	})
	mux.HandleFunc("DELETE /applications/{client}/token", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Token string `json:"access_token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		user, pass, _ := r.BasicAuth()
		f.mu.Lock()
		f.revoked = append(f.revoked, body.Token)
		f.asUser, f.asPass = user, pass
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *revokeGitHub) tokens() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.revoked...)
}

// AC-613.8: the token of the person lives for one call. Afterwards GitHub is
// told to forget it (DELETE /applications/{client_id}/token), whatever the call
// was for: who someone is, or which organizations they administer.
func TestTheUserTokenIsRevokedAfterEveryUseOfIt(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(f *revokeGitHub) error{
		"oauth identify": func(f *revokeGitHub) error {
			_, err := NewGitHub(Config{ClientID: "Iv1.oauth", ClientSecret: "shh", WebBase: f.srv.URL, APIBase: f.srv.URL}).Identify(ctx, "good", "http://x/cb")
			return err
		},
		"oauth prove (organization flow)": func(f *revokeGitHub) error {
			_, err := NewGitHub(Config{ClientID: "Iv1.oauth", ClientSecret: "shh", WebBase: f.srv.URL, APIBase: f.srv.URL}).Prove(ctx, "good", "http://x/cb")
			return err
		},
		"app identify": func(f *revokeGitHub) error {
			app := NewGitHubApp(AppConfig{AppID: 77, Slug: "gt", PrivateKey: appKey(t), ClientID: "Iv1.oauth", ClientSecret: "shh", WebBase: f.srv.URL, APIBase: f.srv.URL})
			_, err := app.Identify(ctx, "good", "http://x/cb")
			return err
		},
		"app prove (organization flow)": func(f *revokeGitHub) error {
			app := NewGitHubApp(AppConfig{AppID: 77, Slug: "gt", PrivateKey: appKey(t), ClientID: "Iv1.oauth", ClientSecret: "shh", WebBase: f.srv.URL, APIBase: f.srv.URL})
			_, err := app.Prove(ctx, "good", "http://x/cb")
			return err
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			f := newRevokeGitHub(t)
			if err := run(f); err != nil {
				t.Fatal(err)
			}
			got := f.tokens()
			if len(got) != 1 || got[0] != "utok" {
				t.Fatalf("the token must be revoked once: %v", got)
			}
			if f.asUser != "Iv1.oauth" || f.asPass != "shh" {
				t.Fatalf("the revocation signs in as the app: %q", f.asUser)
			}
		})
	}
}

func TestARefusedCodeRevokesNothingAndAFailingRevocationChangesNothing(t *testing.T) {
	f := newRevokeGitHub(t)
	gh := NewGitHub(Config{ClientID: "Iv1.oauth", ClientSecret: "shh", WebBase: f.srv.URL, APIBase: f.srv.URL})
	if _, err := gh.Identify(context.Background(), "forged", "http://x/cb"); err == nil {
		t.Fatal("a refused code is an error")
	}
	if len(f.tokens()) != 0 {
		t.Fatal("there is no token to revoke")
	}
	// GitHub being down for the revocation does not undo the answer.
	f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/login/oauth/access_token"):
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "utok"})
		case r.URL.Path == "/user":
			_, _ = w.Write([]byte(`{"login":"octocat","id":583231}`))
		default:
			http.Error(w, "down", http.StatusBadGateway)
		}
	})
	who, err := gh.Identify(context.Background(), "good", "http://x/cb")
	if err != nil || who.ID != 583231 {
		t.Fatalf("a failing revocation must not fail the identification: %+v %v", who, err)
	}
}

func TestTheLinkFlowAsksForNoScope(t *testing.T) {
	gh := NewGitHub(Config{ClientID: "id", ClientSecret: "shh"})
	if u := gh.AuthorizeURL("s", "https://gt.example/cb"); !strings.Contains(u, "scope=read%3Aorg") {
		t.Fatalf("the organization flow of the OAuth app asks for read:org: %s", u)
	}
	link := gh.AuthorizeLinkURL("s", "https://gt.example/cb")
	if strings.Contains(link, "scope") || !strings.Contains(link, "state=s") || !strings.Contains(link, "client_id=id") {
		t.Fatalf("the link flow asks for no scope: %s", link)
	}
	var _ LinkAuthorizer = gh
	var _ LinkAuthorizer = &GitHubApp{}
}

func TestAFailedRevocationLeavesADebugLineWithoutTheToken(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusBadGateway) }))
	defer srv.Close()
	revokeUserToken(context.Background(), srv.Client(), srv.URL, "Iv1.x", "shh", "SECRET-TOKEN")
	out := buf.String()
	if !strings.Contains(out, "github_token_revoke_failed") || strings.Contains(out, "SECRET-TOKEN") || strings.Contains(out, "shh") {
		t.Fatalf("log: %q", out)
	}
}
