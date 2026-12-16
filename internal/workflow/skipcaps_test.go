package workflow

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// recordMerge writes pull request n as opened and then merged, without ticking
// the engine.
func (w *mergeWorld) recordMerge(t *testing.T, n int64, head, base string) {
	t.Helper()
	for _, state := range []string{"open", "merged"} {
		action := map[string]string{"open": "opened", "merged": "closed"}[state]
		if res, err := w.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: n, Action: action,
			Title: "feat: work on " + head, Head: head, Base: base, DefaultBranch: "main", State: state}); err != nil || !res.Applied {
			t.Fatalf("record PR %d: %+v %v", n, res, err)
		}
	}
}

// REQ-881, AC-881.6: the merge of a release branch into main starts the
// chronicle and nothing else; the other workflows show as skipped with the reason
// and call no model. The same for the merge of main back into dev.
func TestAReleaseMergeRunsOnlyTheChronicle(t *testing.T) {
	w := newMergeWorld(t, [2]string{"chronik", chronikDef}, [2]string{"wissen", wissenDef + ""})
	w.model.on(needleChronicle, `{"entry":null,"chapter":null}`)
	w.model.on(needleKnowledge, `{"known":[],"proposals":[]}`)
	w.merge(5, "release/0.1.1", "main")
	runs := w.runs(t)
	if r := runs["chronik"]; r.State != store.RunDone {
		t.Fatalf("chronik: %+v", r)
	}
	for _, name := range []string{"wissen", "melden"} {
		if r := runs[name]; r.State != store.RunSkipped || r.Reason != store.SkipRelease {
			t.Errorf("%s: %s (%q), want skipped with %q", name, r.State, r.Reason, store.SkipRelease)
		}
	}
	if n := w.model.calls(needleKnowledge); n != 0 {
		t.Fatalf("the knowledge step called the model %d times on a release merge", n)
	}
	if n := w.model.calls(needleChronicle); n != 1 {
		t.Fatalf("the chronicle called the model %d times", n)
	}
	// An ordinary merge into main afterwards runs everything.
	w.merge(6, "feat/y", "main")
	if n := w.model.calls(needleKnowledge); n != 1 {
		t.Fatalf("an ordinary merge: the knowledge step called the model %d times", n)
	}
}

func TestAMergeOfMainBackIntoDevRunsOnlyTheChronicle(t *testing.T) {
	devDef := "---\non: pr.merged\nbranches: [dev]\nuses: ghosttree/pr-knowledge@v1\nresults:\n  knowledge: 5\nmodel: mittel\n---\n"
	w := newMergeWorld(t, [2]string{"chronik", chronikDef}, [2]string{"wissen", devDef})
	w.model.on(needleChronicle, `{"entry":null,"chapter":null}`)
	w.merge(371, "chore/main-into-dev", "dev")
	runs := w.runs(t)
	if runs["chronik"].State != store.RunDone || runs["wissen"].State != store.RunSkipped || runs["wissen"].Reason != store.SkipRelease {
		t.Fatalf("runs: chronik %+v, wissen %+v", runs["chronik"], runs["wissen"])
	}
}

// REQ-881, AC-881.8: a workflow whose month budget is used up does not start.
// A run that was queued before the budget ran out ends in the state budget at
// the executor; a merge after it never queues a run. No model call is made.
func TestAWorkflowWithItsMonthBudgetUsedUpDoesNotStart(t *testing.T) {
	w := newMergeWorld(t, [2]string{"wissen", wissenDef})
	w.install(w.eng.AIBaseURL, 100)
	w.model.on(needleKnowledge, `{"known":[],"proposals":[]}`)
	if err := w.st.SetAICap("person:1", store.AICap{OrgID: w.org, Workflow: "wissen", MonthUSD: 5}); err != nil {
		t.Fatal(err)
	}
	w.merge(5, "feat/a", "main")
	first := w.runs(t)["wissen"]
	if first.State != store.RunDone || w.model.calls(needleKnowledge) != 1 {
		t.Fatalf("first run: %+v, calls %d", first, w.model.calls(needleKnowledge))
	}
	// A second merge is queued while 4.50 of 5.00 are spent ...
	w.book(t, first, 4.5)
	w.recordMerge(t, 6, "feat/b", "main")
	if _, err := w.eng.Dispatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	// ... and the budget is gone before it is executed.
	w.book(t, first, 2.67)
	if _, err := w.eng.Execute(context.Background()); err != nil {
		t.Fatal(err)
	}
	var second store.WorkflowRun
	list, _ := w.st.WorkflowRunsIn(project, store.WorkflowRunFilter{Workflow: "wissen", Limit: 5})
	for _, r := range list {
		if r.ID != first.ID {
			second = r
		}
	}
	if second.State != store.RunBudget || second.Reason != store.AICapWorkflow || !strings.Contains(second.Result, "7.17 of 5.00") {
		t.Fatalf("queued run after the budget ran out: %+v", second)
	}
	// A third merge: the dispatcher writes the run as budget, nothing is queued.
	w.merge(7, "feat/c", "main")
	list, _ = w.st.WorkflowRunsIn(project, store.WorkflowRunFilter{Workflow: "wissen", Limit: 5})
	if len(list) != 3 || list[0].State != store.RunBudget || list[0].Reason != store.AICapWorkflow {
		t.Fatalf("runs after a third merge: %+v", list)
	}
	if n := w.model.calls(needleKnowledge); n != 1 {
		t.Fatalf("the model was called %d times, want only the first run's call", n)
	}
}

// REQ-881, AC-881.7: pr.commits keeps the whole message of up to 20 commits and
// only the subject line above that, and ends at a total cap with a note.
func TestPRCommitsAreBounded(t *testing.T) {
	mk := func(n int) []store.WorkflowPRCommit {
		var cs []store.WorkflowPRCommit
		for i := 0; i < n; i++ {
			subject := fmt.Sprintf("feat: change %d", i)
			cs = append(cs, store.WorkflowPRCommit{SHA: fmt.Sprintf("%040d", i), Title: subject,
				Message: subject + "\n\n" + strings.Repeat("Ausführlicher Text. ", 400)})
		}
		return cs
	}
	few := commitsText(mk(3))
	if !strings.Contains(few, "Ausführlicher Text.") || strings.Contains(few, "more commits") {
		t.Fatalf("three commits keep their messages: %.200s", few)
	}
	// 20 commits with 2000 characters each would be 40,000: the total cap ends it.
	twenty := commitsText(mk(20))
	if len(twenty) > maxCommitsChars+40 || !strings.Contains(twenty, "more commits") || !strings.Contains(twenty, "Ausführlicher Text.") {
		t.Fatalf("20 commits: %d characters, tail %q", len(twenty), twenty[max(0, len(twenty)-60):])
	}
	// Above the threshold only the subject lines: 445 commits like #373.
	many := commitsText(mk(445))
	if strings.Contains(many, "Ausführlicher") {
		t.Fatal("more than 20 commits keep a message body")
	}
	if len(many) > maxCommitsChars+40 {
		t.Fatalf("445 commits: %d characters", len(many))
	}
	lines := strings.Split(many, "\n")
	last := lines[len(lines)-1]
	var kept int
	for _, l := range lines[:len(lines)-1] {
		if strings.HasPrefix(l, "commit ") && strings.Contains(l, "feat: change") {
			kept++
		}
	}
	if want := fmt.Sprintf("… %d more commits", 445-kept); last != want || kept == 0 || kept >= 445 {
		t.Fatalf("note %q, want %q (%d kept)", last, want, kept)
	}
	// Few short commits above the threshold fit completely and carry no note.
	var short []store.WorkflowPRCommit
	for i := 0; i < 25; i++ {
		short = append(short, store.WorkflowPRCommit{SHA: fmt.Sprintf("%040d", i), Title: "fix: x", Message: "fix: x\n\nbody"})
	}
	if got := commitsText(short); strings.Contains(got, "more commits") || strings.Count(got, "commit ") != 25 || strings.Contains(got, "body") {
		t.Fatalf("25 short commits: %q", got)
	}
	if commitsText(nil) != "" {
		t.Fatal("no commits, no text")
	}
}
