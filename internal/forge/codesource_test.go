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
		record(r)
		_ = json.NewEncoder(w).Encode(map[string]any{"commit": map[string]any{"sha": strings.ToUpper(codeHead), "commit": map[string]any{"committer": map[string]string{"date": "2026-12-01T10:00:00Z"}}}})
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
		case "link":
			_, _ = w.Write([]byte(`{"type":"symlink","target":"a/b.go"}`))
		case "vendor/mod":
			_, _ = w.Write([]byte(`{"type":"submodule","submodule_git_url":"https://example.invalid/x.git"}`))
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
// right and nothing else; a named branch is asked by name and when it was made is
// returned.
func TestBranchHeadNamesTheBranchItsCommitAndItsTime(t *testing.T) {
	f := newFakeCode(t)
	branch, sha, at, err := f.app().BranchHead(context.Background(), 5, "github.com/Alpha/App", "")
	if err != nil || branch != "dev" || sha != codeHead || at.Year() != 2026 {
		t.Fatalf("%q %q %v %v", branch, sha, at, err)
	}
	if len(f.tokens) != 1 || f.tokens[0] != "contents=read" {
		t.Fatalf("tokens = %v", f.tokens)
	}
	if branch, _, _, err = f.app().BranchHead(context.Background(), 5, "github.com/alpha/app", "feat/x"); err != nil || branch != "feat/x" {
		t.Fatalf("%q %v", branch, err)
	}
	if f.paths[len(f.paths)-1] != "/repos/alpha/app/branches/feat%2Fx" {
		t.Fatalf("paths = %v", f.paths)
	}
	if _, _, _, err := f.app().BranchHead(context.Background(), 5, "not-a-repo", ""); err == nil {
		t.Fatal("a repository that is none was asked")
	}
}

// A file comes back with its text and its blob. Nothing at the path is "missing";
// a directory, a symbolic link and a submodule EXIST and have no blob; a path no
// repository can have is refused, which is not "missing" either.
func TestFileAtReadsAFileAndTellsMissingFromExistingWithoutABlob(t *testing.T) {
	f := newFakeCode(t)
	app := f.app()
	content, blob, err := app.FileAt(context.Background(), 5, "github.com/alpha/app", codeHead, "a/b.go")
	if err != nil || string(content) != "package b\n" || blob != "abc123" {
		t.Fatalf("%q %q %v", content, blob, err)
	}
	if len(f.paths) != 1 || f.paths[0] != "/repos/alpha/app/contents/a/b.go?ref="+codeHead {
		t.Fatalf("paths = %v", f.paths)
	}
	if _, _, err := app.FileAt(context.Background(), 5, "github.com/alpha/app", codeHead, "a/missing.go"); !errors.Is(err, ErrFileMissing) {
		t.Fatalf("missing: %v", err)
	}
	for _, p := range []string{"a", "link", "vendor/mod"} {
		if _, _, err := app.FileAt(context.Background(), 5, "github.com/alpha/app", codeHead, p); !errors.Is(err, ErrNotAFile) {
			t.Errorf("%q exists and is no file: %v", p, err)
		}
	}
	for _, p := range []string{"../etc/passwd", "a//b.go", "a/../b.go", ""} {
		if _, _, err := app.FileAt(context.Background(), 5, "github.com/alpha/app", codeHead, p); !errors.Is(err, ErrBadPath) {
			t.Errorf("%q: %v", p, err)
		}
	}
	if _, _, err := app.FileAt(context.Background(), 5, "github.com/alpha/app", "main", "a/b.go"); err == nil || errors.Is(err, ErrFileMissing) {
		t.Fatalf("a branch name where a commit is needed: %v", err)
	}
}
