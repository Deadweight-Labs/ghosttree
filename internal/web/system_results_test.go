package web

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/garden"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-837: what the gardener files is the result of its run on the run page;
// an automatic approval is taken back there like any workflow's, and the
// description goes with it.
func TestGardenerResultsStandOnTheRunPageAndTheUndoWorksThere(t *testing.T) {
	e, _ := gardenActEnv(t)
	org, _ := e.St.OrgByRef("alpha")
	g := switchGardener(t, e.St, store.GardenRuleDescription)
	account := "person:" + idStr(e.St.GardenerAccountID())
	gr, err := e.St.StartGardenRun(account, org.ID, shellProject)
	if err != nil {
		t.Fatal(err)
	}
	undescribed := ghostPath()
	undescribed.State, undescribed.Old = garden.GhostUndescribed, ""
	auto := describeNote(t, e, shellProject, undescribed, ghostNew, nil)
	waiting := ghostPath()
	waiting.Path = "internal/store/waiting.go"
	seedGhost(t, e.St, shellProject, waiting.Path, ghostOld)
	kept := describeNote(t, e, shellProject, waiting, ghostNew, nil)
	if _, err := e.St.DB().Exec(`UPDATE knowledge SET created_at='2999-01-01T00:00:00Z' WHERE id IN (?,?)`, auto, kept); err != nil {
		t.Fatal(err)
	}
	a := New(e.St).(*appHandler).app
	if n := a.applyGardenAuto(g); n != 1 {
		t.Fatalf("approved %d, want 1", n)
	}
	if err := e.St.FinishGardenRun(account, gr, "done", 0.3, ""); err != nil {
		t.Fatal(err)
	}
	runs, err := e.St.WorkflowRunsIn(shellProject, store.WorkflowRunFilter{Workflow: store.GardenBlock})
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %+v %v", runs, err)
	}
	results, _ := e.St.WorkflowResultsOf(runs[0].ID)
	if len(results) != 2 || results[0].State != store.ResultAuto || results[1].State != store.ResultProposed {
		t.Fatalf("results = %+v", results)
	}
	runPage := e.Base + "/ui/x/shell/workflows/runs/" + idStr(runs[0].ID)
	status, page := fetchPage(t, e.Lead, runPage)
	if status != http.StatusOK {
		t.Fatalf("run page: %d", status)
	}
	mustContain(t, "run page", page, `action="/ui/workflows/undo"`, "Description")

	form := url.Values{"id": {idStr(results[0].ID)}, "csrf_token": {renderedCSRFToken(t, e.Lead, runPage)}}
	resp := sameOriginPostForm(t, e.Lead, e.Base+"/ui/workflows/undo", form)
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("undo = %d", resp.StatusCode)
	}
	if _, err := e.St.GhostFileByPath(shellProject, undescribed.Path); err == nil {
		t.Error("the description is still there after the undo")
	}
	results, _ = e.St.WorkflowResultsOf(runs[0].ID)
	if results[0].State != store.ResultUndone {
		t.Fatalf("result after the undo: %+v", results[0])
	}
	if log, _ := e.St.GardenAutoLog(org.ID, 10); len(log) != 1 || log[0].UndoneAt == "" {
		t.Errorf("the gardener's log does not show the undo: %+v", log)
	}
	// Twice is a conflict, not a second change.
	resp = sameOriginPostForm(t, e.Lead, e.Base+"/ui/workflows/undo", form)
	resp.Body.Close()
	if resp.StatusCode == http.StatusSeeOther {
		t.Error("undone twice")
	}

	// A person adopting the other proposal accepts its result.
	if err := a.confirmGardenNote(mustKnowledge(t, e.St, kept), "Lead", 1); err != nil {
		t.Fatal(err)
	}
	results, _ = e.St.WorkflowResultsOf(runs[0].ID)
	if results[1].State != store.ResultAccepted {
		t.Fatalf("result after the adoption: %+v", results[1])
	}
}

func mustKnowledge(t *testing.T, st *store.Store, id int64) store.Knowledge {
	t.Helper()
	k, err := st.KnowledgeByID(id)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// The distiller is a system workflow next to the gardener: off until an owner
// switches it on in the gardener's settings, then it waits for its first run.
func TestDistillerIsOffUntilTheOwnerSwitchesItOn(t *testing.T) {
	e := actionsEnvNoGardenerRun(t)
	list := e.Base + "/ui/x/shell/workflows?workflow=ghosttree%2Fdistill-sessions"
	_, page := fetchPage(t, e.Owner, list)
	mustContain(t, "distiller", page, "Distiller", "Off")
	mustNotContain(t, "distiller", page, "Not set up")

	org, _ := e.St.OrgByRef("alpha")
	g, _ := e.St.GardenSettingsFor(org.ID)
	g.Distill = true
	if err := e.St.SetGardenSettings("person:1", g); err != nil {
		t.Fatal(err)
	}
	_, page = fetchPage(t, e.Owner, list)
	mustContain(t, "distiller on", page, "On, no run in the last 48 hours")
	if _, err := e.St.RecordDistillRun(store.DistillRun{Project: shellProject, State: store.RunDone, Sessions: 2, Items: 1, CostUSD: 0.2}); err != nil {
		t.Fatal(err)
	}
	_, page = fetchPage(t, e.Owner, list)
	mustContain(t, "distiller ran", page, "Running", "0.20 $")
}
