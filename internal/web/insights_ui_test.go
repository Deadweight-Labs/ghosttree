package web

import (
	"net/http"
	"strings"
	"testing"
)

func TestInsightsTabShowsPulseChartsAndLinks(t *testing.T) {
	e, _ := pullsEnv(t)
	base := e.Base + "/ui/x/shell"

	code, page := fetchPage(t, e.Owner, base+"/insights")
	if code != http.StatusOK {
		t.Fatalf("insights = %d", code)
	}
	mustContain(t, "insights", page, `data-tab="insights"`, "ui-insights", "Last 7 days", "Last 30 days", "Open packages", "Merged PRs", "Active agents",
		`<svg class="ins-svg"`, `viewBox="0 0 480 190"`, `href="/ui/x/shell/packages"`, `href="/ui/search?project=`, "closed%3A")
	// Numbers carry no explanation: no sentence, only labels.
	mustNotContain(t, "insights", page, "No data", "This page shows")

	// Months.
	_, month := fetchPage(t, e.Owner, base+"/insights?bucket=month")
	mustContain(t, "months", month, `<a class="tab on" href="/ui/x/shell/insights?bucket=month"`)

	// A guest reads the page, over what a guest may read: no active agents.
	code, guest := fetchPage(t, e.Guest, base+"/insights")
	if code != http.StatusOK {
		t.Fatalf("guest insights = %d", code)
	}
	mustContain(t, "guest insights", guest, "Open packages", "Merged PRs")
	mustNotContain(t, "guest insights", guest, "Active agents")
}

func TestBarChartScalesAndLinksBars(t *testing.T) {
	svg := string(barChart("x", []string{"a", "b", "c"}, []barSeries{
		{Class: "new", Vals: []float64{0, 3, 12}, Hrefs: []string{"", "/l?a=1&b=2", "/m"}, Tips: []string{"", "t1", "t2"}},
	}, nil, func(f float64) string { return "v" }))
	if got := strings.Count(svg, `<rect class="ins-bar new"`); got != 2 {
		t.Errorf("bars = %d, want 2 (zero draws none)", got)
	}
	if !strings.Contains(svg, `<a href="/l?a=1&amp;b=2">`) {
		t.Errorf("href not escaped or missing: %s", svg)
	}
	if niceMax(12) != 20 || niceMax(0) != 1 || niceMax(5) != 5 || niceMax(0.3) != 0.5 {
		t.Errorf("niceMax: %v %v %v %v", niceMax(12), niceMax(0), niceMax(5), niceMax(0.3))
	}
}

// REQ-846: a run a cap stopped is told next to the failed runs, not hidden in them.
func TestInsightsBudgetWordsRunsACapStopped(t *testing.T) {
	for _, l := range []lang{langEN, langDE} {
		if got := insightsBudget(l, 0); got != "" {
			t.Errorf("no stopped run: %q", got)
		}
		if got := insightsBudget(l, 3); !strings.Contains(got, "3") {
			t.Errorf("three stopped runs: %q", got)
		}
	}
}
