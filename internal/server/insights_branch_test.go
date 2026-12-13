package server

import (
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// A viewer who does not see all branches must not learn from a branch filter
// which branches exist: the filter reads the same view as the search does.
func TestInsightsBranchFilterReadsTheViewersView(t *testing.T) {
	f := accessAPI(t, true)
	if _, err := f.st.DB().Exec(`UPDATE requests SET branch='feat/secret' WHERE id=?`, f.id["r-mia"]); err != nil {
		t.Fatal(err)
	}
	from, to := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Now().UTC()
	count := func(person, branch string) int {
		t.Helper()
		in, err := f.st.Access(store.Principal{ID: person}).Insights(store.InsightsFilter{Project: accProject, From: from, To: to, Bucket: "month", Branch: branch})
		if err != nil {
			t.Fatal(err)
		}
		return in.Total.Created["request"].N
	}
	// mia (member) sees all branches; gus (guest) only the default one.
	if got := count("person:3", "feat/secret"); got != 1 {
		t.Fatalf("a member counts %d on the branch, want 1", got)
	}
	if got := count("person:5", "feat/secret"); got != 0 {
		t.Fatalf("a guest counts %d on a hidden branch, want 0", got)
	}
	// The linked search agrees.
	out := f.expect(t, "gus", 200, "GET", "/api/search?project="+accProject+"&q="+url.QueryEscape("is:request branch:feat/secret"), nil)
	var res map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	var list []json.RawMessage
	_ = json.Unmarshal(res["requests"], &list)
	if len(list) != 0 {
		t.Fatalf("the search lists %d for a guest", len(list))
	}
	// Over the API a guest is refused the filter outright.
	path := "/api/projects/" + url.PathEscape(accProject) + "/insights?branch=feat/secret"
	f.expect(t, "gus", 400, "GET", path, nil)
	f.expect(t, "mia", 200, "GET", path, nil)
}
