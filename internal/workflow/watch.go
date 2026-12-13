package workflow

import (
	"fmt"
	"strconv"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// What the engine notices about its workflows and tells people (REQ-847): a
// monthly cap that is 80 percent used goes to the owners of the namespace, and
// a workflow of which people accept only a small part of the proposals gets a
// note to the people who decide in its project: pause it, or sharpen its
// instruction. Both are hints in the inbox. Nothing here switches anything off:
// the owner decides, KN-5670.

// rateWindow is how far back the acceptance rate looks.
const rateWindow = 60 * 24 * time.Hour

// watch runs after a run was recorded. It must never fail the run, so it
// swallows what goes wrong.
func (e *Engine) watch(run store.WorkflowRun, out store.WorkflowRunOutcome) {
	defer func() { _ = recover() }()
	if run.DryRun || out.State == store.RunSkipped || e.Store == nil {
		return
	}
	if out.CostUSD > 0 {
		if p, ok := e.Store.ProjectByRemote(run.Project); ok {
			WatchCaps(e.Store, p.OrgID)
		}
	}
	WatchProposalRates(e.Store, run.Project)
}

// WatchCaps tells the owners of a namespace once a month for each cap that has
// reached 80 percent: the owner's cap of the namespace and the caps of single
// workflows. It returns how many notes it wrote.
func WatchCaps(st *store.Store, orgID int64) int {
	return watchCapUsage(st, orgID, st.WorkflowCapUsage(orgID))
}

func watchCapUsage(st *store.Store, orgID int64, usage []store.CapUsage) int {
	owners := st.OrgOwnerAccounts(orgID)
	if len(owners) == 0 {
		return 0
	}
	month, n := store.MonthKey(), 0
	for _, c := range usage {
		if c.Limit <= 0 || c.Share() < store.CapWarnShare {
			continue
		}
		h := store.InboxHint{Source: "system", Code: "cap80", Subject: c.Workflow,
			Args:   []string{strconv.Itoa(int(c.Share() * 100)), fmt.Sprintf("%.2f", c.Spent), fmt.Sprintf("%.2f", c.Limit)},
			Dedupe: fmt.Sprintf("cap80:%d:%s:%s", orgID, c.Workflow, month)}
		if c.Workflow != "" {
			h.Code, h.Args = "cap80_workflow", append([]string{c.Workflow}, h.Args...)
		}
		if k, err := st.AddInboxHint(h, owners); err == nil {
			n += k
		}
	}
	return n
}

// WatchProposalRates suggests, once a month for each workflow, to pause it or
// sharpen its instruction when people accepted under ProposalLowRate of the
// proposals they judged, with at least ProposalMinJudged judged and
// ProposalMinJudgedRuns runs with a verdict. It returns how many notes it wrote.
func WatchProposalRates(st *store.Store, project string) int {
	since := time.Now().UTC().Add(-rateWindow).Format(time.RFC3339)
	stats, err := st.WorkflowProposalStats([]string{project}, since)
	if err != nil {
		return 0
	}
	n := 0
	for _, s := range stats {
		if !s.Low() {
			continue
		}
		h := store.InboxHint{Project: project, Source: "system", Code: "rate_low", Subject: s.Workflow,
			Args:   []string{s.Workflow, strconv.Itoa(int(s.Rate() * 100)), strconv.Itoa(s.Accepted), strconv.Itoa(s.Judged())},
			Dedupe: fmt.Sprintf("rate:%s:%s:%s", project, s.Workflow, store.MonthKey())}
		if k, err := st.AddInboxHint(h, st.ProposalReviewers(project)); err == nil {
			n += k
		}
	}
	return n
}
