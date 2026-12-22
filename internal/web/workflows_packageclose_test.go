package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/humantask"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// REQ-834, the merge close. The fixture testdata/packageclose/answer.json is a
// recorded answer of the model for the package below: one criterion met with a
// quote from the diff, one "met" whose quote stands nowhere in the change, one
// uncertain, an optional one whose proof names no file of the change, and an
// invented criterion.

const (
	closeCriterionTrigger = "Der Merge startet den Baustein package-close mit den Branches des Auslösers"
	closeCriterionProof   = "Ohne prüfbaren Beleg wird nichts als erfüllt vorgeschlagen"
	closeCriterionProd    = "Der Probelauf auf prod ist verlinkt und von Hand geprüft"
	closeCriterionBoard   = "Das Board zeigt den Stand des Pakets nach dem Merge"
)

const closeDiff = `diff --git a/internal/workflow/packageclose.go b/internal/workflow/packageclose.go
--- a/internal/workflow/packageclose.go
+++ b/internal/workflow/packageclose.go
@@ -1,3 +1,6 @@
+// package-close starts on pr.merged with the branches of the trigger
+// every verdict without a proof that stands in the change is uncertain
+// the board shows the state of the package after the merge
`

type closeWorld struct {
	a, b, held, pkg, pr int64
	sha                 string
}

// closeEnv is the environment of the merge close: the diff the server reads
// and a workflow made from the template.
func closeEnv(t *testing.T) e3Env {
	t.Helper()
	e := e3Web(t)
	resolver := e.engine.Resolver.(workflow.DefResolver)
	resolver.PRDiff = func(context.Context, string, int64) (string, error) { return closeDiff, nil }
	e.engine.Resolver = resolver
	return e
}

func closeRequest(t *testing.T, e e3Env, title string, criteria ...string) int64 {
	t.Helper()
	d, err := e.St.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: title, Scope: scope.Axes{Project: shellProject}, Person: "alice"},
		Criteria: criteria, AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	return d.Request.ID
}

// newCloseWorld is a pull request with a package of a required issue with three
// criteria and an optional issue with one, merged or opened as asked.
func newCloseWorld(t *testing.T, e e3Env, pr int64, merge bool) closeWorld {
	t.Helper()
	w := closeWorld{pr: pr, sha: strings.Repeat("c4", 20)}
	w.a = closeRequest(t, e, "Merge-Abschluss", closeCriterionTrigger, closeCriterionProof, closeCriterionProd)
	w.b = closeRequest(t, e, "Stand am Board", closeCriterionBoard)
	e.merge(t, pr, "feat: merge close", "Prüft beim Merge das Paket.", store.PullCommit{SHA: w.sha, Title: "feat: merge close", CommittedAt: "2026-12-13T09:10:00Z"})
	// Opening the pull request made its package (REQ-601); the issues come in by hand.
	d, err := e.St.PackageForPR(shellProject, pr)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = e.St.AddPackageRequests(d.ID, []requestdomain.PackageMember{{RequestID: w.a, Role: requestdomain.RolePflicht}, {RequestID: w.b, Role: requestdomain.RoleOptional}}, "", "alice"); err != nil {
		t.Fatal(err)
	}
	w.pkg = d.ID
	if merge {
		e.close(t, pr, "feat: merge close")
	}
	return w
}

func closeAnswerOf(t *testing.T, w closeWorld) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/packageclose/answer.json")
	if err != nil {
		t.Fatal(err)
	}
	return strings.NewReplacer("{A}", fmt.Sprint(w.a), "{B}", fmt.Sprint(w.b), "{SHA7}", w.sha[:7]).Replace(string(raw))
}

func (e e3Env) packageOf(t *testing.T, w closeWorld) requestdomain.Package {
	t.Helper()
	d, err := e.St.PackageByID(w.pkg)
	if err != nil {
		t.Fatal(err)
	}
	return d.Package
}

func (e e3Env) openTasks(t *testing.T) []humantask.Task {
	t.Helper()
	pa := e.St.Access(store.Principal{ID: "person:1", Label: "alice"})
	w, err := e.St.WaitingTasksFor(pa, shellProject, 50)
	if err != nil {
		t.Fatal(err)
	}
	return append(append([]humantask.Task{}, w.Open...), w.Done...)
}

func verdictsOf(t *testing.T, e e3Env, run store.WorkflowRun) map[string]store.WorkflowVerdict {
	t.Helper()
	list, err := e.St.WorkflowVerdictsOf(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]store.WorkflowVerdict{}
	for _, v := range list {
		out[v.Ref()] = v
	}
	return out
}

// AC-834.1 to .4, proposal way: the merge starts the block; the model sees the
// package, the diff and the session of the branch; a criterion is proposed as
// met only with a checked proof; the required rest becomes a follow-up issue
// that waits for a click, with a message in the inbox; the click makes it, with
// exactly the open criteria, derived from the issue, in the package; the package
// and the pull request page show the state.
func TestMergeCloseJudgesEveryOpenCriterionAndProposesTheRest(t *testing.T) {
	e := closeEnv(t)
	e.fromTemplate(t, "merge-abschluss")
	w := newCloseWorld(t, e, 51, false)
	// The session of the branch, shared with the project.
	sid, err := e.St.UpsertSession(store.Session{Harness: "claude-code", ExternalID: "s-close-51", AccountID: 1, Scope: scope.Axes{Project: shellProject}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.St.AppendChunks(sid, intakeChunks([]intakeTurn{{"typed", "Beim Merge soll jedes offene Kriterium geprüft werden, der Rest als Folgeauftrag."}})); err != nil {
		t.Fatal(err)
	}
	if err := e.St.SetSessionVisibility(sid, e.St.Access(store.Principal{ID: "person:1", Label: "alice"}), store.VisProject); err != nil {
		t.Fatal(err)
	}
	sess, _ := e.St.SessionByID(sid)
	if _, err := e.St.RecordSessionGitEvents(1, "", []store.SessionGitEvent{{Harness: "claude-code", SessionExternalID: sess.ExternalID, Seq: 4, Kind: store.GitEventCommit, Op: "commit",
		StartedAt: "2026-12-13T09:10:00Z", EndedAt: "2026-12-13T09:10:01Z", OK: true, Branch: "feat/e3-51", SHAs: []string{w.sha}}}); err != nil {
		t.Fatal(err)
	}
	e.provider.answer = func(system, user string) string {
		if !strings.Contains(system, "Judge every OPEN") {
			t.Errorf("not the prompt of the block: %s", system)
		}
		return closeAnswerOf(t, w)
	}
	if p := e.packageOf(t, w); p.CloseState != "" {
		t.Fatalf("a package that is not merged has a close state: %+v", p)
	}
	e.close(t, 51, "feat: merge close")
	if p := e.packageOf(t, w); p.CloseState != requestdomain.CloseUnchecked {
		t.Fatalf("merged, before the run: %+v", p)
	}
	e.tick(t)

	// AC-834.1: what the model saw.
	if len(e.provider.users) != 1 {
		t.Fatalf("model calls: %d", len(e.provider.users))
	}
	prompt := e.provider.users[0]
	pkgText := intakeInput(prompt, "pr.package")
	for _, want := range []string{fmt.Sprintf("REQ-%d [pflicht] Merge-Abschluss", w.a), fmt.Sprintf("REQ-%d [optional] Stand am Board", w.b),
		fmt.Sprintf("AC-%d.1 [open] %s", w.a, closeCriterionTrigger), fmt.Sprintf("AC-%d.3 [open] %s", w.a, closeCriterionProd), fmt.Sprintf("AC-%d.1 [open] %s", w.b, closeCriterionBoard)} {
		if !strings.Contains(pkgText, want) {
			t.Errorf("the package input lacks %q:\n%s", want, pkgText)
		}
	}
	if !strings.Contains(intakeInput(prompt, "pr.diff"), "package-close starts on pr.merged") {
		t.Error("the diff did not reach the model")
	}
	if !strings.Contains(intakeInput(prompt, "pr.sessions.user_messages"), "jedes offene Kriterium geprüft werden") {
		t.Error("the session of the branch did not reach the model")
	}

	run := e.lastRunOf(t, "merge-abschluss")
	if run.State != store.RunDone || !strings.Contains(run.Result, "4 open criteria: 1 met with proof, 0 not met, 3 uncertain; 1 answers discarded") {
		t.Fatalf("run: %+v", run)
	}

	// AC-834.2: a verdict per open criterion; met only with a proof of the change.
	vs := verdictsOf(t, e, run)
	if len(vs) != 4 {
		t.Fatalf("verdicts: %+v", vs)
	}
	if v := vs[fmt.Sprintf("AC-%d.1", w.a)]; v.Verdict != store.VerdictMet || v.Proof != "commit:"+w.sha[:12] || v.Role != requestdomain.RolePflicht {
		t.Errorf("met with proof: %+v", v)
	}
	if v := vs[fmt.Sprintf("AC-%d.2", w.a)]; v.Verdict != store.VerdictUncertain || !strings.Contains(v.Reason, "no checkable proof") {
		t.Errorf("a quote that stands nowhere in the change is no proof: %+v", v)
	}
	if v := vs[fmt.Sprintf("AC-%d.3", w.a)]; v.Verdict != store.VerdictUncertain {
		t.Errorf("uncertain: %+v", v)
	}
	if v := vs[fmt.Sprintf("AC-%d.1", w.b)]; v.Verdict != store.VerdictUncertain || v.Role != requestdomain.RoleOptional {
		t.Errorf("a proof that names no file of the change: %+v", v)
	}
	results := e.resultsOf(t, run)
	if got := countResults(results, "criterion_met", store.ResultProposed); got != 1 || len(results) != 2 {
		t.Fatalf("results: %+v", results)
	}

	// AC-834.3: one follow-up for the required rest, nothing yet written, a message to the maker of the package.
	fu, ok := resultWith(results, "followup", store.ResultProposed, "")
	if !ok {
		t.Fatalf("results: %+v", results)
	}
	if p := e.packageOf(t, w); p.CloseState != requestdomain.CloseRemainder || p.CloseFollowUp != 0 || p.CloseRun != run.ID {
		t.Fatalf("package after the run: %+v", p)
	}
	noRequestTitled(t, e.St, "Folgeauftrag zu PR")
	var task humantask.Task
	for _, tk := range e.openTasks(t) {
		if strings.Contains(tk.Title, "Folgeauftrag bestätigen") {
			task = tk
		}
	}
	if task.ID == 0 || task.RequestID != w.a || task.Assignee != "alice" {
		t.Fatalf("the message in the inbox: %+v", task)
	}
	_, review := fetchPage(t, e.Owner, e.Base+"/ui/review")
	mustContain(t, "review", review, "[Workflow] Folgeauftrag? Folgeauftrag zu PR #51: Merge-Abschluss", "[Workflow] Kriterium erfüllt? AC-"+fmt.Sprint(w.a)+".1")
	_, runPage := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/workflows/runs/"+itoa(run.ID))
	mustContain(t, "run page", runPage, "Verdicts on the open criteria", fmt.Sprintf("AC-%d.1", w.a), "commit "+w.sha[:12], "Follow-up issue", "Criterion met")

	// The click: exactly the open required criteria, derived from the issue, in the package.
	e.approve(t, fu.NoteID)
	settled, _ := e.St.WorkflowResultByID(fu.ID)
	var follow int64
	fmt.Sscan(strings.TrimPrefix(settled.Ref, "REQ-"), &follow)
	if follow == 0 || settled.State != store.ResultAccepted {
		t.Fatalf("accepted follow-up: %+v", settled)
	}
	d, err := e.St.RequestByID(follow)
	if err != nil || d.Request.State != "open" || !strings.Contains(d.Request.Description, fmt.Sprintf("AC-%d.3", w.a)) {
		t.Fatalf("follow-up: %+v %v", d, err)
	}
	var texts []string
	for _, c := range d.Criteria {
		texts = append(texts, c.Description)
	}
	if strings.Join(texts, "|") != closeCriterionProof+"|"+closeCriterionProd {
		t.Errorf("criteria of the follow-up: %v", texts)
	}
	derived := false
	for _, r := range d.Relations {
		derived = derived || (r.Kind == "derived" && r.OtherRequestID == w.a)
	}
	if !derived || len(d.Relations) != 1 {
		t.Errorf("relations: %+v", d.Relations)
	}
	pk, _ := e.St.PackageByID(w.pkg)
	member := false
	for _, m := range pk.Members {
		member = member || m.RequestID == follow
	}
	if !member || pk.CloseState != requestdomain.CloseRemainder || pk.CloseFollowUp != follow {
		t.Errorf("package after the click: %+v", pk)
	}
	// Accepting it twice, or a second run, makes no second one.
	if _, err := workflow.AcceptProposal(e.St, fu.NoteID, 1); err == nil {
		t.Error("the follow-up was accepted twice")
	}

	// AC-834.4: the package board and the page of the pull request show the state.
	_, board := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/packages/"+itoa(w.pkg))
	mustContain(t, "package board", board, "Merged with rest", fmt.Sprintf("Follow-up REQ-%d", follow), fmt.Sprintf("Run %d", run.ID))
	_, list := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/packages?state=closed")
	mustContain(t, "package list", list, "Merged with rest")
	_, pull := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/pulls/51")
	mustContain(t, "pull request page", pull, "Merged with rest")

	// The met criterion is applied by a click too: its proof is the commit.
	met, _ := resultWith(results, "criterion_met", store.ResultProposed, "")
	e.approve(t, met.NoteID)
	m, _ := e.St.RequestByID(w.a)
	if c := m.Criteria[0]; c.State != "met" || len(c.Evidence) != 1 || c.Evidence[0].Kind != "commit" || c.Evidence[0].Ref != w.sha[:12] {
		t.Errorf("criterion after the click: %+v", c)
	}
	if m.Criteria[1].State != "open" || m.Criteria[2].State != "open" {
		t.Errorf("the others stay open: %+v", m.Criteria)
	}
}

// AC-834.3, automatic way: where the owner lets follow-ups apply at once, the
// follow-up exists after the run, the package names it, the message is a task on
// it, and a second run by hand points to it instead of making another. A met
// criterion, whose kind is not switched on, still waits for a person.
func TestMergeCloseAppliesTheFollowUpAtOnceWhereThePolicyAllowsIt(t *testing.T) {
	e := closeEnv(t)
	e.fromTemplate(t, "merge-abschluss")
	if err := e.St.SetWorkflowPolicy("person:1", e.org.ID, store.WorkflowPolicy{AutoKinds: []string{"followup"}}); err != nil {
		t.Fatal(err)
	}
	w := newCloseWorld(t, e, 52, true)
	e.provider.answer = func(string, string) string { return closeAnswerOf(t, w) }
	e.tick(t)

	run := e.lastRunOf(t, "merge-abschluss")
	results := e.resultsOf(t, run)
	fu, ok := resultWith(results, "followup", store.ResultAuto, "")
	if !ok || countResults(results, "criterion_met", store.ResultProposed) != 1 {
		t.Fatalf("results: %+v", results)
	}
	var follow int64
	fmt.Sscan(strings.TrimPrefix(fu.Ref, "REQ-"), &follow)
	if p := e.packageOf(t, w); p.CloseState != requestdomain.CloseRemainder || p.CloseFollowUp != follow || follow == 0 {
		t.Fatalf("package: %+v (follow-up %d)", p, follow)
	}
	d, err := e.St.RequestByID(follow)
	if err != nil || len(d.Criteria) != 2 || len(d.Relations) != 1 || d.Relations[0].Kind != "derived" || d.Relations[0].OtherRequestID != w.a {
		t.Fatalf("follow-up: %+v %v", d, err)
	}
	// KN-4923: what the model wrote never reaches an issue that applies by itself.
	for _, model := range []string{"A trial run on production", "cannot be seen in the diff", "looks tested"} {
		if strings.Contains(d.Request.Description, model) {
			t.Errorf("model text in the follow-up: %q", d.Request.Description)
		}
	}
	if !strings.Contains(d.Request.Description, fmt.Sprintf("AC-%d.3 %s", w.a, closeCriterionProd)) {
		t.Errorf("the follow-up names its criteria: %q", d.Request.Description)
	}
	var task humantask.Task
	for _, tk := range e.openTasks(t) {
		if strings.Contains(tk.Title, fmt.Sprintf("Folgeauftrag REQ-%d prüfen", follow)) {
			task = tk
		}
	}
	if task.ID == 0 || task.RequestID != follow {
		t.Fatalf("the message in the inbox: %+v", task)
	}
	// Undo takes it back: the issue is dropped.
	if err := workflow.UndoAuto(e.St, fu.ID, 1, "alice"); err != nil {
		t.Fatal(err)
	}
	if d, _ := e.St.RequestByID(follow); d.Request.State != "dropped" {
		t.Fatalf("follow-up after undo: %+v", d.Request)
	}
	// A second run makes a new one: the first was dropped. With one open, it points to it.
	if _, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "merge-abschluss", PR: 52}); err != nil {
		t.Fatal(err)
	}
	e.tick(t)
	run2 := e.lastRunOf(t, "merge-abschluss")
	if run2.ID == run.ID || run2.State != store.RunDone {
		t.Fatalf("second run: %+v", run2)
	}
	fu2, ok := resultWith(e.resultsOf(t, run2), "followup", store.ResultAuto, "")
	if !ok || fu2.Ref == fu.Ref {
		t.Fatalf("second follow-up: %+v", e.resultsOf(t, run2))
	}
	if _, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "merge-abschluss", PR: 52}); err != nil {
		t.Fatal(err)
	}
	e.tick(t)
	run3 := e.lastRunOf(t, "merge-abschluss")
	linked, ok := resultWith(e.resultsOf(t, run3), "followup", store.ResultRejected, store.ResultExists)
	if !ok || linked.Ref != fu2.Ref {
		t.Fatalf("third run: %+v", e.resultsOf(t, run3))
	}
	if p := e.packageOf(t, w); p.CloseState != requestdomain.CloseRemainder || fmt.Sprintf("REQ-%d", p.CloseFollowUp) != fu2.Ref {
		t.Fatalf("package after the third run: %+v", p)
	}
}

// A follow-up comes only from open required criteria: with every required
// criterion met with a proof, and only an optional one open, there is none, and
// the package is complete and closed. A package without anything open needs no
// model call.
func TestMergeCloseMakesNoFollowUpWithoutOpenRequiredCriteria(t *testing.T) {
	e := closeEnv(t)
	e.fromTemplate(t, "merge-abschluss")
	w := newCloseWorld(t, e, 53, true)
	e.provider.answer = func(string, string) string {
		q := []string{"package-close starts on pr.merged with the branches of the trigger", "every verdict without a proof that stands in the change is uncertain",
			"the board shows the state of the package after the merge"}
		var list []map[string]any
		for i, quote := range q {
			list = append(list, map[string]any{"ref": fmt.Sprintf("AC-%d.%d", w.a, i+1), "verdict": "met", "reason": "In the change.", "proof": "internal/workflow/packageclose.go", "quote": quote})
		}
		list = append(list, map[string]any{"ref": fmt.Sprintf("AC-%d.1", w.b), "verdict": "not_met", "reason": "Not in this change."})
		return jsonText(map[string]any{"criteria": list})
	}
	e.tick(t)
	run := e.lastRunOf(t, "merge-abschluss")
	results := e.resultsOf(t, run)
	if countResults(results, "criterion_met", store.ResultProposed) != 3 || len(results) != 3 {
		t.Fatalf("results: %+v", results)
	}
	if v := verdictsOf(t, e, run)[fmt.Sprintf("AC-%d.1", w.b)]; v.Verdict != store.VerdictNotMet || v.Role != requestdomain.RoleOptional {
		t.Errorf("optional verdict: %+v", v)
	}
	// The proposals wait for a person: the criteria are still open, so the package is
	// not complete yet (B1), and no follow-up is made.
	if p := e.packageOf(t, w); p.CloseState != requestdomain.CloseUnchecked || p.CloseFollowUp != 0 {
		t.Fatalf("package while the proposals wait: %+v", p)
	}
	for i, res := range results {
		e.approve(t, res.NoteID)
		want := requestdomain.CloseUnchecked
		if i == len(results)-1 {
			want = requestdomain.CloseComplete
		}
		if p := e.packageOf(t, w); p.CloseState != want {
			t.Fatalf("package after the click %d: %+v", i+1, p)
		}
	}
	if p := e.packageOf(t, w); p.State != requestdomain.PackageClosed || p.CloseFollowUp != 0 {
		t.Fatalf("package: %+v", p)
	}
	_, board := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/packages/"+itoa(w.pkg))
	mustContain(t, "package board", board, "Complete")

	// Nothing open, no call.
	w2 := newCloseWorld(t, e, 54, false)
	for _, id := range []int64{w2.a, w2.b} {
		d, _ := e.St.RequestByID(id)
		for _, c := range d.Criteria {
			if err := e.St.SetCriterionState(c.ID, "waived", requestdomain.Evidence{Kind: "decision", Ref: "not needed", Person: "alice"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	calls := len(e.provider.users)
	e.close(t, 54, "feat: merge close")
	e.tick(t)
	if len(e.provider.users) != calls {
		t.Error("a package with nothing open called the model")
	}
	if p := e.packageOf(t, w2); p.CloseState != requestdomain.CloseComplete {
		t.Fatalf("package without open criteria: %+v", p)
	}
}

// AC-834.4: a package whose run did not judge it stays "unchecked": no workflow
// at all, and a run whose answer is no verdict.
func TestMergeCloseLeavesThePackageUncheckedWhenThereIsNoJudgement(t *testing.T) {
	e := closeEnv(t)
	w := newCloseWorld(t, e, 55, true)
	e.tick(t)
	if p := e.packageOf(t, w); p.CloseState != requestdomain.CloseUnchecked {
		t.Fatalf("without the workflow: %+v", p)
	}
	_, board := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/packages/"+itoa(w.pkg))
	mustContain(t, "package board", board, "Merged, not checked")

	e.fromTemplate(t, "merge-abschluss")
	e.provider.answer = func(string, string) string { return "I cannot judge this." }
	if _, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "merge-abschluss", PR: 55}); err != nil {
		t.Fatal(err)
	}
	e.tick(t)
	run := e.lastRunOf(t, "merge-abschluss")
	if run.State != store.RunFailed {
		t.Fatalf("run: %+v", run)
	}
	if p := e.packageOf(t, w); p.CloseState != requestdomain.CloseUnchecked || p.CloseFollowUp != 0 {
		t.Fatalf("after the failed run: %+v", p)
	}
}

// AC-834.5 (the mechanism): a dry run by hand against a merged pull request
// judges the criteria and checks every result at the gate, and writes nothing
// into the project: no issue, no proposal, no message, no criterion, no state of
// the package. The verdicts and the notes of the gate are its own record.
func TestMergeCloseDryRunWritesNothingIntoTheProject(t *testing.T) {
	e := closeEnv(t)
	w := newCloseWorld(t, e, 56, true)
	e.tick(t) // no workflow yet: the package stays unchecked
	e.fromTemplate(t, "merge-abschluss")
	e.provider.answer = func(string, string) string { return closeAnswerOf(t, w) }
	tasks := len(e.openTasks(t))
	before := e.packageOf(t, w)
	dry, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "merge-abschluss", PR: 56, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	e.tick(t)
	run := e.lastRunOf(t, "merge-abschluss")
	if run.ID != dry.ID || run.State != store.RunDone || !run.DryRun || !strings.Contains(run.Result, "dry run: 2 would be proposed") {
		t.Fatalf("run: %+v", run)
	}
	notes, err := e.St.WorkflowDryResultsOf(run.ID)
	if err != nil || len(notes) != 2 {
		t.Fatalf("notes of the gate: %+v %v", notes, err)
	}
	kinds := map[string]string{}
	for _, n := range notes {
		kinds[n.Kind] = n.Outcome
		if !n.EvidenceOK {
			t.Errorf("the quotes of %s stand in the inputs: %+v", n.Kind, n)
		}
	}
	if kinds["followup"] != store.DryWouldPropose || kinds["criterion_met"] != store.DryWouldPropose {
		t.Errorf("outcomes: %v", kinds)
	}
	if len(e.resultsOf(t, run)) != 0 {
		t.Error("a dry run recorded results")
	}
	if got := verdictsOf(t, e, run); len(got) != 4 {
		t.Errorf("verdicts of the dry run: %+v", got)
	}
	after := e.packageOf(t, w)
	if after != before || after.CloseState != requestdomain.CloseUnchecked {
		t.Errorf("package changed: %+v -> %+v", before, after)
	}
	if len(e.openTasks(t)) != tasks {
		t.Error("a dry run wrote a message")
	}
	noRequestTitled(t, e.St, "Folgeauftrag zu PR")
	d, _ := e.St.RequestByID(w.a)
	for _, c := range d.Criteria {
		if c.State != "open" {
			t.Errorf("a dry run changed a criterion: %+v", c)
		}
	}
	_, review := fetchPage(t, e.Owner, e.Base+"/ui/review")
	mustNotContain(t, "review", review, "[Workflow] Folgeauftrag?", "[Workflow] Kriterium erfüllt?")
	_, runPage := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/workflows/runs/"+itoa(run.ID))
	mustContain(t, "run page of the dry run", runPage, "Verdicts on the open criteria", fmt.Sprintf("AC-%d.3", w.a), "Uncertain")
}

// KN-4817: the run reads only what every member reads. A required issue held
// from the members (distilled from a private session) is not in the input, its
// verdicts and its criteria do not show on the run page, and a package with such
// an issue is never called complete.
func TestMergeCloseReadsOnlyWhatMembersMayRead(t *testing.T) {
	e := closeEnv(t)
	e.St.SetAccessMode(store.AccessMode{Enforce: true})
	e.fromTemplate(t, "merge-abschluss")
	w := newCloseWorld(t, e, 57, false)
	sid, err := e.St.UpsertSession(store.Session{Harness: "claude-code", ExternalID: "s-close-private", AccountID: 1, Scope: scope.Axes{Project: shellProject}})
	if err != nil {
		t.Fatal(err)
	}
	held, err := e.St.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "PRIVATAUFTRAG Gehaltsliste", Origin: "distilled",
		Scope: scope.Axes{Project: shellProject}, SessionRef: fmt.Sprintf("session:%d", sid)}, Criteria: []string{"PRIVATKRITERIUM Liste exportieren"}})
	if err != nil {
		t.Fatal(err)
	}
	if !e.St.HeldFromMembers(store.HeldRequest, held.Request.ID) {
		t.Fatal("precondition: the issue is not held from the members")
	}
	if _, err := e.St.AddPackageRequests(w.pkg, []requestdomain.PackageMember{{RequestID: held.Request.ID, Role: requestdomain.RolePflicht}}, "", "alice"); err != nil {
		t.Fatal(err)
	}
	e.provider.answer = func(string, string) string {
		q := []string{"package-close starts on pr.merged with the branches of the trigger", "every verdict without a proof that stands in the change is uncertain",
			"the board shows the state of the package after the merge"}
		var list []map[string]any
		for i, quote := range q {
			list = append(list, map[string]any{"ref": fmt.Sprintf("AC-%d.%d", w.a, i+1), "verdict": "met", "reason": "In the change.", "proof": "internal/workflow/packageclose.go", "quote": quote})
		}
		// The model names the held criterion all the same; it is not open for it.
		list = append(list, map[string]any{"ref": fmt.Sprintf("AC-%d.1", held.Request.ID), "verdict": "met", "reason": "Guess.", "proof": "internal/workflow/packageclose.go",
			"quote": "package-close starts on pr.merged with the branches of the trigger"})
		return jsonText(map[string]any{"criteria": list})
	}
	e.close(t, 57, "feat: merge close")
	e.tick(t)
	if len(e.provider.users) != 1 {
		t.Fatalf("model calls: %d", len(e.provider.users))
	}
	for _, input := range []string{"pr.package", "pr.text"} {
		if strings.Contains(intakeInput(e.provider.users[0], input), "PRIVAT") {
			t.Errorf("a held issue reached the model in %s", input)
		}
	}
	run := e.lastRunOf(t, "merge-abschluss")
	if run.State != store.RunDone || !strings.Contains(run.Result, "1 answers discarded") {
		t.Fatalf("run: %+v", run)
	}
	if _, ok := verdictsOf(t, e, run)[fmt.Sprintf("AC-%d.1", held.Request.ID)]; ok {
		t.Error("a verdict on a held criterion")
	}
	if p := e.packageOf(t, w); p.CloseState != requestdomain.CloseUnchecked {
		t.Fatalf("a package with a required issue nobody may read is not complete: %+v", p)
	}
	_, runPage := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/workflows/runs/"+itoa(run.ID))
	mustNotContain(t, "run page", runPage, "PRIVAT")
}

// A package larger than the input may be is never called complete: what was
// left out may hold an open required criterion.
func TestMergeCloseNeverCallsATruncatedPackageComplete(t *testing.T) {
	e := closeEnv(t)
	e.fromTemplate(t, "merge-abschluss")
	w := newCloseWorld(t, e, 58, false)
	// Forty issues fill the input; the 42nd, with an open required criterion, does not fit.
	var members []requestdomain.PackageMember
	for _, id := range []int64{w.a, w.b} {
		d, _ := e.St.RequestByID(id)
		for _, c := range d.Criteria {
			if err := e.St.SetCriterionState(c.ID, "waived", requestdomain.Evidence{Kind: "decision", Ref: "not needed", Person: "alice"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := 0; i < 40; i++ {
		id := closeRequest(t, e, fmt.Sprintf("Mitglied %d", i), "Schon erledigt und erlassen")
		d, _ := e.St.RequestByID(id)
		if err := e.St.SetCriterionState(d.Criteria[0].ID, "waived", requestdomain.Evidence{Kind: "decision", Ref: "not needed", Person: "alice"}); err != nil {
			t.Fatal(err)
		}
		members = append(members, requestdomain.PackageMember{RequestID: id, Role: requestdomain.RolePflicht})
	}
	last := closeRequest(t, e, "Zu weit hinten", "Dieses Pflichtkriterium bleibt offen")
	members = append(members, requestdomain.PackageMember{RequestID: last, Role: requestdomain.RolePflicht})
	if _, err := e.St.AddPackageRequests(w.pkg, members, "", "alice"); err != nil {
		t.Fatal(err)
	}
	calls := len(e.provider.users)
	e.close(t, 58, "feat: merge close")
	e.tick(t)
	if len(e.provider.users) != calls {
		t.Error("nothing visible is open, the model is not called")
	}
	run := e.lastRunOf(t, "merge-abschluss")
	if run.State != store.RunDone {
		t.Fatalf("run: %+v", run)
	}
	if p := e.packageOf(t, w); p.CloseState != requestdomain.CloseUnchecked {
		t.Fatalf("a truncated package is not complete: %+v", p)
	}
}

// B1: the state comes from the criteria in the store. A proposal the gate refuses
// (here: the workflow declares no `criterion_met`) leaves its criterion open, so the
// package is "merged with rest" even though every verdict was "met".
func TestMergeCloseStateFollowsTheCriteriaNotTheVerdicts(t *testing.T) {
	e := closeEnv(t)
	text := "---\non: pr.merged\nuses: ghosttree/package-close@v1\nresults:\n  followup: 1\nmodel: mittel\n---\n"
	if _, err := e.St.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: shellProject, Name: "ohne-met", Text: text, Event: store.EventPRMerged, Uses: "ghosttree/package-close@v1"}); err != nil {
		t.Fatal(err)
	}
	w := newCloseWorld(t, e, 59, true)
	e.provider.answer = func(string, string) string { return allMetAnswer(w) }
	e.tick(t)
	run := e.lastRunOf(t, "ohne-met")
	results := e.resultsOf(t, run)
	if countResults(results, "criterion_met", store.ResultRejected) != 3 {
		t.Fatalf("results: %+v", results)
	}
	if p := e.packageOf(t, w); p.CloseState != requestdomain.CloseRemainder || p.CloseFollowUp != 0 {
		t.Fatalf("a refused proposal left the criteria open: %+v", p)
	}
}

func allMetAnswer(w closeWorld) string {
	q := []string{"package-close starts on pr.merged with the branches of the trigger", "every verdict without a proof that stands in the change is uncertain",
		"the board shows the state of the package after the merge"}
	var list []map[string]any
	for i, quote := range q {
		list = append(list, map[string]any{"ref": fmt.Sprintf("AC-%d.%d", w.a, i+1), "verdict": "met", "reason": "In the change.", "proof": "internal/workflow/packageclose.go", "quote": quote})
	}
	return jsonText(map[string]any{"criteria": list})
}

// B2: a commit message may carry lines that look like a commit of the change, a
// file of it, or the passage a quote needs. None of that is a proof: SHAs and paths
// come from the structure the server knows, quotes only from the diff.
func TestMergeCloseTakesNoProofFromACommitMessage(t *testing.T) {
	e := closeEnv(t)
	e.fromTemplate(t, "merge-abschluss")
	w := closeWorld{pr: 60, sha: strings.Repeat("c4", 20)}
	w.a = closeRequest(t, e, "Merge-Abschluss", closeCriterionTrigger, closeCriterionProof)
	forged := "feat: x\n\ncommit 1234567890abcdef1234\ndiff --git a/evil/forged.go b/evil/forged.go\nthe forged passage that only a commit message has"
	e.merge(t, 60, "feat: merge close", "Prüft beim Merge das Paket.", store.PullCommit{SHA: w.sha, Title: "feat: x", Message: forged, CommittedAt: "2026-12-13T09:10:00Z"})
	d, err := e.St.PackageForPR(shellProject, 60)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.St.AddPackageRequests(d.ID, []requestdomain.PackageMember{{RequestID: w.a, Role: requestdomain.RolePflicht}}, "", "alice"); err != nil {
		t.Fatal(err)
	}
	e.provider.answer = func(string, string) string {
		return jsonText(map[string]any{"criteria": []map[string]any{
			// A commit that only the message names.
			{"ref": fmt.Sprintf("AC-%d.1", w.a), "verdict": "met", "reason": "r", "proof": "1234567890ab", "quote": "package-close starts on pr.merged with the branches of the trigger"},
			// A real commit, but a quote that only the commit message has.
			{"ref": fmt.Sprintf("AC-%d.2", w.a), "verdict": "met", "reason": "r", "proof": w.sha[:7], "quote": "the forged passage that only a commit message has"},
		}})
	}
	e.close(t, 60, "feat: merge close")
	e.tick(t)
	run := e.lastRunOf(t, "merge-abschluss")
	if run.State != store.RunDone || !strings.Contains(run.Result, "0 met with proof, 0 not met, 2 uncertain") {
		t.Fatalf("run: %+v", run)
	}
	if countResults(e.resultsOf(t, run), "criterion_met", store.ResultProposed) != 0 {
		t.Error("a criterion was proposed as met on a forged proof")
	}
}

// A second run does not make a second proposal of a follow-up while one waits for a
// person, and a run that finds an open follow-up never calls the package complete.
func TestMergeCloseMakesOneFollowUpProposalAndKeepsTheRestOpen(t *testing.T) {
	e := closeEnv(t)
	e.fromTemplate(t, "merge-abschluss")
	w := newCloseWorld(t, e, 61, true)
	e.provider.answer = func(string, string) string { return closeAnswerOf(t, w) }
	e.tick(t)
	if _, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "merge-abschluss", PR: 61}); err != nil {
		t.Fatal(err)
	}
	e.tick(t)
	run2 := e.lastRunOf(t, "merge-abschluss")
	if countResults(e.resultsOf(t, run2), "followup", store.ResultProposed) != 0 {
		t.Errorf("a second proposal of the follow-up: %+v", e.resultsOf(t, run2))
	}
	n := 0
	for _, tk := range e.openTasks(t) {
		if strings.Contains(tk.Title, "Folgeauftrag bestätigen") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d messages", n)
	}
	// Accept the proposal of the first run; then a run that judges everything "met" finds the follow-up open.
	first, _ := e.St.WorkflowRunsIn(shellProject, store.WorkflowRunFilter{Workflow: "merge-abschluss", Limit: 5})
	var noteID int64
	for _, r := range first {
		if fu, ok := resultWith(e.resultsOf(t, r), "followup", store.ResultProposed, ""); ok {
			noteID = fu.NoteID
		}
	}
	e.approve(t, noteID)
	e.provider.answer = func(string, string) string { return allMetAnswer(w) }
	if _, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "merge-abschluss", PR: 61}); err != nil {
		t.Fatal(err)
	}
	e.tick(t)
	p := e.packageOf(t, w)
	if p.CloseState != requestdomain.CloseRemainder || p.CloseFollowUp == 0 {
		t.Fatalf("package with an open follow-up: %+v", p)
	}
}

// The follow-up does not depend on the public idempotency key: an issue made earlier
// through the API with the key a guess would give neither blocks the follow-up nor
// is taken for it.
func TestMergeCloseIgnoresAnIssueMadeWithAGuessedIdempotencyKey(t *testing.T) {
	e := closeEnv(t)
	e.fromTemplate(t, "merge-abschluss")
	if err := e.St.SetWorkflowPolicy("person:1", e.org.ID, store.WorkflowPolicy{AutoKinds: []string{"followup"}}); err != nil {
		t.Fatal(err)
	}
	w := newCloseWorld(t, e, 62, true)
	var squatted int64
	for run := int64(1); run <= 3; run++ {
		d, err := e.St.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: fmt.Sprintf("Besetzt %d", run), Scope: scope.Axes{Project: shellProject}, Person: "alice"},
			Criteria: []string{"Fremdes Kriterium"}, AuthorID: 1, IdempotencyKey: fmt.Sprintf("workflow-run-%d-followup-%d", run, w.pkg)})
		if err != nil {
			t.Fatal(err)
		}
		squatted = d.Request.ID
	}
	e.provider.answer = func(string, string) string { return closeAnswerOf(t, w) }
	e.tick(t)
	run := e.lastRunOf(t, "merge-abschluss")
	fu, ok := resultWith(e.resultsOf(t, run), "followup", store.ResultAuto, "")
	if !ok {
		t.Fatalf("results: %+v", e.resultsOf(t, run))
	}
	var follow int64
	fmt.Sscan(strings.TrimPrefix(fu.Ref, "REQ-"), &follow)
	d, err := e.St.RequestByID(follow)
	if err != nil || follow <= squatted || !strings.HasPrefix(d.Request.Title, "Folgeauftrag zu PR #62") || len(d.Criteria) != 2 || d.Criteria[0].Description != closeCriterionProof {
		t.Fatalf("follow-up: %+v %v (squatted up to %d)", d, err, squatted)
	}
}

// AC-910.1: where the owner lets met criteria apply at once, the merge close
// meets them with their proof; the undo opens the criterion again, and a package
// that counted as complete is unchecked.
func TestMergeCloseMeetsACriterionAtOnceAndTheUndoReopensIt(t *testing.T) {
	e := closeEnv(t)
	e.fromTemplate(t, "merge-abschluss")
	if err := e.St.SetWorkflowPolicy("person:1", e.org.ID, store.WorkflowPolicy{AutoKinds: []string{"criterion_met"}}); err != nil {
		t.Fatal(err)
	}
	w := newCloseWorld(t, e, 53, true)
	e.provider.answer = func(string, string) string { return closeAnswerOf(t, w) }
	e.tick(t)
	run := e.lastRunOf(t, "merge-abschluss")
	met, ok := resultWith(e.resultsOf(t, run), "criterion_met", store.ResultAuto, store.ResultForeignEvidence)
	if !ok {
		t.Fatalf("results: %+v", e.resultsOf(t, run))
	}
	state := func() string {
		d, err := e.St.RequestByID(w.a)
		if err != nil {
			t.Fatal(err)
		}
		return d.Criteria[0].State
	}
	if state() != "met" {
		t.Fatalf("criterion: %s", state())
	}
	if err := e.St.SetPackageClose(w.pkg, requestdomain.CloseComplete, 0, run.ID); err != nil {
		t.Fatal(err)
	}
	runHref := "/ui/x/shell/workflows/runs/" + itoa(run.ID)
	_, page := fetchPage(t, e.Owner, e.Base+runHref)
	mustContain(t, "run page", page, "Evidence from a pull request or the web", `action="/ui/workflows/undo"`)
	if r := postForm(t, e.shellEnv, e.Owner, "/ui/workflows/undo", url.Values{"id": {itoa(met.ID)}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("undo: %d", r.StatusCode)
	}
	if p := e.packageOf(t, w); state() != "open" || p.CloseState != requestdomain.CloseUnchecked {
		t.Fatalf("after the undo: criterion %s, package %s", state(), p.CloseState)
	}
}
