package main

import (
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"strings"
	"testing"
)

// REQ-833: the wishes of a session are read by the workflow block
// ghosttree/intake; the old mode of the distiller says so and submits nothing.
func TestDistillSessionsRequestsModeIsGone(t *testing.T) {
	code, out := runCtx("distill-sessions", "--requests", "--submit", "--db", t.TempDir()+"/x.db")
	if code != 2 || !strings.Contains(out, "ghosttree/intake") {
		t.Fatalf("code %d, output %q", code, out)
	}
}

// Batches of the old mode may still be running: --requests together with
// --collect goes on to collect them, with a notice, and never submits.
func TestDistillSessionsRequestsWithCollectStillCollects(t *testing.T) {
	code, out := runCtx("distill-sessions", "--requests", "--submit", "--collect", "--db", t.TempDir()+"/x.db")
	if code == 2 {
		t.Fatalf("--collect was refused: %q", out)
	}
	if !strings.Contains(out, "only collecting finished batches, nothing is submitted") {
		t.Fatalf("no notice: %q", out)
	}
	if strings.Contains(out, "submitted batch") {
		t.Fatalf("a batch was submitted: %q", out)
	}
}

// REQ-837: as the system workflow the distiller works only where an owner
// switched it on; with no switch anywhere it says so before it asks for a
// model, and submits nothing.
func TestDistillSessionsAsWorkflowIsOffWithoutASwitch(t *testing.T) {
	t.Setenv("GHOSTTREE_LLM_CONFIG", t.TempDir()+"/absent.json")
	_, out := runCtx("distill-sessions", "--workflow", "--submit", "--collect", "--db", t.TempDir()+"/x.db")
	if !strings.Contains(out, "switched off for every namespace") || strings.Contains(out, "submitted batch") {
		t.Fatalf("output %q", out)
	}
}

func TestBudgetAllowsBatchesUpToTheTotalOfAPass(t *testing.T) {
	for _, c := range []struct {
		total, spent, next float64
		want               bool
	}{{0, 99, 99, true}, {5, 0, 5, true}, {5, 3, 2, true}, {5, 3, 2.01, false}, {5, 5, 0.01, false}} {
		if got := budgetAllows(c.total, c.spent, c.next); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

// Batches of projects whose namespace did not switch the distiller on are
// collected, but leave no run.
func TestDistillRecorderRecordsOnlySwitchedOnProjects(t *testing.T) {
	d := &distillRecorder{runs: map[string]*store.DistillRun{}, allowed: map[string]bool{"github.com/a/on": true}}
	d.run("github.com/a/on").Sessions++
	d.run("github.com/a/off").Sessions++
	if len(d.runs) != 1 || d.runs["github.com/a/on"].Sessions != 1 {
		t.Fatalf("runs = %+v", d.runs)
	}
}
