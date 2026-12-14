package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/collector"
	"github.com/Deadweight-Labs/ghosttree/internal/config"
	"github.com/Deadweight-Labs/ghosttree/internal/server"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-433: a session start reports the file list when the server has none, and
// a checkout that cannot say it is the default branch never replaces a list.
func TestSessionStartReportsTheFileListOnlyWhereItBelongs(t *testing.T) {
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	token, _ := st.AddPerson("alice")
	srv := httptest.NewServer(server.New(st))
	t.Cleanup(srv.Close)
	c := client.New(config.Config{ServerURL: srv.URL, Token: token})
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	repo := newRepo(t) // on master, no origin/HEAD: the default branch is unknown
	gitCtx := collector.ResolveGitContext(repo)
	const project = "github.com/test/repo"

	reportInventoryIfDue(c, gitCtx)
	got, err := st.GhostInventoryOf(project)
	if err != nil || len(got.Entries) != 2 {
		t.Fatalf("nothing reported yet, so this checkout reports: %+v %v", got, err)
	}
	stamp := filepath.Join(os.Getenv("XDG_STATE_HOME"), "ghosttree", "inventory", "github.com_test_repo.stamp")
	if _, err := os.Stat(stamp); err != nil {
		t.Fatalf("the report leaves a stamp so the next start does not repeat it: %v", err)
	}

	// The stamp holds it back for six hours.
	if err := st.PutGhostInventory(store.GhostInventory{Project: project, Branch: "main", Entries: []store.GhostInventoryEntry{{Path: "only.go", Drift: -1}}}); err != nil {
		t.Fatal(err)
	}
	reportInventoryIfDue(c, gitCtx)
	if got, _ := st.GhostInventoryOf(project); len(got.Entries) != 1 {
		t.Fatalf("reported again within the stamp's time: %+v", got)
	}
	// Without the stamp, a checkout that cannot say it is the default branch
	// still leaves the list the server has.
	if err := os.Remove(stamp); err != nil {
		t.Fatal(err)
	}
	reportInventoryIfDue(c, gitCtx)
	if got, _ := st.GhostInventoryOf(project); len(got.Entries) != 1 || got.Branch != "main" {
		t.Fatalf("a checkout of unknown branch replaced the project's list: %+v", got)
	}
}
