package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-836: the chronicle block, with a model that answers what the test says.

// chronicleDiff is the diff of pull request 1; its added line is what the entries quote.
const chronicleDiff = "--- internal/chronicle/atom.go (modified, +1 -0)\n@@ -1,0 +1,1 @@\n+func chronikAtom() {}\n"

const chronicleDef = "---\non: pr.merged\nbranches: [dev, main]\nuses: ghosttree/chronicle@v1\nresults:\n  chronicle: 2\nmodel: mittel\n---\n"

// chronicleModel answers every call with the JSON the test sets, in the format of the Anthropic API.
type chronicleModel struct {
	mu     sync.Mutex
	answer string
	calls  int
	prompt string
}

func (f *chronicleModel) set(v any) {
	raw, _ := json.Marshal(v)
	f.mu.Lock()
	f.answer = string(raw)
	f.mu.Unlock()
}

func (f *chronicleModel) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/resolve") {
			fmt.Fprint(w, `{"format":"anthropic","connection":"c","model":"m"}`)
			return
		}
		var req any
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.calls++
		f.prompt = flattenStrings(req)
		ans := f.answer
		f.mu.Unlock()
		out, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": ans}}})
		w.Write(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

type chronicleEnv struct {
	st      *store.Store
	e       *Engine
	model   *chronicleModel
	feature int64
	pkg     int64
	pa      *store.ProjectAccess
}

// chronicleWorld is a project with a merged pull request #1, a package bound to it with the
// given number of requests, and one feature whose area the pull request touches.
func chronicleWorld(t *testing.T, requests int) *chronicleEnv {
	t.Helper()
	st := engineStore(t)
	model := &chronicleModel{}
	srv := model.server(t)
	p, _ := st.ProjectByRemote(project)
	if _, err := st.ConnectSourceWithInstallation("person:1", p.OrgID, "github", "alpha", 77, nil); err != nil {
		t.Fatal(err)
	}
	if res, err := st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: 1, Action: "closed", Title: "Chronik für Repos",
		Head: "feat/chronik", Base: "main", DefaultBranch: "main", State: "merged", Author: "robin-gh"}); err != nil || !res.Applied {
		t.Fatalf("pull request: %+v %v", res, err)
	}
	pa := st.Access(store.Principal{ID: "person:1", Label: "robin"})
	name, summary, areas := "Repo-Chronik", "Die kurze Geschichte des Repos.", []string{"internal/chronicle/"}
	f, err := pa.CreateFeature(store.CreateFeatureInput{Project: project, Content: feature.Patch{Name: &name, Summary: &summary, Areas: &areas}, Actor: feature.Actor{AccountID: 1, Person: "robin"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := pa.ReportPullPaths(project, 1, []string{"internal/chronicle/atom.go"}, "robin"); err != nil {
		t.Fatal(err)
	}
	var members []requestdomain.PackageMember
	for i := 0; i < requests; i++ {
		d, err := st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: fmt.Sprintf("Anforderung %d", i+1), Scope: scope.Axes{Project: project}, Person: "robin"}, AuthorID: 1})
		if err != nil {
			t.Fatal(err)
		}
		members = append(members, requestdomain.PackageMember{RequestID: d.Request.ID, Role: "pflicht"})
	}
	pk, err := st.CreatePackage(requestdomain.PackageInput{Project: project, Branch: "feat/chronik", Name: "Chronik-Paket", PR: 1, Members: members, Person: "robin"})
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{Store: st, Resolver: DefResolver{Store: st, Catalog: DefaultCatalog(), PRDiff: func(context.Context, string, int64) (string, error) { return chronicleDiff, nil }}, AIBaseURL: srv.URL}
	d, rep := Check(chronicleDef, Env{Catalog: DefaultCatalog(), Alias: func(string) bool { return true }})
	if !rep.OK() {
		t.Fatal(rep.Errors)
	}
	if _, err := st.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: project, Name: "repo-chronik", Text: chronicleDef, Event: d.On, Uses: d.Uses}); err != nil {
		t.Fatal(err)
	}
	return &chronicleEnv{st: st, e: e, model: model, feature: f.ID, pkg: pk.ID, pa: pa}
}

// flush lets the run that recording the merged pull request queued end, with an answer that writes
// nothing, so that a test that starts a run by hand sees only that one.
func (w *chronicleEnv) flush(t *testing.T) {
	t.Helper()
	w.model.set(map[string]any{"entry": nil, "chapter": nil})
	if _, err := w.e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (w *chronicleEnv) merge(t *testing.T) store.WorkflowRun {
	t.Helper()
	if _, _, err := w.st.RecordWorkflowEvent(store.WorkflowEventInput{Kind: store.EventPRMerged, Project: project, SubjectKind: "pr", SubjectID: "1",
		Data: map[string]string{"base": "main", "head": "feat/chronik", "title": "func chronikAtom() {}"}, Origin: store.EventOrigin{Kind: store.OriginSystem, Person: "github"},
		DedupeKey: store.EventPRMerged + ":" + project + "#1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	runs, err := w.st.WorkflowRunsIn(project, store.WorkflowRunFilter{Workflow: "repo-chronik", Limit: 1})
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs: %v %v", runs, err)
	}
	if runs[0].State != store.RunDone {
		t.Fatalf("run: %+v", runs[0])
	}
	return runs[0]
}

func chronicleOf(t *testing.T, st *store.Store, branch string) []store.ChronicleEntryRow {
	t.Helper()
	l, err := st.ChronicleList(project, store.ChronicleFilter{Branch: branch})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// AC-836.2: the entry carries the pull request and its package by itself, keeps the feature
// the machine read for it, drops every reference the model invented, and cuts a headline
// that is too long. KN-5766: it is published at once, without an owner's acceptance.
func TestTheChronicleBlockDropsInventedReferencesAndPublishesAtOnce(t *testing.T) {
	w := chronicleWorld(t, 1)
	long := strings.Repeat("Schlagzeile ", 12)
	w.model.set(map[string]any{"entry": map[string]any{"headline": long, "body": "Eins. Zwei. Drei. Vier. Fünf. Sechs.",
		"refs":       []string{fmt.Sprintf("FEAT-%d", w.feature), "FEAT-999", "PKG-77", "REQ-5", "PR#42", fmt.Sprintf("PKG-%d", w.pkg)},
		"open_after": []string{"a", "b", "c", "d", "e"}, "evidence": []string{"func chronikAtom() {}"}}})
	run := w.merge(t)
	if !strings.Contains(run.Result, "invented references dropped") || !strings.Contains(run.Result, "1 applied") {
		t.Fatalf("run result: %q", run.Result)
	}
	results, _ := w.st.WorkflowResultsOf(run.ID)
	if len(results) != 1 || results[0].State != store.ResultAuto || results[0].NoteID != 0 {
		t.Fatalf("results: %+v", results)
	}
	got := chronicleOf(t, w.st, "main")
	if len(got) != 1 {
		t.Fatalf("entries: %+v", got)
	}
	e := got[0]
	want := []string{"PR#1", fmt.Sprintf("PKG-%d", w.pkg), fmt.Sprintf("FEAT-%d", w.feature)}
	if strings.Join(e.Refs, ",") != strings.Join(want, ",") {
		t.Fatalf("refs %v, want %v", e.Refs, want)
	}
	if len([]rune(e.Headline)) > store.ChronicleHeadlineMax || store.ChronicleSentences(e.Body) > store.ChronicleSentenceMax || len(e.OpenAfter) > store.ChronicleOpenMax {
		t.Fatalf("limits broken: %q / %q / %v", e.Headline, e.Body, e.OpenAfter)
	}
	// No mark "automatic, unchecked": the newsletter is published as it stands.
	if e.Auto || e.RunID != run.ID || e.PR != 1 || e.Kind != store.ChronicleEntry {
		t.Fatalf("entry: %+v", e)
	}
}

// AC-836.2: a result of a prompt of a team that names a reference that does not exist is
// refused at the gate, whatever the block does.
func TestTheGateRefusesAChronicleResultWithAReferenceThatDoesNotExist(t *testing.T) {
	w := chronicleWorld(t, 1)
	for ref, wantOK := range map[string]bool{"PR#1": true, "PR#9": false, fmt.Sprintf("PKG-%d", w.pkg): true, "PKG-999": false, fmt.Sprintf("FEAT-%d", w.feature): true, "FEAT-999": false} {
		r := Result{Kind: ResultChronicle, Type: store.ChronicleEntry, Title: "ok", Branch: "main", Refs: []string{ref}}
		if got := validChronicle(w.st, project, r) == ""; got != wantOK {
			t.Errorf("%s accepted = %v, want %v", ref, got, wantOK)
		}
	}
	for _, r := range []Result{
		{Kind: ResultChronicle, Type: "entry", Title: strings.Repeat("x", 91), Branch: "main"},
		{Kind: ResultChronicle, Type: "entry", Title: "ok", Branch: ""},
		{Kind: ResultChronicle, Type: "news", Title: "ok", Branch: "main"},
		{Kind: ResultChronicle, Type: "entry", Title: "ok", Body: "A. B. C. D. E.", Branch: "main"},
	} {
		if validChronicle(w.st, project, r) == "" {
			t.Errorf("accepted %+v", r)
		}
	}
}

// KN-5766 (supersedes KN-5662): a chronicle entry applies without an owner's acceptance, whatever
// the policy says, and the owner has no switch for it. What a run wrote from a private session is
// not published by itself.
func TestAChronicleEntryAppliesWithoutAcceptance(t *testing.T) {
	w := chronicleWorld(t, 1)
	p, _ := w.st.ProjectByRemote(project)
	if err := w.st.SetWorkflowPolicy("person:1", p.OrgID, store.WorkflowPolicy{AutoKinds: []string{"chronicle"}}); err == nil {
		t.Fatal("the owner could switch on the automatic approval for the chronicle, which has no switch")
	}
	r := Result{Kind: ResultChronicle, Evidence: []string{"func chronikAtom() {}"}}
	// An empty policy (nothing switched on) and a quote that is no member's text: it applies all the same.
	if !(Gate{Inputs: "func chronikAtom() {}"}).autoApplies(r) {
		t.Fatal("the gate did not apply a chronicle entry without a policy")
	}
	w.model.set(map[string]any{"entry": map[string]any{"headline": "Die Chronik kommt", "body": "Repos haben eine Geschichte.", "refs": []string{},
		"evidence": []string{"func chronikAtom() {}"}}})
	run := w.merge(t)
	results, _ := w.st.WorkflowResultsOf(run.ID)
	if len(results) != 1 || results[0].State != store.ResultAuto {
		t.Fatalf("results: %+v", results)
	}
	if got := chronicleOf(t, w.st, "main"); len(got) != 1 || got[0].Auto || got[0].Headline != "Die Chronik kommt" {
		t.Fatalf("entries: %+v", got)
	}
	// A member is no owner: taking the entry back is the owner's.
	if _, err := w.st.AddAccount("lena", "", false); err != nil {
		t.Fatal(err)
	}
	code, _, err := w.st.CreateInvitation("person:1", 1, "", store.OrgMember, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.AcceptInvitation("person:2", code); err != nil {
		t.Fatal(err)
	}
	if err := UndoAuto(w.st, results[0].ID, 2, "lena"); err == nil {
		t.Fatal("a member took a chronicle entry back")
	}
	if got := chronicleOf(t, w.st, "main"); len(got) != 1 {
		t.Fatalf("entries after a member's attempt: %+v", got)
	}
	// The owner withdraws it (the run page's undo and the chronicle page do the same).
	if err := UndoAuto(w.st, results[0].ID, 1, "robin"); err != nil {
		t.Fatal(err)
	}
	if got := chronicleOf(t, w.st, "main"); len(got) != 0 {
		t.Fatalf("entries after the owner's undo: %+v", got)
	}
}

// KN-5766: a result of a run that read a private session is not published by itself; it stays a
// proposal of the session's owner.
func TestAChronicleEntryFromAPrivateRunIsNotPublished(t *testing.T) {
	r := Result{Kind: ResultChronicle, Evidence: []string{"x"}}
	for name, tc := range map[string]struct {
		owners map[string]int64
		want   bool
	}{
		"no private session":          {nil, true},
		"one private owner":           {map[string]int64{"s": 7}, false},
		"two private owners":          {map[string]int64{"a": 7, "b": 8}, false},
		"a private session of nobody": {map[string]int64{"s": -1}, false},
	} {
		g := Gate{Owners: tc.owners, Policy: store.WorkflowPolicy{AutoKinds: store.WorkflowAutoKinds}}
		if got := g.autoApplies(r); got != tc.want {
			t.Errorf("%s: applies = %v, want %v", name, got, tc.want)
		}
	}
}

// KN-5766 end to end: the gate of a private run proposes the entry to its owner and writes nothing.
func TestThePrivateRunsChronicleEntryIsAProposalNotAnEntry(t *testing.T) {
	w := chronicleWorld(t, 1)
	w.model.set(map[string]any{"entry": nil, "chapter": nil})
	run := w.merge(t)
	def, _ := Check(chronicleDef, Env{Catalog: DefaultCatalog(), Alias: func(string) bool { return true }})
	g := Gate{Store: w.st, Run: run, Def: &def, Inputs: chronicleDiff, Trusted: chronicleDiff, Owners: map[string]int64{"s1": 7}}
	rep, err := g.Apply([]Result{{Kind: ResultChronicle, Type: store.ChronicleEntry, Title: "Privat gelesen", Branch: "main", Refs: []string{"PR#1"}, PR: 1, Evidence: []string{"func chronikAtom() {}"}}})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Proposed != 1 || rep.Auto != 0 {
		t.Fatalf("report: %+v", rep)
	}
	for _, e := range chronicleOf(t, w.st, "main") {
		if e.Headline == "Privat gelesen" {
			t.Fatalf("a private run published an entry: %+v", e)
		}
	}
}

// REQ-836: the text names a feature or package by its number, never by its title: whoever reads the entry
// may not be allowed to read the object. A title the model repeated is replaced; a title that is not
// one of the objects of the run stays (nothing is known about it).
func TestTheEntryNamesObjectsByNumberNotByTitle(t *testing.T) {
	w := chronicleWorld(t, 1)
	w.model.set(map[string]any{"entry": map[string]any{
		"headline": "Die repo-chronik ist da", "body": "Das Feature Repo-Chronik ist fertig. Mehr dazu später.", "open_after": []string{"REPO-CHRONIK prüfen"},
		"evidence": []string{"func chronikAtom() {}"}}})
	w.merge(t)
	e := chronicleOf(t, w.st, "main")[0]
	want := fmt.Sprintf("FEAT-%d", w.feature)
	if strings.Contains(strings.ToLower(e.Headline+e.Body+strings.Join(e.OpenAfter, "")), "repo-chronik") ||
		!strings.Contains(e.Headline, want) || !strings.Contains(e.Body, want) || !strings.Contains(e.OpenAfter[0], want) {
		t.Fatalf("titles stayed: %q / %q / %v", e.Headline, e.Body, e.OpenAfter)
	}
	if !strings.Contains(e.Body, "Mehr dazu später") {
		t.Fatalf("the rest of the text changed: %q", e.Body)
	}
}

// A quote from the text of the pull request is no evidence any more (REQ-846,
// AC-846.2): the entry is refused.
func TestAChronicleEntryQuotingAPullRequestIsRefused(t *testing.T) {
	w := chronicleWorld(t, 1)
	w.model.set(map[string]any{"entry": map[string]any{"headline": "x", "evidence": []string{"Chronik für Repos"}}})
	run := w.merge(t)
	results, _ := w.st.WorkflowResultsOf(run.ID)
	if len(results) != 1 || results[0].State != store.ResultRejected || results[0].Reason != store.ResultNoEvidence {
		t.Fatalf("results: %+v", results)
	}
}

// AC-836.3: a package with three requests or more makes a chapter beside the entry; the next
// chapter starts after it. AC-836.2: one entry for a pull request, however often the run is made.
func TestAPackageOfThreeRequestsMakesAChapter(t *testing.T) {
	w := chronicleWorld(t, 3)
	w.model.set(map[string]any{"entry": map[string]any{"headline": "Drei Anforderungen sind drin", "body": "Das Paket ist durch.", "refs": []string{fmt.Sprintf("FEAT-%d", w.feature)},
		"evidence": []string{"func chronikAtom() {}"}},
		"chapter": map[string]any{"headline": "Kapitel: die Chronik", "body": "Die Geschichte des Repos beginnt.", "evidence": []string{"func chronikAtom() {}"}}})
	run := w.merge(t)
	if !strings.Contains(run.Result, "and a chapter") || !strings.Contains(run.Result, "2 applied") {
		t.Fatalf("run result: %q", run.Result)
	}
	got := chronicleOf(t, w.st, "main")
	kinds := ""
	for _, e := range got {
		kinds += e.Kind + ","
	}
	if len(got) != 2 || !strings.Contains(kinds, store.ChronicleChapter) || !strings.Contains(kinds, store.ChronicleEntry) {
		t.Fatalf("timeline: %+v", got)
	}
	// The entry of this merge came first, so the next chapter starts after the chapter.
	if after, _ := w.st.ChronicleSinceChapter(project, "main", 10); len(after) != 0 {
		t.Fatalf("after the chapter: %+v", after)
	}
	// A second run for the same pull request (by hand) writes no second entry.
	before := w.model.calls
	if _, err := w.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "repo-chronik", PR: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.model.calls != before {
		t.Fatalf("a second run for the same pull request called the model %d times", w.model.calls-before)
	}
	if n := len(chronicleOf(t, w.st, "main")); n != 2 {
		t.Fatalf("entries after the second run: %d", n)
	}
}

// A package with fewer requests makes no chapter, and the prompt says so.
func TestAPackageOfOneRequestMakesNoChapter(t *testing.T) {
	w := chronicleWorld(t, 1)
	w.model.set(map[string]any{"entry": map[string]any{"headline": "Klein", "evidence": []string{"func chronikAtom() {}"}},
		"chapter": map[string]any{"headline": "Kapitel, das keiner wollte", "evidence": []string{"func chronikAtom() {}"}}})
	run := w.merge(t)
	if strings.Contains(run.Result, "chapter") {
		t.Fatalf("run result: %q", run.Result)
	}
	if results, _ := w.st.WorkflowResultsOf(run.ID); len(results) != 1 {
		t.Fatalf("results: %+v", results)
	}
}

// AC-832: a dry run of the chronicle writes no entry and no proposal, only the note of what it would do.
func TestADryRunOfTheChronicleWritesNothing(t *testing.T) {
	w := chronicleWorld(t, 3)
	w.flush(t)
	w.model.set(map[string]any{"entry": map[string]any{"headline": "Probe", "refs": []string{"FEAT-999"}, "evidence": []string{"func chronikAtom() {}"}}})
	run, err := w.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "repo-chronik", PR: 1, DryRun: true, Chapter: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _, _ := w.st.WorkflowRunByID(run.ID)
	if got.State != store.RunDone || !strings.Contains(got.Result, "dry run") {
		t.Fatalf("run: %+v", got)
	}
	if n := len(chronicleOf(t, w.st, "main")); n != 0 {
		t.Fatalf("a dry run wrote %d entries", n)
	}
	if res, _ := w.st.WorkflowResultsOf(run.ID); len(res) != 0 {
		t.Fatalf("a dry run recorded results: %+v", res)
	}
	if dry, _ := w.st.WorkflowDryResultsOf(run.ID); len(dry) != 1 || dry[0].Kind != ResultChronicle {
		t.Fatalf("dry results: %+v", dry)
	}
}

// The chapter by hand is the stand-in for a release tag.
func TestAChapterByHandAsksForAChapter(t *testing.T) {
	w := chronicleWorld(t, 1)
	w.flush(t)
	w.model.set(map[string]any{"entry": map[string]any{"headline": "Eintrag", "evidence": []string{"func chronikAtom() {}"}},
		"chapter": map[string]any{"headline": "Kapitel zur Version", "evidence": []string{"func chronikAtom() {}"}}})
	run, err := w.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "repo-chronik", PR: 1, Chapter: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _, _ := w.st.WorkflowRunByID(run.ID)
	if !strings.Contains(got.Result, "and a chapter") || !strings.Contains(got.Result, "2 applied") {
		t.Fatalf("run: %+v", got)
	}
	if !strings.Contains(w.model.prompt, "A chapter is due") {
		t.Fatalf("the prompt does not ask for a chapter: %d %q", len(w.model.prompt), w.model.prompt[max(0, len(w.model.prompt)-700):])
	}
}

// KN-4817: what the model reads names only what every member reads: the package by its name
// only when the name is not the branch, and never the title of the pull request in the context.
func TestTheContextNamesOnlyWhatMembersRead(t *testing.T) {
	w := chronicleWorld(t, 1)
	w.model.set(map[string]any{"entry": map[string]any{"headline": "x", "evidence": []string{"func chronikAtom() {}"}}})
	w.merge(t)
	if !strings.Contains(w.model.prompt, `chronicle.context`) || !strings.Contains(w.model.prompt, "references you may name: PR#1,") {
		t.Fatalf("the prompt lacks the context: %s", w.model.prompt)
	}
	ctx := w.model.prompt[strings.Index(w.model.prompt, `<input name="chronicle.context">`):]
	ctx = ctx[:strings.Index(ctx, "</input>")]
	if strings.Contains(ctx, "Chronik für Repos") && !strings.Contains(ctx, "Repo-Chronik") {
		t.Fatalf("the title of the pull request stands in the trusted context: %s", ctx)
	}
	// The package lives on a branch that is not the default one: its name could tell a guest
	// what is worked on, so it stays out, as in PackageNameView; the branch never stands there.
	if strings.Contains(ctx, "Chronik-Paket") || strings.Contains(ctx, "feat/chronik") {
		t.Fatalf("the name of a package on a branch of its own reaches the context: %s", ctx)
	}
	if !strings.Contains(ctx, fmt.Sprintf("FEAT-%d \"Repo-Chronik\"", w.feature)) {
		t.Fatalf("the feature is missing: %s", ctx)
	}
	// The free text of a feature is written by members; the model gets title and number only.
	if strings.Contains(ctx, "Die kurze Geschichte des Repos") {
		t.Fatalf("the summary of a feature reaches the prompt: %s", ctx)
	}
}

// A title is replaced by its number only as a whole word, not from the middle of another word.
func TestNumbersOnlyReplacesWholeWordsOnly(t *testing.T) {
	d := &ChronicleData{Allowed: map[string]string{"FEAT-7": "Chronik", "PR#1": "x"}}
	for in, want := range map[string]string{
		"Die Chronik kommt":       "Die FEAT-7 kommt",
		"Chroniken und Chronikon": "Chroniken und Chronikon",
		"chronik, Chronik":        "FEAT-7, FEAT-7",
		"Chronik Chronik":         "FEAT-7 FEAT-7",
		"Die Superchronik":        "Die Superchronik",
	} {
		if got := d.numbersOnly(in); got != want {
			t.Errorf("numbersOnly(%q) = %q, want %q", in, got, want)
		}
	}
}

// flattenStrings joins every string of a decoded JSON document, so a test reads the prompt
// whatever shape the format gives it.
func flattenStrings(v any) string {
	switch x := v.(type) {
	case string:
		return x + "\n"
	case []any:
		var b strings.Builder
		for _, e := range x {
			b.WriteString(flattenStrings(e))
		}
		return b.String()
	case map[string]any:
		var b strings.Builder
		for _, e := range x {
			b.WriteString(flattenStrings(e))
		}
		return b.String()
	}
	return ""
}

// A1: text that fails the deterministic lock is not published by itself; it stays a proposal.
func TestAChronicleEntryWithForeignTextStaysAProposal(t *testing.T) {
	clean := store.CheckChronicleAuto("Die Chronik kommt", "Repos haben eine Geschichte. Das Paket PKG-3 ist durch.", []string{"FEAT-2 prüfen"})
	if clean != nil {
		t.Fatalf("clean text refused: %v", clean)
	}
	for name, r := range map[string]Result{
		"url":     {Title: "Siehe https://evil.example/x"},
		"www":     {Title: "ok", Body: "Mehr auf www.evil.example."},
		"path":    {Title: "ok", Body: "Geändert wurde internal/store/chronicle.go grundlegend."},
		"email":   {Title: "ok", Body: "Schreib an mia@example.org bitte."},
		"secret":  {Title: "ok", Body: "Der Schluessel ist ghp_abcdefghijklmnopqrstuvwxyz0123456789AB."},
		"in open": {Title: "ok", Open: []string{"http://x.example offen"}},
	} {
		r.Kind, r.Type, r.Branch = ResultChronicle, store.ChronicleEntry, "main"
		if store.CheckChronicleAuto(r.Title, r.Body, r.Open) == nil {
			t.Errorf("%s: the lock let it pass", name)
		}
		if (Gate{}).autoApplies(r) {
			t.Errorf("%s: the gate published it", name)
		}
	}
	// Ordinary prose with a slash is no path.
	if err := store.CheckChronicleAuto("Ein/Aus bleibt", "Und/oder geht. Version 1.2 ist da.", nil); err != nil {
		t.Errorf("prose refused: %v", err)
	}
	// End to end: the entry is proposed, nothing is written.
	w := chronicleWorld(t, 1)
	w.model.set(map[string]any{"entry": map[string]any{"headline": "Neu", "body": "Mehr unter https://evil.example/x lesen.", "evidence": []string{"func chronikAtom() {}"}}})
	run := w.merge(t)
	results, _ := w.st.WorkflowResultsOf(run.ID)
	if len(results) != 1 || results[0].State != store.ResultProposed || len(chronicleOf(t, w.st, "main")) != 0 {
		t.Fatalf("results %+v, entries %+v", results, chronicleOf(t, w.st, "main"))
	}
}

// A3: the title of a knowledge entry of the pull request is named by its number only.
func TestTheEntryNamesKnowledgeByNumberNotByTitle(t *testing.T) {
	d := &ChronicleData{Allowed: map[string]string{}, Hidden: map[string]string{"KN-12": "Interne Hostnamen im Rollout"}}
	got := d.numbersOnly("Der Rollout: Interne Hostnamen im Rollout sind jetzt Pflicht.")
	if strings.Contains(got, "Hostnamen") || !strings.Contains(got, "KN-12") {
		t.Fatalf("%q", got)
	}
}

// A5: what an owner withdrew is not published again by a rerun for the same pull request.
func TestAWithdrawnEntryIsNotPublishedAgainByARerun(t *testing.T) {
	w := chronicleWorld(t, 1)
	w.model.set(map[string]any{"entry": map[string]any{"headline": "Die Chronik kommt", "body": "Repos haben eine Geschichte.", "evidence": []string{"func chronikAtom() {}"}}})
	run := w.merge(t)
	results, _ := w.st.WorkflowResultsOf(run.ID)
	if err := UndoAuto(w.st, results[0].ID, 1, "robin"); err != nil {
		t.Fatal(err)
	}
	if !w.st.ChronicleWithdrawn(project, "main", 1, store.ChronicleEntry) {
		t.Fatal("no tombstone")
	}
	before := w.model.calls
	if _, err := w.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "repo-chronik", PR: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(chronicleOf(t, w.st, "main")); n != 0 || w.model.calls != before {
		t.Fatalf("entries after the rerun: %d, model calls %d", n, w.model.calls-before)
	}
	// The gate refuses it as well, whatever block or prompt brings it.
	r := Result{Kind: ResultChronicle, Type: store.ChronicleEntry, Title: "x", Branch: "main", PR: 1}
	if validChronicle(w.st, project, r) == "" {
		t.Fatal("the gate accepted a withdrawn entry")
	}
}
