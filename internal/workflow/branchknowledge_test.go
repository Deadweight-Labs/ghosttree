package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-101: the merge distiller. The model is played by a recorded answer on a
// proxy of its own: no model is called here, the answer is what a model of the
// "mittel" class returned for such an input, shaped by prompts/branch_knowledge.txt.

const branchDefText = "---\non: pr.merged\nbranches: [dev, main]\nuses: ghosttree/branch-knowledge@v1\nmodel: mittel\nresults:\n  knowledge_retire: 20\n  knowledge_promote: 20\n---\n"

// fakeModel is a proxy that resolves every alias to one connection and answers
// every call with the recorded answer; it keeps what it was asked.
type fakeModel struct {
	mu      sync.Mutex
	answer  string
	prompts []string
}

func (f *fakeModel) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.prompts)
}

func (f *fakeModel) lastPrompt() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.prompts) == 0 {
		return ""
	}
	return f.prompts[len(f.prompts)-1]
}

func (f *fakeModel) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/resolve") {
			_, _ = w.Write([]byte(`{"format":"anthropic","connection":"recorded","model":"recorded-1"}`))
			return
		}
		raw, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.prompts = append(f.prompts, string(raw))
		answer := f.answer
		f.mu.Unlock()
		out, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": answer}}, "usage": map[string]int{"input_tokens": 10, "output_tokens": 10}})
		_, _ = w.Write(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// branchFixture is a project with an owner, a connected repository and the
// merge distiller switched on.
type branchFixture struct {
	t     *testing.T
	st    *store.Store
	org   int64
	model *fakeModel
	eng   *Engine
}

func newBranchFixture(t *testing.T) *branchFixture {
	t.Helper()
	st := engineStore(t)
	p, _ := st.ProjectByRemote(project)
	if _, err := st.ConnectSourceWithInstallation("person:1", p.OrgID, "github", "alpha", 77, nil); err != nil {
		t.Fatal(err)
	}
	st.SetAccessMode(store.AccessMode{Enforce: true})
	f := &branchFixture{t: t, st: st, org: p.OrgID, model: &fakeModel{answer: `{"entries":[]}`}}
	cat := DefaultCatalog()
	d, rep := Check(branchDefText, Env{Catalog: cat})
	if !rep.OK() {
		t.Fatal(rep.Errors)
	}
	if _, err := st.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: project, Name: "melden", Text: branchDefText, Event: d.On, Branches: d.Branches, Uses: d.Uses}); err != nil {
		t.Fatal(err)
	}
	f.eng = &Engine{Store: st, Resolver: DefResolver{Store: st, Catalog: cat}, AIBaseURL: f.model.server(t).URL}
	return f
}

// entry writes an entry of the project the way an agent on a branch would.
func (f *branchFixture) entry(branch, machine, confidence, title, body string) int64 {
	f.t.Helper()
	id, err := f.st.InsertKnowledge(store.Knowledge{Type: "note", Title: title, Body: body, Scope: scope.Axes{Project: project, Branch: branch, Machine: machine},
		Confidence: confidence, Status: "active", Origin: "human", Person: "robin", AuthorID: 1})
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

// merge records pull request n as merged and ticks the engine once.
func (f *branchFixture) merge(n int64, head, base string) {
	f.t.Helper()
	for _, state := range []string{"open", "merged"} {
		action := map[string]string{"open": "opened", "merged": "closed"}[state]
		if res, err := f.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: n, Action: action,
			Title: "feat: work on " + head, Head: head, Base: base, DefaultBranch: "main", State: state}); err != nil || !res.Applied {
			f.t.Fatalf("record PR %d: %+v %v", n, res, err)
		}
	}
	if _, err := f.eng.Tick(context.Background()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *branchFixture) lastRun() store.WorkflowRun {
	f.t.Helper()
	runs, err := f.st.WorkflowRunsIn(project, store.WorkflowRunFilter{Workflow: "melden", Limit: 1})
	if err != nil || len(runs) != 1 {
		f.t.Fatalf("runs: %v %v", runs, err)
	}
	return runs[0]
}

func (f *branchFixture) answer(entries ...map[string]string) {
	raw, _ := json.Marshal(map[string]any{"entries": entries})
	f.model.mu.Lock()
	f.model.answer = string(raw)
	f.model.mu.Unlock()
}

func kn(id int64) string { return fmt.Sprintf("KN-%d", id) }

func (f *branchFixture) get(id int64) store.Knowledge {
	f.t.Helper()
	k, err := f.st.KnowledgeByID(id)
	if err != nil {
		f.t.Fatal(err)
	}
	return k
}

// branchEntries are the entries of the scenario: three on the merged branch
// and six that must never be offered.
type branchEntries struct {
	note, pitfall, decision                          int64
	other, projectWide, machine, staged, child, done int64
}

func (f *branchFixture) scenario() branchEntries {
	return branchEntries{
		note:        f.entry("feat/x", "", "trusted", "Todo auf feat/x", "Noch den Parser umbauen, bevor der Branch fertig ist."),
		pitfall:     f.entry("feat/x", "", "trusted", "Links laufen nach zehn Minuten ab", "Der Anmeldelink gilt zehn Minuten, danach liefert der Server 410."),
		decision:    f.entry("feat/x", "", "verified", "Wir nutzen SQLite fuer den Cache", "Entschieden fuer SQLite statt Redis, weil kein zweiter Dienst laufen soll."),
		other:       f.entry("feat/other", "", "trusted", "Notiz eines anderen Branches", "Gehoert zu feat/other und nicht zu diesem Merge."),
		projectWide: f.entry("", "", "trusted", "Gilt im ganzen Projekt", "Dieser Eintrag hat keinen Branch-Scope."),
		machine:     f.entry("feat/x", "buildbox", "trusted", "Nur auf der Maschine buildbox", "Der Cache liegt auf buildbox unter /var/cache."),
		staged:      f.entry("feat/x", "", "staged", "Noch ungeprueft auf dem Branch", "Dieser Eintrag wartet auf die Pruefung durch einen Menschen."),
		child:       f.entry("feat/x-sub", "", "trusted", "Eintrag eines abgezweigten Branches", "Gehoert zu feat/x-sub, das einen eigenen Merge bekommt."),
		done:        f.entry("feat/x", "", "trusted", "Alte Notiz die schon abgeraeumt ist", "Diese Notiz wurde schon zurueckgezogen und bleibt aussen vor."),
	}
}

func (f *branchFixture) verdicts(e branchEntries) []map[string]string {
	return []map[string]string{
		{"id": kn(e.note), "outcome": "archive", "reason": "ModelReasonArchive: nur Arbeitsstand des Branches", "quote": "Noch den Parser umbauen"},
		{"id": kn(e.pitfall), "outcome": "project", "reason": "ModelReasonProject: gilt auch spaeter", "quote": "liefert der Server 410"},
		{"id": kn(e.decision), "outcome": "target", "reason": "ModelReasonTarget: nur fuer dev", "quote": "kein zweiter Dienst laufen soll"},
		// Never offered, so never judged.
		{"id": kn(e.other), "outcome": "archive", "reason": "ModelReasonOther", "quote": "Gehoert zu feat/other"},
		{"id": kn(e.machine), "outcome": "project", "reason": "ModelReasonMachine", "quote": "Der Cache liegt auf buildbox"},
		{"id": kn(e.staged), "outcome": "project", "reason": "ModelReasonStaged", "quote": "wartet auf die Pruefung"},
		{"id": kn(e.child), "outcome": "project", "reason": "ModelReasonChild", "quote": "einen eigenen Merge bekommt"},
		// The second verdict on an entry, a quote that is not in its text, and no reason.
		{"id": kn(e.note), "outcome": "project", "reason": "ModelReasonTwice", "quote": "Noch den Parser umbauen"},
		{"id": kn(e.projectWide), "outcome": "archive", "reason": "ModelReasonWide", "quote": "ganzen Projekt"},
	}
}

func resultsByKind(t *testing.T, st *store.Store, runID int64) map[int64]store.WorkflowResult {
	t.Helper()
	rs, err := st.WorkflowResultsOf(runID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]store.WorkflowResult{}
	for _, r := range rs {
		var p Result
		_ = json.Unmarshal([]byte(r.Payload), &p)
		out[p.KnowledgeID] = r
	}
	return out
}

// AC-101.1, AC-101.2: a merge starts the review; exactly the entries that
// apply to the merged branch alone and that members read are offered; each gets
// at most one outcome with the reason on the result; by default everything is a
// proposal and nothing in an entry changes until a person accepts it.
func TestAMergeReviewsOnlyTheEntriesOfTheMergedBranchAndProposesOneOutcomeEach(t *testing.T) {
	f := newBranchFixture(t)
	e := f.scenario()
	if err := f.st.RetireKnowledge(e.done, "schon erledigt", "robin"); err != nil {
		t.Fatal(err)
	}
	f.answer(append(f.verdicts(e), map[string]string{"id": kn(e.pitfall), "outcome": "archive", "reason": "", "quote": "liefert der Server 410"},
		map[string]string{"id": kn(e.decision), "outcome": "archive", "reason": "ModelReasonBadQuote", "quote": "dieser Satz steht nirgends im Eintrag"})...)
	before := map[int64]store.Knowledge{}
	for _, id := range []int64{e.note, e.pitfall, e.decision, e.other, e.projectWide, e.machine, e.staged, e.child} {
		before[id] = f.get(id)
	}
	f.merge(5, "feat/x", "dev")

	run := f.lastRun()
	if run.State != store.RunDone {
		t.Fatalf("run: %+v", run)
	}
	prompt := f.model.lastPrompt()
	for _, want := range []string{"Todo auf feat/x", "Links laufen nach zehn Minuten ab", "Wir nutzen SQLite fuer den Cache", "target branch: dev"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the model was not offered %q", want)
		}
	}
	for _, never := range []string{"Notiz eines anderen Branches", "Gilt im ganzen Projekt", "Nur auf der Maschine buildbox", "Noch ungeprueft", "abgezweigten Branches", "schon abgeraeumt"} {
		if strings.Contains(prompt, never) {
			t.Errorf("the model was offered %q", never)
		}
	}
	// No model text on the lasting result of the run.
	if strings.Contains(run.Result, "ModelReason") || !strings.Contains(run.Result, "3 proposed, 0 applied, 0 refused") || !strings.Contains(run.Result, "1 to archive, 1 to the project, 1 to dev") {
		t.Fatalf("run result: %q", run.Result)
	}
	res := resultsByKind(t, f.st, run.ID)
	if len(res) != 3 {
		t.Fatalf("results: %+v", res)
	}
	wantKind := map[int64]string{e.note: ResultKnowledgeRetire, e.pitfall: ResultKnowledgePromote, e.decision: ResultKnowledgePromote}
	for id, kind := range wantKind {
		r, ok := res[id]
		if !ok || r.Kind != kind || r.State != store.ResultProposed || r.NoteID == 0 {
			t.Fatalf("result of %s: %+v", kn(id), r)
		}
		note := f.get(r.NoteID)
		if note.Confidence != "staged" || !strings.Contains(note.Body, "ModelReason") || !strings.Contains(note.Body, "> ") {
			t.Errorf("proposal note of %s: %+v", kn(id), note)
		}
	}
	// Nothing of any entry changed: a proposal is a note beside it.
	for id, k := range before {
		if now := f.get(id); !now.Scope.Same(k.Scope) || now.Status != k.Status || now.Title != k.Title || now.Body != k.Body {
			t.Errorf("%s changed by a proposal: %+v -> %+v", kn(id), k, now)
		}
	}

	// A second review while the proposals wait offers nothing again and calls no model.
	calls := f.model.calls()
	if _, err := f.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "melden", PR: 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.eng.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.model.calls() != calls || f.lastRun().Result == run.Result {
		t.Errorf("a second run asked the model again (%d calls) or proposed twice: %q", f.model.calls(), f.lastRun().Result)
	}
	if n := f.st.WorkflowProposalsWaiting(project); n != 3 {
		t.Fatalf("proposals waiting: %d", n)
	}

	// A person accepts each; only then does the entry change, and only where it applies or whether it does.
	for id := range wantKind {
		if _, err := AcceptProposal(f.st, res[id].NoteID, 1); err != nil {
			t.Fatalf("accept %s: %v", kn(id), err)
		}
	}
	if k := f.get(e.note); k.Status != "deprecated" || k.Scope.Branch != "feat/x" || k.Body != before[e.note].Body || k.Title != before[e.note].Title {
		t.Errorf("archived entry: %+v", k)
	}
	if k := f.get(e.pitfall); k.Status != "active" || k.Scope.Branch != "" || k.Scope.Project != project || k.Body != before[e.pitfall].Body {
		t.Errorf("entry lifted to the project: %+v", k)
	}
	if k := f.get(e.decision); k.Status != "active" || k.Scope.Branch != "dev" || k.Body != before[e.decision].Body {
		t.Errorf("entry lifted to the target branch: %+v", k)
	}
	// The reason on the archived entry is a fixed sentence, not the model's.
	rs, err := f.st.KnowledgeRetirements(e.note)
	if err != nil || len(rs) != 1 || strings.Contains(rs[0].Reason, "ModelReason") || !strings.Contains(rs[0].Reason, "feat/x") || !strings.Contains(rs[0].Reason, "workflow run") {
		t.Fatalf("retirement log: %+v %v", rs, err)
	}
	mv, _ := f.st.KnowledgeMoves(e.decision)
	if len(mv) != 1 || mv[0].To != project+"@dev" {
		t.Errorf("move log: %+v", mv)
	}
	// Nothing else moved.
	for _, id := range []int64{e.other, e.projectWide, e.machine, e.staged, e.child} {
		if now := f.get(id); !now.Scope.Same(before[id].Scope) || now.Status != before[id].Status {
			t.Errorf("%s changed: %+v", kn(id), now)
		}
	}

	// Undo of an accepted verdict: the entry is back, once.
	for id := range wantKind {
		if err := UndoAuto(f.st, res[id].ID, 1, "robin"); err != nil {
			t.Fatalf("undo %s: %v", kn(id), err)
		}
		if k := f.get(id); !k.Scope.Same(before[id].Scope) || k.Status != "active" || k.Body != before[id].Body {
			t.Errorf("%s after undo: %+v", kn(id), k)
		}
		if err := UndoAuto(f.st, res[id].ID, 1, "robin"); err == nil {
			t.Errorf("%s undone twice", kn(id))
		}
	}
}

// KN-5651: a verdict on an entry never applies by itself, even where an owner
// has the kinds in the policy (an older policy, or a hand-made one): the quote is
// from an entry an agent may have written, and lifting widens who reads it. Every
// verdict waits for a person; the proposal of a lift says who will read it then.
func TestNoVerdictOnAnEntryAppliesByItself(t *testing.T) {
	f := newBranchFixture(t)
	// The store refuses the kinds in a policy; and where an old policy names them anyway, the gate ignores it.
	if err := f.st.SetWorkflowPolicy("person:1", f.org, store.WorkflowPolicy{AutoKinds: []string{ResultKnowledgeRetire, ResultKnowledgePromote}}); err == nil {
		t.Error("a policy with the automatic approval of verdicts on entries was stored")
	}
	g := Gate{Policy: store.WorkflowPolicy{AutoKinds: []string{ResultKnowledgeRetire, ResultKnowledgePromote}}, Trusted: "Noch den Parser umbauen, bevor"}
	for _, kind := range []string{ResultKnowledgeRetire, ResultKnowledgePromote} {
		if g.autoApplies(Result{Kind: kind, Evidence: []string{"Noch den Parser umbauen"}}) {
			t.Errorf("an old policy applies %s by itself", kind)
		}
	}
	// Counter-check: the same policy still applies what it may.
	if !(Gate{Policy: store.WorkflowPolicy{AutoKinds: []string{ResultKnowledge}}}).autoApplies(Result{Kind: ResultKnowledge}) {
		t.Error("the check refuses everything")
	}
	e := f.scenario()
	before := map[int64]store.Knowledge{}
	for _, id := range []int64{e.note, e.pitfall, e.decision} {
		before[id] = f.get(id)
	}
	f.answer(
		map[string]string{"id": kn(e.note), "outcome": "archive", "reason": "ModelReasonArchive", "quote": "Noch den Parser umbauen"},
		map[string]string{"id": kn(e.pitfall), "outcome": "project", "reason": "ModelReasonProject", "quote": "liefert der Server 410"},
		map[string]string{"id": kn(e.decision), "outcome": "project", "reason": "ModelReasonForeign", "quote": "Entschieden fuer SQLite statt Redis", "also": "feat: work on feat/x"},
	)
	f.merge(6, "feat/x", "main")
	run := f.lastRun()
	if !strings.Contains(run.Result, "3 proposed, 0 applied, 0 refused") {
		t.Fatalf("run result: %q", run.Result)
	}
	res := resultsByKind(t, f.st, run.ID)
	for _, id := range []int64{e.note, e.pitfall, e.decision} {
		if res[id].State != store.ResultProposed {
			t.Errorf("%s: %s", kn(id), res[id].State)
		}
		if k := f.get(id); !k.Scope.Same(before[id].Scope) || k.Status != "active" {
			t.Errorf("%s changed without a person: %+v", kn(id), k)
		}
	}
	if note := f.get(res[e.pitfall].NoteID); !strings.Contains(note.Body, "auch Gäste") {
		t.Errorf("the proposal to lift does not say who reads it: %q", note.Body)
	}
	if note := f.get(res[e.note].NoteID); strings.Contains(note.Body, "auch Gäste") {
		t.Errorf("the proposal to archive speaks of guests: %q", note.Body)
	}
	if contains(store.WorkflowAutoKinds, ResultKnowledgeRetire) || contains(store.WorkflowAutoKinds, ResultKnowledgePromote) {
		t.Error("an owner can switch on the automatic approval of a verdict on an entry")
	}
}

// KN-5651: whoever takes a verdict back needs the rights over the entry; an entry
// that is held, staged or quarantined is not touched; and only the run's own
// retirement is taken back, not a later one by hand. Each refusal has its counter-check.
func TestUndoNeedsTheRightsAndOnlyTakesBackTheRunsOwnVerdict(t *testing.T) {
	f := newBranchFixture(t)
	e := f.scenario()
	f.answer(
		map[string]string{"id": kn(e.note), "outcome": "archive", "reason": "ModelReasonArchive", "quote": "Noch den Parser umbauen"},
		map[string]string{"id": kn(e.pitfall), "outcome": "project", "reason": "ModelReasonProject", "quote": "liefert der Server 410"},
	)
	f.merge(11, "feat/x", "dev")
	res := resultsByKind(t, f.st, f.lastRun().ID)
	for _, id := range []int64{e.note, e.pitfall} {
		if _, err := AcceptProposal(f.st, res[id].NoteID, 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.st.AddPerson("mia"); err != nil { // account 2: no role in the project
		t.Fatal(err)
	}

	// No account, no undo: nothing changes.
	if err := UndoAuto(f.st, res[e.pitfall].ID, 0, "nobody"); err == nil {
		t.Fatal("undo without an account")
	}
	if k := f.get(e.pitfall); k.Scope.Branch != "" {
		t.Fatalf("a refused undo moved the entry: %+v", k)
	}

	// A staged entry is not touched: the undo is refused. Counter-check: once it is trusted again, it works.
	if err := f.st.UpdateKnowledge(e.pitfall, map[string]string{"confidence": "staged"}); err != nil {
		t.Fatal(err)
	}
	if err := UndoAuto(f.st, res[e.pitfall].ID, 1, "robin"); err == nil {
		t.Fatal("undo of a staged entry")
	}
	if k := f.get(e.pitfall); k.Scope.Branch != "" {
		t.Fatalf("a refused undo moved the staged entry: %+v", k)
	}
	if err := f.st.UpdateKnowledge(e.pitfall, map[string]string{"confidence": "trusted"}); err != nil {
		t.Fatal(err)
	}
	if err := UndoAuto(f.st, res[e.pitfall].ID, 1, "robin"); err != nil {
		t.Fatalf("undo by the owner: %v", err)
	}
	if k := f.get(e.pitfall); k.Scope.Branch != "feat/x" {
		t.Fatalf("after undo: %+v", k)
	}

	// A later retirement by hand is not the run's: it stays. Counter-check: the run's own is taken back.
	if err := f.st.UpdateKnowledgeFromWeb(e.note, map[string]string{"status": "active"}, "robin"); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RetireKnowledge(e.note, "von Hand, aus anderem Grund", "robin"); err != nil {
		t.Fatal(err)
	}
	if err := UndoAuto(f.st, res[e.note].ID, 1, "robin"); err == nil {
		t.Fatal("undo took back a retirement by hand")
	}
	if k := f.get(e.note); k.Status != "deprecated" {
		t.Fatalf("the retirement by hand was undone: %+v", k)
	}
	if got, _ := f.st.WorkflowResultByID(res[e.note].ID); got.State != store.ResultAccepted {
		t.Fatalf("record of the refused undo: %+v", got)
	}
}

// The default branch is the project: the outcome "target" there is lifting to the project.
func TestTargetOnTheDefaultBranchIsTheProject(t *testing.T) {
	f := newBranchFixture(t)
	e := f.scenario()
	f.answer(map[string]string{"id": kn(e.decision), "outcome": "target", "reason": "ModelReasonTarget", "quote": "Entschieden fuer SQLite"})
	f.merge(7, "feat/x", "main")
	if !strings.Contains(f.model.lastPrompt(), "outcome target is not offered") {
		t.Error("the prompt offers a target branch on the default branch")
	}
	r := resultsByKind(t, f.st, f.lastRun().ID)[e.decision]
	var p Result
	_ = json.Unmarshal([]byte(r.Payload), &p)
	if r.Kind != ResultKnowledgePromote || p.Target != TargetProject || p.ToBranch != "" {
		t.Fatalf("result: %+v %+v", r, p)
	}
}

// AC-832.2 for the new kinds: a dry run runs the block and the gate and notes
// what would happen, but no entry, log, note or record changes.
func TestADryRunOfTheMergeDistillerWritesNothing(t *testing.T) {
	f := newBranchFixture(t)
	e := f.scenario()
	// A merge without a run of the workflow on it: the pull request is recorded, the dispatcher has not ticked.
	for _, state := range []string{"open", "merged"} {
		if _, err := f.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: 9, Action: "sync",
			Title: "feat: work on feat/x", Head: "feat/x", Base: "dev", DefaultBranch: "main", State: state}); err != nil {
			t.Fatal(err)
		}
	}
	f.answer(
		map[string]string{"id": kn(e.note), "outcome": "archive", "reason": "ModelReasonArchive", "quote": "Noch den Parser umbauen"},
		map[string]string{"id": kn(e.pitfall), "outcome": "project", "reason": "ModelReasonProject", "quote": "liefert der Server 410"},
		map[string]string{"id": kn(e.decision), "outcome": "target", "reason": "ModelReasonTarget", "quote": "kein zweiter Dienst"},
	)
	run, err := f.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "melden", PR: 9, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := func() []store.Knowledge {
		ks, err := f.st.KnowledgeForProject(project)
		if err != nil {
			t.Fatal(err)
		}
		return ks
	}
	beforeKnowledge := snapshot()
	moves, _ := f.st.KnowledgeMoves(e.decision)
	retired, _ := f.st.KnowledgeRetirements(e.note)
	if _, err := f.eng.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _, err := f.st.WorkflowRunByID(run.ID)
	if err != nil || got.State != store.RunDone || !got.DryRun || !strings.Contains(got.Result, "dry run: 3 would be proposed, 0 would be applied, 0 refused") {
		t.Fatalf("run: %+v %v", got, err)
	}
	after := snapshot()
	if len(after) != len(beforeKnowledge) {
		t.Fatalf("a dry run wrote an entry: %d -> %d", len(beforeKnowledge), len(after))
	}
	for i := range after {
		if !after[i].Scope.Same(beforeKnowledge[i].Scope) || after[i].Status != beforeKnowledge[i].Status || after[i].UpdatedAt != beforeKnowledge[i].UpdatedAt {
			t.Errorf("a dry run changed %s", kn(after[i].ID))
		}
	}
	if m, _ := f.st.KnowledgeMoves(e.decision); len(m) != len(moves) {
		t.Error("a dry run wrote a move")
	}
	if r, _ := f.st.KnowledgeRetirements(e.note); len(r) != len(retired) {
		t.Error("a dry run wrote a retirement")
	}
	if real, _ := f.st.WorkflowResultsOf(run.ID); len(real) != 0 {
		t.Errorf("real results of a dry run: %+v", real)
	}
	dry, err := f.st.WorkflowDryResultsOf(run.ID)
	if err != nil || len(dry) != 3 || dry[0].Outcome != store.DryWouldPropose || dry[1].Outcome != store.DryWouldPropose || !dry[0].EvidenceOK {
		t.Fatalf("dry results: %+v %v", dry, err)
	}
	if n := f.st.WorkflowProposalsWaiting(project); n != 0 {
		t.Fatalf("a dry run proposed: %d", n)
	}
}

// The same merge delivered twice makes one run and one review.
func TestAMergeDeliveredTwiceIsReviewedOnce(t *testing.T) {
	f := newBranchFixture(t)
	e := f.scenario()
	f.answer(map[string]string{"id": kn(e.note), "outcome": "archive", "reason": "ModelReasonArchive", "quote": "Noch den Parser umbauen"})
	f.merge(8, "feat/x", "dev")
	f.merge(8, "feat/x", "dev")
	runs, err := f.st.WorkflowRunsIn(project, store.WorkflowRunFilter{Workflow: "melden", Limit: 10})
	if err != nil || len(runs) != 1 || f.model.calls() != 1 {
		t.Fatalf("runs %d, model calls %d, %v", len(runs), f.model.calls(), err)
	}
	// A merge of a branch nothing is bound to costs no model call.
	f.merge(10, "feat/empty", "dev")
	if f.model.calls() != 1 {
		t.Fatalf("a branch without entries called the model: %d", f.model.calls())
	}
	if got := f.lastRun().Result; !strings.Contains(got, "no knowledge bound to feat/empty") {
		t.Errorf("run result: %q", got)
	}
}

// The gate checks a verdict on an entry itself, whatever block made it: the
// branch of the pull request, the target, the project, the machine, the
// rights of the account the run acts for.
func TestTheGateRefusesVerdictsThatDoNotFitTheMergeOrTheRights(t *testing.T) {
	f := newBranchFixture(t)
	e := f.scenario()
	otherProject := f.entry("feat/x", "", "trusted", "Gehoert einem anderen Projekt", "Text in einem fremden Projekt, der nicht angefasst wird.")
	if err := f.st.MoveKnowledge(otherProject, scope.Axes{Project: "github.com/beta/other"}, "robin"); err != nil {
		t.Fatal(err)
	}
	mia, err := f.st.AddPerson("mia")
	if err != nil {
		t.Fatal(err)
	}
	_ = mia
	verdict := func(id int64, kind string) Result {
		return Result{Kind: kind, Title: "t", Body: "Grund", Evidence: []string{"x"}, KnowledgeID: id, FromBranch: "feat/x", Target: TargetProject}
	}
	for name, tc := range map[string]struct {
		r       Result
		account int64
		want    string
	}{
		"fits":             {verdict(e.note, ResultKnowledgeRetire), 1, ""},
		"machine entry":    {verdict(e.machine, ResultKnowledgeRetire), 1, store.ResultBadTarget},
		"staged entry":     {verdict(e.staged, ResultKnowledgePromote), 1, store.ResultBadTarget},
		"other branch":     {verdict(e.other, ResultKnowledgeRetire), 1, store.ResultBadTarget},
		"project entry":    {verdict(e.projectWide, ResultKnowledgeRetire), 1, store.ResultBadTarget},
		"other project":    {verdict(otherProject, ResultKnowledgeRetire), 1, store.ResultBadTarget},
		"unknown entry":    {verdict(99999, ResultKnowledgeRetire), 1, store.ResultBadTarget},
		"no right":         {verdict(e.note, ResultKnowledgeRetire), 2, store.ResultBadTarget},
		"no account":       {verdict(e.note, ResultKnowledgeRetire), 0, store.ResultBadTarget},
		"target = from":    {Result{Kind: ResultKnowledgePromote, KnowledgeID: e.note, FromBranch: "feat/x", Target: TargetBranch, ToBranch: "feat/x"}, 1, store.ResultInvalid},
		"project with to":  {Result{Kind: ResultKnowledgePromote, KnowledgeID: e.note, FromBranch: "feat/x", Target: TargetProject, ToBranch: "dev"}, 1, store.ResultInvalid},
		"no target at all": {Result{Kind: ResultKnowledgePromote, KnowledgeID: e.note, FromBranch: "feat/x"}, 1, store.ResultInvalid},
		"branch not named": {Result{Kind: ResultKnowledgeRetire, KnowledgeID: e.note}, 1, store.ResultBadTarget},
	} {
		if got := checkBranchKnowledge(f.st, project, tc.account, tc.r); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	// An entry that was retired since is no longer one to judge.
	if err := f.st.RetireKnowledge(e.done, "erledigt", "robin"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{ResultKnowledgeRetire, ResultKnowledgePromote} {
		if got := checkBranchKnowledge(f.st, project, 1, verdict(e.done, kind)); got != store.ResultBadTarget {
			t.Errorf("retired entry, %s: %q", kind, got)
		}
	}
}

// Through the engine: a result for another branch than the one merged, or for a
// target other than the branch it went into, is refused with its reason, and a
// workflow that does not declare the kind gets nothing.
func TestTheGateKeepsAVerdictToTheBranchesOfTheMerge(t *testing.T) {
	st := engineStore(t)
	seedMemberText(t, st)
	f := &branchFixture{t: t, st: st}
	n := f.entry("feat/x", "", "trusted", "Notiz auf feat/x", "Eine Notiz, die nur auf diesem Branch gilt.")
	e := proposeEngine(t, st, func(in Input) {
		ev := Result{Title: "Notiz auf feat/x", Body: "Grund", Evidence: []string{"Anmeldung per Link"}, KnowledgeID: n}
		ok := ev
		ok.Kind, ok.FromBranch = ResultKnowledgeRetire, "feat/x"
		wrongBranch := ev
		wrongBranch.Kind, wrongBranch.FromBranch = ResultKnowledgeRetire, "feat/other"
		wrongTarget := ev
		wrongTarget.Kind, wrongTarget.FromBranch, wrongTarget.Target, wrongTarget.ToBranch = ResultKnowledgePromote, "feat/x", TargetBranch, "release"
		onDefault := ev
		onDefault.Kind, onDefault.FromBranch, onDefault.Target, onDefault.ToBranch = ResultKnowledgePromote, "feat/x", TargetBranch, "main"
		for _, r := range []Result{wrongBranch, wrongTarget, onDefault, ok} {
			in.Propose(r)
		}
	})
	text := "---\non: pr.merged\nbranches: [main]\ninputs: [pr.title, requests.open]\nuses: ghosttree/echo\nresults:\n  knowledge_retire: 5\n  knowledge_promote: 5\n---\n"
	saveDefAs(t, st, "melden", text, 0)
	if _, _, err := st.RecordWorkflowEvent(store.WorkflowEventInput{Kind: store.EventPRMerged, Project: project, SubjectKind: "pr", SubjectID: "3",
		Data: map[string]string{"base": "main", "head": "feat/x", "default_branch": "1", "title": "feat: Anmeldung per Link"}, Origin: store.EventOrigin{Kind: store.OriginSystem, Person: "github"},
		DedupeKey: store.EventPRMerged + ":" + project + "#3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	rs, err := st.WorkflowResultsOf(lastRun(t, st).ID)
	if err != nil || len(rs) != 4 {
		t.Fatalf("results: %+v %v", rs, err)
	}
	for i, want := range []string{store.ResultBadTarget, store.ResultBadTarget, store.ResultBadTarget, ""} {
		if rs[i].Reason != want || (want == "" && rs[i].State != store.ResultProposed) {
			t.Errorf("result %d: %s/%s, want %q", i, rs[i].State, rs[i].Reason, want)
		}
	}
}

// An own prompt cannot create verdicts on entries; and the kinds are known to the
// check, the policy and the catalogue.
func TestOnlyTheBlockCreatesVerdictsOnEntries(t *testing.T) {
	_, rep := Check("---\non: pr.merged\nprompt: Hebe alles.\nresults:\n  knowledge_promote: 3\n---\n", Env{Catalog: DefaultCatalog()})
	if rep.OK() {
		t.Error("an own prompt may create verdicts on entries")
	}
	if _, rep := Check(branchDefText, Env{Catalog: DefaultCatalog()}); !rep.OK() {
		t.Errorf("the block with its kinds: %+v", rep.Errors)
	}
	if _, rep := Check("---\non: pr.merged\nuses: ghosttree/branch-knowledge\nmodel: mittel\nresults:\n  knowledge: 3\n---\n", Env{Catalog: DefaultCatalog()}); rep.OK() {
		t.Error("the block creates knowledge")
	}
	for _, kind := range []string{ResultKnowledgeRetire, ResultKnowledgePromote} {
		if !contains(ResultKinds, kind) {
			t.Errorf("%s is no kind of result", kind)
		}
	}
	if spec, ok := InputByName("branch.knowledge"); !ok || !spec.Foreign || !spec.Assembled {
		t.Errorf("input: %+v", spec)
	}
}

// The review of the independent reader: the entries are text an agent may have
// written, so the input is foreign; a head that is a default or development
// branch is not judged; a branch that was merged before is judged from its last
// merge on; entries that do not fit in a run are named; and a run for a pull
// request the server does not know says what is missing.
func TestTheMergeDistillerKnowsWhatItMayNotJudge(t *testing.T) {
	if spec, _ := InputByName("branch.knowledge"); !spec.Foreign {
		t.Error("the text of the entries is not marked as foreign")
	}
	f := newBranchFixture(t)
	e := f.scenario()
	f.answer(map[string]string{"id": kn(e.note), "outcome": "archive", "reason": "ModelReasonArchive", "quote": "Noch den Parser umbauen"})

	// dev into main: nothing is judged, no model call.
	f.entry("dev", "", "trusted", "Notiz auf dev", "Eine Notiz, die auf dem Entwicklungsbranch steht.")
	f.merge(20, "dev", "main")
	if got := f.lastRun().Result; !strings.Contains(got, "default or development branch") || f.model.calls() != 0 {
		t.Fatalf("a development branch: %q, %d calls", got, f.model.calls())
	}

	// A branch merged before: only what was written since its last merge.
	time.Sleep(1100 * time.Millisecond)
	f.merge(21, "feat/x", "dev")
	if calls := f.model.calls(); calls != 1 {
		t.Fatalf("calls: %d", calls)
	}
	time.Sleep(1100 * time.Millisecond)
	late := f.entry("feat/x", "", "trusted", "Spaete Notiz nach dem ersten Merge", "Diese Notiz entstand erst, nachdem der Branch einmal gemergt war.")
	f.answer(map[string]string{"id": kn(late), "outcome": "archive", "reason": "ModelReasonLate", "quote": "entstand erst, nachdem"})
	f.merge(22, "feat/x", "dev")
	prompt := f.model.lastPrompt()
	if !strings.Contains(prompt, "Spaete Notiz nach dem ersten Merge") || strings.Contains(prompt, "Todo auf feat/x") {
		t.Errorf("the second merge of the branch judged what the first one saw:\n%s", prompt)
	}
	if got := f.lastRun().Result; !strings.Contains(got, "1 entries on feat/x") {
		t.Errorf("run result: %q", got)
	}

	// More entries than one run takes: the rest is named, not silently dropped.
	for i := 0; i < maxBranchEntries+2; i++ {
		f.entry("feat/big", "", "trusted", fmt.Sprintf("Notiz %d auf feat/big", i), fmt.Sprintf("Text der Notiz %d, nur auf feat/big.", i))
	}
	f.merge(23, "feat/big", "dev")
	if got := f.lastRun().Result; !strings.Contains(got, "2 more did not fit in this run") {
		t.Errorf("run result: %q", got)
	}

	// A hand start for a pull request the server does not know has no head branch.
	if _, err := f.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "melden", PR: 99}); err == nil {
		if _, err := f.eng.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := f.lastRun().Result; !strings.Contains(got, "no known head branch") {
			t.Errorf("run result: %q", got)
		}
	}
}

// Whoever accepts or undoes a verdict needs the rights over the entry, and a
// change is written in the name of the person who accepted it. Counter-checks:
// the same call by a lead works.
func TestAcceptingAndUndoingAVerdictNeedsTheRightsOfThatPerson(t *testing.T) {
	f := newBranchFixture(t)
	e := f.scenario()
	f.answer(
		map[string]string{"id": kn(e.note), "outcome": "archive", "reason": "ModelReasonArchive", "quote": "Noch den Parser umbauen"},
		map[string]string{"id": kn(e.pitfall), "outcome": "project", "reason": "ModelReasonProject", "quote": "liefert der Server 410"},
	)
	f.merge(30, "feat/x", "dev")
	res := resultsByKind(t, f.st, f.lastRun().ID)
	if _, err := f.st.AddAccount("lena", "", false); err != nil { // account 2
		t.Fatal(err)
	}
	if _, err := f.st.AddAccount("mia", "", false); err != nil { // account 3, no role
		t.Fatal(err)
	}
	code, _, err := f.st.CreateInvitation("person:1", 1, "", store.OrgMember, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AcceptInvitation("person:2", code); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetProjectRole("person:1", project, "person:2", store.RoleLead, false, store.RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	// mia has no role: she cannot accept, and nothing changes.
	if _, err := AcceptProposal(f.st, res[e.note].NoteID, 3); err == nil {
		t.Fatal("a person without a role accepted a verdict")
	}
	if k := f.get(e.note); k.Status != "active" {
		t.Fatalf("a refused acceptance changed the entry: %+v", k)
	}
	// lena, a lead, accepts; the change is written in her name.
	if _, err := AcceptProposal(f.st, res[e.note].NoteID, 2); err != nil {
		t.Fatalf("accept by a lead: %v", err)
	}
	if k := f.get(e.note); k.Status != "deprecated" || !strings.HasPrefix(k.LastModifiedBy, "lena") {
		t.Fatalf("entry: %+v", k)
	}
	if rs, _ := f.st.KnowledgeRetirements(e.note); len(rs) != 1 || !strings.HasPrefix(rs[0].RetiredBy, "lena") {
		t.Fatalf("retirement log: %+v", rs)
	}
	if _, err := AcceptProposal(f.st, res[e.pitfall].NoteID, 2); err != nil {
		t.Fatal(err)
	}
	// mia cannot undo either; the lead can, and the line of the log is marked.
	if err := UndoAuto(f.st, res[e.note].ID, 3, "mia"); err == nil {
		t.Fatal("a person without a role undid a retirement")
	}
	if err := UndoAuto(f.st, res[e.pitfall].ID, 3, "mia"); err == nil {
		t.Fatal("a person without a role undid a lift")
	}
	if f.get(e.note).Status != "deprecated" || f.get(e.pitfall).Scope.Branch != "" {
		t.Fatal("a refused undo changed an entry")
	}
	if err := UndoAuto(f.st, res[e.note].ID, 2, "lena"); err != nil {
		t.Fatalf("undo by a lead: %v", err)
	}
	if k := f.get(e.note); k.Status != "active" {
		t.Fatalf("after undo: %+v", k)
	}
}
