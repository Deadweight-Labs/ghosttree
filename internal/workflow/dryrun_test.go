package workflow

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
	_ "modernc.org/sqlite"
)

// tableCounts is the number of rows of every table of the database but those
// in skip: the counter-check of a dry run, which must leave the knowledge, the
// issues, the ideas, the review notes and the automatic approvals untouched.
func tableCounts(t *testing.T, path string, skip func(string) bool) map[string]int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	rows.Close()
	out := map[string]int{}
	for _, n := range names {
		if skip(n) {
			continue
		}
		var c int
		if err := db.QueryRow(`SELECT COUNT(*) FROM "` + n + `"`).Scan(&c); err != nil {
			continue // a virtual table of the full-text index
		}
		out[n] = c
	}
	return out
}

// mergedPR records pull request n as merged into main, the way the webhook does.
func mergedPR(t *testing.T, st *store.Store, orgID int64, n int64, title string) {
	t.Helper()
	if _, err := st.ConnectSourceWithInstallation("person:1", orgID, "github", "alpha", 77, nil); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"open", "merged"} {
		if res, err := st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: n, Action: "sync",
			Title: title, Head: "feat/x", Base: "main", DefaultBranch: "main", State: state}); err != nil || !res.Applied {
			t.Fatalf("record PR %d: %+v %v", n, res, err)
		}
	}
}

// AC-832.2: a dry run calls the block, runs every result through the checks of
// the gate and notes what would have happened, with the check of the quotes,
// but writes no proposal, no note, no issue, no knowledge entry and no
// automatic approval: no table outside the run's own records changes.
func TestADryRunChecksEveryResultAndWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wf.db")
	st, err := store.OpenRuntime(path, store.DefaultWriterConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.AddPerson("robin"); err != nil {
		t.Fatal(err)
	}
	org, err := st.CreateOrg("person:1", "Alpha", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimProject("person:1", project, "alpha"); err != nil {
		t.Fatal(err)
	}
	seedMemberText(t, st)
	if err := st.SetWorkflowPolicy("person:1", org.ID, store.WorkflowPolicy{AutoKinds: []string{"issue"}}); err != nil {
		t.Fatal(err)
	}
	mergedPR(t, st, org.ID, 5, "feat: Anmeldung per Link")
	e := proposeEngine(t, st, func(in Input) {
		in.Propose(Result{Kind: ResultKnowledge, Title: "Links laufen ab", Evidence: []string{"Anmeldung per Link"}})
		in.Propose(Result{Kind: ResultIssue, Title: "Ohne Beleg", Evidence: []string{"steht nirgends im Titel"}})
		in.Propose(Result{Kind: ResultCriterion, Title: "nicht erklärt", RequestID: 1, Evidence: []string{"Anmeldung per Link"}})
		in.Propose(Result{Kind: ResultIssue, Title: "Ablaufzeit einstellbar", Evidence: []string{"Anmeldung per Link"}})
	})
	saveDefAs(t, st, "melden", memberProposeText, 0)

	run, err := st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "melden", PR: 5, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	run2, err := st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "melden", PR: 5, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	skip := func(n string) bool {
		return strings.HasPrefix(n, "workflow_run_texts") || n == "workflow_dry_results" || n == "workflow_runs" || strings.HasPrefix(n, "ai_")
	}
	before := tableCounts(t, path, skip)
	if before["requests"] != 1 || before["workflow_events"] < 2 || len(before) < 20 {
		t.Fatalf("the counter-check does not see the database: %v", before)
	}
	if _, err := e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	after := tableCounts(t, path, skip)
	for n, c := range after {
		if before[n] != c {
			t.Errorf("a dry run changed %s: %d -> %d", n, before[n], c)
		}
	}
	for _, id := range []int64{run.ID, run2.ID} {
		got, _, err := st.WorkflowRunByID(id)
		if err != nil || got.State != store.RunDone || !got.DryRun || !strings.Contains(got.Result, "dry run: 1 would be proposed, 1 would be applied, 2 refused") {
			t.Fatalf("run %d: %+v %v", id, got, err)
		}
		if real, _ := st.WorkflowResultsOf(id); len(real) != 0 {
			t.Fatalf("real results of a dry run: %+v", real)
		}
	}
	dry, err := st.WorkflowDryResultsOf(run.ID)
	if err != nil || len(dry) != 4 {
		t.Fatalf("dry results: %+v %v", dry, err)
	}
	want := []struct {
		outcome, reason string
		evidence        bool
	}{
		{store.DryWouldPropose, "", true}, {store.DryRefused, store.ResultNoEvidence, false},
		{store.DryRefused, store.ResultNotDeclared, true}, {store.DryWouldApply, "", true},
	}
	for i, w := range want {
		if dry[i].Outcome != w.outcome || dry[i].Reason != w.reason || dry[i].EvidenceOK != w.evidence || dry[i].Payload == "" {
			t.Errorf("dry result %d: %+v, want %+v", i, dry[i], w)
		}
	}
	if n := st.WorkflowProposalsWaiting(project); n != 0 {
		t.Fatalf("proposals waiting after dry runs: %d", n)
	}
	if _, err := st.RequestByID(2); err == nil {
		t.Fatal("a dry run opened an issue")
	}

	// The same results of a run that is no dry run are written: the dry-run
	// mark is what held them back.
	live, err := st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "melden", PR: 5})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if real, _ := st.WorkflowResultsOf(live.ID); len(real) != 4 {
		t.Fatalf("results of the live run: %+v", real)
	}
	if n := st.WorkflowProposalsWaiting(project); n != 1 {
		t.Fatalf("proposals waiting after the live run: %d", n)
	}
	if d, err := st.RequestByID(2); err != nil || d.Request.Title != "Ablaufzeit einstellbar" {
		t.Fatalf("issue of the live run: %+v %v", d.Request, err)
	}
}

// The writer refuses a dry run even if the gate were bypassed.
func TestTheWriterRefusesADryRun(t *testing.T) {
	w := writer{run: store.WorkflowRun{DryRun: true}}
	if _, err := w.propose(Result{Kind: ResultKnowledge, Title: "x"}); !errors.Is(err, errDryRunWrite) {
		t.Fatalf("propose: %v", err)
	}
	if _, err := w.apply(Result{Kind: ResultKnowledge, Title: "x"}, 0); !errors.Is(err, errDryRunWrite) {
		t.Fatalf("apply: %v", err)
	}
}
