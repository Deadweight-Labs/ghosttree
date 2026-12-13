package workflow

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
)

// A file that changes lines but has no patch makes the diff incomplete: by the
// App's own mark, and by counts without any hunk. A removed file and a rename
// without changes are not.
func TestAFileWithoutAPatchMakesTheDiffIncomplete(t *testing.T) {
	hunk := "@@ -0,0 +1 @@\n+x\n"
	for name, c := range map[string]struct {
		diff string
		want bool
	}{
		"marked, large file":      {"--- big.go (modified, +40 -2)\n" + forge.NoPatchMarker + "\n--- a.go (added, +1 -0)\n" + hunk, true},
		"counts but no hunk":      {"--- big.go (modified, +40 -2)\n--- a.go (added, +1 -0)\n" + hunk, true},
		"only deletions, no hunk": {"--- big.go (modified, +0 -7)\n--- a.go (added, +1 -0)\n" + hunk, true},
		"binary file":             {"--- logo.png (added, +0 -0)\n--- a.go (added, +1 -0)\n" + hunk, false},
		"removed file, no patch":  {"--- old_test.go (removed, +0 -30)\n--- a.go (added, +1 -0)\n" + hunk, true},
		"removed, marked":         {"--- old_test.go (removed, +0 -30)\n" + forge.NoPatchMarker + "\n--- a.go (added, +1 -0)\n" + hunk, true},
		"removed file, patch":     {"--- old.go (removed, +0 -1)\n@@ -1 +0,0 @@\n-gone\n--- a.go (added, +1 -0)\n" + hunk, false},
		"removed, cut patch":      {"--- old.go (removed, +0 -3)\n@@ -1,3 +0,0 @@\n-gone\n--- a.go (added, +1 -0)\n" + hunk, true},
		"removed, empty":          {"--- old.go (removed, +0 -0)\n--- a.go (added, +1 -0)\n" + hunk, false},
		"rename without change":   {"--- new.go (renamed, +0 -0)\n--- a.go (added, +1 -0)\n" + hunk, false},
		"complete":                {"--- a.go (added, +1 -0)\n" + hunk, false},
		// The mark as content of a hunk is content, not a mark.
		"mark inside a hunk": {"--- a.go (added, +2 -0)\n@@ -0,0 +1,2 @@\n+(no patch)\n+y\n", false},
	} {
		if got := diffIncomplete(c.diff, parseDiff(c.diff)); got != c.want {
			t.Errorf("%s: incomplete=%v, want %v", name, got, c.want)
		}
	}
}

// The mark is what the App really writes for a file without a patch.
func TestTheAppMarksAFileWithoutAPatch(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"t"}`))
	})
	mux.HandleFunc("GET /repos/{o}/{r}/pulls/{n}/files", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"filename": "big.go", "status": "modified", "additions": 4000, "deletions": 3},
			{"filename": "logo.png", "status": "added", "additions": 0, "deletions": 0},
			{"filename": "old.go", "status": "removed", "additions": 0, "deletions": 9},
			{"filename": "a.go", "status": "added", "additions": 1, "deletions": 0, "patch": "@@ -0,0 +1 @@\n+x"},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	app := forge.NewGitHubApp(forge.AppConfig{AppID: 1, Slug: "s", PrivateKey: key, WebhookSecret: "x", ClientID: "i", ClientSecret: "c", WebBase: srv.URL, APIBase: srv.URL})
	d, err := app.PullRequestDiff(context.Background(), 5, "github.com/a/b", 7, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d, "--- big.go (modified, +4000 -3)\n"+forge.NoPatchMarker+"\n") || strings.Count(d, forge.NoPatchMarker) != 2 {
		t.Fatalf("diff:\n%s", d)
	}
	// big.go (changes, no patch) makes the diff incomplete; without it the rest is
	// whole: the removed file and the binary one are exceptions.
	if !diffIncomplete(d, parseDiff(d)) {
		t.Fatal("a diff with a file without patch is whole")
	}
	// The removed file without a patch is incomplete as well: a deleted test may
	// contradict a criterion.
	for _, gone := range []string{"--- big.go (modified, +4000 -3)\n" + forge.NoPatchMarker + "\n", "--- old.go (removed, +0 -9)\n" + forge.NoPatchMarker + "\n"} {
		only := strings.Replace(d, gone, "", 1)
		if !diffIncomplete(only, parseDiff(only)) {
			t.Fatalf("with one patchless file left the diff is whole:\n%s", only)
		}
	}
	whole := strings.Replace(strings.Replace(d, "--- big.go (modified, +4000 -3)\n"+forge.NoPatchMarker+"\n", "", 1), "--- old.go (removed, +0 -9)\n"+forge.NoPatchMarker+"\n", "", 1)
	if diffIncomplete(whole, parseDiff(whole)) {
		t.Fatal("a binary file made the diff incomplete")
	}
}
