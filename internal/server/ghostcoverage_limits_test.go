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
	f.expect(t, "lena", 200, "POST", "/api/ghosts/inventory", store.GhostInventory{Project: accProject, Branch: "secret/branch", Entries: []store.GhostInventoryEntry{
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
	f.expect(t, "lena", 200, "POST", "/api/ghosts/inventory", store.GhostInventory{Project: accProject, Entries: entries})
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
	f.expect(t, "lena", 200, "POST", "/api/ghosts/inventory", store.GhostInventory{Project: accProject, Entries: entries})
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
	f.expect(t, "lena", 200, "POST", "/api/ghosts/inventory", store.GhostInventory{Project: accProject, Entries: []store.GhostInventoryEntry{{Path: "go.sum", GitBlob: "a", Drift: -1}}})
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
	f.expect(t, "lena", 200, "POST", "/api/ghosts/inventory", store.GhostInventory{Project: accProject, Entries: entries})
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

func listOf(n int, name func(i int) string) store.GhostInventory {
	inv := store.GhostInventory{Project: accProject}
	for i := 0; i < n; i++ {
		inv.Entries = append(inv.Entries, store.GhostInventoryEntry{Path: name(i), GitBlob: "b", Drift: -1})
	}
	return inv
}

func exemptBy(t *testing.T, f *accessAPIFixture, who, pattern string) int {
	t.Helper()
	code, _ := f.call(t, who, "POST", "/api/ghosts/exemptions", ghost.ExemptionRequest{Project: accProject, Pattern: pattern, Kind: store.ExemptPermanent, Reason: "because"})
	return code
}

// (a) Where the list says too little, a member names single files and nothing
// that could be a directory or a kind of file; with a usable list, a glob that
// covers a fifth and a directory are for a lead.
func TestAMemberNamesSingleFilesWhereTheListSaysTooLittle(t *testing.T) {
	f := accessAPI(t, true)
	// No list at all: the member cannot report one (see below) and cannot
	// exempt by pattern either.
	for _, p := range []string{"*.go", "**/*.md", "internal", "Makefile", "docs/*"} {
		if code := exemptBy(t, f, "mia", p); code != 403 {
			t.Errorf("no list, %q: %d, want 403", p, code)
		}
	}
	if code := exemptBy(t, f, "mia", "cmd/main.go"); code != 200 {
		t.Errorf("no list, a single file: %d", code)
	}
	// A list of three files is a list that says nothing.
	f.expect(t, "lena", 200, "POST", "/api/ghosts/inventory", store.GhostInventory{Project: accProject, Entries: []store.GhostInventoryEntry{
		{Path: "a.go", GitBlob: "b", Drift: -1}, {Path: "v1.0/b.go", GitBlob: "b", Drift: -1}, {Path: "README.md", GitBlob: "b", Drift: -1}}})
	for _, p := range []string{"*.pb.go", "v1.0"} {
		if code := exemptBy(t, f, "mia", p); code != 403 {
			t.Errorf("small list, %q: %d, want 403", p, code)
		}
	}
	if code := exemptBy(t, f, "mia", "README.md"); code != 200 {
		t.Errorf("small list, a single file: %d", code)
	}

	// A usable list: 60 files, 50 of them Go, 5 in pkg/, 3 Markdown.
	f.expect(t, "lena", 200, "POST", "/api/ghosts/inventory", listOf(60, func(i int) string {
		switch {
		case i < 5:
			return fmt.Sprintf("pkg/f%d.txt", i)
		case i < 8:
			return fmt.Sprintf("docs/d%d.md", i)
		}
		return fmt.Sprintf("src/s%d.go", i)
	}))
	if code := exemptBy(t, f, "mia", "*.go"); code != 403 {
		t.Errorf("a glob over most of the list: %d, want 403", code)
	}
	if code := exemptBy(t, f, "mia", "pkg"); code != 403 {
		t.Errorf("a directory: %d, want 403", code)
	}
	if code := exemptBy(t, f, "mia", "*.md"); code != 403 {
		t.Errorf("a bare glob hits every depth: %d, want 403", code)
	}
	if code := exemptBy(t, f, "mia", "docs/d5.md"); code != 200 {
		t.Errorf("a rooted single file: %d, want 200", code)
	}
	if code := exemptBy(t, f, "mia", "src/s20.go"); code != 200 {
		t.Errorf("a single file: %d", code)
	}
	if code := exemptBy(t, f, "lena", "*.go"); code != 200 {
		t.Errorf("a lead: %d", code)
	}
}

// (c) Many small exemptions of members add up to a wide one.
func TestMembersTogetherCoverOnlyAFifth(t *testing.T) {
	f := accessAPI(t, true)
	f.expect(t, "lena", 200, "POST", "/api/ghosts/inventory", listOf(100, func(i int) string { return fmt.Sprintf("src/s%d.go", i) }))
	for i := 0; i < 20; i++ {
		if code := exemptBy(t, f, "mia", fmt.Sprintf("src/s%d.go", i)); code != 200 {
			t.Fatalf("file %d: %d", i, code)
		}
	}
	if code := exemptBy(t, f, "mia", "src/s20.go"); code != 403 {
		t.Errorf("the 21st of 100 files: %d, want 403", code)
	}
	// Another member's count with it; a lead is not held to the cap.
	if code := exemptBy(t, f, "rex", "src/s21.go"); code != 403 {
		t.Errorf("another member past the cap: %d, want 403", code)
	}
	if code := exemptBy(t, f, "lena", "src/s20.go"); code != 200 {
		t.Errorf("a lead past the cap: %d", code)
	}
	// What a lead set does not count against the members.
	if code := exemptBy(t, f, "mia", "src/s5.go"); code != 200 {
		t.Errorf("replacing her own decision: %d", code)
	}
}

// (b) A new list judges the members' exemptions again: too wide now means
// paused, shown to the lead, and not counted; a lead sets it again to keep it.
func TestANewFileListPausesWhatHasBecomeTooWide(t *testing.T) {
	f := accessAPI(t, true)
	q := "?project=" + url.QueryEscape(accProject)
	mixed := listOf(60, func(i int) string {
		if i < 3 {
			return fmt.Sprintf("docs/d%d.md", i)
		}
		return fmt.Sprintf("src/s%d.go", i)
	})
	f.expect(t, "lena", 200, "POST", "/api/ghosts/inventory", mixed)
	if code := exemptBy(t, f, "mia", "docs/d1*.md"); code != 200 {
		t.Fatalf("a rooted glob over one file: %d", code)
	}
	count := func() ghost.CoverageAnswer {
		var cov ghost.CoverageAnswer
		if err := json.Unmarshal([]byte(f.expect(t, "lena", 200, "GET", "/api/ghosts/coverage"+q, nil)), &cov); err != nil {
			t.Fatal(err)
		}
		return cov
	}
	if c := count(); c.Totals.ExemptPermanent != 1 || c.Paused != 0 {
		t.Fatalf("before: %+v", c)
	}

	// The list now holds 60 Markdown files: the same pattern covers eleven of them.
	var resp map[string]int
	body := f.expect(t, "lena", 200, "POST", "/api/ghosts/inventory", listOf(60, func(i int) string { return fmt.Sprintf("docs/d%d.md", i) }))
	if err := json.Unmarshal([]byte(body), &resp); err != nil || resp["paused"] != 1 {
		t.Fatalf("the answer says what was paused: %s", body)
	}
	if c := count(); c.Totals.ExemptPermanent != 0 || c.Paused != 1 {
		t.Fatalf("paused exemptions must not count, and show: %+v", c)
	}
	var list []store.GhostExemption
	if err := json.Unmarshal([]byte(f.expect(t, "lena", 200, "GET", "/api/ghosts/exemptions"+q, nil)), &list); err != nil {
		t.Fatal(err)
	}
	var paused bool
	for _, e := range list {
		if e.Pattern == "docs/d1*.md" {
			paused = e.Paused
		}
	}
	if !paused {
		t.Fatalf("the paused exemption stays in the list, marked: %+v", list)
	}

	// A lead sets it again and owns it: it is no longer a member's to pause.
	if code := exemptBy(t, f, "lena", "docs/d1*.md"); code != 200 {
		t.Fatal(code)
	}
	f.expect(t, "lena", 200, "POST", "/api/ghosts/inventory", listOf(60, func(i int) string { return fmt.Sprintf("docs/d%d.md", i) }))
	if c := count(); c.Totals.ExemptPermanent != 11 || c.Paused != 0 {
		t.Fatalf("a lead's exemption stays: %+v", c)
	}
}

// (d) The list is a lead's or the gardener's to report.
func TestTheFileListIsReportedByALeadOrTheGardenerOnly(t *testing.T) {
	f := accessAPI(t, true)
	inv := store.GhostInventory{Project: accProject, Entries: []store.GhostInventoryEntry{{Path: "a.go", GitBlob: "b", Drift: -1}}}
	for _, who := range []string{"mia", "rex"} {
		if code, _ := f.call(t, who, "POST", "/api/ghosts/inventory", inv); code != 403 {
			t.Errorf("%s reported a list: %d, want 403", who, code)
		}
	}
	if code, _ := f.call(t, "lena", "POST", "/api/ghosts/inventory", inv); code != 200 {
		t.Errorf("a lead: %d", code)
	}
	if err := f.st.SetGardenerAccount(6); err != nil {
		t.Fatal(err)
	}
	pr, _ := f.st.ProjectByRemote(accProject)
	code, _, _ := f.st.CreateInvitation("person:1", pr.OrgID, "", store.OrgMember, 0)
	if _, err := f.st.AcceptInvitation("person:6", code); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetProjectRole("person:1", accProject, "person:6", store.RoleMember, false, store.RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	if code, body := f.call(t, "nora", "POST", "/api/ghosts/inventory", inv); code != 200 {
		t.Errorf("the gardener's account: %d %s", code, body)
	}
}

// (3) While the list is too small to judge a share, ten exemptions of members
// are all a project gets.
func TestWhileTheListIsSmallMembersGetOnlyTenExemptions(t *testing.T) {
	f := accessAPI(t, true)
	for i := 0; i < ghost.MemberMaxSmallList; i++ {
		if code := exemptBy(t, f, "mia", fmt.Sprintf("cmd/f%d.go", i)); code != 200 {
			t.Fatalf("exemption %d: %d", i, code)
		}
	}
	if code := exemptBy(t, f, "rex", "cmd/one-more.go"); code != 403 {
		t.Errorf("the eleventh: %d, want 403", code)
	}
	if code := exemptBy(t, f, "lena", "cmd/one-more.go"); code != 200 {
		t.Errorf("a lead: %d", code)
	}
}

// (1, 2) A bare name matches in every depth and is not a member's pattern, also
// where the list is small and a prefix check would let it through.
func TestABareNameThatMatchesInEveryDepthIsForALead(t *testing.T) {
	f := accessAPI(t, true)
	f.expect(t, "lena", 200, "POST", "/api/ghosts/inventory", store.GhostInventory{Project: accProject, Entries: []store.GhostInventoryEntry{
		{Path: "config.go", GitBlob: "b", Drift: -1}, {Path: "a/config.go", GitBlob: "b", Drift: -1}, {Path: "b/config.go", GitBlob: "b", Drift: -1}, {Path: "main.go", GitBlob: "b", Drift: -1}}})
	if code := exemptBy(t, f, "mia", "config.go"); code != 403 {
		t.Errorf("config.go hits three files: %d, want 403", code)
	}
	if code := exemptBy(t, f, "mia", "a/config.go"); code != 200 {
		t.Errorf("the rooted one: %d", code)
	}
	if code := exemptBy(t, f, "mia", "main.go"); code != 200 {
		t.Errorf("a bare name that is exactly one listed file: %d", code)
	}
}
