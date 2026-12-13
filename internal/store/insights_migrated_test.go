package store

import "testing"

// A request that arrives already done or dropped carries its closing time from
// the first moment, not from the next start's backfill.
func TestMigratedRequestsCarryTheirClosingTime(t *testing.T) {
	s := openTest(t)
	// The evidence row names a migration run; this test is about the request row alone.
	if _, err := s.DB().Exec(`PRAGMA foreign_keys=OFF`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ state, key string }{{"done", "k1"}, {"dropped", "k2"}, {"open", "k3"}} {
		tx, err := s.DB().Begin()
		if err != nil {
			t.Fatal(err)
		}
		in := MigratedEntry{RequestState: c.state, EvidenceRef: "go test", ItemKey: c.key}
		k := Knowledge{Title: c.key, Body: "b"}
		k.Scope.Project = insightsProject
		res, err := insertMigratedRequest(tx, in, k)
		if err != nil {
			t.Fatal(err)
		}
		var done, dropped string
		if err := s.DB().QueryRow(`SELECT done_at,dropped_at FROM requests WHERE id=?`, res.ID).Scan(&done, &dropped); err != nil {
			t.Fatal(err)
		}
		if (c.state == "done") != (done != "") || (c.state == "dropped") != (dropped != "") {
			t.Errorf("%s: done_at=%q dropped_at=%q", c.state, done, dropped)
		}
	}
}
