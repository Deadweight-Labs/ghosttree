package store

import (
	"errors"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

func countEntries(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM knowledge`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestInsertSupersedingIsOneTransaction(t *testing.T) {
	s := openTest(t)
	old := relEntry(t, s, "p", "old state")
	base := countEntries(t, s)
	next := func(k Knowledge) Knowledge {
		k.Type, k.Title, k.Body, k.Scope = "note", "new state", "b", scope.Axes{Project: "p"}
		return k
	}

	// Effective confidence decides, not the field that was sent.
	for _, k := range []Knowledge{{Origin: "distilled"}, {Confidence: "staged"}, {Confidence: "quarantined"}} {
		if _, _, err := s.InsertKnowledgeSuperseding(next(k), []int64{old}, "r", relActor); !errors.Is(err, ErrNotDeliverable) {
			t.Errorf("%+v: %v", k, err)
		}
	}
	// A missing old entry rolls the insert back.
	if _, _, err := s.InsertKnowledgeSuperseding(next(Knowledge{}), []int64{old, 9999}, "r", relActor); err == nil {
		t.Error("unknown old entry accepted")
	}
	if countEntries(t, s) != base {
		t.Fatal("a failed call left an entry behind")
	}
	if k, _ := s.KnowledgeByID(old); k.Status != "active" {
		t.Fatalf("old entry changed: %+v", k)
	}

	// Status and superseded_by from the caller are ignored.
	id, _, err := s.InsertKnowledgeSuperseding(next(Knowledge{Status: "stale", SupersededBy: 77}), []int64{old}, "r", relActor)
	if err != nil {
		t.Fatal(err)
	}
	if k, _ := s.KnowledgeByID(id); k.Status != "active" || k.SupersededBy != 0 {
		t.Errorf("new entry = %+v", k)
	}
	if k, _ := s.KnowledgeByID(old); k.Status != "superseded" || k.SupersededBy != id {
		t.Errorf("old entry = %+v", k)
	}
	// The second writer for the same old entry loses and leaves nothing.
	base = countEntries(t, s)
	if _, _, err := s.InsertKnowledgeSuperseding(next(Knowledge{}), []int64{old}, "r", relActor); !errors.Is(err, ErrNotCurrent) {
		t.Errorf("already superseded: %v", err)
	}
	if countEntries(t, s) != base {
		t.Error("the loser left an entry behind")
	}
}

func TestSupersedeNeedsExactlyTheSameScope(t *testing.T) {
	s := openTest(t)
	add := func(title string, ax scope.Axes) int64 {
		id, err := s.InsertKnowledge(Knowledge{Type: "note", Title: title, Body: "b", Scope: ax})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	project := add("project wide", scope.Axes{Project: "p"})
	branch := add("branch only", scope.Axes{Project: "p", Branch: "feat"})
	machine := add("machine", scope.Axes{Machine: "box"})
	global := add("global", scope.Axes{})
	for _, c := range []struct {
		name         string
		newID, oldID int64
	}{
		{"branch over project", branch, project},
		{"project over branch", project, branch},
		{"global over machine", global, machine},
		{"machine over global", machine, global},
	} {
		if _, err := s.SupersedeKnowledge(c.newID, []int64{c.oldID}, "r", relActor); !errors.Is(err, ErrScopeMismatch) {
			t.Errorf("%s: %v", c.name, err)
		}
		if k, _ := s.KnowledgeByID(c.oldID); k.Status != "active" {
			t.Errorf("%s hid the old entry", c.name)
		}
	}
	same := add("project again", scope.Axes{Project: "p"})
	if _, err := s.SupersedeKnowledge(same, []int64{project}, "r", relActor); err != nil {
		t.Errorf("same scope: %v", err)
	}
}

// AC-935.2: the head of a chain can be retired. What it replaced was outdated before
// it, so it stays superseded and no way of delivery brings it back.
func TestRetiringTheHeadKeepsItsPredecessorsSuperseded(t *testing.T) {
	s := openTest(t)
	a, b, c := relEntry(t, s, "p", "tunnel a"), relEntry(t, s, "p", "tunnel b"), relEntry(t, s, "p", "tunnel c")
	for _, step := range [][2]int64{{b, a}, {c, b}} {
		if _, err := s.SupersedeKnowledge(step[0], []int64{step[1]}, "r", relActor); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RetireKnowledge(c, "the tunnel is gone", "robin"); err != nil {
		t.Fatal(err)
	}
	head, _ := s.KnowledgeByID(c)
	if closure, err := s.KnowledgeClosure(head); err != nil || head.Status != "deprecated" || closure == nil || closure.Reason != "the tunnel is gone" {
		t.Errorf("head = %s, closure %+v, %v", head.Status, closure, err)
	}
	for _, id := range []int64{a, b} {
		if k, _ := s.KnowledgeByID(id); k.Status != "superseded" || k.SupersededBy != c {
			t.Errorf("predecessor %d = %s by %d", id, k.Status, k.SupersededBy)
		}
	}
	at := scope.Axes{Project: "p"}
	if hits, err := s.SearchKnowledgeForContext("tunnel", at, 10); err != nil || len(hits) != 0 {
		t.Errorf("search delivers %v, %v", hits, err)
	}
	if ks, err := s.KnowledgeForContext(at); err != nil || len(ks) != 0 {
		t.Errorf("the briefing delivers %v, %v", ks, err)
	}
	// Taking the retirement back brings the head alone.
	if err := s.UpdateKnowledgeBy(c, map[string]string{"status": "active"}, "robin"); err != nil {
		t.Fatal(err)
	}
	if ks, _ := s.KnowledgeForContext(at); len(ks) != 1 || ks[0].ID != c {
		t.Errorf("after the restore: %v", ks)
	}
}
