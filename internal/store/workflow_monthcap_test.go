package store

import (
	"strconv"
	"testing"
	"time"
)

// bookSpend writes settled calls of a workflow into the ledger, as the proxy
// does when a call ends.
func bookSpend(t *testing.T, st *Store, orgID int64, project, workflow string, usd float64, at time.Time) {
	t.Helper()
	if _, err := st.db.Exec(`INSERT INTO ai_calls(run_id,org_id,project,workflow,connection_id,connection,via,model,cost_usd,status,created_at)
		VALUES(0,?,?,?,1,'c','own','m',?,200,?)`, orgID, project, workflow, usd, at.UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
}

func ideaEvent(t *testing.T, st *Store, project, id string) {
	t.Helper()
	if _, _, err := st.RecordWorkflowEvent(WorkflowEventInput{Kind: EventIdeaCreated, Project: project, SubjectKind: "idea", SubjectID: id,
		Origin: EventOrigin{Kind: OriginHuman, Person: "robin"}, DedupeKey: "monthcap-" + id}); err != nil {
		t.Fatal(err)
	}
}

// REQ-881, AC-881.8: a workflow whose month budget is used up starts no run:
// the dispatcher writes it as budget with the cap as reason. Another workflow,
// and the same workflow in the next month, are not affected.
func TestAWorkflowWithItsMonthBudgetUsedUpStartsNoRun(t *testing.T) {
	st, o, _ := aiFixture(t)
	if err := st.SetAICap("person:1", AICap{OrgID: o.ID, Workflow: "wf/teuer", MonthUSD: 5}); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"wf/teuer", "wf/billig"} {
		mustTrigger(t, st, WorkflowTrigger{Project: aiProject, Workflow: w, EventKind: EventIdeaCreated})
	}
	// 4.90 of 5: there is room, both start.
	bookSpend(t, st, o.ID, aiProject, "wf/teuer", 4.9, time.Now())
	ideaEvent(t, st, aiProject, "1")
	if rep := mustDispatch(t, st); rep.Queued != 2 {
		t.Fatalf("with room left: %+v", rep)
	}
	// The run that crosses the cap is allowed to finish; the next merge is not.
	bookSpend(t, st, o.ID, aiProject, "wf/teuer", 2.27, time.Now())
	if c := st.WorkflowMonthCap(o.ID, aiProject, "wf/teuer"); !c.Used || c.Limit != 5 || c.Spent < 7.16 {
		t.Fatalf("month cap: %+v", c)
	}
	ideaEvent(t, st, aiProject, "2")
	rep := mustDispatch(t, st)
	if rep.Queued != 1 || rep.Skipped != 1 {
		t.Fatalf("after 7.17 of 5: %+v", rep)
	}
	for _, r := range runsOf(t, st, aiProject, WorkflowRunFilter{SubjectKind: "idea", SubjectID: "2"}) {
		switch r.Workflow {
		case "wf/teuer":
			if r.State != RunBudget || r.Reason != AICapWorkflow || r.FinishedAt == "" {
				t.Errorf("wf/teuer: %s (%q)", r.State, r.Reason)
			}
		default:
			if r.State != RunQueued {
				t.Errorf("%s: %s (%q)", r.Workflow, r.State, r.Reason)
			}
		}
	}
	// Spending of last month does not count.
	if err := st.SetAICap("person:1", AICap{OrgID: o.ID, Workflow: "wf/alt", MonthUSD: 1}); err != nil {
		t.Fatal(err)
	}
	bookSpend(t, st, o.ID, aiProject, "wf/alt", 50, time.Now().AddDate(0, -2, 0))
	if c := st.WorkflowMonthCap(o.ID, aiProject, "wf/alt"); c.Used || c.Spent != 0 {
		t.Fatalf("spending of an earlier month: %+v", c)
	}
}

// The budget in the file of a workflow (budget: month_usd) is the cap, also when
// the settings set none; the lower of the two applies.
func TestTheMonthBudgetInTheFileOfAWorkflowStopsItsRuns(t *testing.T) {
	w := newPainWorld(t)
	st := w.st
	p, ok := st.ProjectByRemote(roleProject)
	if !ok {
		t.Fatal("no project")
	}
	save := WorkflowDefSave{Project: roleProject, Name: "wuensche-im-pr", Event: EventIdeaCreated, Uses: "ghosttree/echo", Via: WorkflowViaWeb, MonthUSD: 5,
		Text: "---\non: idea.created\nuses: ghosttree/echo\nbudget:\n  month_usd: 5\n---\n"}
	if _, err := st.SaveWorkflowDef(principalOfID(2), save); err != nil {
		t.Fatal(err)
	}
	bookSpend(t, st, p.OrgID, roleProject, "wuensche-im-pr", 7.17, time.Now())
	if c := st.WorkflowMonthCap(p.OrgID, roleProject, "wuensche-im-pr"); !c.Used || c.Limit != 5 {
		t.Fatalf("cap from the file: %+v", c)
	}
	ideaEvent(t, st, roleProject, strconv.Itoa(1))
	mustDispatch(t, st)
	runs := runsOf(t, st, roleProject, WorkflowRunFilter{Workflow: "wuensche-im-pr"})
	if len(runs) != 1 || runs[0].State != RunBudget || runs[0].Reason != AICapWorkflow {
		t.Fatalf("runs: %+v", runs)
	}
	// A looser cap in the settings does not loosen the file.
	if err := st.SetAICap("person:1", AICap{OrgID: p.OrgID, Workflow: "wuensche-im-pr", MonthUSD: 100}); err != nil {
		t.Fatal(err)
	}
	if c := st.WorkflowMonthCap(p.OrgID, roleProject, "wuensche-im-pr"); !c.Used || c.Limit != 5 {
		t.Fatalf("the lower cap applies: %+v", c)
	}
}
