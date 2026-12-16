package workflow

import (
	"strconv"
	"time"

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

// intakePass is what one pass of the intake looks at: a merge or a push of a pull
// request (zero), an open package of the daily look (pkg), or the turns of the
// project's recent sessions that nothing with an intake ahead carries, of one
// owner group (unassigned and owner, REQ-881, AC-881.9), active since notBefore.
type intakePass struct {
	pkg        *requestdomain.Package
	unassigned bool
	owner      int64
	notBefore  time.Time
}

// unassignedSubject is the subject the daily look at unassigned turns keeps
// what it read under: one per project.
const unassignedSubject = "project"

// unassignedLookBack is how far back the daily look reads a session it never
// read before: a day and a half, so that a daily schedule that runs late loses
// nothing and the first look after the update does not read weeks.
const unassignedLookBack = 36 * time.Hour

// seenOf is what a run examined of each session: the number and the line of the
// last typed message it read.
func seenOf(sessions []SessionText) []store.CheckinSeen {
	var out []store.CheckinSeen
	for _, s := range sessions {
		if len(s.Messages) == 0 {
			continue
		}
		out = append(out, store.CheckinSeen{Session: s.Ref, Messages: s.number(len(s.Messages) - 1), Seq: s.LastSeq})
	}
	return out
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
	seen := seenOf(data.Sessions)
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
