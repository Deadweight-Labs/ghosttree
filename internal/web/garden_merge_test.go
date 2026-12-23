package web

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/activation"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// gardenSuccessor is a newer entry that carries everything the older one says.
func gardenSuccessor(t *testing.T, st *store.Store, older int64, confidence string) int64 {
	t.Helper()
	k := mustKnowledge(t, st, older)
	id, err := st.InsertKnowledge(store.Knowledge{Type: k.Type, Title: k.Title, Body: "Nachtrag:\n" + k.Body + "\nund auf orax.", Scope: k.Scope, Person: "alice", Confidence: confidence})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// AC-926.1: the rule "all" replaces an entry only by one that carries its title
// and its text. A duplicate that says something of its own stays open for a
// person, on every pass and when the owner applies the backlog; its older entry
// stays in force. Every other kind applies as before
// (TestTheRuleAllAppliesEveryKindOfProposalAndEachCanBeUndone).
func TestTheRuleAllMergesOnlyWhatTheSuccessorCarries(t *testing.T) {
	e, _ := gardenActEnv(t)
	st := e.St
	write := func(typ, title, body string, paths ...string) int64 {
		t.Helper()
		id, err := st.InsertKnowledge(store.Knowledge{Type: typ, Title: title, Body: body, Scope: scope.Axes{Project: shellProject}, Person: "alice", Confidence: "trusted",
			Activation: activation.Rule{Paths: paths}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	const body = "Der Dienst läuft auf dem Server.\nEr hört auf Port 80"
	same := write("note", "Dienst", body)
	type pair struct{ note, older int64 }
	pairs := map[string]pair{}
	add := func(name string, older, newer int64) {
		pairs[name] = pair{gardenDuplicateNote(t, st, shellProject, older, newer), older}
	}
	add("carried", same, write("note", "Dienst (neu)", "Seit gestern gilt:\n\nDer Dienst  läuft auf dem Server. Er hört auf Port 80 und 443."))
	add("own text", write("note", "Dienst", "Der Dienst läuft auf dem Server, weil orax zu klein war"), write("note", "Dienst", "Der Dienst läuft auf dem Server"))
	add("own title", write("note", "Dienst nie auf orax", body), write("note", "Dienst", body))
	add("half a word", write("note", "Dienst", body), write("note", "Dienst", "Der Dienst läuft auf dem Server. Er hört auf Port 8080"))
	add("other type", write("decision", "Dienst", body), write("pitfall", "Dienst", body))
	add("own paths", write("instruction", "Dienst", body, "deploy/**"), write("instruction", "Dienst", body, "internal/**"))
	third := write("note", "Dienst", body)
	other := write("note", "Dienst", "Er startet nachts neu")
	pairs["one of three"] = pair{gardenDuplicateNote(t, st, shellProject, third, other, write("note", "Dienst", body)), other}

	a := New(st).(*appHandler).app
	g := switchGardener(t, st, store.GardenRuleAll)
	if applied, closed, failed := a.applyGardenRules(g, false); applied != 1 || closed != 0 || failed != len(pairs)-1 {
		t.Errorf("applied %d, closed %d, failed %d", applied, closed, failed)
	}
	for _, backlog := range []bool{false, true} {
		if applied, closed, _ := a.applyGardenRules(g, backlog); applied != 0 || closed != 0 {
			t.Errorf("a later pass (backlog %v) applied %d and closed %d", backlog, applied, closed)
		}
	}
	for name, p := range pairs {
		older, note := mustKnowledge(t, st, p.older), mustKnowledge(t, st, p.note)
		if name == "carried" {
			if older.Status != "superseded" || note.Confidence != "trusted" {
				t.Errorf("%s: entry %s, note %s", name, older.Status, note.Confidence)
			}
			continue
		}
		if older.Status != "active" || note.Status != "active" || note.Confidence != "staged" || st.ApplyFailure(p.note) != store.ApplyNeedsPerson {
			t.Errorf("%s: entry %s, note %s/%s, reason %q", name, older.Status, note.Status, note.Confidence, st.ApplyFailure(p.note))
		}
	}
	if k := mustKnowledge(t, st, third); k.Status != "active" {
		t.Errorf("part of a merge was applied: %+v", k)
	}
}

// A successor that is not in force is not delivered, so it carries nothing, even
// with the same words.
func TestOnlyAnEntryInForceCarriesAnother(t *testing.T) {
	old := store.Knowledge{Type: "note", Title: "Dienst", Body: "Er hört auf Port 80", Status: "active"}
	for status, want := range map[string]bool{"active": true, "stale": false, "archived": false, "superseded": false} {
		keep := old
		keep.Status = status
		if got := carries(keep, old); got != want {
			t.Errorf("successor %s: carries = %v, want %v", status, got, want)
		}
	}
}
