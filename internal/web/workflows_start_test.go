package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

const startDefText = "---\ndescription: Merges melden\non: pr.merged\ninputs: [pr.title]\nuses: ghosttree/echo\n---\n"

// REQ-832 in the browser: a lead sees "Start run" with the merged pull requests
// of the repository, newest first, and the dry-run box; a member sees the
// button disabled and cannot post; the post queues a run that names its
// starter and carries the dry-run mark; a refused subject comes back with a
// banner on the workflow's page.
func TestLeadStartsARunByHandFromTheWorkflowPage(t *testing.T) {
	e, _ := workflowEnv(t)
	e.St.SetAccessMode(store.AccessMode{Enforce: true})
	if _, err := e.St.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: shellProject, Name: "melden", Text: startDefText, Event: store.EventPRMerged, Uses: "ghosttree/echo"}); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"open", "merged"} {
		if res, err := e.St.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: shellProject, HeadRemote: shellProject, Number: 16, Action: "closed",
			Title: "fix: neuer", Head: "fix/neuer", Base: "main", DefaultBranch: "main", State: state}); err != nil || !res.Applied {
			t.Fatalf("record PR 16: %+v %v", res, err)
		}
	}
	page := e.Base + "/ui/x/shell/workflows/melden"
	_, lead := fetchPage(t, e.Lead, page)
	mustContain(t, "lead", lead, `class="dd wfstart"`, "Start run", `action="/ui/workflows/run"`, `name="dry_run" value="1" checked`, "Dry run",
		`<option value="16">#16 fix: neuer</option>`, `<option value="15">#15 feat: echo</option>`)
	if first, second := strings.Index(lead, `value="16"`), strings.Index(lead, `value="15"`); first < 0 || first > second {
		t.Fatalf("pull requests are not newest first: %d %d", first, second)
	}
	_, member := fetchPage(t, e.Member, page)
	mustContain(t, "member", member, "Start run")
	mustNotContain(t, "member", member, `action="/ui/workflows/run"`, "wfstartf")

	post := func(c *http.Client, form url.Values) *http.Response {
		t.Helper()
		form.Set("project", shellProject)
		form.Set("name", "melden")
		return postForm(t, e, c, "/ui/workflows/run", form)
	}
	if resp := post(e.Member, url.Values{"pr": {"15"}, "dry_run": {"1"}}); resp.StatusCode == http.StatusSeeOther {
		t.Fatalf("a member started a run: %d", resp.StatusCode)
	}
	if runs, _ := e.St.WorkflowRunsIn(shellProject, store.WorkflowRunFilter{Workflow: "melden"}); len(runs) != 0 {
		t.Fatalf("a refused post queued a run: %+v", runs)
	}
	resp := post(e.Lead, url.Values{"pr": {"15"}, "dry_run": {"1"}})
	runs, _ := e.St.WorkflowRunsIn(shellProject, store.WorkflowRunFilter{Workflow: "melden"})
	if resp.StatusCode != http.StatusSeeOther || len(runs) != 1 || !runs[0].DryRun || runs[0].SubjectID != "15" || runs[0].StartedBy == "" ||
		resp.Header.Get("Location") != "/ui/x/shell/workflows/runs/"+itoa(runs[0].ID) {
		t.Fatalf("lead: %d %+v %s", resp.StatusCode, runs, resp.Header.Get("Location"))
	}
	if resp := post(e.Lead, url.Values{"pr": {"15"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("live run: %d", resp.StatusCode)
	} else if runs, _ := e.St.WorkflowRunsIn(shellProject, store.WorkflowRunFilter{Workflow: "melden"}); len(runs) != 2 || runs[0].DryRun {
		t.Fatalf("live run: %+v", runs)
	}
	resp = post(e.Lead, url.Values{"pr": {"99"}, "dry_run": {"1"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/ui/x/shell/workflows/melden?start=subject" {
		t.Fatalf("unknown PR: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	_, refused := fetchPage(t, e.Lead, e.Base+resp.Header.Get("Location"))
	mustContain(t, "banner", refused, "That pull request or idea does not exist in this repository.")
}

// The page of a dry run says so and who started it, lists what the run would
// have created with the check of the quotes, and keeps those results out of
// the review: nothing waits there.
func TestADryRunPageShowsWhatWouldHaveBeenCreatedWithTheCheckOfTheQuotes(t *testing.T) {
	e, _ := workflowEnv(t)
	if _, err := e.St.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: shellProject, Name: "melden", Text: startDefText, Event: store.EventPRMerged, Uses: "ghosttree/echo"}); err != nil {
		t.Fatal(err)
	}
	run, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "melden", PR: 15, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	claimed, _, ok, err := e.St.ClaimWorkflowRun()
	if err != nil || !ok || claimed.ID != run.ID {
		t.Fatalf("claim: %+v %v %v", claimed, ok, err)
	}
	for _, r := range []store.WorkflowDryResult{
		{RunID: run.ID, Project: shellProject, Kind: "knowledge", Outcome: store.DryWouldPropose, EvidenceOK: true, Payload: `{"kind":"knowledge","title":"Links laufen ab","body":"Zehn Minuten.","evidence":["Anmeldung per Link"]}`},
		{RunID: run.ID, Project: shellProject, Kind: "issue", Outcome: store.DryRefused, Reason: store.ResultNoEvidence, Payload: `{"kind":"issue","title":"Ohne Beleg","evidence":["steht nirgends"]}`},
	} {
		if _, err := e.St.RecordWorkflowDryResult(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.St.FinishWorkflowRun(run.ID, store.WorkflowRunOutcome{State: store.RunDone, Result: "dry run: 1 would be proposed, 0 would be applied, 1 refused", Inputs: "eingaben", Output: "antwort"}); err != nil {
		t.Fatal(err)
	}
	_, page := fetchPage(t, e.Lead, e.Base+"/ui/x/shell/workflows/runs/"+strconv.FormatInt(run.ID, 10))
	mustContain(t, "dry run page", page, "Dry run", "Started by", "Would be proposed", "Links laufen ab", "Quotes found", "Anmeldung per Link",
		"Refused", "Ohne Beleg", "Quotes not found", "No evidence found in the inputs", "1 would be proposed · 1 refused", "antwort", "eingaben")
	mustNotContain(t, "dry run page", page, "waiting for review", "wf.dry", "/ui/workflows/undo")
	_, list := fetchPage(t, e.Lead, e.Base+"/ui/x/shell/workflows")
	mustContain(t, "list", list, "Dry run")
	if n := e.St.WorkflowProposalsWaiting(shellProject); n != 0 {
		t.Fatalf("dry results wait in review: %d", n)
	}
}
