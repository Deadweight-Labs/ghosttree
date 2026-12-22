package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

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

// AC-910.2: with the rule "all" every open proposal of the gardener is applied,
// whatever its kind and however old, logged under the rule, never verified, and
// each is taken back on the gardener's tab with its effect.
func TestTheRuleAllAppliesEveryKindOfProposalAndEachCanBeUndone(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	entry := func(typ, title string) int64 { return gardenEntry(t, st, shellProject, typ, title, "trusted") }

	stale, corrected := entry("note", "alt"), entry("note", "falsch")
	older, newest := entry("note", "eins"), entry("note", "zwei")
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
	plain(gardenVerdictNote(t, st, corrected, garden.Correction))
	plain(gardenContradictionNote(t, st, left, right))
	plain(gardenCoverNote(t, st, shellProject, sketched, garden.Cover{Kind: garden.CoverSketch, File: "a/c_test.go", Test: "TestFehlt", Steps: "eins\nzwei"}))

	// All of them are older than the switch.
	g := switchGardener(t, st, store.GardenRuleAll)
	a := New(st).(*appHandler).app
	if applied, failed := a.applyGardenRules(g, false); applied != len(checks) || failed != 0 {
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
	}
	if k := mustKnowledge(t, st, newest); k.Status != "active" || k.Confidence == "verified" {
		t.Errorf("the entry that stays: %+v", k)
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
// word, what is settled and what is held back stays open with its reason. An
// entry a person verified is not marked stale.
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
	if applied, failed := a.applyGardenRules(g, false); applied != 1 || failed != 4 {
		t.Fatalf("applied %d, failed %d", applied, failed)
	}
	for note, want := range map[int64]string{edited: store.ApplyUnvouched, forged: store.ApplyUnvouched, gone: store.ApplyOutdated, private: store.ApplyPrivate, calledStale: ""} {
		k := mustKnowledge(t, st, note)
		if got := st.ApplyFailure(note); got != want || (want != "") != (k.Confidence == "staged") {
			t.Errorf("%s: reason %q, want %q; %s", k.Title, got, want, k.Confidence)
		}
	}
	if k := mustKnowledge(t, st, verified); k.Status != "active" || k.Confidence != "verified" {
		t.Errorf("a verified entry was touched: %+v", k)
	}
	if k := mustKnowledge(t, st, held); k.Status != "active" {
		t.Errorf("a held entry was touched: %+v", k)
	}
	_, tab := fetchPage(t, e.Lead, e.Base+"/ui/alpha/gardener")
	mustContain(t, "tab", tab, "Not applied automatically: the target is settled or gone")
}

// An undo is refused once somebody changed what the rule left.
func TestAnUndoOfTheRuleAllLeavesWhatChangedSince(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	stale := gardenEntry(t, st, shellProject, "note", "alt", "trusted")
	older, newest := gardenEntry(t, st, shellProject, "note", "eins", "trusted"), gardenEntry(t, st, shellProject, "note", "zwei", "trusted")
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
		st.UpdateKnowledgeFromWeb(notes[4], map[string]string{"confidence": "verified", "confirmed_by": "alice"}, "alice"),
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
	if k := mustKnowledge(t, st, notes[4]); k.Status != "active" || k.Confidence != "verified" {
		t.Errorf("a note a person confirmed: %+v", k)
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
	mustContain(t, "settings", page, "2 applied, 0 could not be applied")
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
