package main

import (
	"strings"
	"testing"
)

// REQ-833: the wishes of a session are read by the workflow block
// ghosttree/intake; the old mode of the distiller says so and does nothing.
func TestDistillSessionsRequestsModeIsGone(t *testing.T) {
	code, out := runCtx("distill-sessions", "--requests", "--submit", "--db", t.TempDir()+"/x.db")
	if code != 2 || !strings.Contains(out, "ghosttree/intake") {
		t.Fatalf("code %d, output %q", code, out)
	}
}
