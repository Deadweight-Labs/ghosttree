package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func TestInsightsCLIPrintsTheTableAndTheDocument(t *testing.T) {
	st := moveCLIFixture(t)
	d, err := st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "done one", Scope: scope.Axes{Project: cliHere}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteRequest(d.Request.ID, requestdomain.Evidence{Kind: "test", Ref: "go test", Person: "alice"}); err != nil {
		t.Fatal(err)
	}
	do := func(args ...string) (int, string) {
		var out bytes.Buffer
		code := run(args, &out)
		return code, out.String()
	}
	code, out := do("insights", "--project", cliHere, "--bucket", "month")
	if code != 0 || !strings.Contains(out, "last  7 days: 1 done, 1 new") || !strings.Contains(out, "request    created 1, done 1, dropped 0") || !strings.Contains(out, "median h") {
		t.Fatalf("table: %d %s", code, out)
	}
	code, out = do("insights", "--project", cliHere, "--json")
	if code != 0 {
		t.Fatalf("json: %d %s", code, out)
	}
	var env struct {
		OK   bool           `json:"ok"`
		Data store.Insights `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || !env.OK {
		t.Fatalf("envelope: %v %s", err, out)
	}
	done := env.Data.Total.Done["request"]
	if done.N != 1 || !strings.HasPrefix(done.Href, "/ui/search?") || !strings.Contains(done.Query, "is:done closed:") {
		t.Fatalf("done = %+v", done)
	}
	if code, out := do("insights", "--project", cliHere, "--bucket", "day"); code == 0 {
		t.Fatalf("a bad bucket must fail: %s", out)
	}
	if code, out := do("insights", "extra"); code != 2 || !strings.Contains(out, "usage: ctx insights") {
		t.Fatalf("usage: %d %s", code, out)
	}
}
