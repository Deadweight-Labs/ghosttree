package workflow

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// A hint is a note in the inbox that asks for nothing: nothing to accept,
// nothing to answer, gone when it is read or after two weeks (REQ-847). Other
// workflows use it in two ways: a block that runs in Go calls Hint, and a
// workflow of a file declares the kind of result "hint" and hands it over like
// any other result. The gate writes it at once, without evidence: it is not a
// claim about the project, only a line for the people who decide there.

// ResultHint is a note for the inbox of the people who review the project's
// proposals.
const ResultHint = "hint"

// HintRunMax is the most hints one run writes, however many its file declares.
const HintRunMax = 3

// Hint puts a note into the inbox of everyone who decides the proposals of the
// project (its owners and every member who may verify knowledge there). A
// second call with the same key writes nothing again.
func Hint(st *store.Store, project, source, title, body, key string) error {
	_, err := st.AddInboxHint(store.InboxHint{Project: project, Source: source, Title: title, Body: body, Dedupe: key}, st.ProposalReviewers(project))
	return err
}

// hintVerdict is the reason the gate refuses a hint, empty when it passes.
func (g Gate) hintVerdict(r Result, used map[string]int, account int64, person string) string {
	switch {
	case g.Def == nil || g.Def.MaxOf(ResultHint) == 0:
		return store.ResultNotDeclared
	case used[ResultHint] >= min(g.Def.MaxOf(ResultHint), HintRunMax):
		// Whatever the file declares, a run writes only a few notes: a hint
		// reaches people unasked.
		return store.ResultOverMax
	case account == 0 || person == "":
		// The author of the workflow no longer holds the right to act for the project.
		return store.ResultInvalid
	case slices.Contains(g.Policy.DenyKinds, ResultHint):
		return store.ResultPolicy
	case strings.TrimSpace(r.Title) == "", !g.ownerKnown(r):
		// ownerKnown: several private sessions come into question; nobody is told a guess.
		return store.ResultInvalid
	}
	return ""
}

// writeHint writes the nth hint of the run.
func (g Gate) writeHint(r Result, n int) error {
	key := hintKey(g.Run.ID, strconv.Itoa(n))
	if owner := g.ownerOrZero(r); owner != 0 {
		// A run that read a private session tells only its owner.
		_, err := g.Store.AddInboxHint(store.InboxHint{Project: g.Run.Project, Source: g.Run.Workflow, Title: r.Title, Body: r.Body, Dedupe: key}, []int64{owner})
		return err
	}
	return Hint(g.Store, g.Run.Project, g.Run.Workflow, r.Title, r.Body, key)
}

// hintRefPrefix stands before the number of a hint in the ref of its result.
const hintRefPrefix = "hint:"

// hintKey is the key of the nth hint of a run in the inbox.
func hintKey(runID int64, n string) string { return fmt.Sprintf("run:%d:%s", runID, n) }
