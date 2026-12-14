package store

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

const gcProject = "github.com/alpha/one"

// gcNotes files notes of the gardener in a run of its own and returns their numbers.
func gcNotes(t *testing.T, st *Store, o Org, refs ...string) []int64 {
	t.Helper()
	g := DefaultGardenSettings(o.ID)
	g.Enabled, g.Repos = true, []string{gcProject}
	if err := st.SetGardenSettings("person:1", g); err != nil {
		t.Fatal(err)
	}
	run, err := st.StartGardenRun("person:3", o.ID, gcProject)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for i, ref := range refs {
		id, err := st.InsertKnowledge(Knowledge{Type: "note", Title: fmt.Sprintf("[Gärtner] Veraltet? KN-%d: t", i+1), Body: "b", Scope: scope.Axes{Project: gcProject},
			Person: "gardener", Harness: GardenerHarness, SessionRef: ref, Confidence: "staged", AuthorID: 3})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := st.FinishGardenRun("person:3", run, "done", 0, ""); err != nil {
		t.Fatal(err)
	}
	return ids
}

func gcApply(note, entry int64) GardenerCheckApply {
	return GardenerCheckApply{Project: gcProject, NoteID: note, Kind: CheckKindStale, Check: "named_reference_gone", Quote: "Der Parser liegt in `x/y.go`", Model: "m", Commit: "abc", EntryID: entry}
}

func gcEntry(t *testing.T, st *Store, confidence string) int64 {
	t.Helper()
	id, err := st.InsertKnowledge(Knowledge{Type: "note", Title: "Eintrag", Body: "Der Parser liegt in `x/y.go`", Scope: scope.Axes{Project: gcProject}, Person: "robin", Confidence: confidence, Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Nothing from a private session: a proposal whose result is owned by an account
// is not listed for the check and the store refuses it when it is asked anyway.
func TestAPrivateSessionsProposalIsNeverTakenOverByTheCheck(t *testing.T) {
	st, o := gardenFixture(t)
	if err := st.SetWorkflowPolicy("person:1", o.ID, WorkflowPolicy{CheckGardener: []string{CheckKindStale}}); err != nil {
		t.Fatal(err)
	}
	ids := gcNotes(t, st, o, "gardener:check-knowledge:1")
	entry := gcEntry(t, st, "trusted")
	if props, err := st.OpenGardenerProposals(gcProject, 10); err != nil || len(props) != 1 {
		t.Fatalf("proposals = %d %v", len(props), err)
	}
	if _, err := st.db.Exec(`UPDATE workflow_run_results SET owner=7 WHERE note_id=?`, ids[0]); err != nil {
		t.Fatal(err)
	}
	if props, _ := st.OpenGardenerProposals(gcProject, 10); len(props) != 0 {
		t.Fatalf("a private proposal is listed: %d", len(props))
	}
	if _, err := st.ApplyGardenerCheck(gcApply(ids[0], entry)); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("err = %v", err)
	}
	if k, _ := st.KnowledgeByID(entry); k.Status != "active" {
		t.Fatalf("the entry became %s", k.Status)
	}
}

// The store checks the switch, the editor, the author and the day by itself, so a
// caller that skips the block cannot take over what the block would not.
func TestTheStoreRefusesWhatTheBlockWouldNotTakeOver(t *testing.T) {
	st, o := gardenFixture(t)
	ids := gcNotes(t, st, o, "gardener:check-knowledge:1", "gardener:check-knowledge:2", "gardener:check-knowledge:3")
	entry := gcEntry(t, st, "trusted")
	// The owner has not switched it on.
	if _, err := st.ApplyGardenerCheck(gcApply(ids[0], entry)); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("without the switch: %v", err)
	}
	if err := st.SetWorkflowPolicy("person:1", o.ID, WorkflowPolicy{CheckGardener: []string{CheckKindStale}}); err != nil {
		t.Fatal(err)
	}
	// A person verified the entry: only a person calls it outdated.
	verified := gcEntry(t, st, "verified")
	if _, err := st.ApplyGardenerCheck(gcApply(ids[0], verified)); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("a verified entry: %v", err)
	}
	// A reason is needed.
	in := gcApply(ids[0], entry)
	in.Quote = " "
	if _, err := st.ApplyGardenerCheck(in); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("without a quote: %v", err)
	}
	// An edited note is not what the gardener wrote.
	if err := st.UpdateKnowledgeFromWeb(ids[1], map[string]string{"body": "geändert"}, "robin"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyGardenerCheck(gcApply(ids[1], entry)); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("an edited note: %v", err)
	}
	// A note that is not the gardener's (another author) is nobody's to take over.
	if _, err := st.db.Exec(`UPDATE knowledge_authors SET account_id=2 WHERE knowledge_id=?`, ids[2]); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyGardenerCheck(gcApply(ids[2], entry)); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("a note of somebody else: %v", err)
	}
	if k, _ := st.KnowledgeByID(entry); k.Status != "active" {
		t.Fatalf("the entry became %s", k.Status)
	}
	// What passes is trusted with nobody as confirmer, and never verified.
	if _, err := st.ApplyGardenerCheck(gcApply(ids[0], entry)); err != nil {
		t.Fatal(err)
	}
	if k, _ := st.KnowledgeByID(ids[0]); k.Confidence != "trusted" || k.ConfirmedBy != "" {
		t.Fatalf("note = %s by %q", k.Confidence, k.ConfirmedBy)
	}
	// Twice is refused.
	if _, err := st.ApplyGardenerCheck(gcApply(ids[0], entry)); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("twice: %v", err)
	}
}

// The day of a project holds PerDay takeovers, taken-back ones included.
func TestTheDayOfAProjectIsCappedInTheStore(t *testing.T) {
	st, o := gardenFixture(t)
	refs := make([]string, GardenerCheckCaps.PerDay+1)
	for i := range refs {
		refs[i] = fmt.Sprintf("gardener:check-knowledge:%d", i+1)
	}
	ids := gcNotes(t, st, o, refs...)
	if err := st.SetWorkflowPolicy("person:1", o.ID, WorkflowPolicy{CheckGardener: []string{CheckKindStale}}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < GardenerCheckCaps.PerDay; i++ {
		if _, err := st.ApplyGardenerCheck(gcApply(ids[i], gcEntry(t, st, "trusted"))); err != nil {
			t.Fatalf("takeover %d: %v", i, err)
		}
	}
	if err := st.UndoGardenerCheck(ids[0], 1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyGardenerCheck(gcApply(ids[GardenerCheckCaps.PerDay], gcEntry(t, st, "trusted"))); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("over the cap: %v", err)
	}
	if n := st.GardenerCheckCountSince(gcProject, time.Now().Add(-time.Hour)); n != GardenerCheckCaps.PerDay {
		t.Fatalf("count = %d", n)
	}
	// Another project has a day of its own.
	if n := st.GardenerCheckCountSince("github.com/alpha/two", time.Now().Add(-time.Hour)); n != 0 {
		t.Fatalf("the other project counts %d", n)
	}
}

// The switch holds only kinds that have a mechanical check.
func TestThePolicyRefusesAKindWithoutAMechanicalCheck(t *testing.T) {
	st, o := gardenFixture(t)
	for _, k := range []string{"criterion_met", "duplicate", "correction", ""} {
		if err := st.SetWorkflowPolicy("person:1", o.ID, WorkflowPolicy{CheckGardener: []string{k}}); err == nil {
			t.Errorf("kind %q accepted", k)
		}
	}
	if err := st.SetWorkflowPolicy("person:1", o.ID, WorkflowPolicy{CheckGardener: GardenerCheckKinds}); err != nil {
		t.Fatal(err)
	}
	if p := st.WorkflowPolicyFor(o.ID); !p.CheckKind(CheckKindTest) || p.CheckKind("criterion_met") {
		t.Fatalf("policy = %+v", p)
	}
}
