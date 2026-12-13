package main

import (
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
