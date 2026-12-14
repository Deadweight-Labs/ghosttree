package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/collector"
	"github.com/Deadweight-Labs/ghosttree/internal/config"
	"github.com/Deadweight-Labs/ghosttree/internal/server"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// makeDefaultBranch lets the checkout know its default branch the way a clone
// does: origin/HEAD points at origin/<current branch>.
func makeDefaultBranch(t *testing.T, repo string) string {
	t.Helper()
	// A checkout of newRepo has nothing committed yet; one that has says so and goes on.
	_ = exec.Command("git", "-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "init").Run()
	out, err := exec.Command("git", "-C", repo, "symbolic-ref", "--short", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	branch := strings.TrimSpace(string(out))
	for _, args := range [][]string{
		{"update-ref", "refs/remotes/origin/" + branch, "HEAD"},
		{"symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/" + branch},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return branch
}

// REQ-433: the file list comes from a checkout of the default branch; no other
// checkout replaces it, and a refusal is not asked again at every session start.
func TestSessionStartReportsTheFileListOnlyFromTheDefaultBranch(t *testing.T) {
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	token, _ := st.AddPerson("alice")
	srv := httptest.NewServer(server.New(st))
	t.Cleanup(srv.Close)
	c := client.New(config.Config{ServerURL: srv.URL, Token: token})
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	stamp := filepath.Join(os.Getenv("XDG_STATE_HOME"), "ghosttree", "inventory", "github.com_test_repo.stamp")
	const project = "github.com/test/repo"

	repo := newRepo(t)
	gitCtx := collector.ResolveGitContext(repo)

	// No origin/HEAD: the default branch is unknown, so nothing is reported.
	reportInventoryIfDue(c, gitCtx)
	if got, _ := st.GhostInventoryOf(project); len(got.Entries) != 0 {
		t.Fatalf("a checkout of unknown default branch reported: %+v", got)
	}
	if _, err := reportGhostInventory(c, project, repo, gitCtx.Branch); err == nil {
		t.Fatal("--report must be refused where the default branch is unknown")
	}

	branch := makeDefaultBranch(t, repo)
	reportInventoryIfDue(c, collector.ResolveGitContext(repo))
	got, err := st.GhostInventoryOf(project)
	if err != nil || len(got.Entries) != 2 || got.Branch != branch {
		t.Fatalf("the default branch reports: %+v %v", got, err)
	}
	if b, err := os.ReadFile(stamp); err != nil || len(b) != 0 {
		t.Fatalf("a good report leaves an empty stamp: %q %v", b, err)
	}

	// The stamp holds a second report back for six hours.
	if err := st.PutGhostInventory(store.GhostInventory{Project: project, Branch: "main", Entries: []store.GhostInventoryEntry{{Path: "only.go", Drift: -1}}}); err != nil {
		t.Fatal(err)
	}
	reportInventoryIfDue(c, collector.ResolveGitContext(repo))
	if got, _ := st.GhostInventoryOf(project); len(got.Entries) != 1 {
		t.Fatalf("reported again within the stamp's time: %+v", got)
	}

	// Another branch never replaces the list.
	if err := os.Remove(stamp); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "checkout", "-q", "-b", "feat/x").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	reportInventoryIfDue(c, collector.ResolveGitContext(repo))
	if got, _ := st.GhostInventoryOf(project); len(got.Entries) != 1 || got.Branch != "main" {
		t.Fatalf("a feature branch replaced the project's list: %+v", got)
	}
}

// A server that refuses the list is asked once per stamp, and the refusal is
// told by ctx ghost status.
func TestARefusedFileListIsNotRetriedAtEverySessionStart(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ghosts/inventory" {
			calls.Add(1)
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	c := client.New(config.Config{ServerURL: srv.URL, Token: "t"})
	repo := newRepo(t)
	makeDefaultBranch(t, repo)

	for i := 0; i < 3; i++ {
		reportInventoryIfDue(c, collector.ResolveGitContext(repo))
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("the refused report was sent %d times, want once", n)
	}
	if msg := lastInventoryFailure("github.com/test/repo"); !strings.Contains(msg, "413") && !strings.Contains(msg, "too large") {
		t.Fatalf("the failure must be kept for ctx ghost status: %q", msg)
	}
}

func TestRelativePathsAreResolvedAgainstTheRepositoryRoot(t *testing.T) {
	repo := newRepo(t)
	t.Chdir(filepath.Join(repo, "internal", "store"))
	for typed, want := range map[string]string{
		"store.go":                       "internal/store/store.go",
		"../store/knowledge.go":          "internal/store/knowledge.go",
		"*.pb.go":                        "*.pb.go", // a glob is meant for the root
		"internal/store/store.go":        "internal/store/internal/store/store.go",
		filepath.Join(repo, "README.md"): "README.md",
	} {
		if got := repoRelative(repo, typed); got != want {
			t.Errorf("repoRelative(%q) = %q, want %q", typed, got, want)
		}
	}
}

// (d) A member's session start has nothing to report, and that is no failure
// for ctx ghost status to tell of.
func TestAMembersSessionStartReportsNothingAndComplainsOfNothing(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ghosts/inventory" {
			calls.Add(1)
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"error":"the file list is reported by a lead or the gardener"}`))
			return
		}
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	c := client.New(config.Config{ServerURL: srv.URL, Token: "t"})
	repo := newRepo(t)
	makeDefaultBranch(t, repo)
	for i := 0; i < 2; i++ {
		reportInventoryIfDue(c, collector.ResolveGitContext(repo))
	}
	if calls.Load() != 1 {
		t.Errorf("asked %d times", calls.Load())
	}
	if msg := lastInventoryFailure("github.com/test/repo"); msg != "" {
		t.Errorf("a 403 for a member is not a failure: %q", msg)
	}
	// ctx ghost status --report names the refusal.
	if _, err := reportGhostInventory(c, "github.com/test/repo", repo, collector.ResolveGitContext(repo).Branch); err == nil || !isForbidden(err) {
		t.Errorf("--report must show the 403: %v", err)
	}
}
