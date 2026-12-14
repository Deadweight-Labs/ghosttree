package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// ProposalQueueName is the block "proposal queue" (REQ-847, KN-5670): a
// workflow without a model that looks after the proposals waiting in a
// project. It bundles proposals about the same object, and it sets aside the
// ones whose evidence is gone (the issue is closed, the pull request was
// dropped, the file or the entry is gone) or that have waited longer than
// ProposalOldAfter. It never deletes and never decides: a parked proposal is
// still proposed, stays on the review page, and one click in the inbox brings
// it back, after which the queue leaves it alone. The numbers of the run stand
// in its result.
const ProposalQueueName = "ghosttree/proposal-queue"

// ProposalOldAfter is how long a proposal may wait before the queue sets it
// aside. A person decides what is still worth it; after a month the evidence
// the model saw is, as a rule, no longer what is true.
const ProposalOldAfter = 30 * 24 * time.Hour

// QueueTally are the numbers of one run of the queue.
type QueueTally struct {
	Open, Bundled, Bundles, Unchanged int
	Parked                            map[string]int
}

// ParkedTotal is how many proposals the run set aside.
func (t QueueTally) ParkedTotal() int {
	n := 0
	for _, v := range t.Parked {
		n += v
	}
	return n
}

// String is the lasting line of the run: no model text, only numbers.
func (t QueueTally) String() string {
	s := fmt.Sprintf("%d waiting, %d bundled in %d groups, %d set aside", t.Open, t.Bundled, t.Bundles, t.ParkedTotal())
	if t.ParkedTotal() > 0 {
		var parts []string
		for _, r := range []string{store.ParkIssueClosed, store.ParkPRDropped, store.ParkFileGone, store.ParkEntryGone, store.ParkOld} {
			if t.Parked[r] > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", r, t.Parked[r]))
			}
		}
		s += " (" + strings.Join(parts, ", ") + ")"
	}
	return s + fmt.Sprintf(", %d unchanged", t.Unchanged)
}

// ProposalQueue is the block of the proposal queue.
var ProposalQueue = BlockFunc(func(ctx context.Context, in Input) (store.WorkflowRunOutcome, error) {
	if in.Store == nil {
		return store.WorkflowRunOutcome{}, fmt.Errorf("the proposal queue needs the store")
	}
	tally, err := TidyProposals(ctx, in.Store, in.Run.Project, time.Now().UTC(), !in.Run.DryRun)
	if err != nil {
		return store.WorkflowRunOutcome{}, err
	}
	result := tally.String()
	if in.Run.DryRun {
		result = "dry run: " + result
	} else {
		if n := tally.ParkedTotal(); n > 0 {
			// One note for the people who decide, so that what was set aside is not
			// found by chance. In their language, from the codes.
			args := []string{strconv.Itoa(n), in.Run.Project}
			_, _ = in.Store.AddInboxHint(store.InboxHint{Project: in.Run.Project, Source: in.Run.Workflow, Code: "queue_parked", Args: args,
				Dedupe: fmt.Sprintf("queue:%d", in.Run.ID)}, in.Store.ProposalReviewers(in.Run.Project))
		}
		WatchProposalRates(in.Store, in.Run.Project)
	}
	return done("", "", result), nil
})

// TidyProposals does the work of the queue on one project: bundles and parks.
// With write false it only counts what it would do. It reads the payload of a
// result where it is still there; a result whose text went with the retention
// is judged by its age alone.
func TidyProposals(ctx context.Context, st *store.Store, project string, at time.Time, write bool) (QueueTally, error) {
	tally := QueueTally{Parked: map[string]int{}}
	results, err := st.OpenWorkflowResults(project)
	if err != nil {
		return tally, err
	}
	type entry struct {
		res    store.WorkflowResult
		r      Result
		parsed bool
	}
	var waiting []entry
	for _, res := range results {
		if res.ParkedAt != "" {
			continue
		}
		e := entry{res: res}
		if res.Payload != "" && json.Unmarshal([]byte(res.Payload), &e.r) == nil {
			e.parsed = true
		}
		waiting = append(waiting, e)
	}
	tally.Open = len(waiting)
	pr := map[int64]string{}
	subject := func(runID int64) string {
		if s, ok := pr[runID]; ok {
			return s
		}
		kind, id := st.WorkflowRunSubject(runID)
		s := ""
		if n, err := strconv.ParseInt(id, 10, 64); kind == "pr" && err == nil {
			s = st.PullRequestState(project, n)
		}
		pr[runID] = s
		return s
	}
	var left []entry
	for _, e := range waiting {
		if ctx.Err() != nil {
			return tally, ctx.Err()
		}
		reason := ""
		if e.res.RestoredAt == "" {
			reason = goneReason(st, project, e.r, e.parsed, subject(e.res.RunID))
			if reason == "" {
				if t, err := time.Parse(time.RFC3339, e.res.CreatedAt); err == nil && at.Sub(t) > ProposalOldAfter {
					reason = store.ParkOld
				}
			}
		}
		if reason == "" {
			left = append(left, e)
			continue
		}
		if write {
			if err := st.ParkWorkflowResult(e.res.ID, reason); err != nil {
				// Settled meanwhile (a person decided it): not ours any more.
				continue
			}
		}
		tally.Parked[reason]++
	}
	byObject := map[string][]entry{}
	for _, e := range left {
		if key := objectOf(e.r, e.parsed); key != "" {
			byObject[key] = append(byObject[key], e)
		}
	}
	for _, key := range slices.Sorted(func(yield func(string) bool) {
		for k := range byObject {
			if !yield(k) {
				return
			}
		}
	}) {
		group := byObject[key]
		if len(group) < 2 {
			continue
		}
		tally.Bundles++
		for _, e := range group {
			tally.Bundled++
			if write && e.res.Bundle != key {
				if err := st.SetWorkflowResultBundle(e.res.ID, key); err != nil {
					return tally, err
				}
			}
		}
	}
	tally.Unchanged = len(left)
	return tally, nil
}

// objectOf names what a proposal is about: the issue, the entry, the idea or the
// session. "" when it names nothing that another proposal could share.
func objectOf(r Result, ok bool) string {
	if !ok {
		return ""
	}
	switch {
	case r.KnowledgeID > 0:
		return fmt.Sprintf("KN-%d", r.KnowledgeID)
	case r.RequestID > 0:
		return fmt.Sprintf("REQ-%d", r.RequestID)
	case r.IdeaID > 0:
		return fmt.Sprintf("IDEA-%d", r.IdeaID)
	case r.PackageID > 0:
		return fmt.Sprintf("PKG-%d", r.PackageID)
	case r.Session != "":
		return "session:" + cut(r.Session, 12)
	}
	return ""
}

// goneReason is the reason a proposal has lost its evidence, "" when it has
// not. prState is the state of the pull request the run was about.
func goneReason(st *store.Store, project string, r Result, parsed bool, prState string) string {
	if prState == "closed" {
		return store.ParkPRDropped
	}
	if !parsed {
		return ""
	}
	closed := func(id int64) bool {
		if id <= 0 {
			return false
		}
		d, err := st.RequestByID(id)
		return err == nil && d.Request.Scope.Project == project && d.Request.State != "open"
	}
	switch r.Kind {
	case ResultCriterion, ResultCriterionMet, ResultRelation:
		if closed(r.RequestID) || (r.Kind == ResultRelation && closed(r.OtherID)) {
			return store.ParkIssueClosed
		}
	case ResultFollowUp:
		if len(r.Origins) > 0 && !slices.ContainsFunc(r.Origins, func(id int64) bool { return !closed(id) }) {
			return store.ParkIssueClosed
		}
	case ResultPainClose:
		d, err := st.PainByID(r.PainID)
		if err != nil || d.Project != project || (d.State != "active" && d.State != "mitigated") {
			return store.ParkEntryGone
		}
	case ResultKnowledgeRetire, ResultKnowledgePromote:
		k, err := st.KnowledgeByID(r.KnowledgeID)
		if err != nil || (k.Status != "active" && k.Status != "stale") {
			return store.ParkEntryGone
		}
	}
	if kind, ref := splitProof(r.Proof); kind == "file" && ref != "" && st.GhostPathGone(project, ref) {
		return store.ParkFileGone
	}
	return ""
}
