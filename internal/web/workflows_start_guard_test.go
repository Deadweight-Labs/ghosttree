package web

import (
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func startPost(t *testing.T, e shellEnv, form url.Values) *http.Response {
	t.Helper()
	form.Set("project", shellProject)
	form.Set("name", "melden")
	return postForm(t, e, e.Lead, "/ui/workflows/run", form)
}

// An unreadable or non-positive number comes back as a message on the page of
// the workflow; it never queues a run. A switched-off workflow says so.
func TestTheStartFormAnswersABadNumberAndASwitchedOffWorkflowWithAMessage(t *testing.T) {
	e, _ := workflowEnv(t)
	e.St.SetAccessMode(store.AccessMode{Enforce: true})
	if _, err := e.St.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: shellProject, Name: "melden", Text: startDefText, Event: store.EventPRMerged, Uses: "ghosttree/echo"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"abc", "-4", "0", "99999999999999999999"} {
		resp := startPost(t, e, url.Values{"pr": {bad}, "dry_run": {"1"}})
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/ui/x/shell/workflows/melden?start=subject" {
			t.Fatalf("pr %q: %d %s", bad, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	if resp := startPost(t, e, url.Values{"idea": {"x1"}}); resp.Header.Get("Location") != "/ui/x/shell/workflows/melden?start=subject" {
		t.Fatalf("idea: %s", resp.Header.Get("Location"))
	}
	if runs, _ := e.St.WorkflowRunsIn(shellProject, store.WorkflowRunFilter{Workflow: "melden"}); len(runs) != 0 {
		t.Fatalf("a bad number queued runs: %+v", runs)
	}
	if err := e.St.SetWorkflowDefEnabled("person:1", shellProject, "melden", false); err != nil {
		t.Fatal(err)
	}
	resp := startPost(t, e, url.Values{"pr": {"15"}, "dry_run": {"1"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/ui/x/shell/workflows/melden?start=off" {
		t.Fatalf("switched off: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	_, page := fetchPage(t, e.Lead, e.Base+resp.Header.Get("Location"))
	mustContain(t, "banner", page, "This workflow is switched off. Switch it on to start a run.")
	if runs, _ := e.St.WorkflowRunsIn(shellProject, store.WorkflowRunFilter{Workflow: "melden"}); len(runs) != 0 {
		t.Fatalf("a switched-off workflow queued runs: %+v", runs)
	}
}

// The text of a dry run's results is model text drawn from the inputs: it is
// shown to whoever sees the review page, as for real results. A member who only
// reads workflows sees kind, outcome and reason.
func TestDryResultTextIsShownOnlyToWhoSeesTheReview(t *testing.T) {
	e, _ := workflowEnv(t)
	e.St.SetAccessMode(store.AccessMode{Enforce: true})
	if _, err := e.St.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: shellProject, Name: "melden", Text: startDefText, Event: store.EventPRMerged, Uses: "ghosttree/echo"}); err != nil {
		t.Fatal(err)
	}
	run, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "melden", PR: 15, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := e.St.ClaimWorkflowRun(); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if _, err := e.St.RecordWorkflowDryResult(store.WorkflowDryResult{RunID: run.ID, Project: shellProject, Kind: "knowledge", Outcome: store.DryWouldPropose, EvidenceOK: true,
		Payload: `{"kind":"knowledge","title":"Geheimer Titel","body":"Geheimer Text","evidence":["Zitat aus dem Merge"]}`}); err != nil {
		t.Fatal(err)
	}
	if err := e.St.FinishWorkflowRun(run.ID, store.WorkflowRunOutcome{State: store.RunDone, Result: "x"}); err != nil {
		t.Fatal(err)
	}
	href := e.Base + "/ui/x/shell/workflows/runs/" + strconv.FormatInt(run.ID, 10)
	_, lead := fetchPage(t, e.Lead, href)
	mustContain(t, "lead", lead, "Would be proposed", "Geheimer Titel", "Geheimer Text", "Zitat aus dem Merge", "Quotes found")
	_, member := fetchPage(t, e.Member, href)
	mustContain(t, "member", member, "Would be proposed", "Knowledge")
	mustNotContain(t, "member", member, "Geheimer Titel", "Geheimer Text", "Zitat aus dem Merge", "Quotes found")
}
