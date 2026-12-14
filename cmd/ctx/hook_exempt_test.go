package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/collector"
	"github.com/Deadweight-Labs/ghosttree/internal/config"
	"github.com/Deadweight-Labs/ghosttree/internal/ghost"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-433: the hook asks for a description or a reasoned exemption, stays quiet
// where someone decided already, and brings the old reason where the decision
// has ended.
func TestTheHintOffersAnExemptionAndKnowsWhatWasDecided(t *testing.T) {
	text := func(note ghost.PathCoverage) string {
		got, _ := renderGhostDeliveryNoted(nil, nil, true, false, "a.go", 0, note)
		return got
	}
	missing := text(ghost.PathCoverage{State: ghost.StateMissing})
	for _, want := range []string{"describe_file", "exempt_file", "a.go"} {
		if !strings.Contains(missing, want) {
			t.Errorf("a missing description must offer both ways, lacks %q: %s", want, missing)
		}
	}
	if got := text(ghost.PathCoverage{State: ghost.StateExempt, ExemptKind: store.ExemptPermanent, Reason: "generated"}); got != "" {
		t.Errorf("an exempt path must not be asked for a description: %q", got)
	}
	ended := text(ghost.PathCoverage{State: ghost.StateMissing, Expired: true, Why: "changed", ExemptKind: store.ExemptTemporary, Reason: "being rewritten"})
	for _, want := range []string{"being rewritten", "no longer holds", "describe_file", "exempt_file"} {
		if !strings.Contains(ended, want) {
			t.Errorf("an ended exemption must bring its old reason and both ways, lacks %q: %s", want, ended)
		}
	}
	// Reading never asks.
	if got, _ := renderGhostDeliveryNoted(nil, nil, false, false, "a.go", 0, ghost.PathCoverage{}); got != "" {
		t.Errorf("reading must stay silent: %q", got)
	}
}

func TestExemptionNoteFollowsTheServersDecisions(t *testing.T) {
	var list []store.GhostExemption
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/ghosts/exemptions" || r.URL.Query().Get("path") != "gen/a.go" {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(list)
	}))
	defer srv.Close()
	withConfig(t, srv.URL)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	gitCtx := collector.ResolveGitContext(newRepo(t))

	note := func() ghost.PathCoverage { return exemptionNote(cfg, gitCtx, "gen/a.go", "blob-now", 10) }

	if n := note(); n.State != "" {
		t.Errorf("no decision, no note: %+v", n)
	}
	list = []store.GhostExemption{{Pattern: "gen/**", Kind: store.ExemptPermanent, Reason: "generated"}}
	if n := note(); n.State != ghost.StateExempt || n.Reason != "generated" {
		t.Errorf("permanent exemption: %+v", n)
	}
	list = []store.GhostExemption{{Pattern: "gen/a.go", Kind: store.ExemptTemporary, Reason: "wip", ExpiresAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}}
	if n := note(); !n.Expired || n.Why != "expired" || n.Reason != "wip" {
		t.Errorf("expired exemption: %+v", n)
	}
	list = []store.GhostExemption{{Pattern: "gen/a.go", Kind: store.ExemptPermanent, Reason: "taken back", RevokedAt: "2026-12-01T00:00:00Z"}}
	if n := note(); n.State == ghost.StateExempt {
		t.Errorf("a revoked exemption does not hold: %+v", n)
	}
}
