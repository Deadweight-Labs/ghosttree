package web

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// seedWorkflowProposals lets a workflow run once in shellProject and propose
// three entries of knowledge, each with a quote from the title of the merged
// pull request. It returns the run and its results.
func seedWorkflowProposals(t *testing.T, e shellEnv) (store.WorkflowRun, []store.WorkflowResult) {
	t.Helper()
	var proposed []workflow.Result
	for _, title := range []string{"Links laufen ab", "Ablauf ist einstellbar", "Zehn Minuten sind knapp"} {
		proposed = append(proposed, workflow.Result{Kind: workflow.ResultKnowledge, Type: "pitfall", Title: title, Body: "Aus dem Merge.", Evidence: []string{"Anmeldung per Link"}})
	}
	return runProposing(t, e, "feat: Anmeldung per Link mit Ablaufzeit", proposed...)
}

// runProposing runs a workflow once in shellProject that proposes the results,
// all of one kind, on the merge of a pull request with the title.
func runProposing(t *testing.T, e shellEnv, title string, proposed ...workflow.Result) (store.WorkflowRun, []store.WorkflowResult) {
	t.Helper()
	cat := workflow.DefaultCatalog()
	spec := cat[workflow.EchoName]
	spec.Results = workflow.ResultKinds
	spec.Run = workflow.BlockFunc(func(_ context.Context, in workflow.Input) (store.WorkflowRunOutcome, error) {
		for _, r := range proposed {
			in.Propose(r)
		}
		return store.WorkflowRunOutcome{State: store.RunDone, Result: "echo"}, nil
	})
	cat[workflow.EchoName] = spec
	text := "---\non: pr.merged\ninputs: [pr.title]\nuses: ghosttree/echo\nresults:\n  " + proposed[0].Kind + ": 3\n---\n"
	d, rep := workflow.Check(text, workflow.Env{Catalog: cat})
	if !rep.OK() {
		t.Fatal(rep.Errors)
	}
	if _, err := e.St.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: shellProject, Name: "melden", Text: text, Event: d.On, Uses: d.Uses}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.St.RecordWorkflowEvent(store.WorkflowEventInput{Kind: store.EventPRMerged, Project: shellProject, SubjectKind: "pr", SubjectID: "7",
		Data: map[string]string{"base": "main", "default_branch": "1", "title": title}, Origin: store.EventOrigin{Kind: store.OriginSystem, Person: "github"},
		DedupeKey: "pr.merged:" + shellProject + "#7"}); err != nil {
		t.Fatal(err)
	}
	eng := &workflow.Engine{Store: e.St, Resolver: workflow.DefResolver{Store: e.St, Catalog: cat}}
	if _, err := eng.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	runs, err := e.St.WorkflowRunsIn(shellProject, store.WorkflowRunFilter{Workflow: "melden", Limit: 1})
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs: %v %v", runs, err)
	}
	results, err := e.St.WorkflowResultsOf(runs[0].ID)
	if err != nil || len(results) != len(proposed) {
		t.Fatalf("results: %+v %v", results, err)
	}
	return runs[0], results
}

func resultStates(t *testing.T, e shellEnv, runID int64) []string {
	t.Helper()
	results, err := e.St.WorkflowResultsOf(runID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range results {
		out = append(out, r.State)
	}
	return out
}

// REQ-847, AC-847.1: what a run proposes is one entry in the inbox with every
// proposal under it, accepted and rejected in a batch by the viewer's decision,
// and it stands once: the generic proposals row does not count it again.
func TestTheInboxShowsTheProposalsOfARunAsOneEntryAndDecidesThemInABatch(t *testing.T) {
	e := ovEnv(t)
	run, results := seedWorkflowProposals(t, e)

	// A member who may not verify sees nothing of it.
	_, page := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	if strings.Contains(page, "data-props") || strings.Contains(page, "Links laufen ab") {
		t.Fatalf("a member who cannot verify sees the proposals: %s", inboxBody(page))
	}

	_, page = fetchPage(t, e.Owner, e.Base+"/ui/inbox")
	waiting := waitingBox(page)
	for _, want := range []string{"data-props", `action="/ui/inbox/proposals"`, "3 proposals", "melden", "Run #" + strconv.FormatInt(run.ID, 10),
		"Links laufen ab", "Ablauf ist einstellbar", "Zehn Minuten sind knapp", `name="verdict" value="approve"`, `name="verdict" value="reject"`, "Accept", "Reject"} {
		if !strings.Contains(waiting, want) {
			t.Errorf("the entry lacks %q:\n%s", want, waiting)
		}
	}
	if n := strings.Count(waiting, `name="result"`); n != 3 {
		t.Errorf("%d ticks, want one per proposal", n)
	}
	if strings.Contains(waiting, `href="/ui/review"`) {
		t.Error("the same proposals stand a second time in the generic proposals row")
	}
	if !strings.Contains(page, `data-f="workflows"`) {
		t.Error("no chip for the workflows")
	}
	// Nothing was decided by looking.
	if got := resultStates(t, e, run.ID); strings.Join(got, ",") != "proposed,proposed,proposed" {
		t.Fatalf("states: %v", got)
	}

	// Two accepted with one action; the third waits.
	resp := tpPost(t, e, e.Owner, "/ui/inbox/proposals", url.Values{"verdict": {"approve"},
		"result": {strconv.FormatInt(results[0].ID, 10), strconv.FormatInt(results[1].ID, 10)}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "pdone=approve") || !strings.Contains(resp.Header.Get("Location"), "pn=2") {
		t.Fatalf("approve -> %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if got := resultStates(t, e, run.ID); strings.Join(got, ",") != "accepted,accepted,proposed" {
		t.Fatalf("states after the batch: %v", got)
	}
	for _, r := range results[:2] {
		if k, err := e.St.KnowledgeByID(r.NoteID); err != nil || k.Confidence != "verified" {
			t.Fatalf("entry %d after the acceptance: %+v %v", r.NoteID, k, err)
		}
	}
	_, page = fetchPage(t, e.Owner, e.Base+resp.Header.Get("Location"))
	if !strings.Contains(page, "2 accepted.") || !strings.Contains(waitingBox(page), "1 proposal<") || strings.Contains(waitingBox(page), "Links laufen ab") {
		t.Errorf("the page after the batch:\n%s", waitingBox(page))
	}

	// The same proposal accepted again, and one that is not in the viewer's inbox:
	// counted as left, nothing applied twice.
	resp = tpPost(t, e, e.Owner, "/ui/inbox/proposals", url.Values{"verdict": {"approve"}, "result": {strconv.FormatInt(results[0].ID, 10), "99999"}})
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); !strings.Contains(loc, "pn=0") || !strings.Contains(loc, "pfail=2") {
		t.Fatalf("a double click -> %q", loc)
	}
	// The member may not decide it at all.
	resp = tpPost(t, e, e.Member, "/ui/inbox/proposals", url.Values{"verdict": {"reject"}, "result": {strconv.FormatInt(results[2].ID, 10)}})
	resp.Body.Close()
	if got := resultStates(t, e, run.ID); got[2] != store.ResultProposed {
		t.Fatalf("a member rejected a proposal: %v", got)
	}
	// Rejected by the owner.
	resp = tpPost(t, e, e.Owner, "/ui/inbox/proposals", url.Values{"verdict": {"reject"}, "result": {strconv.FormatInt(results[2].ID, 10)}})
	resp.Body.Close()
	if got := resultStates(t, e, run.ID); strings.Join(got, ",") != "accepted,accepted,rejected" {
		t.Fatalf("states after the rejection: %v", got)
	}
	_, page = fetchPage(t, e.Owner, e.Base+"/ui/inbox")
	if strings.Contains(page, "data-props") {
		t.Error("a decided run still waits")
	}
}

// AC-847.3: what the proposal queue sets aside stands under the entry of its
// run, folded, with the reason; one click brings it back, and it is never gone.
func TestParkedProposalsStandFoldedUnderTheirRunAndComeBack(t *testing.T) {
	e := ovEnv(t)
	run, results := seedWorkflowProposals(t, e)
	if err := e.St.ParkWorkflowResult(results[2].ID, store.ParkOld); err != nil {
		t.Fatal(err)
	}
	if err := e.St.SetWorkflowResultBundle(results[0].ID, "REQ-12"); err != nil {
		t.Fatal(err)
	}
	if err := e.St.SetWorkflowResultBundle(results[1].ID, "REQ-12"); err != nil {
		t.Fatal(err)
	}
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/inbox")
	waiting := waitingBox(page)
	for _, want := range []string{"2 proposals", `class="pparked"`, "1 set aside", "Waited too long", `data-prop-restore`, "Bring back", `class="pgrp">REQ-12<`} {
		if !strings.Contains(waiting, want) {
			t.Errorf("the entry lacks %q:\n%s", want, waiting)
		}
	}
	if n := strings.Count(waiting, `class="pgrp"`); n != 1 {
		t.Errorf("a bundle is named %d times, want once", n)
	}
	resp := tpPost(t, e, e.Owner, "/ui/inbox/proposals", url.Values{"verdict": {"restore"}, "result": {strconv.FormatInt(results[2].ID, 10)}})
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); !strings.Contains(loc, "pdone=restore") || !strings.Contains(loc, "pn=1") {
		t.Fatalf("restore -> %q", loc)
	}
	_, page = fetchPage(t, e.Owner, e.Base+"/ui/inbox")
	if !strings.Contains(waitingBox(page), "3 proposals") || strings.Contains(waitingBox(page), `class="pparked"`) {
		t.Errorf("the restored proposal does not wait again:\n%s", waitingBox(page))
	}
	if got := resultStates(t, e, run.ID); strings.Join(got, ",") != "proposed,proposed,proposed" {
		t.Fatalf("states: %v", got)
	}
}

// AC-847.2: a hint is read and leaves; it asks for nothing and is shown in the
// words of the reader's language when the server wrote it.
func TestAHintStandsInTheInboxUntilItIsRead(t *testing.T) {
	e := ovEnv(t)
	if _, err := e.St.AddInboxHint(store.InboxHint{Project: shellProject, Source: "melden", Title: "Die Pipeline war zweimal rot", Body: "Zuletzt nach dem Merge von #12.", Dedupe: "a"}, []int64{2}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.St.AddInboxHint(store.InboxHint{Source: "system", Code: "cap80", Args: []string{"80", "20.00", "25.00"}, Dedupe: "b"}, []int64{2}); err != nil {
		t.Fatal(err)
	}
	// What is for somebody else is not shown.
	if _, err := e.St.AddInboxHint(store.InboxHint{Source: "x", Title: "Nur für Alice", Dedupe: "c"}, []int64{1}); err != nil {
		t.Fatal(err)
	}
	_, page := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	for _, want := range []string{"Die Pipeline war zweimal rot", "80 % of the monthly cap used (20.00 of 25.00 USD).", `action="/ui/inbox/hint-read"`, `data-f="workflows"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the inbox lacks %q", want)
		}
	}
	if strings.Contains(page, "Nur für Alice") {
		t.Error("a hint of somebody else")
	}
	id := regexp.MustCompile(`action="/ui/inbox/hint-read"><input type="hidden" name="csrf_token" value="[^"]*"><input type="hidden" name="id" value="(\d+)"`).FindStringSubmatch(page)
	if id == nil {
		t.Fatalf("no button to read a hint:\n%s", inboxBody(page))
	}
	resp := tpPost(t, e, e.Member, "/ui/inbox/hint-read", url.Values{"id": {id[1]}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("read -> %d", resp.StatusCode)
	}
	hints, _ := e.St.InboxHintsOf(2, 10)
	if len(hints) != 1 {
		t.Fatalf("hints left: %+v", hints)
	}
	// Somebody else's hint cannot be read away.
	other, _ := e.St.InboxHintsOf(1, 10)
	resp = tpPost(t, e, e.Member, "/ui/inbox/hint-read", url.Values{"id": {strconv.FormatInt(other[0].ID, 10)}})
	resp.Body.Close()
	if again, _ := e.St.InboxHintsOf(1, 10); len(again) != 1 {
		t.Fatal("a member read the hint of the owner")
	}
}

// AC-847.4: Insights counts accepted, rejected and unread proposals and the cost
// per accepted one, but only from five runs with a verdict.
func TestInsightsShowsTheFiguresOfProposalsOnlyFromEnoughJudgedRuns(t *testing.T) {
	e := ovEnv(t)
	run, results := seedWorkflowProposals(t, e)
	resp := tpPost(t, e, e.Owner, "/ui/inbox/proposals", url.Values{"verdict": {"approve"}, "result": {strconv.FormatInt(results[0].ID, 10)}})
	resp.Body.Close()
	_ = run
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/insights")
	for _, want := range []string{"ins-props", "melden", "from 5 runs with a verdict", "1 so far"} {
		if !strings.Contains(page, want) {
			t.Errorf("insights lacks %q", want)
		}
	}
	if strings.Contains(page, `data-label="Accepted"`) {
		t.Errorf("figures from one judged run:\n%s", page)
	}
	stats, err := e.St.WorkflowProposalStats([]string{shellProject}, "")
	if err != nil || len(stats) != 1 || stats[0].Accepted != 1 || stats[0].Unread != 2 || stats[0].Enough() {
		t.Fatalf("stats: %+v %v", stats, err)
	}
}
