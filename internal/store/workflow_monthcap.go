package store

import "strconv"

// The month's budget of a workflow (REQ-881, AC-881.8). The proxy checks every
// model call against the caps, but a run that starts after the month's budget
// is gone would still assemble its inputs, ask for a route and only then end
// (as failed where the call merely did not fit, as budget where it was used up
// for good). The dispatcher and the executor ask here first, so that such a run
// is never started and shows as "budget" with the cap as reason.

// MonthCap is the month's budget of one workflow with what was settled against
// it this month. Limit is 0 when the workflow has no cap of its own.
type MonthCap struct {
	Limit, Spent float64
	// Used: settled calls have reached the limit. Open reservations do not count,
	// as in the proxy (aiCapLine.reached): what other runs have open may still be
	// released.
	Used bool
}

// workflowMonthLimit is the cap of a workflow for the month: the lower of the cap
// set in the settings of its owner and the budget in its file, as aiCapsFor
// applies it to a call.
func workflowMonthLimit(q rowQuerier, orgID int64, project, workflow string) float64 {
	if workflow == "" {
		return 0
	}
	var set, inFile float64
	_ = q.QueryRow(`SELECT month_usd FROM ai_caps WHERE org_id=? AND workflow=?`, orgID, workflow).Scan(&set)
	if project != "" {
		_ = q.QueryRow(`SELECT month_usd FROM workflow_defs WHERE project=? AND name=?`, project, workflow).Scan(&inFile)
	}
	return tighterCap(set, inFile)
}

func workflowMonthCapOf(q rowQuerier, orgID int64, project, workflow string) MonthCap {
	limit := workflowMonthLimit(q, orgID, project, workflow)
	if limit <= 0 {
		return MonthCap{}
	}
	spent := aiSum(q, `org_id=? AND workflow=? AND created_at>=? AND status<>`+strconv.Itoa(aiCallPending), orgID, workflow, aiMonthStart())
	return MonthCap{Limit: limit, Spent: spent, Used: spent >= limit}
}

// WorkflowMonthCap is the month's budget of a workflow and what is spent of it.
func (s *Store) WorkflowMonthCap(orgID int64, project, workflow string) MonthCap {
	if s.reader != nil {
		return s.reader.WorkflowMonthCap(orgID, project, workflow)
	}
	return workflowMonthCapOf(s.db, orgID, project, workflow)
}
