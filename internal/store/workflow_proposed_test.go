package store

import (
	"fmt"
	"testing"
)

// The comparison of a check-in has no bound that an old wish falls out of:
// the oldest proposal of a session is found after thousands of later results.
func TestProposedWishesOfASessionAreFoundWhateverTheNumberOfLaterResults(t *testing.T) {
	st := openTest(t)
	const project = "github.com/x/y"
	if _, err := st.db.Exec(`INSERT INTO workflow_events(id,kind,project,origin_kind,dedupe_key,created_at) VALUES(1,'pr.merged',?,'system','k','2026-01-01T00:00:00Z')`, project); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO workflow_runs(id,project,workflow,event_id,state,created_at) VALUES(1,?,'w',1,'done','2026-01-01T00:00:00Z')`, project); err != nil {
		t.Fatal(err)
	}
	ins := func(session, quote, state string) {
		payload := fmt.Sprintf(`{"kind":"idea","title":"t","evidence":[%q],"session":%q}`, quote, session)
		if _, err := st.db.Exec(`INSERT INTO workflow_run_results(run_id,project,kind,state,payload,created_at) VALUES(1,?,'idea',?,?,'2026-01-01T00:00:00Z')`, project, state, payload); err != nil {
			t.Fatal(err)
		}
	}
	ins("old", "der älteste Wunsch dieser Session", "proposed")
	ins("old", "ein abgelehnter Wunsch", "rejected")
	ins("old", "ein zurückgenommener Wunsch", "undone")
	for i := 0; i < 2500; i++ {
		ins("other", fmt.Sprintf("ein späterer Wunsch Nummer %d", i), "proposed")
	}
	got, err := st.WorkflowProposedWishes(project, []string{"old"})
	if err != nil || len(got) != 1 || got[0].Session != "old" || got[0].Quotes[0] != "der älteste Wunsch dieser Session" {
		t.Fatalf("got %+v %v", got, err)
	}
	other, err := st.WorkflowProposedWishes(project, []string{"other", "nobody"})
	if err != nil || len(other) != 2500 {
		t.Fatalf("other: %d %v", len(other), err)
	}
}
