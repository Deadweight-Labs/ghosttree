package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	"github.com/Deadweight-Labs/ghosttree/internal/pain"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

const autoQuote = "Anmeldung per Link mit Ablaufzeit"

const autoDescription = "Prüft die Anmeldung per Link und lehnt einen abgelaufenen Link mit 410 ab."

// autoWorld is a project with something each kind of result can be about.
type autoWorld struct {
	t    *testing.T
	st   *store.Store
	org  int64
	pa   *store.ProjectAccess
	req  int64
	pain int64
	idea int64
}

func newAutoWorld(t *testing.T) *autoWorld {
	t.Helper()
	st := engineStore(t)
	p, _ := st.ProjectByRemote(project)
	w := &autoWorld{t: t, st: st, org: p.OrgID, pa: st.Access(store.Principal{ID: "person:1", Label: "robin"})}
	for i, title := range []string{"Anmeldung bauen", "Abmeldung bauen"} {
		d, err := st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: title, Scope: scope.Axes{Project: project}, Person: "robin"},
			Criteria: []string{"Ein Link läuft ab"}, AuthorID: 1})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			w.req = d.Request.ID
		}
	}
	pd, err := w.pa.CreatePain(store.CreatePainInput{Project: project, Title: "Links laufen nie ab", Body: "Alte Links gelten weiter.", Actor: pain.Actor{AccountID: 1, Person: "robin"}, AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	w.pain = pd.Pain.ID
	i, err := w.pa.CreateIdea(store.CreateIdeaInput{Project: project, Title: "Anmeldung ohne Passwort", Body: "Nur ein Link.", Actor: idea.Actor{AccountID: 1, Person: "robin"}})
	if err != nil {
		t.Fatal(err)
	}
	w.idea = i.ID
	return w
}

func (w *autoWorld) policy(kinds ...string) {
	w.t.Helper()
	if err := w.st.SetWorkflowPolicy("person:1", w.org, store.WorkflowPolicy{AutoKinds: kinds}); err != nil {
		w.t.Fatal(err)
	}
}

// run lets a workflow that declares every kind of the results propose them.
func (w *autoWorld) run(results ...Result) []store.WorkflowResult {
	w.t.Helper()
	def := "---\non: pr.merged\ninputs: [pr.title]\nuses: ghosttree/echo\nresults:\n"
	var declared []string
	for _, r := range results {
		if !slices.Contains(declared, r.Kind) {
			declared = append(declared, r.Kind)
			def += "  " + r.Kind + ": 3\n"
		}
	}
	e := proposeEngine(w.t, w.st, func(in Input) {
		for _, r := range results {
			in.Propose(r)
		}
	})
	saveDefAs(w.t, w.st, "melden", def+"---\n", 0)
	mergedTitled(w.t, w.st, "9", "feat: "+autoQuote)
	if _, err := e.Tick(context.Background()); err != nil {
		w.t.Fatal(err)
	}
	run := lastRun(w.t, w.st)
	if run.State != store.RunDone {
		w.t.Fatalf("run: %+v", run)
	}
	out, err := w.st.WorkflowResultsOf(run.ID)
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *autoWorld) criterion() requestdomain.Criterion {
	w.t.Helper()
	d, err := w.st.RequestByID(w.req)
	if err != nil {
		w.t.Fatal(err)
	}
	return d.Criteria[0]
}

func (w *autoWorld) painNow() pain.Pain {
	w.t.Helper()
	p, err := w.st.PainByID(w.pain)
	if err != nil {
		w.t.Fatal(err)
	}
	return p
}

func (w *autoWorld) requirements() []string {
	w.t.Helper()
	c, _, err := w.pa.IdeaConcept(w.idea, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	return c.Concept.Requirements
}

func (w *autoWorld) comments() int {
	w.t.Helper()
	list, err := w.pa.Comments(store.CommentOnIdea, w.idea)
	if err != nil {
		w.t.Fatal(err)
	}
	n := 0
	for _, c := range list {
		if !c.Deleted {
			n++
		}
	}
	return n
}

func (w *autoWorld) described() bool {
	g, err := w.st.GhostFileByPath(project, "internal/login/link.go")
	return err == nil && g.Description == autoDescription
}

func (w *autoWorld) hints() int {
	h, err := w.st.InboxHintsOf(1, 50)
	if err != nil {
		w.t.Fatal(err)
	}
	return len(h)
}

// autoCases has, per kind, a result, whether its effect stands, and whether
// nothing of it is left. The verdicts on entries of a branch have a test of
// their own (TestAVerdictOnAnEntryAppliesOnlyWhereTheOwnerSwitchedItOn).
func autoCases(w *autoWorld) map[string]struct {
	r       Result
	applied func() bool
	gone    func() bool
} {
	ev := []string{autoQuote}
	type c = struct {
		r       Result
		applied func() bool
		gone    func() bool
	}
	reqState := func(id int64) string {
		d, err := w.st.RequestByID(id)
		if err != nil {
			return ""
		}
		return d.Request.State
	}
	relations := func() int { d, _ := w.st.RequestByID(w.req); return len(d.Relations) }
	knowledge := func(status string) func() bool {
		return func() bool {
			k, err := w.st.KnowledgeByID(1)
			return err == nil && k.Status == status && k.Confidence == "quarantined"
		}
	}
	return map[string]c{
		ResultKnowledge: {Result{Kind: ResultKnowledge, Title: "Links laufen ab", Body: "Nach zehn Minuten.", Evidence: ev}, knowledge("active"), knowledge("deprecated")},
		ResultIssue: {Result{Kind: ResultIssue, Title: "Ablaufzeit einstellbar", Evidence: ev},
			func() bool { return reqState(3) == "open" }, func() bool { return reqState(3) == "dropped" }},
		ResultIdea: {Result{Kind: ResultIdea, Title: "Links per QR-Code", Body: "Ein Bild statt Text.", Evidence: ev},
			func() bool { i, err := w.st.IdeaByID(2); return err == nil && i.State != "dismissed" },
			func() bool { i, err := w.st.IdeaByID(2); return err == nil && i.State == "dismissed" }},
		ResultPain: {Result{Kind: ResultPain, Title: "Mails kommen spät", Body: "Der Link ist dann alt.", Evidence: ev},
			func() bool { p, err := w.st.PainByID(2); return err == nil && p.State == pain.Active },
			func() bool { p, err := w.st.PainByID(2); return err == nil && p.State == pain.Obsolete }},
		ResultCriterion: {Result{Kind: ResultCriterion, Title: "Link gilt zehn Minuten", RequestID: w.req, Evidence: ev},
			func() bool {
				d, _ := w.st.RequestByID(w.req)
				return len(d.Criteria) == 2 && d.Criteria[1].State == "open"
			},
			func() bool { d, _ := w.st.RequestByID(w.req); return d.Criteria[1].State == "waived" }},
		ResultRelation: {Result{Kind: ResultRelation, RequestID: w.req, OtherID: w.req + 1, Relation: "related", Evidence: ev},
			func() bool { return relations() == 1 }, func() bool { return relations() == 0 }},
		ResultCriterionMet: {Result{Kind: ResultCriterionMet, Title: "Ein Link läuft ab", RequestID: w.req, Criterion: 1, Proof: "commit:abcdef123456", Evidence: ev},
			func() bool { return w.criterion().State == "met" }, func() bool { return w.criterion().State == "open" }},
		ResultPainClose: {Result{Kind: ResultPainClose, Title: "Links laufen ab", PainID: w.pain, Body: "Alte Links von vorher gelten noch.", Proof: "commit:abcdef123456", Evidence: ev},
			func() bool { return w.painNow().State == pain.Mitigated }, func() bool { return w.painNow().State == pain.Active }},
		ResultRequirement: {Result{Kind: ResultRequirement, Title: "Ein Link gilt genau einmal", IdeaID: w.idea, Evidence: ev},
			func() bool { return slices.Equal(w.requirements(), []string{"Ein Link gilt genau einmal"}) }, func() bool { return len(w.requirements()) == 0 }},
		ResultComment: {Result{Kind: ResultComment, Body: "Das gibt es schon bei der Einladung.", IdeaID: w.idea, Evidence: ev},
			func() bool { return w.comments() == 1 }, func() bool { return w.comments() == 0 }},
		ResultDescription: {Result{Kind: ResultDescription, Title: "Beschreibung", Path: "internal/login/link.go", Body: autoDescription, Evidence: ev},
			w.described, func() bool { return !w.described() }},
		ResultHint: {Result{Kind: ResultHint, Title: "Ein Link ist abgelaufen"},
			func() bool { return w.hints() == 1 }, func() bool { return w.hints() == 0 }},
	}
}

// AC-910.1: a result of a switched-on kind applies at the run, is marked
// automatic, and the undo takes exactly its effect back, once.
func TestEveryKindAppliesAtTheRunAndCanBeUndone(t *testing.T) {
	elsewhere := map[string]string{
		ResultFollowUp:         "never applied since REQ-926: TestTheSweepClosesAFollowUpAnEarlierVersionProposed",
		ResultKnowledgeRetire:  "TestAVerdictOnAnEntryAppliesOnlyWhereTheOwnerSwitchedItOn",
		ResultKnowledgePromote: "TestAVerdictOnAnEntryAppliesOnlyWhereTheOwnerSwitchedItOn",
		ResultChronicle:        "TestAChronicleEntryAppliesWithoutAcceptance",
		ResultReview:           "stored as a review, never handed to the gate as a result",
	}
	names := autoCases(newAutoWorld(t))
	for _, kind := range ResultKinds {
		if _, ok := names[kind]; !ok {
			if elsewhere[kind] == "" {
				t.Errorf("no test applies the kind %s", kind)
			}
			continue
		}
		t.Run(kind, func(t *testing.T) {
			w := newAutoWorld(t)
			w.policy(kind)
			c := autoCases(w)[kind]
			if c.applied() {
				t.Fatal("the effect stands before the run")
			}
			res := w.run(c.r)
			if len(res) != 1 || res[0].State != store.ResultAuto || res[0].NoteID != 0 || res[0].DecidedBy != 0 {
				t.Fatalf("results: %+v", res)
			}
			if !c.applied() {
				t.Fatalf("not applied: %+v", res[0])
			}
			if err := UndoAuto(w.st, res[0].ID, 1, "robin"); err != nil {
				t.Fatal(err)
			}
			if !c.gone() {
				t.Fatal("the effect still stands after the undo")
			}
			if got, _ := w.st.WorkflowResultByID(res[0].ID); got.State != store.ResultUndone {
				t.Fatalf("record after the undo: %+v", got)
			}
			if err := UndoAuto(w.st, res[0].ID, 1, "robin"); err == nil {
				t.Fatal("undone twice")
			}
		})
	}
}

// What somebody changed after the run is not taken back by an undo.
func TestAnUndoLeavesWhatChangedSince(t *testing.T) {
	w := newAutoWorld(t)
	w.policy(ResultPainClose, ResultCriterionMet, ResultDescription)
	c := autoCases(w)
	res := w.run(c[ResultPainClose].r, c[ResultCriterionMet].r, c[ResultDescription].r)
	if _, err := w.pa.SetPainState(w.pain, pain.Resolved, "", pain.Evidence{Kind: "commit", Ref: "fedcba654321"}, "", pain.Actor{AccountID: 1, Person: "robin"}); err != nil {
		t.Fatal(err)
	}
	crit := w.criterion()
	if err := w.st.ReopenCriterion(crit.ID, "der Beleg reicht nicht", "robin", nil); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetCriterionState(crit.ID, "met", requestdomain.Evidence{Kind: "test", Ref: "a_test.go:TestLink", Person: "robin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.PutGhostFile(store.GhostFile{Project: project, Path: "internal/login/link.go", Kind: "file", Description: "Von Hand geschrieben.", Person: "robin"}); err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.State != store.ResultAuto {
			t.Fatalf("%s: %+v", r.Kind, r)
		}
		if err := UndoAuto(w.st, r.ID, 1, "robin"); err == nil {
			t.Errorf("%s: undone although it changed since", r.Kind)
		}
	}
	if w.painNow().State != pain.Resolved || w.criterion().State != "met" {
		t.Errorf("pain %s, criterion %s", w.painNow().State, w.criterion().State)
	}
	if g, _ := w.st.GhostFileByPath(project, "internal/login/link.go"); g.Description != "Von Hand geschrieben." {
		t.Errorf("description: %q", g.Description)
	}
}

// A pain that was mitigated before the run goes back to that rest and proof.
func TestUndoOfAPainCloseRestoresTheEarlierMitigation(t *testing.T) {
	w := newAutoWorld(t)
	if _, err := w.pa.SetPainState(w.pain, pain.Mitigated, "Alles vor Januar", pain.Evidence{Kind: "commit", Ref: "1111111aaaaa"}, "", pain.Actor{AccountID: 1, Person: "robin"}); err != nil {
		t.Fatal(err)
	}
	w.policy(ResultPainClose)
	res := w.run(autoCases(w)[ResultPainClose].r)
	if got := w.painNow(); got.Remaining != "Alte Links von vorher gelten noch." {
		t.Fatalf("pain after the run: %+v", got)
	}
	if err := UndoAuto(w.st, res[0].ID, 1, "robin"); err != nil {
		t.Fatal(err)
	}
	if got := w.painNow(); got.State != pain.Mitigated || got.Remaining != "Alles vor Januar" {
		t.Fatalf("pain after the undo: %+v", got)
	}
}

// A description never replaces one that stands.
func TestAnAutomaticDescriptionReplacesNothing(t *testing.T) {
	w := newAutoWorld(t)
	if _, err := w.st.PutGhostFile(store.GhostFile{Project: project, Path: "internal/login/link.go", Kind: "file", Description: "Von Hand geschrieben.", Person: "robin"}); err != nil {
		t.Fatal(err)
	}
	w.policy(ResultDescription)
	res := w.run(autoCases(w)[ResultDescription].r)
	if len(res) != 1 || res[0].State != store.ResultRejected || res[0].Reason != store.ResultBadTarget {
		t.Fatalf("results: %+v", res)
	}
}

// AC-910.3: proposals that were open before their kind was switched on are
// applied once by ApplyOpenProposals, as automatic results; a kind that is off
// waits on, one from a private session is not touched, and one whose target is
// settled stays open with its reason.
func TestApplyOpenProposalsTakesTheBacklog(t *testing.T) {
	w := newAutoWorld(t)
	c := autoCases(w)
	res := w.run(c[ResultCriterionMet].r, c[ResultRequirement].r, c[ResultPainClose].r, c[ResultIssue].r, c[ResultKnowledge].r, c[ResultComment].r)
	for _, r := range res {
		if r.State != store.ResultProposed {
			t.Fatalf("%s: %+v", r.Kind, r)
		}
	}
	byKind := func(kind string) store.WorkflowResult {
		for _, r := range res {
			if r.Kind == kind {
				got, err := w.st.WorkflowResultByID(r.ID)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
		}
		t.Fatalf("no %s", kind)
		return store.WorkflowResult{}
	}
	// Nothing is switched on: nothing happens.
	if rep, err := ApplyOpenProposals(w.st, project, 1); err != nil || rep != (SweepReport{}) {
		t.Fatalf("without a switch: %+v %v", rep, err)
	}
	// The criterion was met by a person meanwhile; the comment is somebody's own.
	if err := w.st.SetCriterionState(w.criterion().ID, "met", requestdomain.Evidence{Kind: "test", Ref: "a_test.go:TestLink", Person: "robin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.DB().Exec(`UPDATE workflow_run_results SET owner=7 WHERE id=?`, byKind(ResultComment).ID); err != nil {
		t.Fatal(err)
	}
	w.policy(ResultCriterionMet, ResultRequirement, ResultPainClose, ResultKnowledge, ResultComment)
	rep, err := ApplyOpenProposals(w.st, project, 1)
	if err != nil || rep != (SweepReport{Applied: 3, Failed: 1}) {
		t.Fatalf("sweep: %+v %v", rep, err)
	}
	for _, kind := range []string{ResultRequirement, ResultPainClose, ResultKnowledge} {
		got := byKind(kind)
		note, _ := w.st.KnowledgeByID(got.NoteID)
		if got.State != store.ResultAuto || got.DecidedBy != 0 || note.Confidence == "verified" || note.ConfirmedBy != "" {
			t.Errorf("%s: %+v, note %s/%s", kind, got, note.Confidence, note.Status)
		}
		if waits := note.Status == "active" && note.Confidence == "staged"; waits {
			t.Errorf("%s: its note still waits", kind)
		}
	}
	if len(w.requirements()) != 1 || w.painNow().State != pain.Mitigated {
		t.Errorf("effects: %v, pain %s", w.requirements(), w.painNow().State)
	}
	if got := byKind(ResultCriterionMet); got.State != store.ResultProposed || w.st.ApplyFailure(got.NoteID) != store.ApplyChanged {
		t.Errorf("settled target: %+v, reason %q", got, w.st.ApplyFailure(got.NoteID))
	}
	if got := byKind(ResultIssue); got.State != store.ResultProposed || w.st.ApplyFailure(got.NoteID) != "" {
		t.Errorf("a kind that is off: %+v", got)
	}
	if got := byKind(ResultComment); got.State != store.ResultProposed || w.comments() != 0 {
		t.Errorf("a proposal from a private session: %+v", got)
	}
	// Again: only the one that fails is tried.
	if rep, err := ApplyOpenProposals(w.st, project, 1); err != nil || rep != (SweepReport{Failed: 1}) {
		t.Fatalf("second sweep: %+v %v", rep, err)
	}
	for _, kind := range []string{ResultRequirement, ResultPainClose, ResultKnowledge} {
		if err := UndoAuto(w.st, byKind(kind).ID, 1, "robin"); err != nil {
			t.Errorf("undo %s: %v", kind, err)
		}
	}
	if len(w.requirements()) != 0 || w.painNow().State != pain.Active {
		t.Errorf("after the undo: %v, pain %s", w.requirements(), w.painNow().State)
	}
}

// A run that read a private session tells only its owner, and nobody when the
// owner cannot be told.
func TestAHintFromAPrivateSessionReachesItsOwnerAlone(t *testing.T) {
	st := engineStore(t)
	leadAnna(t, st)
	r := Result{Kind: ResultHint, Title: "Privat gelesen"}
	g := Gate{Store: st, Run: store.WorkflowRun{ID: 5, Project: project, Workflow: "melden"}, Owners: map[string]int64{"s": 2}, Def: &Def{Results: []ResultLimit{{Kind: ResultHint, Max: 1}}}}
	if err := g.writeHint(r, 1); err != nil {
		t.Fatal(err)
	}
	mine, _ := st.InboxHintsOf(2, 10)
	others, _ := st.InboxHintsOf(1, 10)
	if len(mine) != 1 || len(others) != 0 {
		t.Fatalf("owner %d, others %d", len(mine), len(others))
	}
	g.Owners = map[string]int64{"a": 2, "b": 1}
	if got := g.hintVerdict(r, map[string]int{}, 1, "robin"); got != store.ResultInvalid {
		t.Fatalf("two private owners: %q", got)
	}
}

// The note of a proposal names what it is about.
func TestTheNoteOfADescriptionNamesThePath(t *testing.T) {
	k := writer{run: store.WorkflowRun{ID: 3, Workflow: "melden"}, person: "robin"}.note(Result{Kind: ResultDescription, Path: "a/b.go", Body: autoDescription, Evidence: []string{autoQuote}})
	if k.Title != ResultTitlePrefix+"Beschreibung? a/b.go" || !strings.Contains(k.Body, autoDescription) || !strings.Contains(k.Body, fmt.Sprintf("Lauf %d", 3)) {
		t.Fatalf("note: %+v", k)
	}
}

// A comment somebody edited after the run is theirs: the undo refuses.
func TestAnUndoLeavesAnEditedComment(t *testing.T) {
	w := newAutoWorld(t)
	w.policy(ResultComment)
	res := w.run(autoCases(w)[ResultComment].r)
	list, err := w.pa.Comments(store.CommentOnIdea, w.idea)
	if err != nil || len(list) != 1 {
		t.Fatalf("comments: %+v %v", list, err)
	}
	if _, err := w.pa.EditComment(list[0].ID, "Das gibt es schon, aber nur für Gäste.", store.CommentActor{Person: "robin"}); err != nil {
		t.Fatal(err)
	}
	if err := UndoAuto(w.st, res[0].ID, 1, "robin"); !errors.Is(err, store.ErrApplyUndo) {
		t.Fatalf("undo: %v", err)
	}
	if got, _ := w.st.WorkflowResultByID(res[0].ID); got.State != store.ResultAuto || w.comments() != 1 {
		t.Fatalf("after the refusal: %+v, %d comments", got, w.comments())
	}
}

// Taking a requirement back changes the concept, with the right of the person who
// does it and in their name, not with that of the run's account.
func TestTheUndoOfARequirementNeedsTheRightOnTheConcept(t *testing.T) {
	w := newAutoWorld(t)
	w.policy(ResultRequirement)
	res := w.run(autoCases(w)[ResultRequirement].r)
	if _, err := w.st.AddPerson("fremd"); err != nil {
		t.Fatal(err)
	}
	if err := UndoAuto(w.st, res[0].ID, 2, "fremd"); err == nil {
		t.Fatal("undone by somebody without a right on the idea")
	}
	if got, _ := w.st.WorkflowResultByID(res[0].ID); got.State != store.ResultAuto || len(w.requirements()) != 1 {
		t.Fatalf("after the refusal: %+v, %v", got, w.requirements())
	}
	if err := UndoAuto(w.st, res[0].ID, 1, "robin"); err != nil || len(w.requirements()) != 0 {
		t.Fatalf("undo by the owner: %v, %v", err, w.requirements())
	}
}

// A person's click and the automatic application at the same moment write the
// effect once.
func TestAProposalAcceptedTwiceAtOnceIsAppliedOnce(t *testing.T) {
	w := newAutoWorld(t)
	note := w.run(autoCases(w)[ResultComment].r)[0].NoteID
	const n = 8
	errs := make(chan error, n)
	start := make(chan struct{})
	for i := range n {
		state := store.ResultAccepted
		if i%2 == 0 {
			state = store.ResultAuto
		}
		go func() {
			<-start
			_, err := acceptProposal(w.st, note, 1, state)
			errs <- err
		}()
	}
	close(start)
	won := 0
	for range n {
		if <-errs == nil {
			won++
		}
	}
	if won != 1 || w.comments() != 1 {
		t.Fatalf("%d accepted it, %d comments", won, w.comments())
	}
}

// A proposal whose effect fails waits again.
func TestAProposalThatCannotBeAppliedWaitsAgain(t *testing.T) {
	w := newAutoWorld(t)
	res := w.run(autoCases(w)[ResultIssue].r)[0]
	if _, err := w.st.DB().Exec(`CREATE TRIGGER kaputt BEFORE INSERT ON requests BEGIN SELECT RAISE(ABORT,'kaputt'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := AcceptProposal(w.st, res.NoteID, 1); err == nil {
		t.Fatal("accepted without an effect")
	}
	if got, _ := w.st.WorkflowResultByID(res.ID); got.State != store.ResultProposed || got.DecidedBy != 0 {
		t.Fatalf("after the failure: %+v", got)
	}
	if _, err := w.st.DB().Exec(`DROP TRIGGER kaputt`); err != nil {
		t.Fatal(err)
	}
	ref, err := AcceptProposal(w.st, res.NoteID, 1)
	if got, _ := w.st.WorkflowResultByID(res.ID); err != nil || got.State != store.ResultAccepted || got.Ref != ref || got.DecidedBy != 1 {
		t.Fatalf("second try: %+v %v", got, err)
	}
}
