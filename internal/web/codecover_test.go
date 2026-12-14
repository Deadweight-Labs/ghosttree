package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-433: the Code tab and Insights count described, out of date, exempt and
// missing files, each number leading to the paths behind it.
func TestCodeTabAndInsightsShowTheCoverageOfDescriptions(t *testing.T) {
	e := ovEnv(t)
	codeSeed(t, e.St, shellProject)

	// No file list reported yet: the page claims nothing.
	_, bare := fetchPage(t, e.Member, e.Base+"/ui/x/shell")
	if strings.Contains(bare, "ct-cover") {
		t.Fatalf("coverage shown without a reported file list:\n%s", bare)
	}

	if err := e.St.PutGhostInventory(store.GhostInventory{Project: shellProject, Branch: "main", Entries: []store.GhostInventoryEntry{
		{Path: "README.md", GitBlob: "b0", Drift: -1},
		{Path: "internal/store/gitanchor.go", GitBlob: "b1", Drift: -1},
		{Path: "internal/web/a.go", GitBlob: "b2", Drift: -1},
		{Path: "internal/web/b.go", GitBlob: "b3", Drift: -1},
		{Path: "go.sum", GitBlob: "b4", Drift: -1}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.St.AddGhostExemption(store.GhostExemption{Project: shellProject, Pattern: "internal/web/b.go", Kind: store.ExemptPermanent, Reason: "only wiring", Person: "robin"}); err != nil {
		t.Fatal(err)
	}

	_, top := fetchPage(t, e.Member, e.Base+"/ui/x/shell")
	mustContain(t, "top", top, `class="ct-cover"`, "<b>2</b> Described", "<b>2</b> Exempt", `href="/ui/x/shell?state=exempt"`)
	mustNotContain(t, "top", top, "Out of date")

	// The list behind a number: paths with their reasons, only below the folder.
	_, web := fetchPage(t, e.Member, e.Base+"/ui/x/shell/tree/main/internal/web?state=exempt")
	mustContain(t, "folder list", web, "internal/web/b.go", "only wiring", `aria-current="true"`)
	mustNotContain(t, "folder list", web, "go.sum")
	_, missing := fetchPage(t, e.Member, e.Base+"/ui/x/shell?state=missing")
	mustContain(t, "missing list", missing, "internal/web/a.go")

	code, ins := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/insights")
	if code != http.StatusOK {
		t.Fatalf("insights = %d", code)
	}
	mustContain(t, "insights", ins, "Descriptions", "Described", "Out of date", "Exempt", "Missing")
}
