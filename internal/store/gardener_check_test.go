package store

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

const gcProject = "github.com/alpha/one"

func gcEntry(t *testing.T, st *Store, typ, confidence string) int64 {
	t.Helper()
	id, err := st.InsertKnowledge(Knowledge{Type: typ, Title: "Eintrag", Body: "Der Parser liegt in `x/y.go`", Scope: scope.Axes{Project: gcProject}, Person: "robin", Confidence: confidence, Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// gcPairs makes n entries and files, in a run of the gardener, a note of
// "outdated" for each. The delay of a day is not waited for.
func gcPairs(t *testing.T, st *Store, o Org, n int) (notes, entries []int64) {
	t.Helper()
	was := GardenerCheckStaleDelay
	GardenerCheckStaleDelay = 0
	t.Cleanup(func() { GardenerCheckStaleDelay = was })
	g := DefaultGardenSettings(o.ID)
	g.Enabled, g.Repos = true, []string{gcProject}
	if err := st.SetGardenSettings("person:1", g); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		entries = append(entries, gcEntry(t, st, "note", "trusted"))
	}
	run, err := st.StartGardenRun("person:3", o.ID, gcProject)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		id, err := st.InsertKnowledge(Knowledge{Type: "note", Title: fmt.Sprintf("[Gärtner] Veraltet? KN-%d: t", e), Body: "b", Scope: scope.Axes{Project: gcProject},
			Person: "gardener", Harness: GardenerHarness, SessionRef: fmt.Sprintf("gardener:check-knowledge:%d", e), Confidence: "staged", AuthorID: 3})
		if err != nil {
			t.Fatal(err)
		}
		notes = append(notes, id)
	}
	if err := st.FinishGardenRun("person:3", run, "done", 0, ""); err != nil {
		t.Fatal(err)
	}
	return notes, entries
}

func gcApply(note, entry int64) GardenerCheckApply {
	return GardenerCheckApply{Project: gcProject, NoteID: note, Kind: CheckKindStale, Check: "named_reference_gone", Quote: "Der Parser liegt in `x/y.go`", Model: "m", Commit: "main@abc", EntryID: entry}
}

func gcSwitchStale(t *testing.T, st *Store, o Org) {
	t.Helper()
	if err := st.SetWorkflowPolicy("person:1", o.ID, WorkflowPolicy{CheckGardener: []string{CheckKindStale}}); err != nil {
		t.Fatal(err)
	}
}

// Nothing from a private session: a proposal whose result is owned by an account
// is not listed for the check and the store refuses it when it is asked anyway.
func TestAPrivateSessionsProposalIsNeverTakenOverByTheCheck(t *testing.T) {
	st, o := gardenFixture(t)
	gcSwitchStale(t, st, o)
	notes, entries := gcPairs(t, st, o, 1)
	if props, err := st.OpenGardenerProposals(gcProject, 10); err != nil || len(props) != 1 {
		t.Fatalf("proposals = %d %v", len(props), err)
	}
	if _, err := st.db.Exec(`UPDATE workflow_run_results SET owner=7 WHERE note_id=?`, notes[0]); err != nil {
		t.Fatal(err)
	}
	if props, _ := st.OpenGardenerProposals(gcProject, 10); len(props) != 0 {
		t.Fatalf("a private proposal is listed: %d", len(props))
	}
	if _, err := st.ApplyGardenerCheck(gcApply(notes[0], entries[0])); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("err = %v", err)
	}
	if k, _ := st.KnowledgeByID(entries[0]); k.Status != "active" {
		t.Fatalf("the entry became %s", k.Status)
	}
}

// The store checks the switch, the editor, the author, the target and the day by
// itself, so a caller that skips the block cannot take over what the block would not.
func TestTheStoreRefusesWhatTheBlockWouldNotTakeOver(t *testing.T) {
	st, o := gardenFixture(t)
	notes, entries := gcPairs(t, st, o, 3)
	// The owner has not switched it on.
	if _, err := st.ApplyGardenerCheck(gcApply(notes[0], entries[0])); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("without the switch: %v", err)
	}
	gcSwitchStale(t, st, o)
	// A person verified the entry: only a person calls it outdated.
	verified := gcEntry(t, st, "note", "verified")
	if _, err := st.ApplyGardenerCheck(gcApply(notes[0], verified)); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("a verified entry: %v", err)
	}
	// A reason is needed.
	in := gcApply(notes[0], entries[0])
	in.Quote = " "
	if _, err := st.ApplyGardenerCheck(in); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("without a quote: %v", err)
	}
	// An edited note is not what the gardener wrote.
	if err := st.UpdateKnowledgeFromWeb(notes[1], map[string]string{"body": "geändert"}, "robin"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyGardenerCheck(gcApply(notes[1], entries[1])); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("an edited note: %v", err)
	}
	// A note that is not the gardener's (another author) is nobody's to take over.
	if _, err := st.db.Exec(`UPDATE knowledge_authors SET account_id=2 WHERE knowledge_id=?`, notes[2]); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyGardenerCheck(gcApply(notes[2], entries[2])); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("a note of somebody else: %v", err)
	}
	if k, _ := st.KnowledgeByID(entries[0]); k.Status != "active" {
		t.Fatalf("the entry became %s", k.Status)
	}
	// What passes is trusted with nobody as confirmer, and never verified.
	if _, err := st.ApplyGardenerCheck(gcApply(notes[0], entries[0])); err != nil {
		t.Fatal(err)
	}
	if k, _ := st.KnowledgeByID(notes[0]); k.Confidence != "trusted" || k.ConfirmedBy != "" {
		t.Fatalf("note = %s by %q", k.Confidence, k.ConfirmedBy)
	}
	// Twice is refused.
	if _, err := st.ApplyGardenerCheck(gcApply(notes[0], entries[0])); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("twice: %v", err)
	}
}

// SHOULD 3, 4 and 5 in the store: the entry has to be the one the note's own
// reference names, a note and not a pitfall, unchanged since the note was
// written, not held back, and the proposal has waited its day.
func TestTheStoreHoldsTheTargetToTheNote(t *testing.T) {
	st, o := gardenFixture(t)
	notes, entries := gcPairs(t, st, o, 5)
	gcSwitchStale(t, st, o)
	// Another entry than the one the note names.
	if _, err := st.ApplyGardenerCheck(gcApply(notes[0], entries[1])); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("an entry the note does not name: %v", err)
	}
	// Changed after the note was written.
	if _, err := st.db.Exec(`UPDATE knowledge SET updated_at='2999-01-01T00:00:00Z' WHERE id=?`, entries[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyGardenerCheck(gcApply(notes[1], entries[1])); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("a changed entry: %v", err)
	}
	// Held back: a quarantined distilled entry.
	if _, err := st.db.Exec(`UPDATE knowledge SET origin='distilled', confidence='quarantined' WHERE id=?`, entries[2]); err != nil {
		t.Fatal(err)
	}
	if k, _ := st.KnowledgeByID(entries[2]); !st.EntryHeldBack(k) {
		t.Fatal("a quarantined entry is not held back")
	}
	if _, err := st.ApplyGardenerCheck(gcApply(notes[2], entries[2])); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("a held entry: %v", err)
	}
	// A decision is not outdated because a path went.
	if _, err := st.db.Exec(`UPDATE knowledge SET type='decision' WHERE id=?`, entries[3]); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyGardenerCheck(gcApply(notes[3], entries[3])); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("a decision: %v", err)
	}
	// A day has to pass.
	GardenerCheckStaleDelay = 24 * time.Hour
	if _, err := st.ApplyGardenerCheck(gcApply(notes[4], entries[4])); !errors.Is(err, ErrGardenerCheck) {
		t.Fatalf("a proposal that has not waited: %v", err)
	}
	GardenerCheckStaleDelay = 0
	if _, err := st.ApplyGardenerCheck(gcApply(notes[4], entries[4])); err != nil {
		t.Fatal(err)
	}
}

// The day of a project holds PerDay takeovers, taken-back ones included.
func TestTheDayOfAProjectIsCappedInTheStore(t *testing.T) {
	st, o := gardenFixture(t)
	notes, entries := gcPairs(t, st, o, GardenerCheckCaps.PerDay+1)
	gcSwitchStale(t, st, o)
	for i := 0; i < GardenerCheckCaps.PerDay; i++ {
		if _, err := st.ApplyGardenerCheck(gcApply(notes[i], entries[i])); err != nil {
			t.Fatalf("takeover %d: %v", i, err)
		}
	}
	if err := st.UndoGardenerCheck(notes[0], 1); err != nil {
		t.Fatal(err)
	}
	last := GardenerCheckCaps.PerDay
	if _, err := st.ApplyGardenerCheck(gcApply(notes[last], entries[last])); !errors.Is(err, ErrGardenerCheck) {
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

// The switch holds only kinds that have a mechanical check, and what the owner
// types for the check is held to its shape.
func TestThePolicyRefusesAKindWithoutAMechanicalCheck(t *testing.T) {
	st, o := gardenFixture(t)
	for _, k := range []string{"criterion_met", "duplicate", "correction", ""} {
		if err := st.SetWorkflowPolicy("person:1", o.ID, WorkflowPolicy{CheckGardener: []string{k}}); err == nil {
			t.Errorf("kind %q accepted", k)
		}
	}
	for name, p := range map[string]WorkflowPolicy{
		"an alias with a space":    {CheckJudgeAlias: "zwei worte"},
		"a bad required check":     {CheckRequired: []string{"a\nb"}},
		"an app that is no number": {CheckRequired: []string{"app:x"}},
		"a bad branch":             {CheckBranches: map[string]string{gcProject: "--force"}},
		"a bad project":            {CheckBranches: map[string]string{"nope": "dev"}},
	} {
		if err := st.SetWorkflowPolicy("person:1", o.ID, p); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	ok := WorkflowPolicy{CheckGardener: GardenerCheckKinds, CheckJudgeAlias: "gründlich", CheckRequired: []string{"go-test", "app:15368"}, CheckBranches: map[string]string{gcProject: "dev"}}
	if err := st.SetWorkflowPolicy("person:1", o.ID, ok); err != nil {
		t.Fatal(err)
	}
	if p := st.WorkflowPolicyFor(o.ID); !p.CheckKind(CheckKindTest) || p.CheckKind("criterion_met") || p.CheckBranch(gcProject) != "dev" || p.CheckJudgeAlias != "gründlich" {
		t.Fatalf("policy = %+v", p)
	}
}

// A trigger is matched by the exact name of the block, not by its beginning.
func TestAWorkflowNamedLikeTheBlockIsNotTheBlock(t *testing.T) {
	st, _ := gardenFixture(t)
	if workflowUsesBlockTx(st.db, gcProject, GardenerCheckBlock+"-evil", GardenerCheckBlock) {
		t.Fatal("a name that only starts like the block")
	}
	if !workflowUsesBlockTx(st.db, gcProject, GardenerCheckBlock+"@v1", GardenerCheckBlock) || !workflowUsesBlockTx(st.db, gcProject, GardenerCheckBlock, GardenerCheckBlock) {
		t.Fatal("the block itself is not matched")
	}
}
