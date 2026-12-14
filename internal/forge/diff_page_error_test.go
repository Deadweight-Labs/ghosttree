package forge

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// A page that fails after the first one does not throw the pages read away: they
// come back with the truncation marker.
func TestAFailingLaterPageReturnsThePagesReadAsCut(t *testing.T) {
	f := newFakeDetails(t)
	f.srv.Config.Handler.(*http.ServeMux).HandleFunc("GET /repos/{o}/{r}/pulls/{n}/files", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") != "1" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		files := make([]map[string]any, 100)
		for i := range files {
			files[i] = map[string]any{"filename": "f.go", "status": "modified", "additions": 1, "deletions": 0, "patch": "@@ -0,0 +1 @@\n+x"}
		}
		_ = json.NewEncoder(w).Encode(files)
	})
	d, err := f.app().PullRequestDiff(context.Background(), 5, "github.com/a/b", 7, 0)
	if err != nil || !strings.HasSuffix(strings.TrimSpace(d), DiffTruncatedMarker) || !strings.Contains(d, "--- f.go") {
		t.Fatalf("%v\n%.200s", err, d)
	}
}
