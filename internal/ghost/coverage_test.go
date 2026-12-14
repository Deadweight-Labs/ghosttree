package ghost

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func TestMatchPattern(t *testing.T) {
	for _, c := range []struct {
		pattern, path string
		want          bool
	}{
		{"go.sum", "go.sum", true},
		{"go.sum", "tools/go.sum", true}, // a name without a slash matches anywhere
		{"*.lock", "web/yarn.lock", true},
		{"*.lock", "web/lockfile.go", false},
		{"vendor/**", "vendor/x/y.go", true},
		{"vendor/**", "internal/vendoring/x.go", false}, // not a string prefix
		{"**/testdata/**", "internal/a/testdata/in.json", true},
		{"**/testdata/**", "testdata/in.json", true},
		{"**/testdata/**", "internal/testdata.go", false},
		{"internal/gen", "internal/gen/a.go", true}, // a directory takes what is below
		{"internal/gen", "internal/generated.go", false},
		{"cmd/*.go", "cmd/main.go", true},
		{"cmd/*.go", "cmd/sub/main.go", false}, // * stays within one segment
		{"*_gen.go", "a/b_gen.go", true},
		{"", "a.go", false},
	} {
		if got := MatchPattern(c.pattern, c.path); got != c.want {
			t.Errorf("MatchPattern(%q, %q) = %v, want %v", c.pattern, c.path, got, c.want)
		}
	}
}

// The starting list must hide the things nobody describes and no source file.
func TestStartingExemptionsHideNoSourceFile(t *testing.T) {
	covered := func(p string) bool {
		for _, d := range DefaultExemptions() {
			if MatchPattern(d.Pattern, p) {
				return true
			}
		}
		return false
	}
	for _, p := range []string{"go.sum", "web/package-lock.json", "a/x.pb.go", "internal/store/testdata/a.json", "vendor/x/y.go", "docs/logo.png", "yarn.lock"} {
		if !covered(p) {
			t.Errorf("%s should be exempt from the start", p)
		}
	}
	for _, p := range []string{"internal/store/store.go", "internal/vendoring/v.go", "docs/generated-tokens.md", "cmd/ctx/main.go", "README.md", "Makefile", "internal/testing.go"} {
		if covered(p) {
			t.Errorf("%s is source and must not be exempt from the start", p)
		}
	}
}

var covNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

func state(t *testing.T, in CoverageInput) map[string]PathCoverage {
	t.Helper()
	out := map[string]PathCoverage{}
	for _, p := range DeriveCoverage(in, covNow) {
		out[p.Path] = p
	}
	return out
}

func TestEveryPathHasADerivedState(t *testing.T) {
	got := state(t, CoverageInput{
		Inventory: []store.GhostInventoryEntry{
			{Path: "fresh.go", GitBlob: "b1", Drift: 0},
			{Path: "small.go", GitBlob: "b2", Drift: 10},
			{Path: "big.go", GitBlob: "b3", Drift: 80},
			{Path: "gone.go", GitBlob: "b4", Drift: -1},
			{Path: "go.sum", GitBlob: "b5", Drift: -1},
			{Path: "none.go", GitBlob: "b6", Drift: -1},
		},
		Ghosts: []store.GhostFile{
			{Path: "fresh.go", GitBlob: "b1", Description: "d"}, {Path: "small.go", GitBlob: "old", Description: "d"}, {Path: "big.go", GitBlob: "old", Description: "d"},
			{Path: "gone.go", GitBlob: "old", Description: "d"}, {Path: "internal", Kind: "dir"},
		},
		Exemptions: []store.GhostExemption{{Pattern: "go.sum", Kind: store.ExemptPermanent, Reason: "lockfile", Person: "robin"}},
	})
	want := map[string]string{"fresh.go": StateDescribed, "small.go": StateDescribed, "big.go": StateStale,
		"gone.go": StateStale, "go.sum": StateExempt, "none.go": StateMissing}
	for p, s := range want {
		if got[p].State != s {
			t.Errorf("%s = %q, want %q", p, got[p].State, s)
		}
	}
	if e := got["go.sum"]; e.ExemptKind != store.ExemptPermanent || e.Reason != "lockfile" || e.Person != "robin" {
		t.Errorf("an exempt path carries kind, reason and author: %+v", e)
	}
}

func TestATemporaryExemptionEndsAndTheOldReasonStays(t *testing.T) {
	inv := func(blob string, drift int) []store.GhostInventoryEntry {
		return []store.GhostInventoryEntry{{Path: "wip.go", GitBlob: blob, Drift: drift}}
	}
	ex := func(e store.GhostExemption) []store.GhostExemption {
		e.Pattern, e.Kind, e.Reason, e.GitBlob = "wip.go", store.ExemptTemporary, "being rewritten", "v1"
		return []store.GhostExemption{e}
	}
	for name, c := range map[string]struct {
		in      CoverageInput
		state   string
		expired bool
		why     string
	}{
		"holds on the same file":     {CoverageInput{Inventory: inv("v1", 0), Exemptions: ex(store.GhostExemption{})}, StateExempt, false, ""},
		"holds on a small change":    {CoverageInput{Inventory: inv("v2", 5), Exemptions: ex(store.GhostExemption{})}, StateExempt, false, ""},
		"ends on a marked change":    {CoverageInput{Inventory: inv("v2", 60), Exemptions: ex(store.GhostExemption{})}, StateMissing, true, "changed"},
		"ends on an unknown change":  {CoverageInput{Inventory: inv("v2", -1), Exemptions: ex(store.GhostExemption{})}, StateMissing, true, "changed"},
		"ends at its date":           {CoverageInput{Inventory: inv("v1", 0), Exemptions: ex(store.GhostExemption{ExpiresAt: "2026-12-14T00:00:00Z"})}, StateMissing, true, "expired"},
		"holds before its date":      {CoverageInput{Inventory: inv("v1", 0), Exemptions: ex(store.GhostExemption{ExpiresAt: "2026-12-15T00:00:00Z"})}, StateExempt, false, ""},
		"ends with its request":      {CoverageInput{Inventory: inv("v1", 0), Exemptions: ex(store.GhostExemption{RequestID: 9}), Requests: map[int64]string{9: "done"}}, StateMissing, true, "request"},
		"holds while it is open":     {CoverageInput{Inventory: inv("v1", 0), Exemptions: ex(store.GhostExemption{RequestID: 9}), Requests: map[int64]string{9: "open"}}, StateExempt, false, ""},
		"a dropped request ends too": {CoverageInput{Inventory: inv("v1", 0), Exemptions: ex(store.GhostExemption{RequestID: 9}), Requests: map[int64]string{9: "dropped"}}, StateMissing, true, "request"},
	} {
		p := state(t, c.in)["wip.go"]
		if p.State != c.state || p.Expired != c.expired || p.Why != c.why {
			t.Errorf("%s: %+v, want state %s expired %v why %q", name, p, c.state, c.expired, c.why)
		}
		if c.expired && (p.Reason != "being rewritten" || p.ExemptKind != store.ExemptTemporary) {
			t.Errorf("%s: the old reason must stay with the open path: %+v", name, p)
		}
	}
}

func TestAPermanentExemptionHoldsThroughChangesAndAGhostWins(t *testing.T) {
	got := state(t, CoverageInput{
		Inventory:  []store.GhostInventoryEntry{{Path: "gen/a.go", GitBlob: "z", Drift: 100}, {Path: "gen/b.go", GitBlob: "z", Drift: -1}},
		Ghosts:     []store.GhostFile{{Path: "gen/b.go", GitBlob: "z", Description: "d"}},
		Exemptions: []store.GhostExemption{{Pattern: "gen/**", Kind: store.ExemptPermanent, Reason: "generated"}},
	})
	if got["gen/a.go"].State != StateExempt {
		t.Errorf("a permanent exemption ends with a change: %+v", got["gen/a.go"])
	}
	if got["gen/b.go"].State != StateDescribed {
		t.Errorf("a written description counts before an exemption: %+v", got["gen/b.go"])
	}
}

func TestANothingToSayReviewIsATemporaryExemptionBoundToTheFile(t *testing.T) {
	inv := func(blob string, drift int) CoverageInput {
		return CoverageInput{Inventory: []store.GhostInventoryEntry{{Path: "a.go", GitBlob: blob, Drift: drift}},
			Reviews: []store.GhostReview{{Path: "a.go", GitBlob: "v1", Person: "mia"}}}
	}
	if p := state(t, inv("v1", 0))["a.go"]; p.State != StateExempt || p.ExemptKind != store.ExemptTemporary || p.Person != "mia" {
		t.Errorf("reviewed, unchanged: %+v", p)
	}
	if p := state(t, inv("v2", 70))["a.go"]; p.State != StateMissing || !p.Expired {
		t.Errorf("reviewed, then changed markedly: %+v", p)
	}
}

func TestSummarizeCountsPerDirectoryAndState(t *testing.T) {
	paths := []PathCoverage{
		{Path: "README.md", State: StateDescribed},
		{Path: "internal/a/x.go", State: StateDescribed},
		{Path: "internal/a/y.go", State: StateStale},
		{Path: "internal/b/z.go", State: StateMissing},
		{Path: "internal/b/old.go", State: StateMissing, Expired: true, ExemptKind: store.ExemptTemporary},
		{Path: "internal/go.sum", State: StateExempt, ExemptKind: store.ExemptPermanent},
		{Path: "internal/w.go", State: StateExempt, ExemptKind: store.ExemptTemporary},
	}
	all, kids := Summarize(paths, "")
	if all.Total != 7 || all.Described != 2 || all.Stale != 1 || all.Missing != 2 || all.Expired != 1 || all.ExemptPermanent != 1 || all.ExemptTemporary != 1 {
		t.Fatalf("totals = %+v", all)
	}
	if len(kids) != 2 || kids[0].Path != "internal" || kids[0].Kind != "dir" || kids[1].Path != "README.md" || kids[1].State != StateDescribed {
		t.Fatalf("children (directories first) = %+v", kids)
	}
	in, kids := Summarize(paths, "internal")
	if in.Total != 6 || len(kids) != 4 || kids[0].Path != "internal/a" || kids[0].Totals.Stale != 1 {
		t.Fatalf("internal = %+v %+v", in, kids)
	}
	// Stale files are described but wrong: they do not count as dealt with.
	if got := in.Share(); got != (1+1+1)*100/6 {
		t.Errorf("share = %d", got)
	}
}

func TestAnEmptyDescriptionIsNoDescription(t *testing.T) {
	got := state(t, CoverageInput{
		Inventory: []store.GhostInventoryEntry{{Path: "a.go", GitBlob: "b", Drift: 0}},
		Ghosts:    []store.GhostFile{{Path: "a.go", GitBlob: "b", Description: "  \n"}},
	})
	if got["a.go"].State != StateMissing {
		t.Errorf("a blank description counts as described: %+v", got["a.go"])
	}
}

func TestCleanPathIsOneCheckForEveryWayIn(t *testing.T) {
	for _, bad := range []string{"", "..", "a/../b", "../x", "a/./b", "a//b", ".ghosttree", ".ghosttree/tree/a.md", "a\\b", "a\x00b", "a\nb", strings.Repeat("a", MaxPatternLen+1)} {
		if got, err := CleanPath(bad, MaxPatternLen); err == nil {
			t.Errorf("CleanPath(%q) = %q, want an error", bad, got)
		}
	}
	for in, want := range map[string]string{"/a/b/": "a/b", " cmd/*.go ": "cmd/*.go", "**/testdata/**": "**/testdata/**", "a..b/c": "a..b/c"} {
		if got, err := CleanPath(in, MaxPatternLen); err != nil || got != want {
			t.Errorf("CleanPath(%q) = %q %v, want %q", in, got, err, want)
		}
	}
	for _, broad := range []string{"**", "*", "**/*", "*/**", ".", "/"} {
		if !IsBroadPattern(broad) {
			t.Errorf("%q names every file", broad)
		}
	}
	if IsBroadPattern("*.go") || IsBroadPattern("a/**") {
		t.Error("a pattern with a name is not broad")
	}
}

func TestWhatAMemberMayExemptAndWhatAListPauses(t *testing.T) {
	var big []string
	for i := 0; i < 60; i++ {
		big = append(big, fmt.Sprintf("src/s%d.go", i))
	}
	big = append(big, "config.go", "deep/er/config.go", "Makefile", "docs/one.md")
	small := []string{"config.go", "a/config.go", "main.go"}
	for name, c := range map[string]struct {
		pattern string
		paths   []string
		wide    bool
	}{
		"single rooted file, no list":       {"cmd/main.go", nil, false},
		"a bare name, no list":              {"Makefile", nil, true},
		"glob, no list":                     {"cmd/*.go", nil, true},
		"a bare name hits every depth":      {"config.go", small, true}, // also a/config.go
		"a bare name hits every depth, big": {"config.go", big, true},
		"a bare name that is one file":      {"main.go", small, false},
		"rooted path":                       {"deep/er/config.go", big, false},
		"glob over many":                    {"*.go", big, true},
		"rooted glob over one file":         {"docs/*.md", big, false},
		"rooted glob over many":             {"src/*.go", big, true},
		"directory":                         {"src", big, true},
		"glob, small list":                  {"a/*.go", small, true},
	} {
		if got := WideForMember(c.pattern, c.paths); got != c.wide {
			t.Errorf("%s: WideForMember(%q) = %v, want %v", name, c.pattern, got, c.wide)
		}
	}
	// The share on a usable list: 12 of 64 files is under a fifth, 13 is over.
	var pats []string
	for i := 0; i < 13; i++ {
		pats = append(pats, fmt.Sprintf("src/s%d.go", i))
	}
	if MembersCoverTooMuch(pats[:12], big) || !MembersCoverTooMuch(pats, big) {
		t.Error("the cap is a fifth of the list (12 of 64 fine, 13 not)")
	}
	// A small list has no share, so an absolute cap holds.
	var many []string
	for i := 0; i <= MemberMaxSmallList; i++ {
		many = append(many, fmt.Sprintf("d/f%d.go", i))
	}
	if MembersCoverTooMuch(many[:MemberMaxSmallList], small) || !MembersCoverTooMuch(many, small) || !MembersCoverTooMuch(many, nil) {
		t.Errorf("at most %d exemptions of members while the list is small", MemberMaxSmallList)
	}
	ex := []store.GhostExemption{ // newest first
		{ID: 3, Pattern: "src/s2.go"}, {ID: 2, Pattern: "src/*.go"}, {ID: 1, Pattern: "docs/a.md", ByLead: true}, {ID: 4, Pattern: "go.sum", Default: true},
	}
	got := PauseMembersExemptions(ex, big)
	if got[2] != true || got[3] != false || len(got) != 2 {
		t.Errorf("only members' own exemptions are judged, oldest first: %v", got)
	}
}
