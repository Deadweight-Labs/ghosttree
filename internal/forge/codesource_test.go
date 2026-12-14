package forge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const codeHead = "bbbbbbb2222222222222222222222222222222bb"

// fakeCode is a GitHub with a default branch and a few files.
type fakeCode struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	tokens []string
	paths  []string
}

func newFakeCode(t *testing.T) *fakeCode {
	f := &fakeCode{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Permissions map[string]string `json:"permissions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var keys []string
		for k, v := range body.Permissions {
			keys = append(keys, k+"="+v)
		}
		f.mu.Lock()
		f.tokens = append(f.tokens, strings.Join(sortedStrings(keys), ","))
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "itok-code"})
	})
	record := func(r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.RequestURI())
		f.mu.Unlock()
	}
	mux.HandleFunc("GET /repos/{o}/{r}", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		_ = json.NewEncoder(w).Encode(map[string]string{"default_branch": "dev"})
	})
	mux.HandleFunc("GET /repos/{o}/{r}/branches/{b}", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		_ = json.NewEncoder(w).Encode(map[string]any{"commit": map[string]string{"sha": strings.ToUpper(codeHead)}})
	})
	mux.HandleFunc("GET /repos/{o}/{r}/contents/{path...}", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		switch r.PathValue("path") {
		case "a/b.go":
			text := "package b\n"
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "file", "encoding": "base64", "size": len(text), "sha": "ABC123",
				"content": base64.StdEncoding.EncodeToString([]byte(text))})
		case "a":
			_, _ = w.Write([]byte(`[{"type":"file","name":"b.go"}]`))
		default:
			http.NotFound(w, r)
		}
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeCode) app() *GitHubApp {
	return NewGitHubApp(AppConfig{AppID: 77, Slug: "s", PrivateKey: appKey(f.t), WebhookSecret: "x", ClientID: "i", ClientSecret: "c", WebBase: f.srv.URL, APIBase: f.srv.URL})
}

// The default branch and its commit come from the repository, with the contents
// right and nothing else.
func TestDefaultBranchHeadNamesTheBranchAndItsCommit(t *testing.T) {
	f := newFakeCode(t)
	branch, sha, err := f.app().DefaultBranchHead(context.Background(), 5, "github.com/Alpha/App")
	if err != nil || branch != "dev" || sha != codeHead {
		t.Fatalf("%q %q %v", branch, sha, err)
	}
	if len(f.tokens) != 1 || f.tokens[0] != "contents=read" {
		t.Fatalf("tokens = %v", f.tokens)
	}
	if _, _, err := f.app().DefaultBranchHead(context.Background(), 5, "not-a-repo"); err == nil {
		t.Fatal("a repository that is none was asked")
	}
}

// A file comes back with its text and its blob; a path that is none, a directory
// and a path that tries to leave the tree are "not there".
func TestFileAtReadsAFileAndSaysMissingForAnythingElse(t *testing.T) {
	f := newFakeCode(t)
	app := f.app()
	content, blob, err := app.FileAt(context.Background(), 5, "github.com/alpha/app", codeHead, "a/b.go")
	if err != nil || string(content) != "package b\n" || blob != "abc123" {
		t.Fatalf("%q %q %v", content, blob, err)
	}
	if len(f.paths) != 1 || f.paths[0] != "/repos/alpha/app/contents/a/b.go?ref="+codeHead {
		t.Fatalf("paths = %v", f.paths)
	}
	for _, p := range []string{"a/missing.go", "a", "../etc/passwd", "a//b.go", "a/../b.go", ""} {
		if _, _, err := app.FileAt(context.Background(), 5, "github.com/alpha/app", codeHead, p); !errors.Is(err, ErrFileMissing) {
			t.Errorf("%q: %v", p, err)
		}
	}
	if _, _, err := app.FileAt(context.Background(), 5, "github.com/alpha/app", "main", "a/b.go"); err == nil || errors.Is(err, ErrFileMissing) {
		t.Fatalf("a branch name where a commit is needed: %v", err)
	}
}
