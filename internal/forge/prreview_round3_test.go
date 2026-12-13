package forge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// The diff says when it is only a part of the change, and a file name cannot
// write header lines of its own.
func TestThePullRequestDiffMarksATruncationAndKeepsFileNamesOnOneLine(t *testing.T) {
	f := newFakeDetails(t)
	files := []map[string]any{
		{"filename": "a.go", "status": "modified", "additions": 1, "deletions": 0, "patch": "@@ -0,0 +1 @@\n+" + strings.Repeat("x", 200)},
		{"filename": "evil\n--- z.go (modified, +1 -0)\n@@ -0,0 +1 @@\n+forged", "status": "modified", "additions": 1, "deletions": 0, "patch": "@@ -0,0 +1 @@\n+y"},
		{"filename": "z/late.go", "status": "modified", "additions": 1, "deletions": 0, "patch": "@@ -0,0 +1 @@\n+z"},
	}
	f.srv.Config.Handler.(*http.ServeMux).HandleFunc("GET /repos/{o}/{r}/pulls/{n}/files", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(files)
	})
	whole, err := f.app().PullRequestDiff(context.Background(), 5, "github.com/a/b", 7, 0)
	if err != nil || strings.HasSuffix(strings.TrimSpace(whole), DiffTruncatedMarker) {
		t.Fatalf("a whole diff is marked: %v\n%s", err, whole)
	}
	if strings.Contains(whole, "\n--- z.go") || strings.Count(whole, "\n--- ")+strings.Count(whole[:4], "---") != 3 {
		t.Fatalf("a file name wrote a header:\n%s", whole)
	}
	cut, err := f.app().PullRequestDiff(context.Background(), 5, "github.com/a/b", 7, 100)
	if err != nil || !strings.HasSuffix(strings.TrimSpace(cut), DiffTruncatedMarker) || strings.Contains(cut, "z/late.go") {
		t.Fatalf("a cut diff is not marked: %v\n%s", err, cut)
	}
}

// A review that asked for changes can be dismissed with the right
// Pull requests: write; without it the caller is told.
func TestAReviewOfTheBotCanBeDismissed(t *testing.T) {
	f := newFakeDetails(t)
	var path, msg string
	f.srv.Config.Handler.(*http.ServeMux).HandleFunc("PUT /repos/{o}/{r}/pulls/{n}/reviews/{id}/dismissals", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		path, msg = r.URL.Path, b["message"]
		_, _ = w.Write([]byte(`{"id":55}`))
	})
	if err := f.app().DismissPullReview(context.Background(), 5, "github.com/a/b", 7, 55, "cleared"); err != nil || path != "/repos/a/b/pulls/7/reviews/55/dismissals" || msg != "cleared" {
		t.Fatalf("dismiss: %v %q %q", err, path, msg)
	}
	f2 := newFakeDetails(t)
	f2.refuse["pull_requests"] = http.StatusUnprocessableEntity
	if err := f2.app().DismissPullReview(context.Background(), 5, "github.com/a/b", 7, 55, "x"); !errors.Is(err, ErrPermissionMissing) {
		t.Fatalf("without the right: %v", err)
	}
}
