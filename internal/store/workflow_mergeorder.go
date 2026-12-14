package store

import (
	"database/sql"
	"slices"
	"sort"
	"strings"
)

// The merge as one ordered run (REQ-846, KN-5670): the blocks that hang on
// pr.merged run one after the other in a fixed order, so that a later one can
// read what the earlier ones proposed and one budget can be kept per merge.
// The executor takes queued runs oldest first, so the order is the order in
// which the dispatcher creates the runs of one event.

// MergeSteps are the blocks of a merge, in the order they run. The old name of
// the intake (ghosttree/pr-wishes) takes the place of the intake.
var MergeSteps = []string{
	"ghosttree/package-close",
	"ghosttree/branch-knowledge",
	"ghosttree/pr-knowledge",
	"ghosttree/intake",
	"ghosttree/chronicle",
}

// MergeStepRank is the place of a block (as "ghosttree/intake" or
// "ghosttree/intake@v1") in the merge: 1 for the first. 0 says it is no step.
func MergeStepRank(uses string) int {
	name, _, _ := strings.Cut(strings.TrimSpace(uses), "@")
	if name == "ghosttree/pr-wishes" {
		name = "ghosttree/intake"
	}
	if i := slices.Index(MergeSteps, name); i >= 0 {
		return i + 1
	}
	return 0
}

// SkipMergeBudget is the reason a run ends in the state budget because the
// merge it belongs to has used up its budget (the cap of the merge, not of one
// run): the step did not call a model.
const SkipMergeBudget = "cap.merge"

// workflowUsesTx is the block a workflow of a project uses: the name itself
// for a trigger that names a block directly, else what its definition says.
func workflowUsesTx(tx *sql.Tx, project, workflow string) string {
	if strings.Contains(workflow, "/") {
		return workflow
	}
	var uses string
	if err := tx.QueryRow(`SELECT uses FROM workflow_defs WHERE project=? AND name=?`, project, workflow).Scan(&uses); err != nil {
		return ""
	}
	return uses
}

// orderMergeTriggers puts the triggers of a merge in the order of the steps.
// What is no step comes after them, in the order it had.
func orderMergeTriggers(tx *sql.Tx, ev WorkflowEvent, ts []WorkflowTrigger) []WorkflowTrigger {
	if ev.Kind != EventPRMerged || len(ts) < 2 {
		return ts
	}
	rank := map[int64]int{}
	for _, t := range ts {
		r := MergeStepRank(workflowUsesTx(tx, t.Project, t.Workflow))
		if r == 0 {
			r = len(MergeSteps) + 1
		}
		rank[t.ID] = r
	}
	out := slices.Clone(ts)
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].ID] < rank[out[j].ID] })
	return out
}

// WorkflowEventCost is what the runs of an event that ran before the given
// run cost, in USD, as the model proxy booked it (ai_calls): also a run that
// was interrupted or failed after calls were booked. A run without booked calls
// counts with the cost on the run. Dry runs do not count: they are a person's
// test. A model without a price books 0, so no budget in dollars stops it.
func (s *Store) WorkflowEventCost(eventID, beforeRun int64) float64 {
	if s.reader != nil {
		return s.reader.WorkflowEventCost(eventID, beforeRun)
	}
	var sum sql.NullFloat64
	if err := s.db.QueryRow(`SELECT SUM(MAX(r.cost_usd, COALESCE(c.s,0))) FROM workflow_runs r
		LEFT JOIN (SELECT run_id, SUM(cost_usd) s FROM ai_calls GROUP BY run_id) c ON c.run_id=r.id
		WHERE r.event_id=? AND r.id<? AND r.dry_run=0`, eventID, beforeRun).Scan(&sum); err != nil {
		return 0
	}
	return sum.Float64
}

// MergeEventOf is the event of the real merge of a pull request (the one the
// server wrote when GitHub reported it), 0 when there is none. A run started by
// hand against a merged pull request has an event of its own; the budget and the
// earlier steps of the merge belong to the real one.
func (s *Store) MergeEventOf(project, pr string) int64 {
	if s.reader != nil {
		return s.reader.MergeEventOf(project, pr)
	}
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM workflow_events WHERE kind=? AND project=? AND subject_kind='pr' AND subject_id=? AND origin_kind=? ORDER BY id LIMIT 1`,
		EventPRMerged, project, pr, OriginSystem).Scan(&id); err != nil {
		return 0
	}
	return id
}

// WorkflowResultsBefore are the results the earlier runs of the same event
// wrote, oldest first, whatever their state and owner: the caller decides what
// it may show (a result of a private session is shown to nobody else).
func (s *Store) WorkflowResultsBefore(eventID, beforeRun int64) ([]WorkflowResult, error) {
	if s.reader != nil {
		return s.reader.WorkflowResultsBefore(eventID, beforeRun)
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT `+workflowResultCols+` FROM workflow_run_results WHERE run_id IN
		(SELECT id FROM workflow_runs WHERE event_id=? AND id<? AND dry_run=0) ORDER BY id`, eventID, beforeRun)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkflowResult
	for rows.Next() {
		w, err := scanWorkflowResult(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
