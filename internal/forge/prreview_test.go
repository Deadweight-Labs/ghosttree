package forge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// REQ-838: the check run can be written as running (no conclusion) and then
// updated to its verdict.
func TestACheckRunCanBeWrittenAsRunningAndUpdated(t *testing.T) {
	f := newFakeDetails(t)
	var bodies []map[string]any
	mux := f.srv.Config.Handler.(*http.ServeMux)
	mux.HandleFunc("POST /repos/{o}/{r}/check-runs", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":7}`))
	})
	mux.HandleFunc("PATCH /repos/{o}/{r}/check-runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		_, _ = w.Write([]byte(`{"id":7}`))
	})
	app := f.app()
	id, err := app.PublishCheckRun(context.Background(), 5, "github.com/a/b", detailSHA, CheckRun{Name: "ghosttree Review", Title: "running", Conclusion: CheckInProgress}, 0)
	if err != nil || id != 7 {
		t.Fatalf("running: %d %v", id, err)
	}
	if _, has := bodies[0]["conclusion"]; has || bodies[0]["status"] != "in_progress" || bodies[0]["head_sha"] != detailSHA {
		t.Fatalf("a running check run has a status and no conclusion: %+v", bodies[0])
	}
	if _, err := app.PublishCheckRun(context.Background(), 5, "github.com/a/b", detailSHA, CheckRun{Name: "ghosttree Review", Title: "done", Conclusion: CheckFailure}, 7); err != nil {
		t.Fatal(err)
	}
	if bodies[1]["status"] != "completed" || bodies[1]["conclusion"] != "failure" {
		t.Fatalf("the verdict: %+v", bodies[1])
	}
}

// The comment and the review of the bot need Pull requests: write; the comment
// is added once and updated afterwards; a missing right is ErrPermissionMissing.
func TestTheBotCommentIsAddedOnceAndThenUpdated(t *testing.T) {
	f := newFakeDetails(t)
	type call struct{ method, path, body, event string }
	var calls []call
	mux := f.srv.Config.Handler.(*http.ServeMux)
	record := func(w http.ResponseWriter, r *http.Request, status int, reply string) {
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		calls = append(calls, call{r.Method, r.URL.Path, b["body"], b["event"]})
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}
	patchStatus := http.StatusOK
	mux.HandleFunc("POST /repos/{o}/{r}/issues/{n}/comments", func(w http.ResponseWriter, r *http.Request) { record(w, r, http.StatusCreated, `{"id":31}`) })
	mux.HandleFunc("PATCH /repos/{o}/{r}/issues/comments/{id}", func(w http.ResponseWriter, r *http.Request) {
		if patchStatus != http.StatusOK {
			http.Error(w, "gone", patchStatus)
			return
		}
		record(w, r, http.StatusOK, `{"id":31}`)
	})
	mux.HandleFunc("POST /repos/{o}/{r}/pulls/{n}/reviews", func(w http.ResponseWriter, r *http.Request) { record(w, r, http.StatusOK, `{"id":55}`) })
	app := f.app()
	ctx := context.Background()
	id, err := app.UpsertPullComment(ctx, 5, "github.com/a/b", 7, "first", 0)
	if err != nil || id != 31 || calls[0].method != "POST" || !strings.Contains(calls[0].body, CommentMarker) || !strings.Contains(calls[0].body, "first") {
		t.Fatalf("add: %d %v %+v", id, err, calls)
	}
	id, err = app.UpsertPullComment(ctx, 5, "github.com/a/b", 7, "second", 31)
	if err != nil || id != 31 || calls[1].method != "PATCH" || calls[1].path != "/repos/a/b/issues/comments/31" {
		t.Fatalf("update: %d %v %+v", id, err, calls)
	}
	// A comment that was deleted on GitHub is added again.
	patchStatus = http.StatusNotFound
	if id, err = app.UpsertPullComment(ctx, 5, "github.com/a/b", 7, "third", 31); err != nil || id != 31 || calls[len(calls)-1].method != "POST" {
		t.Fatalf("deleted comment: %d %v %+v", id, err, calls)
	}
	rid, err := app.SubmitPullReview(ctx, 5, "github.com/a/b", 7, detailSHA, ReviewRequestChanges, "blocked")
	if err != nil || rid != 55 || calls[len(calls)-1].event != ReviewRequestChanges || calls[len(calls)-1].path != "/repos/a/b/pulls/7/reviews" {
		t.Fatalf("review: %d %v %+v", rid, err, calls)
	}
	for _, key := range f.tokenReq {
		if key != "pull_requests" {
			t.Errorf("the token asked for %q, not for pull requests only", key)
		}
	}
	if _, err := app.SubmitPullReview(ctx, 5, "github.com/a/b", 7, detailSHA, "COMMENT", "x"); err == nil {
		t.Error("a verdict that is none was accepted")
	}
	if _, err := app.SubmitPullReview(ctx, 5, "github.com/a/b", 7, "nothex", ReviewApprove, "x"); err == nil {
		t.Error("a sha that is not hexadecimal was accepted")
	}

	// Without the right nothing is sent, and the caller is told.
	f2 := newFakeDetails(t)
	f2.refuse["pull_requests"] = http.StatusUnprocessableEntity
	f2.srv.Config.Handler.(*http.ServeMux).HandleFunc("POST /repos/{o}/{r}/issues/{n}/comments", func(http.ResponseWriter, *http.Request) {
		t.Error("a comment was sent without the right")
	})
	if _, err := f2.app().UpsertPullComment(ctx, 5, "github.com/a/b", 7, "x", 0); !errors.Is(err, ErrPermissionMissing) {
		t.Fatalf("without the right: %v", err)
	}
	f3 := newFakeDetails(t)
	f3.srv.Config.Handler.(*http.ServeMux).HandleFunc("POST /repos/{o}/{r}/pulls/{n}/reviews", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Resource not accessible by integration", http.StatusForbidden)
	})
	if _, err := f3.app().SubmitPullReview(ctx, 5, "github.com/a/b", 7, detailSHA, ReviewApprove, "x"); !errors.Is(err, ErrPermissionMissing) {
		t.Fatalf("forbidden: %v", err)
	}
}
