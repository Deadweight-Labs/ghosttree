package store

import (
	"strings"
	"testing"
)

// AC-846.1: the runs of one merge are made in the order of the steps, however
// the triggers were created; a block that is no step comes after them.
func TestTheRunsOfAMergeComeInTheOrderOfItsSteps(t *testing.T) {
	st := prFixture(t)
	// Created in the reverse of the order they must run in.
	for _, w := range []string{"ghosttree/echo", "ghosttree/chronicle", "ghosttree/pr-wishes", "ghosttree/pr-knowledge", "ghosttree/branch-knowledge", "ghosttree/package-close"} {
		mustTrigger(t, st, WorkflowTrigger{Project: prProject, Workflow: w, EventKind: EventPRMerged, Branch: "*"})
	}
	if _, err := st.RecordPullRequest(prEvent(7, "opened", "open", "feat/a")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordPullRequest(prEvent(7, "closed", "merged", "feat/a")); err != nil {
		t.Fatal(err)
	}
	if rep := mustDispatch(t, st); rep.Queued != 6 {
		t.Fatalf("dispatch: %+v", rep)
	}
	runs := runsOf(t, st, prProject, WorkflowRunFilter{SubjectKind: "pr", SubjectID: "7", Limit: 20})
	byID := map[int64]string{}
	var ids []int64
	for _, r := range runs {
		byID[r.ID] = r.Workflow
		ids = append(ids, r.ID)
	}
	// Oldest first is the order the executor takes them in.
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			if ids[j] < ids[i] {
				ids[i], ids[j] = ids[j], ids[i]
			}
		}
	}
	var got []string
	for _, id := range ids {
		got = append(got, byID[id])
	}
	want := []string{"ghosttree/package-close", "ghosttree/branch-knowledge", "ghosttree/pr-knowledge", "ghosttree/pr-wishes", "ghosttree/chronicle", "ghosttree/echo"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order of the runs: %v", got)
	}
}

func TestMergeStepRankKnowsTheOldNameOfTheIntake(t *testing.T) {
	for uses, want := range map[string]int{"ghosttree/package-close@v1": 1, "ghosttree/branch-knowledge": 2, "ghosttree/pr-knowledge": 3,
		"ghosttree/intake@v1": 4, "ghosttree/pr-wishes": 4, "ghosttree/chronicle": 5, "ghosttree/ask": 0, "": 0} {
		if got := MergeStepRank(uses); got != want {
			t.Errorf("%q: %d, want %d", uses, got, want)
		}
	}
}

// AC-846.3: what the earlier runs of an event cost is the spent part of the
// budget of the merge; a dry run does not count, a later run is not "before".
func TestWorkflowEventCostSumsTheRunsBefore(t *testing.T) {
	st := prFixture(t)
	mustTrigger(t, st, WorkflowTrigger{Project: prProject, Workflow: "ghosttree/package-close", EventKind: EventPRMerged, Branch: "*"})
	mustTrigger(t, st, WorkflowTrigger{Project: prProject, Workflow: "ghosttree/chronicle", EventKind: EventPRMerged, Branch: "*"})
	if _, err := st.RecordPullRequest(prEvent(7, "opened", "open", "feat/a")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordPullRequest(prEvent(7, "closed", "merged", "feat/a")); err != nil {
		t.Fatal(err)
	}
	mustDispatch(t, st)
	first, ev, ok, err := st.ClaimWorkflowRun()
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if err := st.FinishWorkflowRun(first.ID, WorkflowRunOutcome{State: RunDone, CostUSD: 0.4}); err != nil {
		t.Fatal(err)
	}
	second, _, _, _ := st.ClaimWorkflowRun()
	if got := st.WorkflowEventCost(ev.ID, second.ID); got != 0.4 {
		t.Fatalf("cost before the second run: %v", got)
	}
	if got := st.WorkflowEventCost(ev.ID, first.ID); got != 0 {
		t.Fatalf("cost before the first run: %v", got)
	}
}

// AC-846.6: intake and review hang on the same pr.pushed event, so they share
// its one window: pushes inside the window make no event and so no run for
// either; after it there is one event and one run for each, not two windows.
func TestIntakeAndReviewShareTheWindowOfAPullRequest(t *testing.T) {
	st := prFixture(t)
	mustTrigger(t, st, WorkflowTrigger{Project: prProject, Workflow: "ghosttree/intake", EventKind: EventPRPushed, Branch: "*"})
	mustTrigger(t, st, WorkflowTrigger{Project: prProject, Workflow: "ghosttree/pr-review", EventKind: EventPRPushed, Branch: "*"})
	record := func(action, sha string) {
		t.Helper()
		if _, err := st.RecordPullRequest(prEventAt(9, action, "open", "feat/z", sha)); err != nil {
			t.Fatal(err)
		}
	}
	record("opened", hdA)
	mustDispatch(t, st)
	record("synchronize", hdB)
	record("synchronize", hdC)
	mustDispatch(t, st)
	if runs := runsOf(t, st, prProject, WorkflowRunFilter{SubjectKind: "pr", SubjectID: "9", Limit: 20}); len(runs) != 0 {
		t.Fatalf("pushes inside the window made runs: %+v", runs)
	}
	backdate(t, st, "9")
	mustDispatch(t, st)
	perWorkflow := map[string]int{}
	for _, r := range runsOf(t, st, prProject, WorkflowRunFilter{SubjectKind: "pr", SubjectID: "9", Limit: 20}) {
		perWorkflow[r.Workflow]++
	}
	if perWorkflow["ghosttree/intake"] != 1 || perWorkflow["ghosttree/pr-review"] != 1 {
		t.Fatalf("runs after the window: %v", perWorkflow)
	}
	// The same event, so the same head: one pending entry, one window.
	if got := eventsOf(t, st, EventPRPushed, "9"); len(got) != 1 || got[0] != hdC {
		t.Fatalf("events: %v", got)
	}
}

// AC-846.4: the alias "klein" of a new server on Anthropic is the cheap model
// and is priced at its list price; the others stay on the model of the connection.
func TestKleinPointsAtTheCheapModelOnANewServer(t *testing.T) {
	st, _, _ := aiFixture(t)
	conn := AIFileConnection{Name: "standard", Format: AIFormatAnthropic, BaseURL: "http://127.0.0.1:4000", Model: "claude-sonnet-5-5", InUSD: 2, OutUSD: 10, KeyLast4: "abcd"}
	c, err := st.ImportFileAIConnection(conn)
	if err != nil {
		t.Fatal(err)
	}
	aliases, _ := st.ServerAIAliases()
	got := map[string]string{}
	for _, a := range aliases {
		got[a.Alias] = a.Model
	}
	if got["klein"] != DefaultSmallModel || got["mittel"] != "claude-sonnet-5-5" || got["gründlich"] != "claude-sonnet-5-5" {
		t.Fatalf("aliases: %v", got)
	}
	var in, out float64
	if err := st.db.QueryRow(`SELECT in_usd_per_mtok, out_usd_per_mtok FROM ai_connection_models WHERE connection_id=? AND model=?`, c.ID, DefaultSmallModel).Scan(&in, &out); err != nil || in != 0.10 || out != 0.50 {
		t.Fatalf("price of the small model: %v %v %v", in, out, err)
	}
}

// The cost of a merge is what the proxy booked per run (ai_calls), also of a run
// that failed or was interrupted and left a cost of 0 on the run itself.
func TestWorkflowEventCostCountsTheBookedCallsOfEveryRun(t *testing.T) {
	st := prFixture(t)
	for _, w := range []string{"ghosttree/package-close", "ghosttree/chronicle", "ghosttree/pr-knowledge"} {
		mustTrigger(t, st, WorkflowTrigger{Project: prProject, Workflow: w, EventKind: EventPRMerged, Branch: "*"})
	}
	if _, err := st.RecordPullRequest(prEvent(7, "opened", "open", "feat/a")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordPullRequest(prEvent(7, "closed", "merged", "feat/a")); err != nil {
		t.Fatal(err)
	}
	mustDispatch(t, st)
	book := func(run WorkflowRun, usd float64) {
		t.Helper()
		route := AIRoute{RunID: run.ID, OrgID: run.OrgID, Project: run.Project, Workflow: run.Workflow, Connection: AIConnection{ID: 1, Name: "c"}, Model: AIModel{Model: "m"}, Via: AIViaOwn}
		if _, err := st.RecordAICall(AICall{RunID: run.ID, Route: route, CostUSD: usd, Status: 200}); err != nil {
			t.Fatal(err)
		}
	}
	first, ev, _, _ := st.ClaimWorkflowRun()
	book(first, 0.3)
	book(first, 0.2)
	if err := st.FinishWorkflowRun(first.ID, WorkflowRunOutcome{State: RunFailed, Reason: "boom"}); err != nil { // cost on the run: 0
		t.Fatal(err)
	}
	second, _, _, _ := st.ClaimWorkflowRun()
	book(second, 0.1)
	if err := st.FinishWorkflowRun(second.ID, WorkflowRunOutcome{State: RunDone, CostUSD: 0.4}); err != nil { // the run's own figure is the larger
		t.Fatal(err)
	}
	third, _, _, _ := st.ClaimWorkflowRun()
	if got := st.WorkflowEventCost(ev.ID, third.ID); got < 0.8999 || got > 0.9001 {
		t.Fatalf("cost before the third run: %v, want 0.9 (0.5 booked of a failed run, 0.4 of the next)", got)
	}
}

// The real merge is the event the server wrote; one a person made by hand is not.
func TestMergeEventOfIsTheRealMergeNotARunByHand(t *testing.T) {
	st := prFixture(t)
	mustTrigger(t, st, WorkflowTrigger{Project: prProject, Workflow: "ghosttree/echo", EventKind: EventPRMerged, Branch: "*"})
	if got := st.MergeEventOf(prProject, "7"); got != 0 {
		t.Fatalf("before the merge: %d", got)
	}
	if _, err := st.RecordPullRequest(prEvent(7, "opened", "open", "feat/a")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordPullRequest(prEvent(7, "closed", "merged", "feat/a")); err != nil {
		t.Fatal(err)
	}
	real := st.MergeEventOf(prProject, "7")
	if real == 0 {
		t.Fatal("no real merge event")
	}
	if _, _, err := st.RecordWorkflowEvent(WorkflowEventInput{Kind: EventPRMerged, Project: prProject, SubjectKind: "pr", SubjectID: "7",
		Origin: EventOrigin{Kind: OriginHuman, Person: "person:1"}, DedupeKey: "manual:x"}); err != nil {
		t.Fatal(err)
	}
	if got := st.MergeEventOf(prProject, "7"); got != real {
		t.Fatalf("after a run by hand: %d, want %d", got, real)
	}
}
