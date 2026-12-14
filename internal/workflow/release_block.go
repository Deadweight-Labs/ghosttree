package workflow

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// KnowledgeRelease is the block of the knowledge release (REQ-95): no model,
// on the clock. It runs store.ReleaseKnowledge on the project of the run, with
// the rule store.DistilledKnowledgeRule. The numbers stand in the result of the
// run; people are told by one note when something moved, in the language of the
// reader, with the codes of the reasons and no model text. It decides nothing a
// person decides: verified stays theirs, and an entry that is part of a
// duplicate or contradiction is theirs too.
var KnowledgeRelease = BlockFunc(func(ctx context.Context, in Input) (store.WorkflowRunOutcome, error) {
	if in.Store == nil {
		return store.WorkflowRunOutcome{}, fmt.Errorf("the knowledge release needs the store")
	}
	// Only what the owner switched on changes anything: the switch is a part of
	// the policy of the namespace, which only its owner may set.
	switched := in.Store.WorkflowPolicyOfProject(in.Run.Project).ReleaseKnowledge
	t, err := in.Store.ReleaseKnowledge(in.Run.Project, store.DistilledKnowledgeRule, !in.Run.DryRun && switched)
	if err != nil {
		return store.WorkflowRunOutcome{}, err
	}
	result := releaseLine(t)
	if in.Run.DryRun {
		return done("", "", "dry run: "+result), nil
	}
	if !switched {
		return done("", "", "not switched on, nothing changed; would have: "+result), nil
	}
	if t.Released > 0 || t.Total(t.Reverted) > 0 {
		args := []string{strconv.Itoa(t.Released), strconv.Itoa(t.Total(t.Reverted)), in.Run.Project}
		_, _ = in.Store.AddInboxHint(store.InboxHint{Project: in.Run.Project, Source: in.Run.Workflow, Code: "release_done", Args: args,
			Dedupe: fmt.Sprintf("release:%d", in.Run.ID)}, in.Store.ProposalReviewers(in.Run.Project))
	}
	return done("", "", result), nil
})

// releaseLine is the lasting line of a pass: numbers and reason codes only.
func releaseLine(t store.ReleaseTally) string {
	s := fmt.Sprintf("%d looked at, %d released, %d held back, %d taken back", t.Looked, t.Released, t.Total(t.Held), t.Total(t.Reverted))
	list := func(m map[string]int) string {
		var parts []string
		for k, v := range m {
			parts = append(parts, fmt.Sprintf("%s %d", k, v))
		}
		slices.Sort(parts)
		return strings.Join(parts, ", ")
	}
	if len(t.Held) > 0 {
		s += " (held: " + list(t.Held) + ")"
	}
	if len(t.Reverted) > 0 {
		s += " (taken back: " + list(t.Reverted) + ")"
	}
	return s
}

func releaseBlocks() []BlockSpec {
	return []BlockSpec{
		{Name: KnowledgeReleaseName, Version: "v1", Summary: "on a schedule, no model: distilled knowledge with a second session, grounded quotes and no open conflict leaves quarantine as trusted; what was released and is unused or no longer holds goes back to staged; never verified, never from a private session",
			Events: []string{store.EventSchedule}, Reads: []string{"distilled knowledge", "session evidence", "usage of knowledge"}, Results: []string{ResultHint}, Run: KnowledgeRelease},
	}
}

func init() {
	TemplateNames = append(TemplateNames, "wissens-freigabe")
}
