package store

import (
	"testing"
	"time"
)

// REQ-833, AC-833.4: the balances of the intake runs are a series of the
// insights, per span and in total; a dry run does not count, and a span
// without a balance reads zero.
func TestInsightsCarryTheWishBalanceOfRealRunsOnly(t *testing.T) {
	s := insightsFixture(t)
	insightsExec(t, s, `UPDATE workflow_runs SET dry_run=1 WHERE id=3`)
	insightsExec(t, s, `INSERT INTO workflow_run_balances(run_id,session,wishes,captured,partial,done,new_idea,new_pain,new_request,new_criterion,discarded) VALUES
		(2,'sa',10,4,1,2,1,1,1,0,3),(2,'sb',5,1,0,1,1,0,1,1,0),(3,'sa',99,99,0,0,0,0,0,0,0)`)
	in, err := s.insights(InsightsFilter{
		Project: insightsProject, From: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC),
		Bucket: "week", Now: time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := in.Buckets[0].Workflow.Wishes; got != (WishTally{}) {
		t.Errorf("week without an intake run: %+v", got)
	}
	want := WishTally{Wishes: 15, Captured: 5, Partial: 1, Done: 3, New: 6}
	if got := in.Buckets[1].Workflow.Wishes; got != want {
		t.Errorf("week 2 = %+v, want %+v", got, want)
	}
	if got := in.Total.Workflow.Wishes; got != want {
		t.Errorf("total = %+v, want %+v", got, want)
	}
}
