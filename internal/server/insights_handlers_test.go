package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func TestInsightsRouteFollowsProjectReadRights(t *testing.T) {
	f := accessAPI(t, true)
	proof := requestdomain.Evidence{Kind: "test", Ref: "go test", Person: "mia"}
	if err := f.st.CompleteRequest(f.id["r-mia"], proof); err != nil {
		t.Fatal(err)
	}
	if err := f.st.DropRequest(f.id["r-robin"], "no", "robin"); err != nil {
		t.Fatal(err)
	}
	today := time.Now().UTC().Format("2006-01-02")
	escaped := url.PathEscape(accProject)

	body := f.expect(t, "mia", 200, "GET", "/api/projects/"+escaped+"/insights?bucket=month", nil)
	var in store.Insights
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		t.Fatal(err)
	}
	if in.Project != accProject || in.Bucket != "month" || len(in.Buckets) != 12 || len(in.Pulse) != 2 {
		t.Fatalf("insights = %s", body)
	}
	if got := in.Total.Created["request"].N; got != 2 {
		t.Errorf("created requests = %d, want 2", got)
	}
	if in.Total.Done["request"].N != 1 || in.Total.Dropped["request"].N != 1 || in.Total.Open.N != 0 {
		t.Errorf("done %d dropped %d open %d", in.Total.Done["request"].N, in.Total.Dropped["request"].N, in.Total.Open.N)
	}

	// The same project by its number answers the same.
	p, _ := f.st.ProjectByRemote(accProject)
	byID := f.expect(t, "mia", 200, "GET", fmt.Sprintf("/api/projects/%d/insights?bucket=month", p.ID), nil)
	if byID != body {
		t.Errorf("project by number differs")
	}

	// Every number that counts objects carries a link, and the search line behind
	// it lists exactly what was counted.
	for name, c := range map[string]store.Count{
		"created": in.Total.Created["request"], "done": in.Total.Done["request"], "dropped": in.Total.Dropped["request"], "open": in.Total.Open,
		"criteria": in.Total.Criteria["met"],
	} {
		if !strings.HasPrefix(c.Href, "/ui/search?") || !strings.Contains(c.Href, url.QueryEscape(c.Query)) {
			t.Errorf("%s: href %q for query %q", name, c.Href, c.Query)
		}
	}
	for name, c := range map[string]store.Count{"created": in.Total.Created["request"], "done": in.Total.Done["request"], "dropped": in.Total.Dropped["request"]} {
		out := f.expect(t, "mia", 200, "GET", "/api/search?project="+accProject+"&kind=requests&q="+url.QueryEscape(c.Query), nil)
		var res struct {
			Requests []json.RawMessage `json:"requests"`
		}
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatal(err)
		}
		if len(res.Requests) != c.N {
			t.Errorf("%s: the line %q lists %d, the number says %d (%s)", name, c.Query, len(res.Requests), c.N, out)
		}
	}
	if !strings.Contains(in.Total.Done["request"].Query, today[:4]) {
		t.Errorf("query without the period: %q", in.Total.Done["request"].Query)
	}
	if in.Pulse[0].OpenPackages.Href != "/ui/dw/p/packages" {
		t.Errorf("pulse link = %q", in.Pulse[0].OpenPackages.Href)
	}

	f.expect(t, "mia", 400, "GET", "/api/projects/"+escaped+"/insights?bucket=day", nil)
	f.expect(t, "mia", 400, "GET", "/api/projects/"+escaped+"/insights?from=yesterday", nil)
	f.expect(t, "mia", 400, "GET", "/api/projects/"+escaped+"/insights?package=x", nil)
	f.expect(t, "mia", 400, "GET", "/api/projects/"+escaped+"/insights?from=2026-12-02&to=2026-11-01", nil)
	// No role, a guest and an unknown project all hear the same.
	f.expect(t, "nora", 404, "GET", "/api/projects/"+escaped+"/insights", nil)
	f.expect(t, "gus", 404, "GET", "/api/projects/"+escaped+"/insights", nil)
	f.expect(t, "mia", 404, "GET", "/api/projects/"+url.PathEscape("github.com/dw/none")+"/insights", nil)
	f.expect(t, "mia", 404, "GET", "/api/projects/9999/insights", nil)
}

func TestMetricsCarryDomainCounters(t *testing.T) {
	f := accessAPI(t, false)
	resp, err := http.Get(f.srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	body := string(raw)
	for _, want := range []string{
		"ghosttree_requests_open 3\n",
		`ghosttree_proposals_open{kind="idea"} 0`,
		`ghosttree_proposals_open{kind="knowledge"} 1`,
		`ghosttree_proposals_open{kind="runbook"} 0`,
		"# TYPE ghosttree_workflow_runs gauge",
		"# TYPE ghosttree_workflow_cost_usd gauge",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in\n%s", want, body)
		}
	}
	// No person and no project in a label.
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "ghosttree_workflow_") || strings.HasPrefix(line, "ghosttree_requests_open") || strings.HasPrefix(line, "ghosttree_proposals_open") {
			if strings.Contains(line, "project=") || strings.Contains(line, "person=") {
				t.Errorf("personal label: %s", line)
			}
		}
	}
}
