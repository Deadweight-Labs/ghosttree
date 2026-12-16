package workflow

import (
	"slices"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/sessionturns"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The turns of the sessions a run reads (REQ-881). A session is often days long
// and works on many pull requests; a workflow about one pull request reads only
// the turns that worked on it: a typed message plus everything until the next,
// assigned by evidence inside the turn (internal/sessionturns, git events of the
// session from the store). A turn without evidence belongs to no pull request;
// the daily look of the project reads those once (AC-881.9).

// Bounds of reading one session's transcript for its turns.
const (
	turnsPageSize    = 2000
	maxSessionChunks = 60_000
)

// sessionTurns is a session cut into turns, with its lines.
type sessionTurns struct {
	chunks []store.Chunk
	turns  []sessionturns.Turn
}

// chunksOf are the lines of the given turns, in order.
func (s *sessionTurns) chunksOf(turns []sessionturns.Turn) []store.Chunk {
	var out []store.Chunk
	for _, c := range s.chunks {
		if slices.ContainsFunc(turns, func(t sessionturns.Turn) bool { return t.Contains(c.Seq) }) {
			out = append(out, c)
		}
	}
	return out
}

// turnsOf reads a session whole and cuts it into turns, once per run.
func (a *assembler) turnsOf(sess store.Session) *sessionTurns {
	if a.turnCache == nil {
		a.turnCache = map[int64]*sessionTurns{}
	}
	if t, ok := a.turnCache[sess.ID]; ok {
		return t
	}
	st := &sessionTurns{}
	for from := 0; len(st.chunks) < maxSessionChunks; {
		page, err := a.st.ReadSession(sess.ID, from, turnsPageSize)
		if err != nil {
			a.errs = append(a.errs, "session: "+err.Error())
			break
		}
		st.chunks = append(st.chunks, page...)
		if len(page) < turnsPageSize {
			break
		}
		from = page[len(page)-1].Seq + 1
	}
	st.turns = sessionturns.Segment(sess.Harness, sess.Scope.Project, st.chunks)
	if lines, err := a.st.SessionLinePRs(sess.Scope.Project, sess.ID); err != nil {
		a.errs = append(a.errs, "git events of the session: "+err.Error())
	} else {
		var git []sessionturns.GitSignal
		for _, l := range lines {
			git = append(git, sessionturns.GitSignal{Seq: l.Seq, PR: l.PR})
		}
		sessionturns.AddGit(st.turns, git)
	}
	a.turnCache[sess.ID] = st
	return st
}

// turnTarget is what a turn has to have worked on to belong to the run: the pull
// request, its package or one of the package's issues; or, for the daily look at
// what nothing carries, no evidence at all.
type turnTarget struct {
	pr         int64
	pkg        int64
	members    map[int64]bool
	unassigned bool
}

// target is what the turns of this run must have worked on.
func (a *assembler) target() turnTarget {
	if a.targetSet {
		return a.turnTarget
	}
	a.targetSet = true
	t := turnTarget{members: map[int64]bool{}, unassigned: a.unassigned}
	if t.unassigned {
		a.turnTarget = t
		return t
	}
	if pr := a.pr(); pr != nil {
		t.pr = pr.Number
	}
	var pkgID int64
	switch {
	case a.pkg != nil:
		pkgID = a.pkg.ID
	case t.pr > 0:
		if p, ok := a.st.WorkPackageOfPR(a.run.Project, t.pr); ok {
			pkgID = p.ID
		}
	}
	if pkgID > 0 {
		t.pkg = pkgID
		if d, err := a.st.PackageByID(pkgID); err == nil {
			for _, m := range d.Members {
				t.members[m.RequestID] = true
			}
		}
	}
	a.turnTarget = t
	return t
}

// belongs says whether a turn worked on what the run is about.
func (t turnTarget) belongs(turn sessionturns.Turn) bool {
	if t.unassigned {
		return turn.Unassigned()
	}
	if t.pr > 0 && slices.Contains(turn.PRs(), t.pr) {
		return true
	}
	if t.pkg > 0 && slices.Contains(turn.Packages(), t.pkg) {
		return true
	}
	for _, r := range turn.Requests() {
		if t.members[r] {
			return true
		}
	}
	return false
}

// assignedTurns are the turns of a session that worked on what the run is
// about, with a typed message, after the line a run about the same subject
// examined last (after; -1 reads all) and, without such a line, not older than
// notBefore (zero: no bound). A message typed again with the same words (a
// scheduled prompt) counts once.
func (a *assembler) assignedTurns(st *sessionTurns, after int, notBefore time.Time) []sessionturns.Turn {
	target := a.target()
	var out []sessionturns.Turn
	said := map[string]bool{}
	for _, t := range st.turns {
		if t.N == 0 || t.Message == "" || said[t.Message] {
			continue
		}
		said[t.Message] = true
		if t.Seq <= after || !target.belongs(t) {
			continue
		}
		if after < 0 && !notBefore.IsZero() && (t.At.IsZero() || t.At.Before(notBefore)) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// turnsWith are the turns of a session that worked on what the run is about,
// typed message or not (the work before the first message counts too): what a
// session recorded counts for the pull request only from these (AC-881.5).
func (a *assembler) turnsWith(st *sessionTurns) []sessionturns.Turn {
	target := a.target()
	var out []sessionturns.Turn
	for _, t := range st.turns {
		if target.belongs(t) {
			out = append(out, t)
		}
	}
	return out
}

// inTurns says whether a time lies inside one of the turns: from the typed
// message to the next one. turns are in the order of the session, all.
func inTurns(all []sessionturns.Turn, picked []sessionturns.Turn, at time.Time) bool {
	if at.IsZero() {
		return false
	}
	for i, t := range all {
		if !slices.ContainsFunc(picked, func(p sessionturns.Turn) bool { return p.Seq == t.Seq }) {
			continue
		}
		start := t.At
		if t.N == 0 {
			start = time.Time{}
		}
		if !start.IsZero() && at.Before(start) {
			continue
		}
		// The turn ends where the next one with a known time starts.
		var end time.Time
		for _, n := range all[i+1:] {
			if !n.At.IsZero() {
				end = n.At
				break
			}
		}
		if (start.IsZero() && t.N != 0) || (!end.IsZero() && !at.Before(end)) {
			continue
		}
		return true
	}
	return false
}

// prKnowledge is the pull request with the entries written on it as a workflow
// reads them (REQ-881, AC-881.5): what its anchor or its branch carries, and of
// what a linked session wrote, only what it wrote in a turn that worked on the
// pull request. A session that worked on many pull requests over days would
// otherwise bring every entry of its days.
func (a *assembler) prKnowledge() *store.WorkflowPR {
	pr := a.pr()
	if pr == nil || a.loaded["pr_knowledge"] {
		return pr
	}
	a.loaded["pr_knowledge"] = true
	var sessions map[int64]store.Session
	kept := pr.Knowledge[:0]
	for _, k := range pr.Knowledge {
		if k.Via != store.PRKnowledgeSession {
			kept = append(kept, k)
			continue
		}
		if sessions == nil {
			var err error
			if sessions, err = a.st.SessionsWithOwners(pr.Sessions); err != nil {
				a.errs = append(a.errs, "sessions: "+err.Error())
				sessions = map[int64]store.Session{}
			}
		}
		sess, ok := sessions[k.SessionID]
		if !ok {
			if s, err := a.st.SessionByID(k.SessionID); err == nil {
				sess, ok = s, true
			}
		}
		if !ok {
			continue
		}
		st := a.turnsOf(sess)
		at, _ := time.Parse(time.RFC3339Nano, k.CreatedAt)
		if inTurns(st.turns, a.turnsWith(st), at) {
			kept = append(kept, k)
		}
	}
	pr.Knowledge = kept
	return pr
}
