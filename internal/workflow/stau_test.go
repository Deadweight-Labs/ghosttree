package workflow

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-847, AC-847.3: the proposal queue bundles proposals about one object and
// sets aside, never deletes, those whose evidence is gone or that are old. What
// it set aside is still proposed, a person brings it back, and the queue does
// not set it aside a second time.
func TestTheProposalQueueBundlesParksAndNeverDeletes(t *testing.T) {
	st := engineStore(t)
	seedMemberText(t, st)
	title := "feat: Anmeldung per Link mit Ablaufzeit"
	e := proposeEngine(t, st, func(in Input) {
		in.Propose(Result{Kind: ResultCriterion, Title: "Link läuft ab", RequestID: 1, Evidence: []string{"Anmeldung per Link"}})
		in.Propose(Result{Kind: ResultCriterion, Title: "Ablaufzeit einstellbar", RequestID: 1, Evidence: []string{"Anmeldung per Link"}})
		in.Propose(Result{Kind: ResultKnowledge, Type: "pitfall", Title: "Links laufen ab", Body: "Zehn Minuten.", Evidence: []string{"Anmeldung per Link"}})
	})
	saveDefAs(t, st, "melden", "---\non: pr.merged\ninputs: [pr.title]\nuses: ghosttree/echo\nresults:\n  knowledge: 1\n  criterion: 2\n---\n", 0)
	mergedTitled(t, st, "1", title)
	if _, err := e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().UTC()

	// A dry count changes nothing.
	tally, err := TidyProposals(ctx, st, project, now, false)
	if err != nil || tally.Open != 3 || tally.Bundles != 1 || tally.Bundled != 2 || tally.ParkedTotal() != 0 {
		t.Fatalf("dry tally: %+v %v", tally, err)
	}
	open, _ := st.OpenWorkflowResults(project)
	for _, r := range open {
		if r.Bundle != "" {
			t.Fatalf("a dry count wrote a bundle: %+v", r)
		}
	}
	// The real run bundles the two criteria of the same issue.
	tally, err = TidyProposals(ctx, st, project, now, true)
	if err != nil || tally.Bundled != 2 || tally.Unchanged != 3 {
		t.Fatalf("tally: %+v %v", tally, err)
	}
	bundled := 0
	for _, r := range mustOpen(t, st) {
		if r.Bundle == "REQ-1" {
			bundled++
		}
	}
	if bundled != 2 {
		t.Fatalf("%d results bundled under REQ-1", bundled)
	}
	if !strings.Contains(tally.String(), "3 waiting, 2 bundled in 1 groups, 0 set aside") {
		t.Fatalf("the numbers of the run: %s", tally)
	}

	// The issue is dropped: the evidence of both criteria is gone.
	if err := st.DropRequest(1, "doppelt", "robin"); err != nil {
		t.Fatal(err)
	}
	tally, err = TidyProposals(ctx, st, project, now, true)
	if err != nil || tally.Parked[store.ParkIssueClosed] != 2 || tally.Unchanged != 1 {
		t.Fatalf("after the issue closed: %+v %v", tally, err)
	}
	all := mustOpen(t, st)
	if len(all) != 3 {
		t.Fatalf("a parked proposal is deleted: %d results", len(all))
	}
	var parked []store.WorkflowResult
	for _, r := range all {
		if r.ParkedAt != "" {
			parked = append(parked, r)
			if r.State != store.ResultProposed || r.ParkReason != store.ParkIssueClosed {
				t.Fatalf("parked result: %+v", r)
			}
		}
	}
	if len(parked) != 2 {
		t.Fatalf("%d parked", len(parked))
	}
	// Brought back by a person, a proposal is left alone, even when it is old.
	if err := st.RestoreWorkflowResult(parked[0].ID); err != nil {
		t.Fatal(err)
	}
	tally, err = TidyProposals(ctx, st, project, now.Add(2*ProposalOldAfter), true)
	if err != nil || tally.Parked[store.ParkOld] != 1 || tally.Open != 2 {
		t.Fatalf("after the restore, with age: %+v %v", tally, err)
	}
	for _, r := range mustOpen(t, st) {
		if r.ID == parked[0].ID && r.ParkedAt != "" {
			t.Fatalf("the queue parked a restored proposal again: %+v", r)
		}
	}
	// The result of the run carries only numbers.
	if got := tally.String(); !strings.Contains(got, "old 1") {
		t.Fatalf("the reasons are not in the numbers: %s", got)
	}
}

func mustOpen(t *testing.T, st *store.Store) []store.WorkflowResult {
	t.Helper()
	out, err := st.OpenWorkflowResults(project)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The queue as a workflow of its template: on a schedule, no model, the numbers
// in the result of the run, and a note for the people who decide.
func TestTheProposalQueueRunsAsATemplateOnTheScheduleWithoutAModel(t *testing.T) {
	tpl, ok := TemplateByName("vorschlags-stau")
	if !ok {
		t.Fatal("no template")
	}
	d, rep := Check(tpl.Text, Env{})
	if !rep.OK() || d.On != store.EventSchedule || d.Model != "" || rep.MaxRunUSD != 0 || rep.Block != ProposalQueueName {
		t.Fatalf("check: %+v %+v", d, rep)
	}
	st := engineStore(t)
	seedMemberText(t, st)
	e := proposeEngine(t, st, func(in Input) {
		in.Propose(Result{Kind: ResultCriterion, Title: "Link läuft ab", RequestID: 1, Evidence: []string{"Anmeldung per Link"}})
	})
	saveDefAs(t, st, "melden", "---\non: pr.merged\ninputs: [pr.title]\nuses: ghosttree/echo\nresults:\n  criterion: 1\n---\n", 0)
	mergedTitled(t, st, "1", "feat: Anmeldung per Link mit Ablaufzeit")
	if _, err := e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := st.DropRequest(1, "doppelt", "robin"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: project, Name: "stau", Text: tpl.Text, Event: d.On, Uses: d.Uses}); err != nil {
		t.Fatal(err)
	}
	run, ok2 := runQueue(t, st, e)
	if !ok2 || run.State != store.RunDone || !strings.Contains(run.Result, "1 set aside (issue_closed 1)") || run.CostUSD != 0 {
		t.Fatalf("queue run: %+v", run)
	}
	hints, err := st.InboxHintsOf(1, 10)
	if err != nil || len(hints) != 1 || hints[0].Code != "queue_parked" || hints[0].Args[0] != "1" {
		t.Fatalf("the note for the owner: %+v %v", hints, err)
	}
}

// runQueue starts the queue by hand, as the schedule would, and runs it.
func runQueue(t *testing.T, st *store.Store, e *Engine) (store.WorkflowRun, bool) {
	t.Helper()
	if _, err := st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "stau"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	runs, err := st.WorkflowRunsIn(project, store.WorkflowRunFilter{Workflow: "stau", Limit: 1})
	if err != nil || len(runs) != 1 {
		return store.WorkflowRun{}, false
	}
	return runs[0], true
}

// AC-847.2: a workflow that declares the kind "hint" writes a note into the
// inbox of the people who decide; nothing to accept, once per run and number.
func TestAHintOfAWorkflowReachesTheInboxWithoutAProposal(t *testing.T) {
	st := engineStore(t)
	e := proposeEngine(t, st, func(in Input) {
		in.Propose(Result{Kind: ResultHint, Title: "Die Pipeline war zweimal rot", Body: "Zuletzt nach dem Merge von #12."})
		in.Propose(Result{Kind: ResultHint, Title: "Ein zweiter, über der Grenze"})
		in.Propose(Result{Kind: ResultHint})
	})
	saveDefAs(t, st, "melden", "---\non: pr.merged\ninputs: [pr.title]\nuses: ghosttree/echo\nresults:\n  hint: 1\n---\n", 0)
	mergedTitled(t, st, "1", "feat: etwas")
	if _, err := e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	run := lastRun(t, st)
	if !strings.Contains(run.Result, "0 proposed, 0 applied, 2 refused, 1 noted") {
		t.Fatalf("run result: %q", run.Result)
	}
	hints, err := st.InboxHintsOf(1, 10)
	if err != nil || len(hints) != 1 || hints[0].Title != "Die Pipeline war zweimal rot" || hints[0].Source != "melden" || hints[0].Project != project {
		t.Fatalf("hints: %+v %v", hints, err)
	}
	if groups, _ := st.Access(store.Principal{ID: "person:1"}).WorkflowProposalGroups(project); len(groups) != 0 {
		t.Fatalf("a hint is no proposal: %+v", groups)
	}
	results, _ := st.WorkflowResultsOf(run.ID)
	if len(results) != 3 || results[0].State != store.ResultAuto || results[1].Reason != store.ResultOverMax || results[2].Reason != store.ResultOverMax {
		t.Fatalf("results: %+v", results)
	}
	if err := st.ReadInboxHint(1, hints[0].ID); err != nil {
		t.Fatal(err)
	}
	if hints, _ = st.InboxHintsOf(1, 10); len(hints) != 0 {
		t.Fatalf("a read hint stays: %+v", hints)
	}
	// A workflow that did not declare the kind writes nothing.
	if err := Hint(st, project, "x", "", "", "k"); err == nil {
		t.Fatal("a hint without text")
	}
}

// AC-847.5: at 80 percent of a monthly cap the owner gets a note, once a month;
// under a rate of accepted proposals the people who decide get the suggestion
// to pause the workflow or sharpen its instruction. Nothing is switched off.
func TestTheOwnerIsToldAtEightyPercentAndALowRateGetsASuggestion(t *testing.T) {
	st := engineStore(t)
	p, _ := st.ProjectByRemote(project)
	usage := []store.CapUsage{
		{OrgID: p.OrgID, Limit: 25, Spent: 19.9},
		{OrgID: p.OrgID, Workflow: "melden", Limit: 5, Spent: 4.0},
		{OrgID: p.OrgID, Workflow: "ruhig", Limit: 5, Spent: 1.0},
	}
	if n := watchCapUsage(st, p.OrgID, usage); n != 1 {
		t.Fatalf("%d notes at 79.6 percent of the owner's cap and 80 percent of one workflow", n)
	}
	usage[0].Spent = 20
	if n := watchCapUsage(st, p.OrgID, usage); n != 1 {
		t.Fatalf("the owner's cap reaches 80 percent: %d new notes", n)
	}
	if n := watchCapUsage(st, p.OrgID, usage); n != 0 {
		t.Fatalf("the same month tells the owner again: %d", n)
	}
	hints, _ := st.InboxHintsOf(1, 10)
	if len(hints) != 2 {
		t.Fatalf("hints: %+v", hints)
	}
	codes := map[string]bool{}
	for _, h := range hints {
		codes[h.Code] = true
	}
	if !codes["cap80"] || !codes["cap80_workflow"] {
		t.Fatalf("codes: %v", codes)
	}

	// Ten proposals judged over five runs, two of them accepted.
	e := proposeEngine(t, st, func(in Input) {
		for i := 0; i < 2; i++ {
			in.Propose(Result{Kind: ResultKnowledge, Title: "Wissen " + in.Event.SubjectID + string(rune('a'+i)), Evidence: []string{"Anmeldung per Link"}})
		}
	})
	saveDefAs(t, st, "melden", "---\non: pr.merged\ninputs: [pr.title]\nuses: ghosttree/echo\nresults:\n  knowledge: 2\n---\n", 0)
	for i := 1; i <= 5; i++ {
		mergedTitled(t, st, string(rune('0'+i)), "feat: Anmeldung per Link mit Ablaufzeit")
		if _, err := e.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := WatchProposalRates(st, project); n != 0 {
		t.Fatalf("a note before anybody judged: %d", n)
	}
	runs, _ := st.WorkflowRunsIn(project, store.WorkflowRunFilter{Workflow: "melden", Limit: 20})
	accepted := 0
	for _, run := range runs {
		results, _ := st.WorkflowResultsOf(run.ID)
		for i, res := range results {
			to := store.ResultRejected
			if accepted < 2 && i == 0 {
				to = store.ResultAccepted
				accepted++
			}
			if err := st.SettleWorkflowResult(res.ID, store.ResultProposed, to, "", 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	stats, err := st.WorkflowProposalStats([]string{project}, "")
	if err != nil || len(stats) != 1 || stats[0].Accepted != 2 || stats[0].Rejected != 8 || stats[0].JudgedRuns != 5 || !stats[0].Low() {
		t.Fatalf("stats: %+v %v", stats, err)
	}
	if n := WatchProposalRates(st, project); n != 1 {
		t.Fatalf("the suggestion: %d notes", n)
	}
	if n := WatchProposalRates(st, project); n != 0 {
		t.Fatalf("the suggestion twice in a month: %d", n)
	}
	// Nothing is switched off by it.
	if def, err := st.WorkflowDefByName(project, "melden"); err != nil || !def.Enabled {
		t.Fatalf("the workflow was switched off: %+v %v", def, err)
	}
}
