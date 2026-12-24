package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/garden"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

func gardenVerdictNote(t *testing.T, st *store.Store, entry int64, kind string) int64 {
	t.Helper()
	k := mustKnowledge(t, st, entry)
	n, ok := garden.Proposal(shellProject, garden.Verdict{Entry: garden.Entry{ID: entry, Title: k.Title}, Kind: kind, Reason: "Der Code sagt etwas anderes.", Correction: "Der Dienst läuft auf orax."})
	if !ok {
		t.Fatal("no proposal")
	}
	return gardenerWrote(t, st, n, st.GardenerAccountID())
}

func gardenContradictionNote(t *testing.T, st *store.Store, ids ...int64) int64 {
	t.Helper()
	titles, quotes := map[int64]string{}, map[int64]string{}
	for _, id := range ids {
		titles[id], quotes[id] = mustKnowledge(t, st, id).Title, "Der Dienst läuft auf dem Server"
	}
	return gardenerWrote(t, st, garden.RelationProposal(shellProject, garden.Relation{Kind: garden.Contradiction, IDs: ids, Reason: "Beide nennen einen anderen Server.", Quotes: quotes}, titles), st.GardenerAccountID())
}

func autoLogOf(t *testing.T, st *store.Store) map[int64]store.GardenAuto {
	t.Helper()
	org, _ := st.OrgByRef("alpha")
	log, err := st.GardenAutoLog(org.ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]store.GardenAuto{}
	for _, e := range log {
		out[e.NoteID] = e
	}
	return out
}

// noStaleDelay lets a proposal of "outdated" apply at once.
func noStaleDelay(t *testing.T) {
	t.Helper()
	was := store.GardenerCheckStaleDelay
	store.GardenerCheckStaleDelay = 0
	t.Cleanup(func() { store.GardenerCheckStaleDelay = was })
}

// AC-910.2: with the rule "all" every open proposal of the gardener that has an
// effect is applied, whatever its kind and however old, logged under the rule,
// never verified, and each is taken back on the gardener's tab with its effect. A
// contradiction has none: it stays open with its reason.
func TestTheRuleAllAppliesEveryKindOfProposalAndEachCanBeUndone(t *testing.T) {
	noStaleDelay(t)
	e, _ := gardenActEnv(t)
	st := e.St
	st.SetAccessMode(store.AccessMode{Enforce: true})
	entry := func(typ, title string) int64 { return gardenEntry(t, st, shellProject, typ, title, "trusted") }

	stale, corrected := entry("note", "alt"), entry("note", "falsch")
	older := entry("note", "eins")
	newest := gardenSuccessor(t, st, older, "trusted")
	left, right := entry("note", "links"), entry("note", "rechts")
	covered, untestable, sketched := entry("pitfall", "mit Test"), entry("pitfall", "ohne Test"), entry("pitfall", "Test fehlt")
	j := newJobRequest(t, e, shellProject)
	replaced := ghostPath()
	seedGhost(t, st, shellProject, replaced.Path, ghostOld)
	missing := ghostPath()
	missing.Path, missing.State, missing.Old = "internal/store/new.go", garden.GhostUndescribed, ""

	type check struct {
		note           int64
		kind           string
		applied, taken func() bool
	}
	status := func(id int64, want string) func() bool {
		return func() bool { return mustKnowledge(t, st, id).Status == want }
	}
	regression := func(id int64, want string) func() bool {
		return func() bool { return mustKnowledge(t, st, id).RegressionState == want }
	}
	criterion := func(want string) func() bool { return func() bool { return criterionOf(t, st, j, 0).State == want } }
	ghost := func(path, want string) func() bool {
		return func() bool { g, _ := st.GhostFileByPath(shellProject, path); return g.Description == want }
	}
	var checks []check
	plain := func(note int64) {
		checks = append(checks, check{note, autoNote, func() bool { return mustKnowledge(t, st, note).Confidence == "trusted" }, status(note, "deprecated")})
	}
	checks = append(checks,
		check{gardenVerdictNote(t, st, stale, garden.Stale), autoStale, status(stale, "stale"), status(stale, "active")},
		check{gardenDuplicateNote(t, st, shellProject, older, newest), autoMerge, status(older, "superseded"), status(older, "active")},
		check{gardenCoverNote(t, st, shellProject, covered, garden.Cover{Kind: garden.CoverExisting, File: "a/b_test.go", Test: "TestDienst"}), autoRegression, regression(covered, "covered"), regression(covered, "")},
		check{gardenCoverNote(t, st, shellProject, untestable, garden.Cover{Kind: garden.CoverUntestable, Reason: "Nur auf dem Server."}), autoRegression, regression(untestable, "not_applicable"), regression(untestable, "")},
		check{criterionNote(t, e, shellProject, j.proof(), nil), autoCriterion, criterion("met"), criterion("open")},
		check{describeNote(t, e, shellProject, replaced, ghostNew, nil), autoGhost, ghost(replaced.Path, ghostNew), ghost(replaced.Path, ghostOld)},
		check{describeNote(t, e, shellProject, missing, ghostNew, nil), autoGhost, ghost(missing.Path, ghostNew), ghost(missing.Path, "")},
	)
	text := func(want string) func() bool {
		return func() bool {
			k := mustKnowledge(t, st, corrected)
			return k.Body == want && k.Status == "active" && k.Confidence == "trusted"
		}
	}
	checks = append(checks, check{gardenVerdictNote(t, st, corrected, garden.Correction), autoCorrection, text("Der Dienst läuft auf orax."), text("Der Dienst läuft auf dem Server falsch")})
	contradiction := gardenContradictionNote(t, st, left, right)
	plain(gardenCoverNote(t, st, shellProject, sketched, garden.Cover{Kind: garden.CoverSketch, File: "a/c_test.go", Test: "TestFehlt", Steps: "eins\nzwei"}))

	// All of them are older than the switch.
	g := switchGardener(t, st, store.GardenRuleAll)
	a := New(st).(*appHandler).app
	if applied, _, failed := a.applyGardenRules(g, false); applied != len(checks) || failed != 1 {
		for _, c := range checks {
			if r := st.ApplyFailure(c.note); r != "" {
				t.Logf("%s: %s", mustKnowledge(t, st, c.note).Title, r)
			}
		}
		t.Fatalf("applied %d of %d, failed %d", applied, len(checks), failed)
	}
	log := autoLogOf(t, st)
	for _, c := range checks {
		note := mustKnowledge(t, st, c.note)
		if got := log[c.note]; got.Rule != store.GardenRuleAll || got.TargetKind != c.kind || got.EnabledBy != 1 {
			t.Errorf("%s: log = %+v", note.Title, got)
		}
		if note.Confidence != "trusted" || note.ConfirmedBy != "" {
			t.Errorf("%s: note is %s, confirmed by %q", note.Title, note.Confidence, note.ConfirmedBy)
		}
		if !c.applied() {
			t.Errorf("%s: not applied", note.Title)
		}
		if c.kind == autoGhost {
			g, err := st.GhostFileByPath(shellProject, log[c.note].TargetID)
			if err != nil || !store.AppliedAutomatically(g.Person) || !st.Access(store.Principal{ID: "person:1"}).CanDeliverGhost(g) {
				t.Errorf("%s: by %q, not delivered to agents (%v)", g.Path, g.Person, err)
			}
		}
	}
	if k := mustKnowledge(t, st, newest); k.Status != "active" || k.Confidence == "verified" {
		t.Errorf("the entry that stays: %+v", k)
	}
	if k := mustKnowledge(t, st, contradiction); k.Confidence != "staged" || k.Status != "active" || st.ApplyFailure(contradiction) != store.ApplyNeedsPerson {
		t.Errorf("the contradiction: %s/%s, reason %q", k.Status, k.Confidence, st.ApplyFailure(contradiction))
	}
	if n := a.applyGardenAuto(g); n != 0 {
		t.Fatalf("applied again: %d", n)
	}

	_, tab := fetchPage(t, e.Lead, e.Base+"/ui/alpha/gardener")
	mustContain(t, "tab", tab, "Everything", `action="/ui/gardener/undo"`)
	token := renderedCSRFToken(t, e.Lead, e.Base+"/ui/alpha/gardener")
	for _, c := range checks {
		form := url.Values{"id": {idStr(log[c.note].ID)}, "csrf_token": {token}}
		resp := sameOriginPostForm(t, e.Lead, e.Base+"/ui/gardener/undo", form)
		resp.Body.Close()
		note := mustKnowledge(t, st, c.note)
		if resp.StatusCode != http.StatusSeeOther || !c.taken() {
			t.Errorf("%s: undo %d, effect gone %v", note.Title, resp.StatusCode, c.taken())
		}
		if note.Status != "deprecated" {
			t.Errorf("%s: the note is %s after the undo", note.Title, note.Status)
		}
	}
	if n := a.applyGardenAuto(g); n != 0 {
		t.Fatalf("applied %d that a person took back", n)
	}
}

// The checks of the click hold for the rule: what is not the gardener's own
// word and what is held back stays open with its reason, what is settled is closed.
// An entry a person verified is not marked stale.
func TestTheRuleAllLeavesWhatAClickWouldRefuseAndSaysWhy(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	entry := func(title, confidence string) int64 {
		return gardenEntry(t, st, shellProject, "note", title, confidence)
	}

	edited := gardenVerdictNote(t, st, entry("bearbeitet", "trusted"), garden.Correction)
	if err := st.UpdateKnowledgeBy(edited, map[string]string{"body": "Begründung: untergeschoben"}, "mallory"); err != nil {
		t.Fatal(err)
	}
	target := entry("gefälscht", "trusted")
	claim, _ := garden.Proposal(shellProject, garden.Verdict{Entry: garden.Entry{ID: target, Title: "gefälscht"}, Kind: garden.Correction, Reason: "Behauptet.", Correction: "Anders."})
	forged := gardenerWrote(t, st, claim, 1) // written by alice, not by the gardener's account
	one, two := entry("eins", "trusted"), entry("zwei", "trusted")
	gone := gardenDuplicateNote(t, st, shellProject, one, two)
	if err := st.RetireKnowledge(one, "gibt es nicht mehr", "alice"); err != nil {
		t.Fatal(err)
	}
	held, err := st.InsertKnowledge(store.Knowledge{Type: "note", Title: "privat", Body: "Aus einer Session", Scope: scope.Axes{Project: shellProject}, Origin: "distilled", Confidence: "quarantined"})
	if err != nil {
		t.Fatal(err)
	}
	private := gardenVerdictNote(t, st, held, garden.Stale)
	verified := entry("geprüft", "verified")
	calledStale := gardenVerdictNote(t, st, verified, garden.Stale)

	g := switchGardener(t, st, store.GardenRuleAll)
	a := New(st).(*appHandler).app
	if applied, closed, failed := a.applyGardenRules(g, false); applied != 0 || closed != 1 || failed != 4 {
		t.Fatalf("applied %d, closed %d, failed %d", applied, closed, failed)
	}
	for note, want := range map[int64]string{edited: store.ApplyUnvouched, forged: store.ApplyUnvouched, gone: store.ApplyOutdated, private: store.ApplyPrivate, calledStale: store.ApplyVerified} {
		k := mustKnowledge(t, st, note)
		if got := st.ApplyFailure(note); got != want || k.Confidence != "staged" {
			t.Errorf("%s: reason %q, want %q; %s", k.Title, got, want, k.Confidence)
		}
	}
	for note, want := range map[int64]string{edited: "active", forged: "active", gone: "deprecated", private: "active", calledStale: "active"} {
		if k := mustKnowledge(t, st, note); k.Status != want {
			t.Errorf("%s: %s, want %s", k.Title, k.Status, want)
		}
	}
	if k := mustKnowledge(t, st, verified); k.Status != "active" || k.Confidence != "verified" {
		t.Errorf("a verified entry was touched: %+v", k)
	}
	if k := mustKnowledge(t, st, held); k.Status != "active" {
		t.Errorf("a held entry was touched: %+v", k)
	}
	_, tab := fetchPage(t, e.Lead, e.Base+"/ui/alpha/gardener")
	mustContain(t, "tab", tab, "Not applied automatically: a person verified the entry", "Closed automatically", "the target is settled or gone")
}

// An undo is refused once somebody changed what the rule left.
// An entry that took the judgement of the rule over loses it with the undo.
func TestTheUndoOfACoverReachesTheEntryThatReplacedIt(t *testing.T) {
	noStaleDelay(t)
	e, _ := gardenActEnv(t)
	st := e.St
	old := gardenEntry(t, st, shellProject, "pitfall", "mit Test", "trusted")
	note := gardenCoverNote(t, st, shellProject, old, garden.Cover{Kind: garden.CoverExisting, File: "a/b_test.go", Test: "TestDienst"})
	a := New(st).(*appHandler).app
	if n := a.applyGardenAuto(switchGardener(t, st, store.GardenRuleAll)); n != 1 {
		t.Fatalf("applied %d", n)
	}
	next := gardenEntry(t, st, shellProject, "pitfall", "neu", "trusted")
	if _, err := st.SupersedeKnowledge(next, []int64{old}, "r", store.RelationActor{Name: "alice", AccountID: 1, Via: "web", MayJudge: true}); err != nil {
		t.Fatal(err)
	}
	if k := mustKnowledge(t, st, next); k.RegressionState != "covered" {
		t.Fatalf("not carried: %q", k.RegressionState)
	}
	if err := a.undoGardenAuto(autoLogOf(t, st)[note], "person:1"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{old, next} {
		if k := mustKnowledge(t, st, id); k.RegressionState != "" || k.RegressionTest != "" {
			t.Errorf("%d is still %q (%q)", id, k.RegressionState, k.RegressionTest)
		}
	}
}

func TestAnUndoOfTheRuleAllLeavesWhatChangedSince(t *testing.T) {
	noStaleDelay(t)
	e, _ := gardenActEnv(t)
	st := e.St
	stale := gardenEntry(t, st, shellProject, "note", "alt", "trusted")
	older := gardenEntry(t, st, shellProject, "note", "eins", "trusted")
	newest := gardenSuccessor(t, st, older, "trusted")
	corrected := gardenEntry(t, st, shellProject, "note", "falsch", "trusted")
	j := newJobRequest(t, e, shellProject)
	replaced := ghostPath()
	seedGhost(t, st, shellProject, replaced.Path, ghostOld)
	notes := []int64{gardenVerdictNote(t, st, stale, garden.Stale), gardenDuplicateNote(t, st, shellProject, older, newest),
		criterionNote(t, e, shellProject, j.proof(), nil), describeNote(t, e, shellProject, replaced, ghostNew, nil), gardenVerdictNote(t, st, corrected, garden.Correction)}
	a := New(st).(*appHandler).app
	if n := a.applyGardenAuto(switchGardener(t, st, store.GardenRuleAll)); n != len(notes) {
		t.Fatalf("applied %d", n)
	}
	for _, step := range []error{
		st.UpdateKnowledgeBy(stale, map[string]string{"status": "active"}, "alice"),
		st.UpdateKnowledgeBy(older, map[string]string{"status": "active"}, "alice"),
		st.ReopenCriterion(j.crit[0], "nicht belegt", "alice", nil),
		st.UpdateKnowledgeFromWeb(corrected, map[string]string{"confidence": "verified", "confirmed_by": "alice"}, "alice"),
	} {
		if step != nil {
			t.Fatal(step)
		}
	}
	seedGhost(t, st, shellProject, replaced.Path, "Von Hand geschrieben und deshalb nicht mehr die des Gärtners.")
	log := autoLogOf(t, st)
	for _, n := range notes {
		if err := a.undoGardenAuto(log[n], "person:1"); err == nil {
			t.Errorf("%s: undone although it changed since", mustKnowledge(t, st, n).Title)
		}
	}
	if g, _ := st.GhostFileByPath(shellProject, replaced.Path); !strings.HasPrefix(g.Description, "Von Hand") {
		t.Errorf("description: %q", g.Description)
	}
	if k := mustKnowledge(t, st, corrected); k.Body != "Der Dienst läuft auf orax." || k.Confidence != "verified" {
		t.Errorf("a correction a person confirmed: %+v", k)
	}
}

// AC-910.3: the owner applies the backlog once from the settings: older
// proposals of the gardener under the narrow rules and open proposals of a
// workflow of the kinds switched on. Nobody else can.
func TestTheOwnerAppliesTheBacklogFromTheSettings(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	org, _ := st.OrgByRef("alpha")
	missing := ghostPath()
	missing.State, missing.Old = garden.GhostUndescribed, ""
	note := describeNote(t, e, shellProject, missing, ghostNew, nil)
	if _, err := st.DB().Exec(`UPDATE knowledge SET created_at='2020-01-01T00:00:00Z' WHERE id=?`, note); err != nil {
		t.Fatal(err)
	}
	g := switchGardener(t, st, store.GardenRuleDescription)
	a := New(st).(*appHandler).app
	if n := a.applyGardenAuto(g); n != 0 {
		t.Fatalf("the narrow rule took %d older proposals by itself", n)
	}
	req := newJobRequest(t, e, shellProject)
	_, results := runProposing(t, e, "feat: Rückstau abarbeiten", workflow.Result{Kind: workflow.ResultCriterion, Title: "Der Rückstau ist leer", RequestID: req.req, Evidence: []string{"Rückstau abarbeiten"}})
	proposal := results[0].ID
	if err := st.SetWorkflowPolicy("person:1", org.ID, store.WorkflowPolicy{AutoKinds: []string{"criterion"}}); err != nil {
		t.Fatal(err)
	}

	if r := postForm(t, e, e.Lead, "/ui/orgs/apply-open", url.Values{"org": {"alpha"}}); r.StatusCode == http.StatusSeeOther {
		t.Fatalf("a lead applies the backlog: %d", r.StatusCode)
	}
	if got, _ := st.WorkflowResultByID(proposal); got.State != store.ResultProposed {
		t.Fatalf("after the lead's attempt: %+v", got)
	}
	r := postForm(t, e, e.Owner, "/ui/orgs/apply-open", url.Values{"org": {"alpha"}})
	if r.StatusCode != http.StatusSeeOther {
		t.Fatalf("owner: %d", r.StatusCode)
	}
	_, page := fetchPage(t, e.Owner, e.Base+r.Header.Get("Location"))
	mustContain(t, "settings", page, "2 applied, 0 closed as outdated, 0 could not be applied")
	if got, _ := st.WorkflowResultByID(proposal); got.State != store.ResultAuto {
		t.Errorf("workflow proposal: %+v", got)
	}
	if d, _ := st.RequestByID(req.req); len(d.Criteria) != 3 || d.Criteria[2].State != "open" {
		t.Errorf("criteria: %+v", d.Criteria)
	}
	if gh, _ := st.GhostFileByPath(shellProject, missing.Path); gh.Description != ghostNew {
		t.Errorf("description: %q", gh.Description)
	}
	if got := autoLogOf(t, st)[note]; got.Rule != store.GardenRuleDescription {
		t.Errorf("log: %+v", got)
	}
}

// The proof rule still only adds a proof: the state of the criterion stays.
func TestTheRuleAllReplacesAVanishedProofWithoutChangingTheCriterion(t *testing.T) {
	e, _ := gardenActEnv(t)
	j := newJobRequest(t, e, shellProject)
	if err := e.St.SetCriterionState(j.crit[0], "met", requestdomain.Evidence{Kind: "commit", Ref: "deadbeef0001 (#1)", Person: "alice"}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO git_pull_requests(project, number, state, head_ref, opened_at, updated_at) VALUES('` + shellProject + `',149,'merged','b','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
		`INSERT INTO git_pr_commits(project, pr, sha, recorded_at) VALUES('` + shellProject + `',149,'4584fb7a1c2d','2026-01-01T00:00:00Z')`,
	} {
		if _, err := e.St.DB().Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	note := criterionNote(t, e, shellProject, j.proof(), nil)
	a := New(e.St).(*appHandler).app
	if n := a.applyGardenAuto(switchGardener(t, e.St, store.GardenRuleAll)); n != 1 {
		t.Fatalf("applied %d: %s", n, e.St.ApplyFailure(note))
	}
	entry := autoLogOf(t, e.St)[note]
	if entry.TargetKind != autoProof || entry.Rule != store.GardenRuleAll {
		t.Fatalf("log: %+v", entry)
	}
	if err := a.undoGardenAuto(entry, "person:1"); err != nil {
		t.Fatal(err)
	}
	if c := criterionOf(t, e.St, j, 0); c.State != "met" {
		t.Fatalf("criterion: %+v", c)
	}
}

func undoOnTab(t *testing.T, e shellEnv, id int64, more url.Values) *http.Response {
	t.Helper()
	form := url.Values{"id": {idStr(id)}, "csrf_token": {renderedCSRFToken(t, e.Lead, e.Base+"/ui/alpha/gardener")}}
	for k, v := range more {
		form[k] = v
	}
	resp := sameOriginPostForm(t, e.Lead, e.Base+"/ui/gardener/undo", form)
	resp.Body.Close()
	return resp
}

// An undo holds. It changes the entry, so the gardener files the same proposal
// again; the rule leaves the new note open and says why.
func TestAnUndoneChangeIsNotAppliedAgainFromANewProposal(t *testing.T) {
	noStaleDelay(t)
	e, _ := gardenActEnv(t)
	st := e.St
	entry := func(typ, title string) int64 { return gardenEntry(t, st, shellProject, typ, title, "trusted") }
	stale, corrected, pitfall, other := entry("note", "alt"), entry("note", "falsch"), entry("pitfall", "mit Test"), entry("note", "anders")
	older := entry("note", "eins")
	newest := gardenSuccessor(t, st, older, "trusted")
	cover := garden.Cover{Kind: garden.CoverExisting, File: "a/b_test.go", Test: "TestDienst"}
	missing := ghostPath()
	missing.State, missing.Old = garden.GhostUndescribed, ""
	propose := func() []int64 {
		return []int64{gardenVerdictNote(t, st, stale, garden.Stale), gardenVerdictNote(t, st, corrected, garden.Correction),
			gardenCoverNote(t, st, shellProject, pitfall, cover), gardenDuplicateNote(t, st, shellProject, older, newest), describeNote(t, e, shellProject, missing, ghostNew, nil)}
	}
	first := propose()
	a := New(st).(*appHandler).app
	g := switchGardener(t, st, store.GardenRuleAll)
	if n := a.applyGardenAuto(g); n != len(first) {
		t.Fatalf("applied %d of %d", n, len(first))
	}
	log := autoLogOf(t, st)
	for _, n := range first {
		if resp := undoOnTab(t, e, log[n].ID, nil); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("undo of %s: %d", log[n].TargetKind, resp.StatusCode)
		}
	}
	// "alt" was only called outdated: a correction of it is another change.
	second := propose()
	fresh := gardenVerdictNote(t, st, other, garden.Stale)
	if applied, _, failed := a.applyGardenRules(g, false); applied != 1 || failed != len(second) {
		t.Fatalf("applied %d, failed %d", applied, failed)
	}
	for _, n := range second {
		if k := mustKnowledge(t, st, n); k.Confidence != "staged" || st.ApplyFailure(n) != store.ApplyUndone {
			t.Errorf("%s: %s, reason %q", k.Title, k.Confidence, st.ApplyFailure(n))
		}
	}
	if mustKnowledge(t, st, stale).Status != "active" || mustKnowledge(t, st, pitfall).RegressionState != "" || mustKnowledge(t, st, older).Status != "active" {
		t.Error("a change a person took back was made again")
	}
	if mustKnowledge(t, st, fresh).Confidence != "trusted" || mustKnowledge(t, st, other).Status != "stale" {
		t.Error("an undo held back another target")
	}
	// The narrow rule says so as well, and asking for the backlog changes nothing.
	third := gardenCoverNote(t, st, shellProject, pitfall, cover)
	if applied, _, _ := a.applyGardenRules(switchGardener(t, st, store.GardenRuleTest), true); applied != 0 || st.ApplyFailure(third) != store.ApplyUndone {
		t.Errorf("narrow rule: applied %d, reason %q", applied, st.ApplyFailure(third))
	}
}

// A merge, a correction and "outdated" stay open with their reason when a person
// verified the entry they would change, or it was changed after the note.
func TestTheRuleAllLeavesVerifiedAndLaterChangedEntries(t *testing.T) {
	noStaleDelay(t)
	e, _ := gardenActEnv(t)
	st := e.St
	entry := func(title, confidence string) int64 {
		return gardenEntry(t, st, shellProject, "note", title, confidence)
	}
	want := map[int64]string{}
	verified := entry("geprüft", "verified")
	want[gardenDuplicateNote(t, st, shellProject, verified, entry("neu", "trusted"))] = store.ApplyVerified
	want[gardenVerdictNote(t, st, verified, garden.Correction)] = store.ApplyVerified
	want[gardenVerdictNote(t, st, verified, garden.Stale)] = store.ApplyVerified
	changedOld, changedKeep := entry("alt geändert", "trusted"), entry("alt", "trusted")
	keep := entry("neu geändert", "trusted")
	want[gardenDuplicateNote(t, st, shellProject, changedOld, entry("neu", "trusted"))] = store.ApplyChanged
	want[gardenDuplicateNote(t, st, shellProject, changedKeep, keep)] = store.ApplyChanged
	want[gardenVerdictNote(t, st, changedOld, garden.Correction)] = store.ApplyChanged
	want[gardenVerdictNote(t, st, changedOld, garden.Stale)] = store.ApplyChanged
	if _, err := st.DB().Exec(`UPDATE knowledge SET updated_at='2999-01-01T00:00:00Z' WHERE id IN (?,?)`, changedOld, keep); err != nil {
		t.Fatal(err)
	}
	// The one that stays may be verified: nothing about it changes.
	merged := entry("doppelt", "trusted")
	fine := gardenDuplicateNote(t, st, shellProject, merged, gardenSuccessor(t, st, merged, "verified"))

	a := New(st).(*appHandler).app
	if applied, _, failed := a.applyGardenRules(switchGardener(t, st, store.GardenRuleAll), false); applied != 1 || failed != len(want) {
		t.Fatalf("applied %d, failed %d", applied, failed)
	}
	for note, reason := range want {
		if k := mustKnowledge(t, st, note); k.Confidence != "staged" || st.ApplyFailure(note) != reason {
			t.Errorf("%s: %s, reason %q, want %q", k.Title, k.Confidence, st.ApplyFailure(note), reason)
		}
	}
	for _, id := range []int64{verified, changedOld, changedKeep} {
		if k := mustKnowledge(t, st, id); k.Status != "active" || !strings.HasPrefix(k.Body, "Der Dienst läuft auf dem Server") {
			t.Errorf("touched: %+v", k)
		}
	}
	if mustKnowledge(t, st, merged).Status != "superseded" || mustKnowledge(t, st, fine).Confidence != "trusted" {
		t.Error("a merge into a verified entry was refused")
	}
}

// A correction replaces the text only when the proposed one can stand for all of
// it, and keeps the version it replaced in the history.
func TestACorrectionAppliesOnlyAWholeText(t *testing.T) {
	long := strings.Repeat("Der Dienst läuft auf dem Server. ", 20)
	for name, c := range map[string]struct {
		note, was string
		ok        bool
	}{
		"whole":               {"Begründung: x\n\nVorgeschlagener Text:\n" + strings.Replace(long, "dem Server", "orax", 1) + "\n", long, true},
		"only a sentence":     {"Begründung: x\n\nVorgeschlagener Text:\nDer Dienst läuft auf orax.\n", long, false},
		"none":                {"Begründung: x\n", long, false},
		"empty":               {"Begründung: x\n\nVorgeschlagener Text:\n \n", long, false},
		"the same":            {"Begründung: x\n\nVorgeschlagener Text:\n" + long + "\n", long, false},
		"not seen to the end": {"Begründung: x\n\nVorgeschlagener Text:\n" + strings.Repeat("a", gardenEntrySeen) + "\n", strings.Repeat("b", gardenEntrySeen+1), false},
	} {
		if _, ok := correctedText(c.note, c.was); ok != c.ok {
			t.Errorf("%s: usable = %v", name, ok)
		}
	}
	if gardenEntrySeen != garden.MaxBodyLen {
		t.Errorf("the gardener reads %d of an entry, the rule assumes %d", garden.MaxBodyLen, gardenEntrySeen)
	}

	e, _ := gardenActEnv(t)
	st := e.St
	id := gardenEntry(t, st, shellProject, "note", "lang", "trusted")
	if err := st.UpdateKnowledgeBy(id, map[string]string{"body": long}, "alice"); err != nil {
		t.Fatal(err)
	}
	note := gardenVerdictNote(t, st, id, garden.Correction) // proposes one sentence
	a := New(st).(*appHandler).app
	if applied, _, _ := a.applyGardenRules(switchGardener(t, st, store.GardenRuleAll), false); applied != 0 || st.ApplyFailure(note) != store.ApplyNeedsPerson {
		t.Fatalf("applied %d, reason %q", applied, st.ApplyFailure(note))
	}
	if k := mustKnowledge(t, st, id); k.Body != long {
		t.Fatalf("the entry lost its text: %q", k.Body)
	}
	_, tab := fetchPage(t, e.Lead, e.Base+"/ui/alpha/gardener")
	mustContain(t, "tab", tab, "needs a person&#39;s judgement")
}

// "Outdated" waits a day, as with the machine check.
func TestTheRuleAllLetsOutdatedWaitADay(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	id := gardenEntry(t, st, shellProject, "note", "alt", "trusted")
	note := gardenVerdictNote(t, st, id, garden.Stale)
	a := New(st).(*appHandler).app
	g := switchGardener(t, st, store.GardenRuleAll)
	if n := a.applyGardenAuto(g); n != 0 || st.ApplyFailure(note) != store.ApplyWaiting {
		t.Fatalf("applied %d, reason %q", n, st.ApplyFailure(note))
	}
	yesterday := time.Now().UTC().Add(-25 * time.Hour).Format(time.RFC3339)
	if _, err := st.DB().Exec(`UPDATE knowledge SET created_at=?, updated_at=? WHERE id IN (?,?)`, yesterday, yesterday, id, note); err != nil {
		t.Fatal(err)
	}
	if n := a.applyGardenAuto(g); n != 1 || mustKnowledge(t, st, id).Status != "stale" || st.ApplyFailure(note) != "" {
		t.Fatalf("after a day: applied %d, reason %q", n, st.ApplyFailure(note))
	}
}

func sketchNotes(t *testing.T, st *store.Store, n int) []int64 {
	t.Helper()
	var out []int64
	for range n {
		pitfall := gardenEntry(t, st, shellProject, "pitfall", "Test fehlt", "trusted")
		out = append(out, gardenCoverNote(t, st, shellProject, pitfall, garden.Cover{Kind: garden.CoverSketch, File: "a/c_test.go", Test: "TestFehlt", Steps: "eins\nzwei"}))
	}
	return out
}

// The rules stop at the owner's cap per repository and day; what the owner asks
// for with "Apply now" is neither held by it nor uses it up.
func TestTheRulesStopAtTheCapOfTheDay(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	g := switchGardener(t, st, store.GardenRuleAll)
	if g.AutoPerDay != store.GardenerCheckCaps.PerDay {
		t.Fatalf("default cap: %d", g.AutoPerDay)
	}
	g.AutoPerDay = 2
	if err := st.SetGardenSettings("person:1", g); err != nil {
		t.Fatal(err)
	}
	g, _ = st.GardenSettingsFor(g.OrgID)
	a := New(st).(*appHandler).app
	// An owner's own pass first: it takes all three and leaves the day free.
	sketchNotes(t, st, 3)
	if applied, _, _ := a.applyGardenRules(g, true); applied != 3 {
		t.Fatalf("backlog: applied %d", applied)
	}
	notes := sketchNotes(t, st, 3)
	if n := a.applyGardenAuto(g); n != 2 {
		t.Fatalf("applied %d with a cap of 2", n)
	}
	if n := a.applyGardenAuto(g); n != 0 || st.ApplyFailure(notes[2]) != store.ApplyDailyCap {
		t.Fatalf("second pass: applied %d, reason %q", n, st.ApplyFailure(notes[2]))
	}
	// Taking one back does not free its place.
	if resp := undoOnTab(t, e, autoLogOf(t, st)[notes[0]].ID, nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("undo: %d", resp.StatusCode)
	}
	if n := a.applyGardenAuto(g); n != 0 {
		t.Fatalf("after an undo: applied %d", n)
	}
	if _, err := st.DB().Exec(`UPDATE garden_auto_log SET created_at='2020-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	if n := a.applyGardenAuto(g); n != 1 || st.ApplyFailure(notes[2]) != "" {
		t.Fatalf("the next day: applied %d, reason %q", n, st.ApplyFailure(notes[2]))
	}
}

// The owner sets the cap in the gardener's settings.
func TestTheOwnerSetsTheCapOfTheDay(t *testing.T) {
	e, _ := gardenActEnv(t)
	org, _ := e.St.OrgByRef("alpha")
	save := func(limit string) int {
		return postForm(t, e, e.Owner, "/ui/orgs/garden", url.Values{"org": {"alpha"}, "enabled": {"1"}, "frequency": {"daily"}, "weekday": {"1"}, "at": {"04:30"},
			"budget_run": {"3"}, "budget_month": {"90"}, "repo": {shellProject}, "rule": {"all"}, "auto_per_day": {limit}}).StatusCode
	}
	cur := func() int { g, _ := e.St.GardenSettingsFor(org.ID); return g.AutoPerDay }
	if code := save("7"); code != http.StatusSeeOther || cur() != 7 {
		t.Fatalf("saved: %d, cap %d", code, cur())
	}
	mustContain(t, "settings", getOrgs(t, e.Owner, e.Base, "?org=alpha"), `name="auto_per_day" min="1" max="1000" step="1" value="7"`)
	for _, bad := range []string{"0", "-1", "1001", "viele"} {
		save(bad)
		if cur() != 7 {
			t.Fatalf("%q was taken: cap %d", bad, cur())
		}
	}
	if save(""); cur() != 7 {
		t.Fatalf("a form without the field changed the cap: %d", cur())
	}
}

// Every automatic approval stays within reach of its undo, page by page, and
// rows of a repository the viewer has no role in take no place on a page.
func TestTheTabPagesThroughEveryAutomaticApproval(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	g := switchGardener(t, st, store.GardenRuleAll)
	record := func(project string, note int64) {
		if _, err := st.RecordGardenAuto(store.GardenAuto{OrgID: g.OrgID, Rule: store.GardenRuleAll, NoteID: note, Project: project, TargetKind: autoNote, TargetID: "KN-" + idStr(note), EnabledBy: 1}); err != nil {
			t.Fatal(err)
		}
	}
	first := sketchNotes(t, st, 1)[0]
	if n := New(st).(*appHandler).app.applyGardenAuto(g); n != 1 {
		t.Fatalf("applied %d", n)
	}
	for i := range int64(gardenAutoPerPage) {
		record(shellProject, 5000+i)
		record("github.com/fremd/geheim", 7000+i)
	}
	tab := e.Base + "/ui/alpha/gardener"
	_, page := fetchPage(t, e.Lead, tab)
	mustContain(t, "first page", page, "KN-5029", "KN-5000", "auto="+idStr(gardenAutoPerPage)+"#auto")
	mustNotContain(t, "first page", page, "KN-7000", "geheim", "KN-"+idStr(first)+"<")
	_, page = fetchPage(t, e.Lead, tab+"?auto="+idStr(gardenAutoPerPage))
	mustContain(t, "second page", page, "KN-"+idStr(first), `name="auto" value="30"`, `href="/ui/alpha/gardener?#auto"`)
	mustNotContain(t, "second page", page, "KN-5000", "auto=60")
	resp := undoOnTab(t, e, autoLogOf(t, st)[first].ID, url.Values{"auto": {"30"}})
	if resp.StatusCode != http.StatusSeeOther || !strings.HasSuffix(resp.Header.Get("Location"), "/ui/alpha/gardener?auto=30#auto") {
		t.Fatalf("undo: %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if mustKnowledge(t, st, first).Status != "deprecated" {
		t.Error("the undo of the oldest approval had no effect")
	}
}

// An undo waits for a pass of the rules, and the second of two finds it done.
func TestAnUndoWaitsForThePassOfTheRules(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	note := sketchNotes(t, st, 1)[0]
	a := New(st).(*appHandler).app
	if n := a.applyGardenAuto(switchGardener(t, st, store.GardenRuleAll)); n != 1 {
		t.Fatalf("applied %d", n)
	}
	id := autoLogOf(t, st)[note].ID
	a.autoApply.Lock()
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- a.takeBackGardenAuto(id, "person:1") }()
	}
	select {
	case <-done:
		t.Fatal("undone in the middle of a pass")
	case <-time.After(50 * time.Millisecond):
	}
	a.autoApply.Unlock()
	one, two := <-done, <-done
	if (one == nil) == (two == nil) {
		t.Fatalf("two undos: %v, %v", one, two)
	}
}

// The gardener reads the entries when its run starts and files the notes later:
// what a person wrote in between is not overwritten.
func TestAnEditDuringTheRunIsNotOverwritten(t *testing.T) {
	noStaleDelay(t)
	e, _ := gardenActEnv(t)
	st := e.St
	entry := func(title string) int64 { return gardenEntry(t, st, shellProject, "note", title, "trusted") }
	edited, older, untouched := entry("bearbeitet"), entry("eins"), entry("falsch")
	want := map[int64]string{gardenVerdictNote(t, st, edited, garden.Correction): store.ApplyChanged, gardenVerdictNote(t, st, edited, garden.Stale): store.ApplyChanged,
		gardenDuplicateNote(t, st, shellProject, older, edited): store.ApplyChanged, gardenVerdictNote(t, st, untouched, garden.Correction): ""}
	g := switchGardener(t, st, store.GardenRuleAll)
	for _, stmt := range []string{
		`UPDATE knowledge SET created_at='2026-01-01T00:00:00Z', updated_at='2026-01-01T00:00:00Z'`,
		`UPDATE knowledge SET updated_at='2026-01-02T03:30:00Z' WHERE id=` + idStr(edited),
		`UPDATE knowledge SET created_at='2026-01-02T04:00:00Z' WHERE harness='gardener'`,
		`INSERT INTO garden_runs(org_id,project,started_at,finished_at,state) VALUES(` + idStr(g.OrgID) + `,'` + shellProject + `','2026-01-02T03:00:00Z','2026-01-02T04:00:00Z','done')`,
	} {
		if _, err := st.DB().Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	a := New(st).(*appHandler).app
	if applied, _, _ := a.applyGardenRules(g, false); applied != 1 {
		t.Fatalf("applied %d", applied)
	}
	for note, reason := range want {
		if got := st.ApplyFailure(note); got != reason {
			t.Errorf("%s: reason %q, want %q", mustKnowledge(t, st, note).Title, got, reason)
		}
	}
	if k := mustKnowledge(t, st, edited); k.Status != "active" || k.Body != "Der Dienst läuft auf dem Server bearbeitet" {
		t.Errorf("the edited entry: %+v", k)
	}
}

// A reviewer of one repository who is a guest in another sees there that something
// was applied, not the versions of the entry the log quotes.
func TestTheLogQuotesNoVersionsToAGuestOfTheRepository(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	g := switchGardener(t, st, store.GardenRuleAll)
	if err := st.SetProjectRole("person:1", shellHiddenProject, "person:4", store.RoleGuest, false, store.RoleViaCLI); err != nil {
		t.Fatal(err)
	}
	for project, text := range map[string]string{shellProject: "OFFENE-FASSUNG", shellHiddenProject: "INTERNE-FASSUNG"} {
		id := gardenEntry(t, st, project, "note", "Dienst", "trusted")
		note := gardenVerdictNote(t, st, id, garden.Correction)
		if _, err := st.RecordGardenAuto(store.GardenAuto{OrgID: g.OrgID, Rule: store.GardenRuleAll, NoteID: note, Project: project, TargetKind: autoCorrection, TargetID: "KN-" + idStr(id), Before: text, After: text + "-NEU", EnabledBy: 1}); err != nil {
			t.Fatal(err)
		}
	}
	_, page := fetchPage(t, e.Lead, e.Base+"/ui/alpha/gardener")
	mustContain(t, "the lead's tab", page, "OFFENE-FASSUNG-NEU", lastSegment(shellHiddenProject)+" · KN-")
	mustNotContain(t, "the lead's tab", page, "INTERNE-FASSUNG")
	_, page = fetchPage(t, e.Owner, e.Base+"/ui/alpha/gardener")
	mustContain(t, "the owner's tab", page, "INTERNE-FASSUNG-NEU")
}

// A description by an account that may not write is not given to the gardener, which
// then calls the path undescribed. No rule replaces it; a person may.
func TestARuleLeavesADescriptionTheGardenerWasNotGivenToAPerson(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	st.SetAccessMode(store.AccessMode{Enforce: true})
	g := ghostPath()
	g.State, g.Old = garden.GhostUndescribed, ""
	if _, err := st.PutGhostFile(store.GhostFile{Project: shellProject, Path: g.Path, Kind: "file", Description: ghostOld, Person: "somebody gone"}); err != nil {
		t.Fatal(err)
	}
	note := describeNote(t, e, shellProject, g, ghostNew, nil)
	a := New(st).(*appHandler).app
	if applied, closed, failed := a.applyGardenRules(switchGardener(t, st, store.GardenRuleAll), false); applied != 0 || closed != 0 || failed != 1 {
		t.Fatalf("applied %d, closed %d, failed %d", applied, closed, failed)
	}
	if got, _ := st.GhostFileByPath(shellProject, g.Path); got.Description != ghostOld || st.ApplyFailure(note) != store.ApplyNeedsPerson {
		t.Fatalf("description %q, reason %q", got.Description, st.ApplyFailure(note))
	}
	if _, err := a.planDescribe(st.Access(store.Principal{ID: "person:1", TokenKind: store.WebSessionKind}), mustKnowledge(t, st, note)); err != nil {
		t.Fatalf("a person cannot adopt it: %v", err)
	}
}
