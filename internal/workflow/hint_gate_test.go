package workflow

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Review of #354, 1: a file that declares a huge number of hints still writes
// three per run; the hint passes the same actor check as every other result;
// one person is sent at most InboxHintDayMax notes of workflows a day.
func TestAHintIsCappedPerRunPerPersonAndNeedsAnActor(t *testing.T) {
	st := engineStore(t)
	e := proposeEngine(t, st, func(in Input) {
		for i := 0; i < 6; i++ {
			in.Propose(Result{Kind: ResultHint, Title: fmt.Sprintf("Hinweis %d", i)})
		}
	})
	saveDefAs(t, st, "melden", "---\non: pr.merged\ninputs: [pr.title]\nuses: ghosttree/echo\nresults:\n  hint: 100000\n---\n", 0)
	mergedTitled(t, st, "1", "feat: etwas")
	if _, err := e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if run := lastRun(t, st); !strings.Contains(run.Result, "3 refused, 3 noted") {
		t.Fatalf("run result: %q", run.Result)
	}
	if hints, _ := st.InboxHintsOf(1, 50); len(hints) != HintRunMax {
		t.Fatalf("%d hints from one run", len(hints))
	}

	// No actor, no hint: the author has lost the right to act for the project.
	g := Gate{Def: &Def{Results: []ResultLimit{{Kind: ResultHint, Max: 3}}}}
	if got := g.hintVerdict(Result{Kind: ResultHint, Title: "x"}, map[string]int{}, 0, ""); got != store.ResultInvalid {
		t.Fatalf("a hint without an actor: %q", got)
	}
	if got := g.hintVerdict(Result{Kind: ResultHint, Title: "x"}, map[string]int{}, 1, "robin"); got != "" {
		t.Fatalf("a hint with an actor: %q", got)
	}

	// Per person and day.
	for i := 0; i < store.InboxHintDayMax+5; i++ {
		if err := Hint(st, project, "melden", fmt.Sprintf("Tag %d", i), "", fmt.Sprintf("day-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	hints, _ := st.InboxHintsOf(1, 200)
	if len(hints) != store.InboxHintDayMax {
		t.Fatalf("%d notes of workflows in a day, want %d", len(hints), store.InboxHintDayMax)
	}
	// The server's own notes (with a code) are not counted against it.
	if n, err := st.AddInboxHint(store.InboxHint{Source: "system", Code: "cap80", Args: []string{"80", "1", "1"}, Dedupe: "own"}, []int64{1}); err != nil || n != 1 {
		t.Fatalf("a note of the server over the day's cap: %d %v", n, err)
	}
}

// Review of #354, 3: the names the server signs its own notes with cannot be a
// workflow's name.
func TestTheNamesOfTheServerAreNotWorkflowNames(t *testing.T) {
	for _, n := range []string{"system", "ghosttree"} {
		if _, ok := store.CleanWorkflowDefName(n); ok {
			t.Errorf("%q is a workflow name", n)
		}
	}
	if _, ok := store.CleanWorkflowDefName("melden"); !ok {
		t.Error("a plain name is refused")
	}
}
