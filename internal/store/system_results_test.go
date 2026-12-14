package store

import (
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// What the gardener files in a run is the run's results: one row per entry,
// waiting while the entry waits, settled when a person or a rule decides it.
func TestTheGardenersFilingsAreResultsOfItsRun(t *testing.T) {
	st, o := gardenFixture(t)
	g := DefaultGardenSettings(o.ID)
	g.Enabled, g.Repos = true, []string{"github.com/alpha/one"}
	if err := st.SetGardenSettings("person:1", g); err != nil {
		t.Fatal(err)
	}
	id, err := st.StartGardenRun("person:3", o.ID, "github.com/alpha/one")
	if err != nil {
		t.Fatal(err)
	}
	file := func(ref string) int64 {
		n, err := st.InsertKnowledge(Knowledge{Type: "note", Title: "t " + ref, Body: "b", Scope: scope.Axes{Project: "github.com/alpha/one"},
			Person: "gardener", Harness: GardenerHarness, SessionRef: ref, Confidence: "staged"})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	ghost := file(GardenGhostRefPrefix + "a/b.go")
	check := file("gardener:check-knowledge:1")
	// A decision on a note of the run's repository from another harness is not its result.
	if _, err := st.InsertKnowledge(Knowledge{Type: "note", Title: "other", Body: "b", Scope: scope.Axes{Project: "github.com/alpha/one"}, Person: "x", Harness: "claude"}); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishGardenRun("person:3", id, "done", 1.5, ""); err != nil {
		t.Fatal(err)
	}
	var wr int64
	if err := st.db.QueryRow(`SELECT workflow_run_id FROM garden_runs WHERE id=?`, id).Scan(&wr); err != nil {
		t.Fatal(err)
	}
	res, err := st.WorkflowResultsOf(wr)
	if err != nil || len(res) != 2 {
		t.Fatalf("results = %+v %v", res, err)
	}
	if res[0].Kind != "description" || res[1].Kind != "knowledge" || res[0].State != ResultProposed || res[0].NoteID != ghost || res[1].NoteID != check {
		t.Fatalf("results = %+v", res)
	}
	// A person accepts the description, a rule approves nothing here; undo of an
	// automatic one settles the row once.
	if err := st.SettleSystemResultOfNote(ghost, ResultProposed, ResultAccepted, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.SettleSystemResultOfNote(check, ResultProposed, ResultRejected, 1); err != nil {
		t.Fatal(err)
	}
	res, _ = st.WorkflowResultsOf(wr)
	if res[0].State != ResultAccepted || res[1].State != ResultRejected || res[0].DecidedBy != 1 {
		t.Fatalf("after the decisions: %+v", res)
	}
	// The workflow engine's own proposal lookup never finds the gardener's rows.
	if _, err := st.WorkflowResultOfNote(check); err == nil {
		t.Fatal("a rejected gardener result is still a waiting proposal")
	}
}

func TestAnEntryApprovedByARuleBeforeTheRunEndsIsAnAutomaticResult(t *testing.T) {
	st, o := gardenFixture(t)
	g := DefaultGardenSettings(o.ID)
	g.Enabled, g.Repos = true, []string{"github.com/alpha/one"}
	if err := st.SetGardenSettings("person:1", g); err != nil {
		t.Fatal(err)
	}
	id, _ := st.StartGardenRun("person:3", o.ID, "github.com/alpha/one")
	n, err := st.InsertKnowledge(Knowledge{Type: "note", Title: "d", Body: "b", Scope: scope.Axes{Project: "github.com/alpha/one"},
		Person: "gardener", Harness: GardenerHarness, SessionRef: GardenGhostRefPrefix + "x.go", Confidence: "verified"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordGardenAuto(GardenAuto{OrgID: o.ID, Rule: GardenRuleDescription, NoteID: n, Project: "github.com/alpha/one", TargetKind: "ghost", TargetID: "x.go", EnabledBy: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishGardenRun("person:3", id, "done", 0, ""); err != nil {
		t.Fatal(err)
	}
	var wr int64
	_ = st.db.QueryRow(`SELECT workflow_run_id FROM garden_runs WHERE id=?`, id).Scan(&wr)
	res, _ := st.WorkflowResultsOf(wr)
	if len(res) != 1 || res[0].State != ResultAuto {
		t.Fatalf("results = %+v", res)
	}
	if e, ok := st.SystemResultAuto(res[0]); !ok || e.NoteID != n {
		t.Fatalf("auto line = %+v %v", e, ok)
	}
	if err := st.SettleSystemResultOfNote(n, ResultAuto, ResultUndone, 1); err != nil {
		t.Fatal(err)
	}
	res, _ = st.WorkflowResultsOf(wr)
	if res[0].State != ResultUndone || res[0].UndoneAt == "" {
		t.Fatalf("undone = %+v", res)
	}
}

// The distiller is off for everybody until an owner switches it on, and a pass
// of it is a run of its block with its cost, whose filings are its results.
func TestTheDistillerIsOffByDefaultAndItsPassIsARun(t *testing.T) {
	st, o := gardenFixture(t)
	if p, _ := st.DistillProjects(); len(p) != 0 {
		t.Fatalf("projects before any switch: %v", p)
	}
	g, _ := st.GardenSettingsFor(o.ID)
	if g.Distill {
		t.Fatal("the distiller is on by default")
	}
	g.Distill = true
	if err := st.SetGardenSettings("person:2", g); err == nil {
		t.Fatal("a member switched the distiller on")
	}
	if err := st.SetGardenSettings("person:1", g); err != nil {
		t.Fatal(err)
	}
	if g, _ := st.GardenSettingsFor(o.ID); !g.Distill || g.Enabled {
		t.Fatalf("settings = %+v", g)
	}
	if p, _ := st.DistillProjects(); len(p) != 2 {
		t.Fatalf("projects = %v", p)
	}
	started := time.Now().UTC().Add(-time.Minute)
	n, err := st.InsertKnowledge(Knowledge{Type: "pitfall", Title: "x", Body: "b", Scope: scope.Axes{Project: "github.com/alpha/one"},
		Person: "p", Origin: "distilled", Confidence: "quarantined", SessionRef: "session:1#0"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.RecordDistillRun(DistillRun{Project: "github.com/alpha/one", StartedAt: started, State: RunDone, Sessions: 3, Items: 1, Skipped: 2, CostUSD: 0.42})
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := st.WorkflowRunByID(run)
	if err != nil || got.Workflow != DistillBlock || got.CostUSD != 0.42 || got.State != RunDone || got.TriggerID != -1 {
		t.Fatalf("run = %+v %v", got, err)
	}
	if got.Result != "3 sessions, 1 items, 2 already proposed" {
		t.Fatalf("result = %q", got.Result)
	}
	res, _ := st.WorkflowResultsOf(run)
	if len(res) != 1 || res[0].NoteID != n || res[0].State != ResultProposed || res[0].Kind != "knowledge" {
		t.Fatalf("results = %+v", res)
	}
	// The same entry is not the result of a second run.
	run2, err := st.RecordDistillRun(DistillRun{Project: "github.com/alpha/one", StartedAt: started, State: RunDone, Sessions: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res, _ := st.WorkflowResultsOf(run2); len(res) != 0 {
		t.Fatalf("second run results = %+v", res)
	}
	if _, err := st.RecordDistillRun(DistillRun{Project: "github.com/nobody/none", State: RunDone}); err == nil {
		t.Fatal("a run in an unknown project")
	}
	// Off again: the project leaves the list.
	g.Distill = false
	if err := st.SetGardenSettings("person:1", g); err != nil {
		t.Fatal(err)
	}
	if p, _ := st.DistillProjects(); len(p) != 0 {
		t.Fatalf("projects after the switch is off: %v", p)
	}
}

// A finding that says what an open proposal already says is left out; one that
// only shares a word, or sits next to an entry nobody proposes, is not.
func TestAFindingThatAnOpenProposalAlreadyMakesIsADuplicate(t *testing.T) {
	st, _ := gardenFixture(t)
	proj := "github.com/alpha/one"
	if _, err := st.InsertKnowledge(Knowledge{Type: "pitfall", Title: "SQLite writer queue blocks on long transactions", Body: "b", Scope: scope.Axes{Project: proj},
		Person: "w", Harness: "workflow", Confidence: "staged", SessionRef: "workflow-run:9"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertKnowledge(Knowledge{Type: "note", Title: "Verified entry about the writer queue and long transactions", Body: "b", Scope: scope.Axes{Project: proj},
		Person: "w", Confidence: "verified"}); err != nil {
		t.Fatal(err)
	}
	for title, want := range map[string]bool{
		"Long transactions block the SQLite writer queue": true,
		"sqlite writer queue blocks on long transactions": true,
		"The queue of the cache":                          false,
		"Verified entry about the writer queue":           false,
		"":                                                false,
	} {
		if got := st.DuplicateOfOpenProposal(proj, title); got != want {
			t.Errorf("%q: duplicate = %v, want %v", title, got, want)
		}
	}
	if st.DuplicateOfOpenProposal("github.com/alpha/two", "Long transactions block the SQLite writer queue") {
		t.Error("a proposal of another project counts")
	}
}

// An entry that ends by another way than the review page (archived by a newer
// distillation, retired, deprecated, confirmed through the API) ends its result
// with it, so no result waits for an entry that is gone; one that ended before
// the run was recorded is recorded as it stands.
func TestAResultFollowsItsEntryWhateverEndsIt(t *testing.T) {
	st, o := gardenFixture(t)
	g := DefaultGardenSettings(o.ID)
	g.Enabled, g.Repos = true, []string{"github.com/alpha/one"}
	if err := st.SetGardenSettings("person:1", g); err != nil {
		t.Fatal(err)
	}
	proj := "github.com/alpha/one"
	id, _ := st.StartGardenRun("person:3", o.ID, proj)
	file := func(title string) int64 {
		n, err := st.InsertKnowledge(Knowledge{Type: "note", Title: title, Body: "b", Scope: scope.Axes{Project: proj},
			Person: "gardener", Harness: GardenerHarness, SessionRef: "gardener:check-knowledge:1", Confidence: "staged"})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	archived, confirmed, early := file("a"), file("b"), file("c")
	if _, err := st.db.Exec(`UPDATE knowledge SET status='archived' WHERE id=?`, early); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishGardenRun("person:3", id, "done", 0, ""); err != nil {
		t.Fatal(err)
	}
	var wr int64
	_ = st.db.QueryRow(`SELECT workflow_run_id FROM garden_runs WHERE id=?`, id).Scan(&wr)
	state := func(note int64) string {
		var s string
		if err := st.db.QueryRow(`SELECT state FROM workflow_run_results WHERE run_id=? AND note_id=?`, wr, note).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if state(early) != ResultRejected || state(archived) != ResultProposed || st.WorkflowProposalsWaiting(proj) != 2 {
		t.Fatalf("after the run: early=%s archived=%s waiting=%d", state(early), state(archived), st.WorkflowProposalsWaiting(proj))
	}
	if _, err := st.db.Exec(`UPDATE knowledge SET status='archived' WHERE id=?`, archived); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE knowledge SET confidence='verified' WHERE id=?`, confirmed); err != nil {
		t.Fatal(err)
	}
	if state(archived) != ResultRejected || state(confirmed) != ResultAccepted || st.WorkflowProposalsWaiting(proj) != 0 {
		t.Fatalf("after the changes: archived=%s confirmed=%s waiting=%d", state(archived), state(confirmed), st.WorkflowProposalsWaiting(proj))
	}
}

// A user's workflow may use the block of the distiller under its name; its runs
// are no runs of the system workflow.
func TestSystemFilterLeavesOutRunsOfTheEngine(t *testing.T) {
	st, _ := gardenFixture(t)
	proj := "github.com/alpha/one"
	if _, err := st.RecordDistillRun(DistillRun{Project: proj, State: RunDone}); err != nil {
		t.Fatal(err)
	}
	ev, err := st.db.Exec(`INSERT INTO workflow_events(kind,project,org_id,subject_kind,subject_id,data,origin_kind,origin_person,chain_depth,dedupe_key,created_at,dispatched_at)
		VALUES('schedule',?,0,'x','1','{}','system','x',0,'k',?,?)`, proj, now(), now())
	if err != nil {
		t.Fatal(err)
	}
	evID, _ := ev.LastInsertId()
	if _, err := st.db.Exec(`INSERT INTO workflow_runs(org_id,project,workflow,trigger_id,event_id,state,created_at) VALUES(0,?,?,5,?,'done',?)`, proj, DistillBlock, evID, now()); err != nil {
		t.Fatal(err)
	}
	runs, err := st.WorkflowRunsIn(proj, WorkflowRunFilter{Workflow: DistillBlock, System: true, Limit: 10})
	if err != nil || len(runs) != 1 || runs[0].TriggerID != -1 {
		t.Fatalf("runs = %+v %v", runs, err)
	}
}
