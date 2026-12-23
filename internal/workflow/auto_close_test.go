package workflow

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"testing"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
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
// that passes, closes nothing. "Not found" counts only when the store has no such
// target either: it is also the answer to an account that may not read it.
func TestOnlyASettledTargetCountsAsOutdated(t *testing.T) {
	w := newAutoWorld(t)
	about := func(r Result) store.WorkflowResult {
		payload, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return store.WorkflowResult{Kind: r.Kind, Payload: string(payload)}
	}
	rule := func(code string) error {
		return fmt.Errorf("apply: %w", requestdomain.NewRuleError(code, "no", "", nil))
	}
	there := about(Result{Kind: ResultComment, IdeaID: w.idea})
	for code, want := range map[string]string{"request_terminal": store.ApplyOutdated, "criterion_terminal": store.ApplyOutdated, "idea_closed": store.ApplyOutdated,
		"feature_retired": store.ApplyOutdated, "comment_target_not_found": store.ApplyNoRight, "idea_not_found": store.ApplyNoRight,
		"secret_detected": store.ApplyFailed, "text_changed": store.ApplyFailed, "comment_too_long": store.ApplyFailed, "evidence_invalid": store.ApplyFailed} {
		if got := applyFailure(w.st, there, rule(code)); got != want {
			t.Errorf("%s: %q, want %q", code, got, want)
		}
	}
	const gone = 999
	for name, r := range map[string]Result{
		"request": {Kind: ResultCriterion, RequestID: gone}, "other request": {Kind: ResultRelation, RequestID: w.req, OtherID: gone},
		"idea": {Kind: ResultRequirement, IdeaID: gone}, "feature": {Kind: ResultRelation, IdeaID: w.idea, FeatureID: gone},
		"pain": {Kind: ResultPainClose, PainID: gone}, "knowledge": {Kind: ResultKnowledgeRetire, KnowledgeID: gone},
		"criterion": {Kind: ResultCriterionMet, RequestID: w.req, Criterion: gone},
	} {
		for _, err := range []error{rule("x_not_found"), sql.ErrNoRows} {
			if got := applyFailure(w.st, about(r), err); got != store.ApplyOutdated {
				t.Errorf("%s gone, %v: %q", name, err, got)
			}
		}
	}
	met := about(Result{Kind: ResultCriterionMet, RequestID: w.req, Criterion: w.criterion().Number, PackageID: gone})
	if got := applyFailure(w.st, met, sql.ErrNoRows); got != store.ApplyFailed {
		t.Errorf("nothing it is about is gone: %q", got)
	}
	// A check that fails is no proof that the target is gone.
	if _, err := w.st.DB().Exec(`ALTER TABLE ideas RENAME TO ideas_away`); err != nil {
		t.Fatal(err)
	}
	if got := applyFailure(w.st, there, rule("comment_target_not_found")); got != store.ApplyFailed {
		t.Errorf("unreadable: %q", got)
	}
}

// A target the account of the run may not read is there all the same: the
// proposal stays open for somebody who may.
func TestTheSweepKeepsAProposalWhoseTargetTheAccountCannotRead(t *testing.T) {
	for _, kind := range []string{ResultRequirement, ResultComment} {
		t.Run(kind, func(t *testing.T) {
			w := newAutoWorld(t)
			w.st.SetAccessMode(store.AccessMode{Enforce: true})
			res := w.run(autoCases(w)[kind].r)[0]
			if _, err := w.st.DB().Exec(`INSERT INTO held_entries(kind, entry_id, project, author_id, held_at) VALUES('idea',?,?,2,'2026-12-22T00:00:00Z')`, w.idea, project); err != nil {
				t.Fatal(err)
			}
			w.policy(kind)
			if rep, err := ApplyOpenProposals(w.st, project, 1); err != nil || rep != (SweepReport{Failed: 1}) {
				t.Fatalf("sweep: %+v %v", rep, err)
			}
			if r, _ := w.st.WorkflowResultByID(res.ID); r.State != store.ResultProposed || w.st.ApplyFailure(res.NoteID) != store.ApplyNoRight {
				t.Fatalf("%+v, reason %q", r, w.st.ApplyFailure(res.NoteID))
			}
		})
	}
}

// REQ-926: a follow-up that an earlier version proposed and nobody decided makes no
// second issue: not by a click, and "Apply now" closes it.
func TestTheSweepClosesAFollowUpAnEarlierVersionProposed(t *testing.T) {
	w := newAutoWorld(t)
	run := w.run(autoCases(w)[ResultComment].r)[0].RunID
	ref := store.WorkflowRunRefPrefix + strconv.FormatInt(run, 10)
	note, err := w.st.InsertKnowledge(store.Knowledge{Type: "note", Title: ResultTitlePrefix + "Folgeauftrag? Rest", Body: "Rest", Scope: scope.Axes{Project: project},
		Confidence: "staged", Status: "active", Origin: "distilled", Person: "robin", Harness: Harness, SessionRef: ref, AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	payload := fmt.Sprintf(`{"kind":"followup","title":"Rest","origins":[%d],"criteria":["Ein Link läuft ab"]}`, w.req)
	id, err := w.st.RecordWorkflowResult(store.WorkflowResult{RunID: run, Project: project, Kind: ResultFollowUp, State: store.ResultProposed, NoteID: note, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	issues := func() (n int) {
		t.Helper()
		if err := w.st.DB().QueryRow(`SELECT COUNT(*) FROM requests`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := issues()
	if _, err := AcceptProposal(w.st, note, 1); !errors.Is(err, errFollowUpCovered) {
		t.Fatalf("a click: %v", err)
	}
	if r, _ := w.st.WorkflowResultByID(id); r.State != store.ResultProposed {
		t.Fatalf("after the click: %+v", r)
	}
	w.policy(ResultFollowUp)
	if rep, err := ApplyOpenProposals(w.st, project, 1); err != nil || rep != (SweepReport{Closed: 1}) {
		t.Fatalf("sweep: %+v %v", rep, err)
	}
	if r, _ := w.st.WorkflowResultByID(id); !r.ClosedAsOutdated() || issues() != before {
		t.Fatalf("%+v, issues %d of %d", r, issues(), before)
	}
}
