package server

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/ghost"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func TestAGuestSeesTotalsAndShareAndNothingElse(t *testing.T) {
	f := accessAPI(t, true)
	f.expect(t, "mia", 200, "POST", "/api/ghosts/inventory", store.GhostInventory{Project: accProject, Branch: "secret/branch", Entries: []store.GhostInventoryEntry{
		{Path: "internal/secret/x.go", GitBlob: "a", Drift: -1}, {Path: "b.go", GitBlob: "b", Drift: -1}}})
	q := "?project=" + url.QueryEscape(accProject)

	body := f.expect(t, "gus", 200, "GET", "/api/ghosts/coverage"+q, nil)
	for _, leak := range []string{"secret", "internal", "b.go", "branch"} {
		if strings.Contains(body, leak) {
			t.Errorf("the guest answer names %q: %s", leak, body)
		}
	}
	var cov ghost.CoverageAnswer
	if err := json.Unmarshal([]byte(body), &cov); err != nil {
		t.Fatal(err)
	}
	if cov.Totals.Total != 2 || len(cov.Children) != 0 || cov.Branch != "" {
		t.Errorf("guest coverage = %+v", cov)
	}
	// The directories cannot be walked through the counters either.
	if code, _ := f.call(t, "gus", "GET", "/api/ghosts/coverage"+q+"&prefix=internal", nil); code != 403 {
		t.Errorf("a guest asked for a prefix: %d", code)
	}
	// A member gets the same data with the directories and the branch.
	if err := json.Unmarshal([]byte(f.expect(t, "mia", 200, "GET", "/api/ghosts/coverage"+q, nil)), &cov); err != nil {
		t.Fatal(err)
	}
	if len(cov.Children) != 2 || cov.Branch != "secret/branch" {
		t.Errorf("member coverage = %+v", cov)
	}
}

// A real repository is some thousand files: that is more than the default body
// limit of one MiB and must still arrive.
func TestALargeFileListIsAcceptedAndALongPathIsNot(t *testing.T) {
	f := accessAPI(t, true)
	var entries []store.GhostInventoryEntry
	for i := 0; i < 12000; i++ {
		entries = append(entries, store.GhostInventoryEntry{Path: fmt.Sprintf("internal/pkg%d/some_file_with_a_long_name_%d.go", i%50, i), GitBlob: strings.Repeat("a", 40), Drift: -1})
	}
	f.expect(t, "mia", 200, "POST", "/api/ghosts/inventory", store.GhostInventory{Project: accProject, Entries: entries})
	if inv, _ := f.st.GhostInventoryOf(accProject); len(inv.Entries) != 12000 {
		t.Fatalf("stored %d of 12000", len(inv.Entries))
	}
	long := store.GhostInventory{Project: accProject, Entries: []store.GhostInventoryEntry{{Path: strings.Repeat("a/", 600) + "x.go", GitBlob: "b", Drift: -1}}}
	if code, _ := f.call(t, "mia", "POST", "/api/ghosts/inventory", long); code != 400 {
		t.Errorf("a 1200 character path: %d, want 400", code)
	}
}

func TestExemptionPatternsAreCheckedAsPathsAndAWideOneIsForALead(t *testing.T) {
	f := accessAPI(t, true)
	var entries []store.GhostInventoryEntry
	for i := 0; i < 30; i++ {
		entries = append(entries, store.GhostInventoryEntry{Path: fmt.Sprintf("a%d.go", i), GitBlob: "b", Drift: -1})
	}
	entries = append(entries, store.GhostInventoryEntry{Path: "README.md", GitBlob: "r", Drift: -1})
	f.expect(t, "mia", 200, "POST", "/api/ghosts/inventory", store.GhostInventory{Project: accProject, Entries: entries})
	post := func(who string, in ghost.ExemptionRequest) (int, string) {
		in.Project = accProject
		if in.Kind == "" {
			in.Kind = store.ExemptPermanent
		}
		if in.Reason == "" {
			in.Reason = "because"
		}
		return f.call(t, who, "POST", "/api/ghosts/exemptions", in)
	}

	// Segments with .. and the ghost tree itself are no paths; neither is a pattern too long.
	for _, p := range []string{"../etc/passwd", "a/../b", ".ghosttree/tree/x.md", strings.Repeat("a", 257), "a\nb"} {
		if code, _ := post("mia", ghost.ExemptionRequest{Pattern: p}); code != 400 {
			t.Errorf("pattern %q: %d, want 400", p, code)
		}
	}
	// A temporary exemption is for one file.
	if code, _ := post("mia", ghost.ExemptionRequest{Pattern: "*.go", Kind: store.ExemptTemporary, ExpiresAt: "2099-01-01T00:00:00Z"}); code != 400 {
		t.Errorf("a temporary glob: %d, want 400", code)
	}
	// *.go covers 30 of 31 files: a member does not decide that, a lead does.
	if code, body := post("mia", ghost.ExemptionRequest{Pattern: "*.go"}); code != 403 || !strings.Contains(body, "30 of 31") {
		t.Errorf("a member set a pattern for 30 of 31 files: %d %s", code, body)
	}
	var made struct{ ID, Affected int64 }
	code, body := post("lena", ghost.ExemptionRequest{Pattern: "*.go"})
	if code != 200 {
		t.Fatalf("a lead sets it: %d %s", code, body)
	}
	if err := json.Unmarshal([]byte(body), &made); err != nil || made.Affected != 30 {
		t.Errorf("the answer names the files affected: %s", body)
	}
	// A narrow one is a member's business, and the list shows what each covers.
	if code, _ := post("mia", ghost.ExemptionRequest{Pattern: "README.md"}); code != 200 {
		t.Errorf("a single file: %d", code)
	}
	var list []store.GhostExemption
	if err := json.Unmarshal([]byte(f.expect(t, "mia", 200, "GET", "/api/ghosts/exemptions?project="+url.QueryEscape(accProject)+"&limit=2", nil)), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("the limit of the list: %d", len(list))
	}
	for _, e := range list {
		if e.Pattern == "*.go" && e.Affected != 30 || e.Pattern == "README.md" && e.Affected != 1 {
			t.Errorf("affected of %s = %d", e.Pattern, e.Affected)
		}
	}
}

// A read writes nothing: the starting list counts before the first write
// without being stored, and the first write stores it.
func TestReadingTheCoverageDoesNotSeedTheStartingList(t *testing.T) {
	f := accessAPI(t, true)
	q := "?project=" + url.QueryEscape(accProject)
	f.expect(t, "mia", 200, "GET", "/api/ghosts/coverage"+q, nil)
	f.expect(t, "mia", 200, "GET", "/api/ghosts/exemptions"+q, nil)
	if seeded, _ := f.st.GhostExemptionsSeeded(accProject); seeded {
		t.Fatal("a GET seeded the project")
	}
	var list []store.GhostExemption
	if err := json.Unmarshal([]byte(f.expect(t, "mia", 200, "GET", "/api/ghosts/exemptions"+q, nil)), &list); err != nil || len(list) == 0 {
		t.Fatalf("before the first write the starting list is shown: %v %v", list, err)
	}
	f.expect(t, "mia", 200, "POST", "/api/ghosts/inventory", store.GhostInventory{Project: accProject, Entries: []store.GhostInventoryEntry{{Path: "go.sum", GitBlob: "a", Drift: -1}}})
	if seeded, _ := f.st.GhostExemptionsSeeded(accProject); !seeded {
		t.Fatal("the first file list did not seed the project")
	}
}

func TestACoverageListSaysWhenItWasCut(t *testing.T) {
	f := accessAPI(t, true)
	var entries []store.GhostInventoryEntry
	for i := 0; i < coverageListMax+5; i++ {
		entries = append(entries, store.GhostInventoryEntry{Path: fmt.Sprintf("d/f%d.go", i), GitBlob: "b", Drift: -1})
	}
	f.expect(t, "mia", 200, "POST", "/api/ghosts/inventory", store.GhostInventory{Project: accProject, Entries: entries})
	var cov ghost.CoverageAnswer
	if err := json.Unmarshal([]byte(f.expect(t, "mia", 200, "GET", "/api/ghosts/coverage?project="+url.QueryEscape(accProject)+"&state=missing", nil)), &cov); err != nil {
		t.Fatal(err)
	}
	if len(cov.Paths) != coverageListMax || !cov.Truncated {
		t.Errorf("paths %d truncated %v", len(cov.Paths), cov.Truncated)
	}
	var short ghost.CoverageAnswer
	if err := json.Unmarshal([]byte(f.expect(t, "mia", 200, "GET", "/api/ghosts/coverage?project="+url.QueryEscape(accProject), nil)), &short); err != nil || short.Truncated {
		t.Errorf("a short answer is not truncated: %v", short.Truncated)
	}
}
