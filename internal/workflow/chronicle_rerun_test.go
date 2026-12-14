package workflow

import (
	"context"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// A rerun for a pull request whose proposal still waits does not add a second proposal.
func TestARerunDoesNotProposeASecondEntryWhileOneIsOpen(t *testing.T) {
	w := chronicleWorld(t, 1)
	w.model.set(map[string]any{"entry": map[string]any{"headline": "Die Chronik kommt", "body": "Repos haben eine Geschichte.", "refs": []string{},
		"evidence": []string{"func chronikAtom() {}"}}})
	run := w.merge(t)
	before := w.model.calls
	if _, err := w.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "repo-chronik", PR: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	open, err := w.st.OpenWorkflowResultsOfKind(project, ResultChronicle)
	if err != nil || len(open) != 1 || open[0].RunID != run.ID || w.model.calls != before {
		t.Fatalf("open proposals %+v (%v), model calls %d", open, err, w.model.calls-before)
	}
}
