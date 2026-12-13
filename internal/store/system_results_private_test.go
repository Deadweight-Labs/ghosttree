package store

import (
	"fmt"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// REQ-833: what the distiller found in a private session is its owner's result
// until it is accepted (by the review page, a rule or the trigger on the entry);
// a finding of a shared session, and the gardener's, are everybody's.
func TestDistillerFindingsFromPrivateSessionsAreTheirOwnersResults(t *testing.T) {
	st, _ := gardenFixture(t)
	const proj = "github.com/alpha/one"
	mk := func(ext string, account int64, share bool) int64 {
		id, err := st.UpsertSession(Session{Harness: "claude-code", ExternalID: ext, AccountID: account, Scope: scope.Axes{Project: proj}})
		if err != nil {
			t.Fatal(err)
		}
		if share {
			if _, err := st.db.Exec(`UPDATE sessions SET visibility='project', shared=1 WHERE id=?`, id); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	private, shared := mk("priv", 2, false), mk("pub", 2, true)
	finding := func(title string, session int64) int64 {
		id, err := st.InsertKnowledge(Knowledge{Type: "pitfall", Title: title, Body: "b", Scope: scope.Axes{Project: proj}, Person: "p", Origin: "distilled",
			Confidence: "quarantined", SessionRef: fmt.Sprintf("session:%d#0", session)})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b, c := finding("privat", private), finding("geteilt", shared), finding("verschwunden", 9999)
	run, err := st.RecordDistillRun(DistillRun{Project: proj, StartedAt: time.Now().UTC().Add(-time.Minute), State: RunDone, Sessions: 3, Items: 3})
	if err != nil {
		t.Fatal(err)
	}
	owners := map[int64]int64{}
	res, _ := st.WorkflowResultsOf(run)
	for _, r := range res {
		owners[r.NoteID] = r.Owner
	}
	if len(res) != 3 || owners[a] != 2 || owners[b] != 0 || owners[c] != -1 {
		t.Fatalf("owners of the results: %v", owners)
	}
	// An acceptance clears the mark, by the settling of the entry and by the trigger on it.
	if err := st.SettleSystemResultOfNote(a, ResultProposed, ResultAccepted, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE knowledge SET confidence='verified' WHERE id=?`, c); err != nil {
		t.Fatal(err)
	}
	res, _ = st.WorkflowResultsOf(run)
	for _, r := range res {
		if (r.NoteID == a || r.NoteID == c) && (r.Owner != 0 || r.State != ResultAccepted) {
			t.Errorf("accepted result keeps its mark: %+v", r)
		}
	}
}
