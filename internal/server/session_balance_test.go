package server

import (
	"encoding/json"
	"net/url"
	"testing"
)

// The balance of a session is told to the people who may see the session, and a
// session of another account that is private does not exist for the others.
// A session that changed nothing answers an empty balance with outcome "empty".
func TestSessionBalanceAnswersOnlyForVisibleSessions(t *testing.T) {
	f := accessAPI(t, true)
	own := shareSessionOf(t, f, 3, "mia-balance", accProject)
	path := idPath("/api/sessions/%d/balance", own)

	out := f.expect(t, "mia", 200, "GET", path, nil)
	var b struct {
		Outcome   string         `json:"outcome"`
		Empty     bool           `json:"empty"`
		Counts    map[string]int `json:"counts"`
		Knowledge []any          `json:"knowledge"`
		Narrative []any          `json:"narrative"`
	}
	if err := json.Unmarshal([]byte(out), &b); err != nil {
		t.Fatalf("answer %q: %v", out, err)
	}
	if b.Outcome != "empty" || !b.Empty || b.Counts["knowledge"] != 0 || b.Knowledge == nil || len(b.Narrative) != 0 {
		t.Errorf("a session without changes: %s", out)
	}

	// Private to mia: nobody else sees even that it exists.
	f.expect(t, "rex", 404, "GET", path, nil)
	f.expect(t, "lena", 404, "GET", path, nil)
	f.expect(t, "nora", 404, "GET", path, nil)
}

// The counts per harness list only sessions the viewer may see.
func TestSessionOutcomesCountOnlyVisibleSessions(t *testing.T) {
	f := accessAPI(t, true)
	id := shareSessionOf(t, f, 3, "mia-outcome", accProject)
	// A session seen a moment ago still runs and has no outcome yet.
	if _, err := f.st.DB().Exec(`UPDATE sessions SET last_seen_at='2026-01-01T00:00:00Z' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	path := "/api/session-outcomes?project=" + url.QueryEscape(accProject)
	total := func(who string) int {
		var rows []struct{ Count int }
		if err := json.Unmarshal([]byte(f.expect(t, who, 200, "GET", path, nil)), &rows); err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, r := range rows {
			n += r.Count
		}
		return n
	}
	if total("mia") < 1 {
		t.Error("mia sees her own session")
	}
	if a, b := total("rex"), total("mia"); b-a != 1 {
		t.Errorf("rex sees %d, mia %d: the private session of mia counts for her only", a, b)
	}
}
