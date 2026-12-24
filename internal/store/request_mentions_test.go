package store

import (
	"fmt"
	"testing"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

func TestRequestMentionsNameWhatTheViewerMayBeGiven(t *testing.T) {
	st := accessFixture(t)
	st.SetAccessMode(AccessMode{Enforce: true})
	d := requestdomain.Detail{Request: requestdomain.Request{ID: 12, Scope: scope.Axes{Project: roleProject}}}
	add := func(title, body string, change func(*Knowledge)) int64 {
		t.Helper()
		k := Knowledge{Type: "note", Title: title, Body: body, Person: "mia", Scope: scope.Axes{Project: roleProject}, Confidence: "trusted"}
		if change != nil {
			change(&k)
		}
		id, err := st.InsertKnowledge(k)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	inTitle := add("REQ-12: der Aufbau", "x", nil)
	inBody := add("Fallstrick", "siehe (req-12), dort", nil)
	add("REQ-123 ist ein anderer", "auch REQ-1 und XREQ-12", nil)
	add("noch nicht bestätigt", "REQ-12", func(k *Knowledge) { k.Confidence = "staged" })
	add("aus Quarantäne", "REQ-12", func(k *Knowledge) { k.Confidence = "quarantined" })
	add("anderes Projekt", "REQ-12", func(k *Knowledge) { k.Scope.Project = "github.com/alpha/secret" })
	// Written by somebody without a role in the project: readable, not delivered.
	add("von außen", "REQ-12", func(k *Knowledge) { k.Person = "nora" })
	old := add("überholt", "REQ-12", nil)
	if _, err := st.db.Exec(`UPDATE knowledge SET status='superseded' WHERE id=?`, old); err != nil {
		t.Fatal(err)
	}

	got, more := viewer(st, "person:3", "mia").RequestMentions(d)
	if len(got) != 2 || more != 0 || got[0].ID != inBody || got[1].ID != inTitle || got[1].Title != "REQ-12: der Aufbau" || got[1].Type != "note" {
		t.Fatalf("member: %+v, %d more; want KN-%d and KN-%d", got, more, inBody, inTitle)
	}
	if got, more := viewer(st, "person:6", "nora").RequestMentions(d); len(got) != 0 || more != 0 {
		t.Fatalf("a stranger is told of %+v and %d more", got, more)
	}

	for i := range maxRequestMentions + 1 {
		add(fmt.Sprintf("weiterer %d", i), "REQ-12", nil)
	}
	if got, more := viewer(st, "person:3", "mia").RequestMentions(d); len(got) != maxRequestMentions || more != 3 {
		t.Fatalf("%d listed, %d more", len(got), more)
	}
}
