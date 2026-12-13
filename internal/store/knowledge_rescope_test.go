package store

import (
	"errors"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

func branchEntry(t *testing.T, s *Store, project, branch, machine, title string) int64 {
	t.Helper()
	id, err := s.InsertKnowledge(Knowledge{Type: "note", Title: title, Body: "text of " + title, Scope: scope.Axes{Project: project, Branch: branch, Machine: machine}, Status: "active", Confidence: "trusted", Origin: "human"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// REQ-101: BranchKnowledge lists exactly one branch of one project, never an
// entry bound to a machine; RescopeBranchKnowledge changes only the scope, logs
// the move, and refuses when the entry is not where the caller expects it.
func TestRescopeBranchKnowledgeChangesOnlyTheScopeAndChecksWhereTheEntryIs(t *testing.T) {
	s := openTest(t)
	a := branchEntry(t, s, "p", "feat/x", "", "on the branch")
	branchEntry(t, s, "p", "feat/x-sub", "", "child branch")
	branchEntry(t, s, "p", "", "", "project wide")
	branchEntry(t, s, "p", "feat/x", "box", "machine bound")
	branchEntry(t, s, "q", "feat/x", "", "other project")
	got, err := s.BranchKnowledge("p", "feat/x", "")
	if err != nil || len(got) != 1 || got[0].ID != a {
		t.Fatalf("branch knowledge: %+v %v", got, err)
	}
	if none, _ := s.BranchKnowledge("p", "", ""); len(none) != 0 {
		t.Fatalf("no branch is no question: %+v", none)
	}
	before, _ := s.KnowledgeByID(a)

	if err := s.RescopeBranchKnowledge(a, "p", "feat/y", "dev", "robin"); !errors.Is(err, ErrNotWhereExpected) {
		t.Fatalf("wrong branch: %v", err)
	}
	if err := s.RescopeBranchKnowledge(a, "q", "feat/x", "dev", "robin"); !errors.Is(err, ErrNotWhereExpected) {
		t.Fatalf("wrong project: %v", err)
	}
	if err := s.RescopeBranchKnowledge(a, "p", "feat/x", "feat/x", "robin"); !errors.Is(err, ErrNothingToMove) {
		t.Fatalf("same place: %v", err)
	}
	if err := s.RescopeBranchKnowledge(a, "p", "feat/x", "dev", "robin"); err != nil {
		t.Fatal(err)
	}
	k, _ := s.KnowledgeByID(a)
	if k.Scope.Branch != "dev" || k.Scope.Project != "p" || k.Title != before.Title || k.Body != before.Body || k.Status != "active" || k.LastModifiedBy != "robin" {
		t.Fatalf("after: %+v", k)
	}
	if hits, _ := s.SearchKnowledge("branch", scope.Axes{Project: "p", Branch: "dev"}, 10); len(hits) != 1 {
		t.Errorf("the search index still has the old branch: %+v", hits)
	}
	if err := s.RescopeBranchKnowledge(a, "p", "dev", "", "robin"); err != nil {
		t.Fatal(err)
	}
	if k, _ := s.KnowledgeByID(a); k.Scope.Branch != "" {
		t.Fatalf("lifted to the project: %+v", k)
	}
	moves, err := s.KnowledgeMoves(a)
	if err != nil || len(moves) != 2 || moves[1].To != "p@dev" || moves[0].To != "p" {
		t.Fatalf("moves: %+v %v", moves, err)
	}
	// An entry that waits in a proposal is reported, nothing else.
	if waiting, err := s.WorkflowWaitingKnowledgeIDs("p"); err != nil || len(waiting) != 0 {
		t.Fatalf("waiting: %+v %v", waiting, err)
	}
}

// REQ-101: the lower bound keeps a merge from judging what an earlier merge of
// the same branch already saw; a retirement is taken back only while it is the
// newest line of the log and not yet undone.
func TestBranchKnowledgeSinceAndReactivateRetiredKnowledge(t *testing.T) {
	s := openTest(t)
	a := branchEntry(t, s, "p", "feat/x", "", "old note")
	time.Sleep(1100 * time.Millisecond)
	cut := time.Now().UTC().Format(time.RFC3339)
	time.Sleep(1100 * time.Millisecond)
	b := branchEntry(t, s, "p", "feat/x", "", "new note")
	if got, _ := s.BranchKnowledge("p", "feat/x", cut); len(got) != 1 || got[0].ID != b {
		t.Fatalf("since: %+v", got)
	}
	if got, _ := s.BranchKnowledge("p", "feat/x", ""); len(got) != 2 {
		t.Fatalf("without a bound: %+v", got)
	}
	if err := s.RetireKnowledge(a, "reason one", "robin"); err != nil {
		t.Fatal(err)
	}
	if err := s.ReactivateRetiredKnowledge(a, "another reason", "robin"); !errors.Is(err, ErrNotWhereExpected) {
		t.Fatalf("a retirement with another reason: %v", err)
	}
	if k, _ := s.KnowledgeByID(a); k.Status != "deprecated" {
		t.Fatalf("a refused reactivation changed the entry: %+v", k)
	}
	if err := s.ReactivateRetiredKnowledge(a, "reason one", "robin"); err != nil {
		t.Fatal(err)
	}
	if k, _ := s.KnowledgeByID(a); k.Status != "active" {
		t.Fatalf("after: %+v", k)
	}
	// A second retirement, by hand: the line of the first is no longer the newest.
	if err := s.RetireKnowledge(a, "by hand", "robin"); err != nil {
		t.Fatal(err)
	}
	if err := s.ReactivateRetiredKnowledge(a, "reason one", "robin"); !errors.Is(err, ErrNotWhereExpected) {
		t.Fatalf("an older line was taken back: %v", err)
	}
	if k, _ := s.KnowledgeByID(a); k.Status != "deprecated" {
		t.Fatalf("entry: %+v", k)
	}
}
