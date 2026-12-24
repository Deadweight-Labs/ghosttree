package server

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/knref"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

var refLine = regexp.MustCompile(`^- KN-[1-9][0-9]* \[`)

// REQ-929: every line of knowledge an agent gets unasked starts with the number
// that opens the entry, and the briefing says once how.
func TestEveryDeliveredKnowledgeLineNamesItsNumber(t *testing.T) {
	entries := []store.Knowledge{
		{ID: 11, Type: "instruction", Title: "rule", Body: "b", Confidence: "verified"},
		{ID: 12, Type: "pitfall", Title: "project trap", Body: "b", Scope: scope.Axes{Project: "p"}, Confidence: "trusted"},
		{ID: 13, Type: "pitfall", Title: "machine trap", Body: "b", Scope: scope.Axes{Machine: "m"}, Confidence: "trusted"},
		{ID: 14, Type: "instruction", Title: "a member's rule", Body: "b", Person: "gus", Confidence: "trusted"},
	}
	standing := func(k store.Knowledge) store.Standing { return store.Standing{Name: "x", Binding: k.ID != 14} }
	full, _, _ := renderBootstrapWith(entries, 4000, false, 0, true, standing)
	lean, _, _ := renderLeanBootstrap(entries, "", standing)
	for name, out := range map[string]string{"full": full, "lean": lean} {
		lines := 0
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "- ") {
				lines++
				if !refLine.MatchString(l) {
					t.Errorf("%s: a line without its number: %q", name, l)
				}
			}
		}
		if want := map[string]int{"full": 4, "lean": 3}[name]; lines != want {
			t.Errorf("%s: %d lines, want %d:\n%s", name, lines, want, out)
		}
		if strings.Count(out, "knowledge_id=<n>") != 1 {
			t.Errorf("%s: the way to open an entry must be said once:\n%s", name, out)
		}
	}
}

func TestRelevantLineNamesItsNumber(t *testing.T) {
	f := newAffinityFixture(t)
	out := f.expect(t, "mia", 200, "GET", "/api/context/relevant?project="+accProject+"&machine=mia-box&q=zorblaxen", nil)
	if want := fmt.Sprintf("- %s [pitfall|", knref.Format(f.elsewhere)); !strings.Contains(out, want) {
		t.Errorf("no %q in:\n%s", want, out)
	}
}
