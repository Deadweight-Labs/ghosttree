package workflow

import (
	"errors"
	"fmt"
	"testing"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// AC-918.1: an open proposal whose target is settled is closed by the sweep as a
// person's no would close it, with the reason and the owner on whose authority it
// happened. It can be opened again, and the next sweep then leaves it open.
func TestTheSweepClosesAnOutdatedProposalWhichCanBeReopened(t *testing.T) {
	w := newAutoWorld(t)
	res := w.run(autoCases(w)[ResultRequirement].r)[0]
	if _, err := w.st.DB().Exec(`UPDATE ideas SET phase='done' WHERE id=?`, w.idea); err != nil {
		t.Fatal(err)
	}
	w.policy(ResultRequirement)
	state := func() (store.WorkflowResult, store.Knowledge) {
		t.Helper()
		r, err := w.st.WorkflowResultByID(res.ID)
		if err != nil {
			t.Fatal(err)
		}
		k, err := w.st.KnowledgeByID(res.NoteID)
		if err != nil {
			t.Fatal(err)
		}
		return r, k
	}
	if rep, err := ApplyOpenProposals(w.st, project, 1); err != nil || rep != (SweepReport{Closed: 1}) {
		t.Fatalf("sweep: %+v %v", rep, err)
	}
	r, k := state()
	if !r.ClosedAsOutdated() || r.DecidedBy != 1 || k.Status != "deprecated" || k.LastModifiedBy != k.SessionRef+" (automatic)" {
		t.Fatalf("closed: %+v, note %s by %q", r, k.Status, k.LastModifiedBy)
	}
	if w.st.ApplyFailure(res.NoteID) != store.ApplyOutdated {
		t.Errorf("reason %q", w.st.ApplyFailure(res.NoteID))
	}
	if open, _ := w.st.OpenWorkflowResults(project); len(open) != 0 {
		t.Errorf("still open: %+v", open)
	}
	if rep, err := ApplyOpenProposals(w.st, project, 1); err != nil || rep != (SweepReport{}) {
		t.Fatalf("second sweep: %+v %v", rep, err)
	}

	if err := UndoAuto(w.st, res.ID, 1, "robin"); err != nil {
		t.Fatal(err)
	}
	if r, k = state(); r.State != store.ResultProposed || r.Reason != "" || r.DecidedBy != 0 || r.UndoneAt == "" || k.Status != "active" || k.Confidence != "staged" {
		t.Fatalf("reopened: %+v, note %s/%s", r, k.Status, k.Confidence)
	}
	if err := UndoAuto(w.st, res.ID, 1, "robin"); !errors.Is(err, store.ErrWorkflowResult) {
		t.Fatalf("reopened twice: %v", err)
	}
	if rep, err := ApplyOpenProposals(w.st, project, 1); err != nil || rep != (SweepReport{Failed: 1}) {
		t.Fatalf("sweep after the reopening: %+v %v", rep, err)
	}
	if r, k = state(); r.State != store.ResultProposed || k.Status != "active" || w.st.ApplyFailure(res.NoteID) != store.ApplyOutdated {
		t.Fatalf("closed again: %+v, note %s", r, k.Status)
	}
	// Its target is back: it applies like any other.
	if _, err := w.st.DB().Exec(`UPDATE ideas SET phase='raw' WHERE id=?`, w.idea); err != nil {
		t.Fatal(err)
	}
	if rep, err := ApplyOpenProposals(w.st, project, 1); err != nil || rep != (SweepReport{Applied: 1}) || len(w.requirements()) != 1 {
		t.Fatalf("with its target back: %+v %v, %v", rep, err, w.requirements())
	}
}

// Only a settled or missing target is "outdated". A refusal of the text, or one
// that passes, closes nothing.
func TestOnlyASettledTargetCountsAsOutdated(t *testing.T) {
	for code, want := range map[string]string{"request_terminal": store.ApplyOutdated, "criterion_terminal": store.ApplyOutdated, "idea_closed": store.ApplyOutdated,
		"feature_retired": store.ApplyOutdated, "feature_not_found": store.ApplyOutdated,
		"secret_detected": store.ApplyFailed, "text_changed": store.ApplyFailed, "comment_too_long": store.ApplyFailed, "evidence_invalid": store.ApplyFailed} {
		if got := applyFailure(fmt.Errorf("apply: %w", requestdomain.NewRuleError(code, "no", "", nil))); got != want {
			t.Errorf("%s: %q, want %q", code, got, want)
		}
	}
}
