package web

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// Review of #354, 2: a chronicle entry reaches everybody who follows the
// repository, so the batch accepts it only for a person who may edit the
// chronicle: a reviewer who may verify knowledge is not enough, the owner is.
func TestTheBatchAcceptsAChronicleEntryOnlyForWhoMayEditTheChronicle(t *testing.T) {
	e := ovEnv(t)
	cat := workflow.DefaultCatalog()
	spec := cat[workflow.EchoName]
	spec.Results = workflow.ResultKinds
	spec.Run = workflow.BlockFunc(func(_ context.Context, in workflow.Input) (store.WorkflowRunOutcome, error) {
		in.Propose(workflow.Result{Kind: workflow.ResultChronicle, Type: store.ChronicleEntry, Title: "Anmeldung per Link", Body: "Der Link gilt zehn Minuten.",
			Branch: "main", PR: 7, Evidence: []string{"Anmeldung per Link"}})
		return store.WorkflowRunOutcome{State: store.RunDone, Result: "echo"}, nil
	})
	cat[workflow.EchoName] = spec
	text := "---\non: pr.merged\ninputs: [pr.title]\nuses: ghosttree/echo\nresults:\n  chronicle: 1\n---\n"
	d, rep := workflow.Check(text, workflow.Env{Catalog: cat})
	if !rep.OK() {
		t.Fatal(rep.Errors)
	}
	if _, err := e.St.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: shellProject, Name: "chronik", Text: text, Event: d.On, Uses: d.Uses}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.St.RecordWorkflowEvent(store.WorkflowEventInput{Kind: store.EventPRMerged, Project: shellProject, SubjectKind: "pr", SubjectID: "7",
		Data: map[string]string{"base": "main", "default_branch": "1", "title": "feat: Anmeldung per Link mit Ablaufzeit"}, Origin: store.EventOrigin{Kind: store.OriginSystem, Person: "github"},
		DedupeKey: "pr.merged:" + shellProject + "#7"}); err != nil {
		t.Fatal(err)
	}
	eng := &workflow.Engine{Store: e.St, Resolver: workflow.DefResolver{Store: e.St, Catalog: cat}}
	if _, err := eng.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	runs, _ := e.St.WorkflowRunsIn(shellProject, store.WorkflowRunFilter{Workflow: "chronik", Limit: 1})
	if len(runs) != 1 {
		t.Fatalf("runs: %+v", runs)
	}
	// KN-5766: a run that read no private session publishes the entry at once.
	results, _ := e.St.WorkflowResultsOf(runs[0].ID)
	if len(results) != 1 || results[0].State != store.ResultAuto {
		t.Fatalf("the chronicle result: %+v", results)
	}
	// A run that read a private session only proposes it to the owner of that session.
	def, _ := workflow.Check(text, workflow.Env{Catalog: cat})
	gate := workflow.Gate{Store: e.St, Run: runs[0], Def: &def, Inputs: "Anmeldung per Link", Owners: map[string]int64{"s1": 1}}
	if rep, err := gate.Apply([]workflow.Result{{Kind: workflow.ResultChronicle, Type: store.ChronicleEntry, Title: "Privat gelesen", Body: "Nur für den Besitzer.",
		Branch: "main", PR: 7, Evidence: []string{"Anmeldung per Link"}}}); err != nil || rep.Proposed != 1 {
		t.Fatalf("private gate: %+v %v", rep, err)
	}
	results, _ = e.St.WorkflowResultsOf(runs[0].ID)
	var proposed []store.WorkflowResult
	for _, r := range results {
		if r.State == store.ResultProposed {
			proposed = append(proposed, r)
		}
	}
	if len(proposed) != 1 {
		t.Fatalf("the chronicle proposal: %+v", results)
	}
	results = proposed
	id := strconv.FormatInt(results[0].ID, 10)
	if loc := postBatch(t, e, e.Reviewer, "approve", id); !strings.Contains(loc, "pn=0") {
		t.Fatalf("a reviewer without the right to edit the chronicle accepted it: %s", loc)
	}
	if got := resultStates(t, e, runs[0].ID); got[len(got)-1] != store.ResultProposed {
		t.Fatalf("states: %v", got)
	}
	if loc := postBatch(t, e, e.Owner, "approve", id); !strings.Contains(loc, "pn=1") {
		t.Fatalf("the owner could not accept it: %s", loc)
	}
	if got := resultStates(t, e, runs[0].ID); got[len(got)-1] != store.ResultAccepted {
		t.Fatalf("states: %v", got)
	}
}
