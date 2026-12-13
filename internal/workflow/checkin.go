package workflow

import (
	"strconv"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The check-ins and the owners of private sessions, as the intake meets them
// (REQ-833). Both are about one run reading the sessions of a pull request or
// package: what it examined is remembered per session for the next look, and
// the sessions that were not shared are marked with their owners.

// checkinSubject names what a look at an open pull request or package is kept
// for: the pull request (also when a package carries it), else the package.
func checkinSubject(ev store.WorkflowEvent, pkg *requestdomain.Package) (kind, id string) {
	switch {
	case pkg != nil && pkg.PR > 0:
		return store.CheckinPR, strconv.FormatInt(pkg.PR, 10)
	case pkg != nil:
		return store.CheckinPackage, strconv.FormatInt(pkg.ID, 10)
	case ev.SubjectKind == "pr":
		return store.CheckinPR, ev.SubjectID
	}
	return "", ""
}

// privateOwners are the sessions that were not shared, with their owners
// (-1 for a private session whose owner is unknown: nobody reads it).
func privateOwners(sessions []SessionText) map[string]int64 {
	owners := map[string]int64{}
	for _, s := range sessions {
		if s.Private {
			owner := s.Owner
			if owner <= 0 {
				owner = -1
			}
			owners[s.Ref] = owner
		}
	}
	return owners
}

// recordCheckin carries the note of a pull request or package forward by this
// look: what it examined of each session, and what it found, summed per owner
// of the private sessions so that a viewer is told only what they may read.
func recordCheckin(st *store.Store, run store.WorkflowRun, kind, id string, data *Data) error {
	var seen []store.CheckinSeen
	for _, s := range data.Sessions {
		seen = append(seen, store.CheckinSeen{Session: s.Ref, Messages: s.First + len(s.Messages)})
	}
	totals := map[int64]*store.WorkflowBalance{}
	for _, b := range data.Balances {
		if totals[b.Owner] == nil {
			totals[b.Owner] = &store.WorkflowBalance{}
		}
		totals[b.Owner].Add(b)
	}
	if len(totals) == 0 {
		totals[0] = &store.WorkflowBalance{}
	}
	for owner, t := range totals {
		if err := st.RecordWorkflowCheckin(store.WorkflowCheckinInput{Project: run.Project, SubjectKind: kind, SubjectID: id, RunID: run.ID, Seen: seen, Owner: owner,
			Captured: t.Captured + t.Partial, Done: t.Done, New: t.New()}); err != nil {
			return err
		}
		seen = nil
	}
	return nil
}

// mergeBalances sums the rows of one session that several passes produced.
func mergeBalances(rows []store.WorkflowBalance) []store.WorkflowBalance {
	var out []store.WorkflowBalance
	at := map[string]int{}
	for _, b := range rows {
		if i, ok := at[b.Session]; ok {
			out[i].Add(b)
			continue
		}
		at[b.Session] = len(out)
		out = append(out, b)
	}
	return out
}
