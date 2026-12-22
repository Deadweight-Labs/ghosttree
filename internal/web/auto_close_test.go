package web

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/garden"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// outdatedNote is a duplicate note one of whose entries is gone.
func outdatedNote(t *testing.T, st *store.Store, title string) int64 {
	t.Helper()
	one, two := gardenEntry(t, st, shellProject, "note", title+" eins", "trusted"), gardenEntry(t, st, shellProject, "note", title+" zwei", "trusted")
	note := gardenDuplicateNote(t, st, shellProject, one, two)
	if err := st.RetireKnowledge(one, "gibt es nicht mehr", "alice"); err != nil {
		t.Fatal(err)
	}
	return note
}

// AC-918.1 for the gardener: a note whose target is gone is archived by the rule,
// shows on the tab and on the run page why, and opens again from either. What a
// person reopened the rules leave open.
func TestTheRuleClosesAnOutdatedNoteWhichCanBeReopened(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	g := switchGardener(t, st, store.GardenRuleAll)
	account := "person:" + idStr(st.GardenerAccountID())
	gr, err := st.StartGardenRun(account, g.OrgID, shellProject)
	if err != nil {
		t.Fatal(err)
	}
	early, late := outdatedNote(t, st, "früh"), outdatedNote(t, st, "spät")
	if _, err := st.DB().Exec(`UPDATE knowledge SET created_at='2999-01-01T00:00:00Z' WHERE id IN (?,?)`, early, late); err != nil {
		t.Fatal(err)
	}
	a := New(st).(*appHandler).app
	// One is closed before its run is recorded, the other after.
	if _, err := st.DB().Exec(`UPDATE knowledge SET confidence='quarantined' WHERE id=?`, late); err != nil {
		t.Fatal(err)
	}
	if applied, closed, failed := a.applyGardenRules(g, false); applied != 0 || closed != 1 || failed != 0 {
		t.Fatalf("applied %d, closed %d, failed %d", applied, closed, failed)
	}
	if _, err := st.DB().Exec(`UPDATE knowledge SET confidence='staged' WHERE id=?`, late); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishGardenRun(account, gr, "done", 0.1, ""); err != nil {
		t.Fatal(err)
	}
	if _, closed, _ := a.applyGardenRules(g, true); closed != 1 {
		t.Fatalf("the backlog closed %d", closed)
	}
	runs, err := st.WorkflowRunsIn(shellProject, store.WorkflowRunFilter{Workflow: store.GardenBlock})
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %+v %v", runs, err)
	}
	resultOf := func(note int64) store.WorkflowResult {
		t.Helper()
		results, _ := st.WorkflowResultsOf(runs[0].ID)
		for _, r := range results {
			if r.NoteID == note {
				return r
			}
		}
		t.Fatalf("no result for %d in %+v", note, results)
		return store.WorkflowResult{}
	}
	for _, note := range []int64{early, late} {
		if k, r := mustKnowledge(t, st, note), resultOf(note); k.Status != "deprecated" || !r.ClosedAsOutdated() || r.DecidedBy != 1 || st.ApplyFailure(note) != store.ApplyOutdated {
			t.Errorf("%s: %s, %+v, reason %q", k.Title, k.Status, r, st.ApplyFailure(note))
		}
		if l := autoLogOf(t, st)[note]; l.TargetKind != store.GardenAutoClosed || l.After != store.ApplyOutdated || l.EnabledBy != 1 {
			t.Errorf("log: %+v", l)
		}
	}
	if open, _ := st.OpenGardenerNotes(shellProject); len(open) != 0 {
		t.Errorf("still open: %d", len(open))
	}

	tab, runPage := e.Base+"/ui/alpha/gardener", e.Base+"/ui/x/shell/workflows/runs/"+idStr(runs[0].ID)
	for _, page := range []string{tab, runPage} {
		_, body := fetchPage(t, e.Lead, page)
		mustContain(t, page, body, "Closed automatically", "the target is settled or gone")
	}
	reopen := func(path, id, from string) {
		t.Helper()
		resp := sameOriginPostForm(t, e.Lead, e.Base+path, url.Values{"id": {id}, "csrf_token": {renderedCSRFToken(t, e.Lead, from)}})
		resp.Body.Close()
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s: %d", path, resp.StatusCode)
		}
	}
	reopen("/ui/gardener/undo", idStr(autoLogOf(t, st)[early].ID), tab)
	reopen("/ui/workflows/undo", idStr(resultOf(late).ID), runPage)
	if applied, closed, failed := a.applyGardenRules(g, true); applied+closed+failed != 0 {
		t.Fatalf("a rule took a reopened note: %d %d %d", applied, closed, failed)
	}
	for _, note := range []int64{early, late} {
		if k, r := mustKnowledge(t, st, note), resultOf(note); k.Status != "active" || k.Confidence != "staged" || r.State != store.ResultProposed || r.Reason != "" {
			t.Errorf("%s reopened: %s/%s, %+v", k.Title, k.Status, k.Confidence, r)
		}
		if autoLogOf(t, st)[note].UndoneAt == "" {
			t.Errorf("the log does not show the reopening of %d", note)
		}
	}
}

// What only waits is not closed: a duplicate whose newest entry nobody approved
// yet, and a proof whose commit is not synchronized.
func TestTheRuleKeepsWhatMayStillApply(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	older, newest := gardenEntry(t, st, shellProject, "note", "eins", "trusted"), gardenEntry(t, st, shellProject, "note", "zwei", "staged")
	duplicate := gardenDuplicateNote(t, st, shellProject, older, newest)
	j := newJobRequest(t, e, shellProject)
	if err := st.SetCriterionState(j.crit[0], "met", requestdomain.Evidence{Kind: "commit", Ref: "deadbeef0001 (#1)", Person: "alice"}); err != nil {
		t.Fatal(err)
	}
	proof := criterionNote(t, e, shellProject, j.proof(), nil)
	a := New(st).(*appHandler).app
	if applied, closed, failed := a.applyGardenRules(switchGardener(t, st, store.GardenRuleAll), false); applied != 0 || closed != 0 || failed != 2 {
		t.Fatalf("applied %d, closed %d, failed %d", applied, closed, failed)
	}
	for note, want := range map[int64]string{duplicate: store.ApplyNeedsPerson, proof: store.ApplyUnsynced} {
		if k := mustKnowledge(t, st, note); k.Status != "active" || st.ApplyFailure(note) != want {
			t.Errorf("%s: %s, reason %q, want %q", k.Title, k.Status, st.ApplyFailure(note), want)
		}
	}
}

// AC-918.1 for workflows: "Apply now" closes the outdated proposal, the inbox
// drops it, the run page says why, and restoring the note on the review page
// makes the proposal wait again, not only its note.
func TestApplyNowClosesAnOutdatedProposalAndRestoringItsNoteReopensIt(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	org, _ := st.OrgByRef("alpha")
	i, err := st.Access(store.Principal{ID: "person:1", Label: "alice"}).CreateIdea(store.CreateIdeaInput{Project: shellProject, Title: "Anmeldung ohne Passwort", Body: "Nur ein Link."})
	if err != nil {
		t.Fatal(err)
	}
	run, results := runProposing(t, e, "feat: Anmeldung per Link", workflow.Result{Kind: workflow.ResultRequirement, Title: "Ein Link läuft nach einer Stunde ab", IdeaID: i.ID, Evidence: []string{"Anmeldung per Link"}})
	res := results[0]
	if res.State != store.ResultProposed {
		t.Fatalf("result: %+v", res)
	}
	if _, err := st.DB().Exec(`UPDATE ideas SET phase='done' WHERE id=?`, i.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.SetWorkflowPolicy("person:1", org.ID, store.WorkflowPolicy{AutoKinds: []string{"requirement"}}); err != nil {
		t.Fatal(err)
	}
	const title = "Ein Link läuft nach einer Stunde ab"
	_, inbox := fetchPage(t, e.Owner, e.Base+"/ui/inbox")
	mustContain(t, "inbox before", inbox, title)
	r := postForm(t, e, e.Owner, "/ui/orgs/apply-open", url.Values{"org": {"alpha"}})
	_, page := fetchPage(t, e.Owner, e.Base+r.Header.Get("Location"))
	mustContain(t, "settings", page, "0 applied, 1 closed as outdated, 0 could not be applied")
	if got, _ := st.WorkflowResultByID(res.ID); !got.ClosedAsOutdated() || mustKnowledge(t, st, res.NoteID).Status != "deprecated" {
		t.Fatalf("closed: %+v", got)
	}
	_, inbox = fetchPage(t, e.Owner, e.Base+"/ui/inbox")
	mustNotContain(t, "inbox after", inbox, title)
	_, page = fetchPage(t, e.Owner, e.Base+"/ui/x/shell/workflows/runs/"+idStr(run.ID))
	mustContain(t, "run page", page, "Closed automatically", "the target is settled or gone", `action="/ui/workflows/undo"`)

	if r := postForm(t, e, e.Owner, "/ui/review/"+idStr(res.NoteID)+"/restore", url.Values{"next": {"review"}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("restore: %d", r.StatusCode)
	}
	if got, _ := st.WorkflowResultByID(res.ID); got.State != store.ResultProposed || got.UndoneAt == "" || mustKnowledge(t, st, res.NoteID).Status != "active" {
		t.Fatalf("restored: %+v", got)
	}
	_, inbox = fetchPage(t, e.Owner, e.Base+"/ui/inbox")
	mustContain(t, "inbox restored", inbox, title)
}

// Restoring the note of the gardener goes the same way as the undo on its tab.
func TestRestoringAClosedNoteOfTheGardenerMarksTheLog(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	note := outdatedNote(t, st, "Dienst")
	a := New(st).(*appHandler).app
	if _, closed, _ := a.applyGardenRules(switchGardener(t, st, store.GardenRuleAll), false); closed != 1 {
		t.Fatalf("closed %d", closed)
	}
	if r := postForm(t, e, e.Owner, "/ui/review/"+idStr(note)+"/restore", url.Values{"next": {"review"}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("restore: %d", r.StatusCode)
	}
	if l := autoLogOf(t, st)[note]; l.UndoneAt == "" || l.UndoneBy != 1 || mustKnowledge(t, st, note).Status != "active" {
		t.Fatalf("log: %+v", l)
	}
}

// gardenAction is a note of the gardener with an action of its own, how its target
// is settled and opened again, and whether the action took effect.
type gardenAction struct {
	note         int64
	path         string
	settle, open func()
	done         func() bool
}

func gardenActions(t *testing.T, e shellEnv) map[string]gardenAction {
	t.Helper()
	st := e.St
	exec := func(stmt string, args ...any) func() {
		return func() {
			t.Helper()
			if _, err := st.DB().Exec(stmt, args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	older, newest := gardenEntry(t, st, shellProject, "note", "eins", "trusted"), gardenEntry(t, st, shellProject, "note", "zwei", "trusted")
	pitfall := gardenEntry(t, st, shellProject, "pitfall", "Falle", "trusted")
	j := newJobRequest(t, e, shellProject)
	g := ghostPath()
	seedGhost(t, st, shellProject, g.Path, ghostOld)
	described := func() string { f, _ := st.GhostFileByPath(shellProject, g.Path); return f.Description }
	return map[string]gardenAction{
		"merge": {gardenDuplicateNote(t, st, shellProject, older, newest), "merge",
			exec(`UPDATE knowledge SET status='deprecated' WHERE id=?`, older), exec(`UPDATE knowledge SET status='active' WHERE id=?`, older),
			func() bool { return mustKnowledge(t, st, older).Status == "superseded" }},
		"cover": {gardenCoverNote(t, st, shellProject, pitfall, garden.Cover{Kind: garden.CoverUntestable, Reason: "Nur am Gerät."}), "cover",
			exec(`UPDATE knowledge SET regression_state='uncovered' WHERE id=?`, pitfall), exec(`UPDATE knowledge SET regression_state='' WHERE id=?`, pitfall),
			func() bool { return mustKnowledge(t, st, pitfall).RegressionState == "not_applicable" }},
		"criterion": {criterionNote(t, e, shellProject, j.proof(), nil), "criterion",
			exec(`UPDATE requests SET state='dropped' WHERE id=?`, j.req), exec(`UPDATE requests SET state='open' WHERE id=?`, j.req),
			func() bool { return criterionOf(t, st, j, 0).State == "met" }},
		"describe": {describeNote(t, e, shellProject, g, ghostNew, nil), "describe",
			exec(`UPDATE ghost_files SET description='Von Hand geschrieben.' WHERE path=?`, g.Path), exec(`UPDATE ghost_files SET description=? WHERE path=?`, ghostOld, g.Path),
			func() bool { return described() == ghostNew }},
	}
}

// Closing and reopening archive a version of the note, but its text is still the
// gardener's: a person can accept it, whichever way it was reopened.
func TestAReopenedNoteCanStillBeAccepted(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	actions := gardenActions(t, e)
	for _, c := range actions {
		c.settle()
	}
	a := New(st).(*appHandler).app
	if applied, closed, failed := a.applyGardenRules(switchGardener(t, st, store.GardenRuleAll), false); applied != 0 || closed != len(actions) || failed != 0 {
		t.Fatalf("applied %d, closed %d, failed %d", applied, closed, failed)
	}
	for name, c := range actions {
		c.open()
		if name == "merge" {
			if r := postForm(t, e, e.Owner, "/ui/review/"+idStr(c.note)+"/restore", url.Values{"next": {"review"}}); r.StatusCode != http.StatusSeeOther {
				t.Fatalf("restore: %d", r.StatusCode)
			}
		} else if err := a.takeBackGardenAuto(autoLogOf(t, st)[c.note].ID, "person:1"); err != nil {
			t.Fatal(err)
		}
		if offered, _ := offers(t, e, c.note, c.path); !offered {
			t.Errorf("%s: the reopened note offers no action", name)
		}
		if code := postGardenAction(t, e, e.Lead, "/ui/review/"+idStr(c.note)+"/"+c.path); code != http.StatusSeeOther || !c.done() || mustKnowledge(t, st, c.note).Confidence != "verified" {
			t.Errorf("%s: %d, done %v", name, code, c.done())
		}
	}
}

// A person's action and a pass of the rules take turns: a pass between the effect
// and the confirmation would find the target settled and close the note.
func TestAPersonsActionWaitsForThePassOfTheRules(t *testing.T) {
	e, _ := gardenActEnv(t)
	a := e.Srv.Config.Handler.(*appHandler).app
	for name, c := range gardenActions(t, e) {
		token := renderedCSRFToken(t, e.Lead, e.Base+"/ui/review")
		a.autoApply.Lock()
		code := make(chan int, 1)
		go func() {
			resp := sameOriginPostForm(t, e.Lead, e.Base+"/ui/review/"+idStr(c.note)+"/"+c.path, url.Values{"csrf_token": {token}})
			resp.Body.Close()
			code <- resp.StatusCode
		}()
		early := false
		select {
		case <-code:
			early = true
		case <-time.After(100 * time.Millisecond):
		}
		if early || c.done() {
			a.autoApply.Unlock()
			t.Fatalf("%s: acted in the middle of a pass", name)
		}
		a.autoApply.Unlock()
		if got := <-code; got != http.StatusSeeOther || !c.done() || mustKnowledge(t, e.St, c.note).Confidence != "verified" {
			t.Errorf("%s: %d, done %v", name, got, c.done())
		}
	}
}

// A stale entry is still in force: only a note that calls it outdated has nothing
// left to do. A correction of it stays open for a person.
func TestACorrectionOfAStaleEntryStaysOpen(t *testing.T) {
	noStaleDelay(t)
	e, _ := gardenActEnv(t)
	st := e.St
	stale, later := gardenEntry(t, st, shellProject, "note", "veraltet", "trusted"), gardenEntry(t, st, shellProject, "note", "danach veraltet", "trusted")
	correction, outdated, changed := gardenVerdictNote(t, st, stale, garden.Correction), gardenVerdictNote(t, st, stale, garden.Stale), gardenVerdictNote(t, st, later, garden.Correction)
	for _, stmt := range []string{`UPDATE knowledge SET status='stale' WHERE id IN (` + idStr(stale) + `,` + idStr(later) + `)`,
		`UPDATE knowledge SET updated_at='2999-01-01T00:00:00Z' WHERE id=` + idStr(later)} {
		if _, err := st.DB().Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	a := New(st).(*appHandler).app
	if applied, closed, failed := a.applyGardenRules(switchGardener(t, st, store.GardenRuleAll), false); applied != 0 || closed != 1 || failed != 2 {
		t.Fatalf("applied %d, closed %d, failed %d", applied, closed, failed)
	}
	for note, want := range map[int64][2]string{correction: {"active", store.ApplyNeedsPerson}, changed: {"active", store.ApplyChanged}, outdated: {"deprecated", store.ApplyOutdated}} {
		if k := mustKnowledge(t, st, note); k.Status != want[0] || st.ApplyFailure(note) != want[1] {
			t.Errorf("%s: %s, reason %q, want %v", k.Title, k.Status, st.ApplyFailure(note), want)
		}
	}
}
