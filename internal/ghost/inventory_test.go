package ghost

import (
	"os/exec"
	"strings"
	"testing"
	"time"
)

func gitIn(t *testing.T, repo string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// The inventory is the tracked files with their blobs, and a file that differs
// from the version a decision was made on says by how much.
func TestInventoryListsTrackedFilesWithBlobAndDrift(t *testing.T) {
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q")
	old := write(t, repo, "a.go", strings.Repeat("line\n", 10))
	same := write(t, repo, "b.go", "package b\n")
	write(t, repo, "c.go", "package c\n")
	write(t, repo, "untracked.go", "x\n")
	write(t, repo, ".ghosttree/tree/a.md", "mirror\n")
	gitIn(t, repo, "add", "a.go", "b.go", "c.go")
	gitIn(t, repo, "commit", "-q", "-m", "one")
	// a.go changes by two of ten lines (one removed, one added) after the decision.
	write(t, repo, "a.go", strings.Repeat("line\n", 9)+"changed\n")
	gitIn(t, repo, "add", "a.go")
	gitIn(t, repo, "commit", "-q", "-m", "two")

	got, err := BuildInventory(repo, map[string]string{"a.go": old, "b.go": same}, 100, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]int{}
	for _, e := range got {
		byPath[e.Path] = e.Drift
		if e.GitBlob == "" {
			t.Errorf("%s has no blob", e.Path)
		}
	}
	if len(got) != 3 {
		t.Fatalf("untracked files and the mirror must not be listed: %+v", got)
	}
	if byPath["b.go"] != 0 {
		t.Errorf("an unchanged file has no drift: %d", byPath["b.go"])
	}
	if d := byPath["a.go"]; d <= 0 || d > 100 {
		t.Errorf("a changed file measures its drift: %d", d)
	}
	if byPath["c.go"] != -1 {
		t.Errorf("a file nothing was decided about has nothing to drift from: %d", byPath["c.go"])
	}
}

// Past the cap of measured files, or the deadline, the rest is "changed, extent unknown".
func TestInventoryStopsMeasuringAtItsBudget(t *testing.T) {
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q")
	old := map[string]string{}
	for _, n := range []string{"a.go", "b.go", "c.go"} {
		old[n] = write(t, repo, n, "one\ntwo\n")
	}
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "one")
	for _, n := range []string{"a.go", "b.go", "c.go"} {
		write(t, repo, n, "one\ntwo\nthree\n")
	}
	gitIn(t, repo, "add", ".")
	measured := func(maxDiffs int, deadline time.Time) int {
		got, err := BuildInventory(repo, old, maxDiffs, deadline)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range got {
			if e.Drift >= 0 {
				n++
			}
		}
		return n
	}
	if n := measured(2, time.Now().Add(time.Minute)); n != 2 {
		t.Errorf("a cap of two measured %d", n)
	}
	if n := measured(10, time.Now().Add(-time.Second)); n != 0 {
		t.Errorf("a passed deadline measured %d", n)
	}
}
