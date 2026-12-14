package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/ghost"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func decodeBody(t *testing.T, res *http.Response, into any) {
	t.Helper()
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	if err := json.NewDecoder(res.Body).Decode(into); err != nil {
		t.Fatal(err)
	}
}

// REQ-433: the numbers per project, directory and state come from the API, and
// an exemption with its reason changes them.
func TestGhostCoverageByStateAndDirectory(t *testing.T) {
	srv, token := newTestServer(t)
	post := func(path string, body any) *http.Response { return req(t, "POST", srv.URL+path, token, body) }

	var empty ghost.CoverageAnswer
	decodeBody(t, req(t, "GET", srv.URL+"/api/ghosts/coverage?project=p", token, nil), &empty)
	if empty.Inventory || empty.Totals.Total != 0 {
		t.Fatalf("no file list reported yet must say so, not claim zero files to describe: %+v", empty)
	}

	res := post("/api/ghosts/inventory", store.GhostInventory{Project: "p", Branch: "main", Entries: []store.GhostInventoryEntry{
		{Path: "internal/a/x.go", GitBlob: "b1", Drift: 0}, {Path: "internal/a/y.go", GitBlob: "b2", Drift: 80},
		{Path: "internal/b/z.go", GitBlob: "b3", Drift: -1}, {Path: "go.sum", GitBlob: "b4", Drift: -1}, {Path: "README.md", GitBlob: "b5", Drift: -1}}})
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("inventory status %d", res.StatusCode)
	}
	for _, g := range []store.GhostFile{
		{Project: "p", Path: "internal/a/x.go", Kind: "file", Description: "describes x in a way that is long enough", GitBlob: "b1"},
		{Project: "p", Path: "internal/a/y.go", Kind: "file", Description: "describes y in a way that is long enough", GitBlob: "old"}} {
		r := post("/api/ghosts", g)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("describe status %d", r.StatusCode)
		}
	}

	var cov ghost.CoverageAnswer
	decodeBody(t, req(t, "GET", srv.URL+"/api/ghosts/coverage?project=p&state=missing", token, nil), &cov)
	// go.sum is exempt from the start (the project's copy of the starting list).
	if !cov.Inventory || cov.Totals.Total != 5 || cov.Totals.Described != 1 || cov.Totals.Stale != 1 || cov.Totals.ExemptPermanent != 1 || cov.Totals.Missing != 2 {
		t.Fatalf("totals = %+v", cov.Totals)
	}
	if len(cov.Paths) != 2 || cov.Branch != "main" || cov.AsOf == "" {
		t.Fatalf("missing list = %+v", cov)
	}

	var sub ghost.CoverageAnswer
	decodeBody(t, req(t, "GET", srv.URL+"/api/ghosts/coverage?project=p&prefix=internal", token, nil), &sub)
	if sub.Totals.Total != 3 || len(sub.Children) != 2 || sub.Children[0].Path != "internal/a" || sub.Children[0].Totals.Stale != 1 {
		t.Fatalf("internal = %+v", sub)
	}

	// An exemption with a reason: the path is dealt with and carries the reason.
	var made struct{ ID int64 }
	decodeBody(t, post("/api/ghosts/exemptions", ghost.ExemptionRequest{Project: "p", Pattern: "README.md", Kind: store.ExemptPermanent, Reason: "just a pointer"}), &made)
	decodeBody(t, req(t, "GET", srv.URL+"/api/ghosts/coverage?project=p&state=permanent", token, nil), &cov)
	if cov.Totals.ExemptPermanent != 2 || cov.Totals.Missing != 1 {
		t.Fatalf("after exempting: %+v", cov.Totals)
	}
	var reason string
	for _, p := range cov.Paths {
		if p.Path == "README.md" {
			reason = p.Reason
			if p.Person != "test" {
				t.Errorf("the author comes from the token: %q", p.Person)
			}
		}
	}
	if reason != "just a pointer" {
		t.Fatalf("reason = %q in %+v", reason, cov.Paths)
	}

	// Taken back, the path is open again and its decision stays readable.
	r := post("/api/ghosts/exemptions/revoke", map[string]any{"project": "p", "id": made.ID})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("revoke status %d", r.StatusCode)
	}
	var past []store.GhostExemption
	decodeBody(t, req(t, "GET", srv.URL+"/api/ghosts/exemptions?project=p&path=README.md", token, nil), &past)
	if len(past) != 1 || past[0].RevokedAt == "" || past[0].Reason != "just a pointer" {
		t.Fatalf("the next agent must see what was decided before: %+v", past)
	}
	decodeBody(t, req(t, "GET", srv.URL+"/api/ghosts/coverage?project=p", token, nil), &cov)
	if cov.Totals.Missing != 2 {
		t.Fatalf("after taking back: %+v", cov.Totals)
	}
}

func TestGhostExemptionNeedsReasonAndATemporaryOneAnEnd(t *testing.T) {
	srv, token := newTestServer(t)
	for name, in := range map[string]ghost.ExemptionRequest{
		"no reason":                {Project: "p", Pattern: "a.go", Kind: store.ExemptPermanent},
		"no project":               {Pattern: "a.go", Kind: store.ExemptPermanent, Reason: "x"},
		"temporary without an end": {Project: "p", Pattern: "a.go", Kind: store.ExemptTemporary, Reason: "x"},
		"bad date":                 {Project: "p", Pattern: "a.go", Kind: store.ExemptTemporary, Reason: "x", ExpiresAt: "tomorrow"},
		"unknown kind":             {Project: "p", Pattern: "a.go", Kind: "forever", Reason: "x"},
	} {
		res := req(t, "POST", srv.URL+"/api/ghosts/exemptions", token, in)
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d", name, res.StatusCode)
		}
	}
}
