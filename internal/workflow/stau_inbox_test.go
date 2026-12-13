package workflow

import (
	"context"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// AC-847.1 and AC-847.2 for the API: the inbox of the store lists the proposals
// of a run as one entry with a count, and a hint as an entry that asks for
// nothing; neither is a finished entry.
func TestTheStoreInboxListsProposalsOfARunAndHints(t *testing.T) {
	st := engineStore(t)
	e := proposeEngine(t, st, func(in Input) {
		in.Propose(Result{Kind: ResultKnowledge, Title: "Eins", Evidence: []string{"Anmeldung per Link"}})
		in.Propose(Result{Kind: ResultKnowledge, Title: "Zwei", Evidence: []string{"Anmeldung per Link"}})
		in.Propose(Result{Kind: ResultHint, Title: "Nur zur Kenntnis"})
	})
	saveDefAs(t, st, "melden", "---\non: pr.merged\ninputs: [pr.title]\nuses: ghosttree/echo\nresults:\n  knowledge: 2\n  hint: 1\n---\n", 0)
	mergedTitled(t, st, "1", "feat: Anmeldung per Link mit Ablaufzeit")
	if _, err := e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	pa := st.Access(store.Principal{ID: "person:1"})
	list, err := pa.Inbox(store.CoordAccess{}, store.InboxFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var props, hints []store.InboxEntry
	for _, en := range list {
		switch en.Kind {
		case store.InboxProposals:
			props = append(props, en)
		case store.InboxHintKind:
			hints = append(hints, en)
		}
	}
	if len(props) != 1 || props[0].Count != 2 || len(props[0].Items) != 2 || props[0].Source != "melden" || props[0].Project != project {
		t.Fatalf("proposals: %+v", props)
	}
	if len(hints) != 1 || hints[0].Title != "Nur zur Kenntnis" || hints[0].State != store.InboxOpen {
		t.Fatalf("hints: %+v", hints)
	}
	done, err := pa.Inbox(store.CoordAccess{}, store.InboxFilter{State: store.InboxDone})
	if err != nil || len(done) != 0 {
		t.Fatalf("finished entries: %+v %v", done, err)
	}
}
