package mcpserver

import (
	"strings"
	"testing"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// Kennzahlen über MCP: das Werkzeug insights_get und die Aktion insights von
// context_get führen zu denselben Zahlen wie die API.
func TestInsightsToolOverTheWire(t *testing.T) {
	c, st := newTestClient(t)
	org, err := st.CreateOrg("person:1", "X", "x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimProject("person:1", linkProject, "x"); err != nil {
		t.Fatal(err)
	}
	_ = org
	d, err := st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "fertig", Scope: scope.Axes{Project: linkProject}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteRequest(d.Request.ID, requestdomain.Evidence{Kind: "test", Ref: "go test", Person: "alice"}); err != nil {
		t.Fatal(err)
	}
	s := &Server{client: c, ctxAxes: scope.Axes{Project: linkProject, Branch: "main", Machine: "workstation-a"}}
	session := connect(t, s)

	got := wireText(t, s, "insights_get", map[string]any{"bucket": "month"})
	mustHave(t, "insights_get", got, "per month", "last 7 days: 1 done, 1 new", "request: created 1, done 1, dropped 0", "lead time:")
	got = wireText(t, s, "context_get", map[string]any{"action": "insights", "bucket": "week"})
	mustHave(t, "context_get insights", got, "per week", "request: created 1, done 1, dropped 0")
	if got, failed := callTool(t, session, "insights_get", map[string]any{"bucket": "day"}); !failed || !strings.Contains(got, "bucket") {
		t.Errorf("bad bucket: %v %s", failed, got)
	}
}
