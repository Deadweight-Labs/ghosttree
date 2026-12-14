package store

import (
	"errors"
	"strconv"
	"testing"
)

func startFixture(t *testing.T) *painWorld {
	t.Helper()
	w := newPainWorld(t)
	for _, n := range []int{7, 9} {
		if _, err := w.st.db.Exec(`INSERT INTO git_pull_requests(project,number,title,state,head_ref,base_ref,default_branch,merge_sha,opened_at,updated_at,merged_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, roleProject, n, "PR "+strconv.Itoa(n), "merged", "feat/x", "main", "main", "abc123", now(), now(), now()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.st.db.Exec(`INSERT INTO git_pull_requests(project,number,title,state,head_ref,base_ref,default_branch,merge_sha,opened_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, roleProject, 11, "offen", "open", "feat/y", "main", "main", "", now(), now()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.SetWorkflowTriggerAsOperator(WorkflowTrigger{Project: roleProject, Workflow: "ghosttree/echo", EventKind: EventPRMerged, Branch: "release", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	return w
}

// AC-832.1/.3: a lead starts a run against any merged pull request, whatever
// the branch filter of the trigger says; the run names who started it, carries
// the dry-run mark, and its event cannot collide with the real merge event.
func TestARunByHandNamesItsStarterAndDoesNotCollideWithTheRealEvent(t *testing.T) {
	w := startFixture(t)
	st := w.st
	run, err := st.StartWorkflowRun(principalOfID(2), WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", PR: 7, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if run.State != RunQueued || !run.DryRun || run.StartedBy != principalOfID(2) || !run.Manual() || run.SubjectKind != "pr" || run.SubjectID != "7" || run.EventKind != EventPRMerged || run.ChainDepth != 1 {
		t.Fatalf("run: %+v", run)
	}
	ev, err := st.WorkflowEventByID(run.EventID)
	if err != nil || ev.Data[ManualEventKey] != "1" || ev.Data["title"] != "PR 7" || ev.Origin.Kind != OriginHuman || ev.Origin.Person != principalOfID(2) || ev.DispatchedAt == "" {
		t.Fatalf("event: %+v %v", ev, err)
	}
	if ev.DedupeKey == "pr.merged:"+roleProject+"#7" {
		t.Fatalf("manual key collides with the real one: %s", ev.DedupeKey)
	}
	// The real merge event for the same PR still makes its own event and run.
	if _, created, err := st.RecordWorkflowEvent(WorkflowEventInput{Kind: EventPRMerged, Project: roleProject, SubjectKind: "pr", SubjectID: "7",
		Data: map[string]string{"pr": "7", "base": "release"}, Origin: EventOrigin{Kind: OriginSystem, Person: "github"}, DedupeKey: "pr.merged:" + roleProject + "#7"}); err != nil || !created {
		t.Fatalf("real event after a manual one: %v %v", created, err)
	}
	if rep := mustDispatch(t, st); rep.Events != 1 || rep.Queued != 1 {
		t.Fatalf("dispatch: %+v (the manual event must not be dispatched again)", rep)
	}
	// A second manual run of the same PR is a second run.
	again, err := st.StartWorkflowRun(principalOfID(1), WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", PR: 7})
	if err != nil || again.ID == run.ID || again.DryRun {
		t.Fatalf("second run: %+v %v", again, err)
	}
	// A run started again from a dry run stays a dry run and names the new starter.
	if _, err := st.db.Exec(`UPDATE workflow_runs SET state='failed', reason='x' WHERE id=?`, run.ID); err != nil {
		t.Fatal(err)
	}
	re, err := st.RerunWorkflowRun(principalOfID(1), run.ID)
	if err != nil || !re.DryRun || re.StartedBy != principalOfID(1) {
		t.Fatalf("rerun: %+v %v", re, err)
	}
}

func TestARunByHandNeedsTheRightAMergedPullRequestAndAWorkflowOnThatKind(t *testing.T) {
	w := startFixture(t)
	st := w.st
	start := func(by string, in WorkflowStartInput) error {
		in.Project, in.Workflow = roleProject, "ghosttree/echo"
		_, err := st.StartWorkflowRun(by, in)
		return err
	}
	if err := start(principalOfID(3), WorkflowStartInput{PR: 7}); !errors.Is(err, ErrAccessForbidden) {
		t.Fatalf("member: %v", err)
	}
	if _, err := w.pa["mia"].StartWorkflowRun(WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", PR: 7}); !errors.Is(err, ErrAccessForbidden) {
		t.Fatalf("member through access: %v", err)
	}
	if _, err := w.pa["gus"].StartWorkflowRun(WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", PR: 7}); err == nil {
		t.Fatal("guest started a run")
	}
	if _, err := w.pa["lena"].StartWorkflowRun(WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", PR: 7}); err != nil {
		t.Fatalf("lead through access: %v", err)
	}
	for name, in := range map[string]WorkflowStartInput{
		"open PR":      {PR: 11},
		"unknown PR":   {PR: 99},
		"idea on a PR": {Idea: 1},
		"both":         {PR: 7, Idea: 1},
		"schedule":     {},
	} {
		if err := start(principalOfID(2), in); !errors.Is(err, ErrWorkflowStart) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := st.StartWorkflowRun(principalOfID(2), WorkflowStartInput{Project: roleProject, Workflow: "unbekannt", PR: 7}); !errors.Is(err, ErrWorkflowStart) {
		t.Fatalf("workflow without a trigger: %v", err)
	}
	// Nothing was queued by the refusals.
	if n := len(runsOf(t, st, roleProject, WorkflowRunFilter{})); n != 1 {
		t.Fatalf("runs after refusals: %d, want the one of the lead", n)
	}
}

func TestARunByHandCanAimAtAnIdeaOrASchedule(t *testing.T) {
	w := startFixture(t)
	st := w.st
	if _, err := st.db.Exec(`INSERT INTO ideas(project,title,body,state,reason,person,session_ref,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		roleProject, "Eine Idee", "", "open", "", "robin", "", now(), now()); err != nil {
		t.Fatal(err)
	}
	var idea int64
	if err := st.db.QueryRow(`SELECT id FROM ideas WHERE project=?`, roleProject).Scan(&idea); err != nil {
		t.Fatal(err)
	}
	mustTrigger(t, st, WorkflowTrigger{Project: roleProject, Workflow: "ghosttree/echo", EventKind: EventIdeaCreated})
	mustTrigger(t, st, WorkflowTrigger{Project: roleProject, Workflow: "ghosttree/echo", EventKind: EventSchedule, EveryMinutes: 60})
	run, err := st.StartWorkflowRun(principalOfID(2), WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", Idea: idea})
	if err != nil || run.SubjectKind != "idea" || run.SubjectID != strconv.FormatInt(idea, 10) || run.EventKind != EventIdeaCreated {
		t.Fatalf("idea run: %+v %v", run, err)
	}
	ev, _ := st.WorkflowEventByID(run.EventID)
	if ev.Data["title"] != "Eine Idee" {
		t.Fatalf("idea event data: %+v", ev.Data)
	}
	if _, err := st.StartWorkflowRun(principalOfID(2), WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", Idea: idea + 100}); !errors.Is(err, ErrWorkflowStart) {
		t.Fatalf("unknown idea: %v", err)
	}
	sched, err := st.StartWorkflowRun(principalOfID(2), WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo"})
	if err != nil || sched.EventKind != EventSchedule || sched.SubjectKind != "schedule" {
		t.Fatalf("schedule run: %+v %v", sched, err)
	}
}

// AC-832.3: a run by hand counts against the hourly cap of its trigger, and
// the runs it makes count for the dispatcher's runs too.
func TestRunsByHandCountAgainstTheHourlyCap(t *testing.T) {
	old := WorkflowTriggerHourlyCap
	WorkflowTriggerHourlyCap = 2
	defer func() { WorkflowTriggerHourlyCap = old }()
	w := startFixture(t)
	st := w.st
	for i := 0; i < 2; i++ {
		if _, err := st.StartWorkflowRun(principalOfID(2), WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", PR: 7, DryRun: i == 0}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.StartWorkflowRun(principalOfID(2), WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", PR: 9}); !errors.Is(err, ErrWorkflowStartRate) {
		t.Fatalf("third run in the hour: %v", err)
	}
	if n := len(runsOf(t, st, roleProject, WorkflowRunFilter{})); n != 2 {
		t.Fatalf("runs: %d", n)
	}
	// The dispatcher sees the manual runs too: a real event is skipped for the cap.
	if _, _, err := st.RecordWorkflowEvent(WorkflowEventInput{Kind: EventPRMerged, Project: roleProject, SubjectKind: "pr", SubjectID: "9",
		Data: map[string]string{"pr": "9", "base": "release"}, Origin: EventOrigin{Kind: OriginSystem}, DedupeKey: "pr.merged:cap"}); err != nil {
		t.Fatal(err)
	}
	if rep := mustDispatch(t, st); rep.Skipped != 1 {
		t.Fatalf("dispatch after manual runs: %+v", rep)
	}
	if _, err := st.db.Exec(`UPDATE workflow_runs SET created_at='2000-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.StartWorkflowRun(principalOfID(2), WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", PR: 9}); err != nil {
		t.Fatalf("after the hour: %v", err)
	}
}

// A dry run records what it would have created in a table of its own; the
// ordinary record of results refuses it, and a run that is no dry run cannot
// write there.
func TestADryRunHasItsOwnResultsAndTheOrdinaryRecordRefusesIt(t *testing.T) {
	w := startFixture(t)
	st := w.st
	dry, err := st.StartWorkflowRun(principalOfID(2), WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", PR: 7, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	live, err := st.StartWorkflowRun(principalOfID(2), WorkflowStartInput{Project: roleProject, Workflow: "ghosttree/echo", PR: 9})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordWorkflowResult(WorkflowResult{RunID: dry.ID, Project: roleProject, Kind: "knowledge", State: ResultProposed}); !errors.Is(err, ErrWorkflowRun) {
		t.Fatalf("result record of a dry run: %v", err)
	}
	if _, err := st.RecordWorkflowDryResult(WorkflowDryResult{RunID: live.ID, Project: roleProject, Kind: "knowledge", Outcome: DryWouldPropose}); !errors.Is(err, ErrWorkflowRun) {
		t.Fatalf("dry record of a live run: %v", err)
	}
	if _, err := st.RecordWorkflowDryResult(WorkflowDryResult{RunID: dry.ID, Project: roleProject, Kind: "knowledge", Outcome: DryWouldPropose, EvidenceOK: true, Payload: `{"title":"t"}`}); err != nil {
		t.Fatal(err)
	}
	got, err := st.WorkflowDryResultsOf(dry.ID)
	if err != nil || len(got) != 1 || got[0].Outcome != DryWouldPropose || !got[0].EvidenceOK {
		t.Fatalf("dry results: %+v %v", got, err)
	}
	if real, _ := st.WorkflowResultsOf(dry.ID); len(real) != 0 {
		t.Fatalf("real results of a dry run: %+v", real)
	}
	if n := st.WorkflowProposalsWaiting(roleProject); n != 0 {
		t.Fatalf("a dry result waits for review: %d", n)
	}
}
