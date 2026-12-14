package server

import (
	"encoding/json"
	"net/url"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/ghost"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func TestGhostCoverageWritesAreForMembersOfTheProject(t *testing.T) {
	f := accessAPI(t, true)
	ex := ghost.ExemptionRequest{Project: accProject, Pattern: "gen/**", Kind: store.ExemptPermanent, Reason: "generated"}
	inv := store.GhostInventory{Project: accProject, Entries: []store.GhostInventoryEntry{{Path: "a.go", GitBlob: "b", Drift: -1}}}

	// A guest and a stranger write nothing; a lead does.
	for _, who := range []string{"gus", "nora"} {
		if code, _ := f.call(t, who, "POST", "/api/ghosts/exemptions", ex); code < 400 {
			t.Errorf("%s set an exemption: %d", who, code)
		}
		if code, _ := f.call(t, who, "POST", "/api/ghosts/inventory", inv); code < 400 {
			t.Errorf("%s reported a file list: %d", who, code)
		}
	}
	var made struct{ ID int64 }
	if err := json.Unmarshal([]byte(f.expect(t, "lena", 200, "POST", "/api/ghosts/exemptions", ex)), &made); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"gus", "nora"} {
		if code, _ := f.call(t, who, "POST", "/api/ghosts/exemptions/revoke", map[string]any{"project": accProject, "id": made.ID}); code < 400 {
			t.Errorf("%s took an exemption back: %d", who, code)
		}
	}
	f.expect(t, "lena", 200, "POST", "/api/ghosts/exemptions/revoke", map[string]any{"project": accProject, "id": made.ID})
}

func TestAnExemptionThatNamesEveryFileIsRefused(t *testing.T) {
	f := accessAPI(t, true)
	for _, pattern := range []string{"**", "*", "**/*", "/", ".", "*/**", " ** "} {
		code, _ := f.call(t, "lena", "POST", "/api/ghosts/exemptions", ghost.ExemptionRequest{Project: accProject, Pattern: pattern, Kind: store.ExemptPermanent, Reason: "all of it"})
		if code != 400 {
			t.Errorf("pattern %q: %d, want 400", pattern, code)
		}
	}
	f.expect(t, "lena", 200, "POST", "/api/ghosts/exemptions", ghost.ExemptionRequest{Project: accProject, Pattern: "*.pb.go", Kind: store.ExemptPermanent, Reason: "generated"})
}

func TestAGuestReadsTheCoverageNumbersAndNoPathsOrReasons(t *testing.T) {
	f := accessAPI(t, true)
	f.expect(t, "lena", 200, "POST", "/api/ghosts/inventory", store.GhostInventory{Project: accProject, Entries: []store.GhostInventoryEntry{{Path: "a.go", GitBlob: "b", Drift: -1}, {Path: "secret/x.go", GitBlob: "c", Drift: -1}}})
	f.expect(t, "mia", 200, "POST", "/api/ghosts/exemptions", ghost.ExemptionRequest{Project: accProject, Pattern: "secret/x.go", Kind: store.ExemptPermanent, Reason: "private reason", GitBlob: ""})
	q := "?project=" + url.QueryEscape(accProject)

	var cov ghost.CoverageAnswer
	if err := json.Unmarshal([]byte(f.expect(t, "gus", 200, "GET", "/api/ghosts/coverage"+q, nil)), &cov); err != nil {
		t.Fatal(err)
	}
	if cov.Totals.Total != 2 || len(cov.Paths) != 0 || len(cov.Expired) != 0 {
		t.Errorf("guest coverage = %+v", cov)
	}
	if code, _ := f.call(t, "gus", "GET", "/api/ghosts/coverage"+q+"&state=exempt", nil); code != 403 {
		t.Errorf("a guest asked for a list of paths: %d", code)
	}
	if code, body := f.call(t, "gus", "GET", "/api/ghosts/exemptions"+q, nil); code != 403 {
		t.Errorf("a guest read the exemptions: %d %s", code, body)
	}
	// A member reads both.
	f.expect(t, "mia", 200, "GET", "/api/ghosts/coverage"+q+"&state=exempt", nil)
	f.expect(t, "mia", 200, "GET", "/api/ghosts/exemptions"+q, nil)
}

func TestAnExemptionCannotWatchARequestOfAnotherProject(t *testing.T) {
	f := accessAPI(t, true)
	mk := func(request int64) int {
		code, _ := f.call(t, "mia", "POST", "/api/ghosts/exemptions", ghost.ExemptionRequest{Project: accProject, Pattern: "src/a.go", Kind: store.ExemptTemporary, Reason: "wip", RequestID: request})
		return code
	}
	if code := mk(f.id["r-other"]); code != 400 {
		t.Errorf("a request of another project: %d, want 400", code)
	}
	if code := mk(999999); code != 400 {
		t.Errorf("no such request: %d, want 400 (the same answer)", code)
	}
	if code := mk(f.id["r-mia"]); code != 200 {
		t.Errorf("a request of this project: %d", code)
	}
}

func TestRequestStatesAreOfTheProjectOnly(t *testing.T) {
	f := accessAPI(t, true)
	got, err := f.st.RequestStatesOf(accProject, []int64{f.id["r-mia"], f.id["r-other"]})
	if err != nil || len(got) != 1 || got[f.id["r-mia"]] != "open" {
		t.Fatalf("states = %v %v", got, err)
	}
}
