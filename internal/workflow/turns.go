package workflow

import (
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/sessionturns"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The turns of the sessions a run reads (REQ-881). A session is often days long
// and works on many pull requests; a workflow about one pull request reads only
// the turns that worked on it: a typed message plus everything until the next,
// assigned by evidence inside the turn (internal/sessionturns, git events of the
// session from the store). A turn whose evidence leads to nothing that still has
// an intake ahead (no evidence, a merged or closed pull request, an issue in no
// open package) is read by the daily look of the project, once (AC-881.9).

// Bounds of reading one session for its turns. A longer session is read from its
// newest end: the turns cut are the oldest, never the ones a run is about.
// Variables so that a test can lower them.
var (
	turnsPageSize    = 2000
	maxSessionChunks = 60_000
	maxSessionBytes  = 64 << 20
)

const (
	// maxTurnChunks and maxTurnBytes bound the lines of the turns a run picked,
	// read again for the changes and the reports of sub-agents.
	maxTurnChunks = 20_000
	maxTurnBytes  = 16 << 20
	// maxCachedSessions bounds the sessions whose turns a server keeps.
	maxCachedSessions = 64
)

// TurnCache keeps the turns of sessions between the runs of a server: the steps
// of one merge (intake, review scope, knowledge) and the review of each push read
// the same sessions, and cutting a long one into turns parses every line. An
// entry holds the turns only, no lines, and is valid while the session has no
// newer line.
type TurnCache struct {
	mu      sync.Mutex
	entries map[int64]*turnEntry
	tick    int64
}

type turnEntry struct {
	last  int // the last line of the session when it was cut
	first int // the first line read: above the first line when the session was too long
	turns []sessionturns.Turn
	used  int64
}

// NewTurnCache is an empty cache.
func NewTurnCache() *TurnCache { return &TurnCache{entries: map[int64]*turnEntry{}} }

func (c *TurnCache) get(id int64, last int) (*turnEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[id]
	if !ok || e.last != last {
		return nil, false
	}
	c.tick++
	e.used = c.tick
	return e, true
}

func (c *TurnCache) put(id int64, e *turnEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[id]; !ok && len(c.entries) >= maxCachedSessions {
		var oldest int64
		var at int64 = -1
		for k, v := range c.entries {
			if at < 0 || v.used < at {
				oldest, at = k, v.used
			}
		}
		delete(c.entries, oldest)
	}
	c.tick++
	e.used = c.tick
	c.entries[id] = e
}

// sessionTurns is a session cut into turns, with the git events of the session
// in them.
type sessionTurns struct {
	id    int64
	first int
	turns []sessionturns.Turn
}

// chunksOf reads the lines of the given turns again, in order, within bounds:
// the cache keeps no lines, and only the turns a run picked need theirs.
func (a *assembler) chunksOf(s *sessionTurns, turns []sessionturns.Turn) []store.Chunk {
	var out []store.Chunk
	size := 0
	for _, t := range turns {
		for from := max(t.Seq, s.first); from < t.End; {
			if len(out) >= maxTurnChunks || size >= maxTurnBytes {
				return out
			}
			page, err := a.st.ReadSession(s.id, from, turnsPageSize)
			if err != nil {
				a.errs = append(a.errs, "session: "+err.Error())
				return out
			}
			for _, c := range page {
				if c.Seq >= t.End {
					break
				}
				out = append(out, c)
				size += len(c.Raw)
			}
			if len(page) < turnsPageSize || page[len(page)-1].Seq >= t.End {
				break
			}
			from = page[len(page)-1].Seq + 1
		}
	}
	return out
}

// turnsOf cuts a session into turns, once per run, and from the server's cache
// while the session has no newer line.
func (a *assembler) turnsOf(sess store.Session) *sessionTurns {
	if a.turnMemo == nil {
		a.turnMemo = map[int64]*sessionTurns{}
	}
	if t, ok := a.turnMemo[sess.ID]; ok {
		return t
	}
	if a.turnCache == nil {
		a.turnCache = NewTurnCache()
	}
	st := &sessionTurns{id: sess.ID}
	last, err := a.st.SessionLastSeq(sess.ID)
	if err != nil {
		a.errs = append(a.errs, "session: "+err.Error())
	}
	e, ok := a.turnCache.get(sess.ID, last)
	if !ok {
		e = a.cutSession(sess, last)
		if err == nil {
			a.turnCache.put(sess.ID, e)
		}
	}
	st.first = e.first
	// The cached turns stay as they were cut: the git events of the session are
	// added to a copy (their signals are clipped, so adding reallocates).
	st.turns = slices.Clone(e.turns)
	if lines, err := a.st.SessionLinePRs(sess.Scope.Project, sess.ID); err != nil {
		a.errs = append(a.errs, "git events of the session: "+err.Error())
	} else {
		var git []sessionturns.GitSignal
		for _, l := range lines {
			git = append(git, sessionturns.GitSignal{Seq: l.Seq, PR: l.PR})
		}
		sessionturns.AddGit(st.turns, git)
	}
	a.turnMemo[sess.ID] = st
	return st
}

// cutSession reads a session from its newest line back, at most maxSessionChunks
// lines and about maxSessionBytes, and cuts it into turns. In a session longer
// than that, the oldest turns are left out and the messages are numbered from
// the first one read.
func (a *assembler) cutSession(sess store.Session, last int) *turnEntry {
	e := &turnEntry{last: last}
	var pages [][]store.Chunk
	lines, size := 0, 0
	for before := last + 1; lines < maxSessionChunks && size < maxSessionBytes; {
		page, err := a.st.ReadSessionBefore(sess.ID, before, min(turnsPageSize, maxSessionChunks-lines))
		if err != nil {
			a.errs = append(a.errs, "session: "+err.Error())
			break
		}
		if len(page) == 0 {
			break
		}
		pages = append(pages, page)
		lines += len(page)
		for _, c := range page {
			size += len(c.Raw)
		}
		before = page[0].Seq
		if before <= 0 {
			break
		}
	}
	chunks := make([]store.Chunk, 0, lines)
	for i := len(pages) - 1; i >= 0; i-- {
		chunks = append(chunks, pages[i]...)
	}
	if len(chunks) > 0 {
		e.first = chunks[0].Seq
	}
	e.turns = sessionturns.Segment(sess.Harness, sess.Scope.Project, chunks)
	for i := range e.turns {
		e.turns[i].Signals = slices.Clip(e.turns[i].Signals)
	}
	return e
}

// turnTarget is what a turn has to have worked on to belong to the run: the pull
// request, its package or one of the package's issues.
type turnTarget struct {
	pr      int64
	pkg     int64
	members map[int64]bool
}

// target is what the turns of this run must have worked on.
func (a *assembler) target() turnTarget {
	if a.targetSet {
		return a.turnTarget
	}
	a.targetSet = true
	t := turnTarget{members: map[int64]bool{}}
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

// turnPick is a turn a run reads, and for the daily look the subjects whose
// reading it stands for (store.SeenKey): a run about such a subject later knows
// that the turn was read.
type turnPick struct {
	sessionturns.Turn
	subjects []string
}

// assignedTurns are the turns of a session with a typed message that the run
// reads, in order: for a run about a pull request or package the turns that
// worked on it, after the line a run about the same subject examined last
// (after; -1 reads all) and, without such a line, not older than notBefore
// (zero: no bound). For the daily look see dailyTurn. A message typed again
// with the same words after the same answer (a scheduled prompt) counts once;
// the same short answer to another proposal ("ja" twice) is another message.
func (a *assembler) assignedTurns(st *sessionTurns, ref string, after int, notBefore time.Time) []turnPick {
	var seen store.SessionReadState
	if a.unassigned {
		seen = a.st.WorkflowSeenOfSession(a.run.Project, ref)
	}
	target := turnTarget{}
	if !a.unassigned {
		target = a.target()
	}
	var out []turnPick
	said := map[[2]string]bool{}
	for _, t := range st.turns {
		if t.N == 0 || t.Message == "" {
			continue
		}
		var subjects []string
		if a.unassigned {
			var ok bool
			if subjects, ok = a.dailyTurn(t, seen, after, notBefore); !ok {
				continue
			}
		} else {
			if t.Seq <= after || !target.belongs(t) {
				continue
			}
			if after < 0 && !notBefore.IsZero() && (t.At.IsZero() || t.At.Before(notBefore)) {
				continue
			}
		}
		key := [2]string{t.Message, t.Previous}
		if said[key] {
			continue
		}
		said[key] = true
		out = append(out, turnPick{Turn: t, subjects: subjects})
	}
	return out
}

// dailyTurn decides whether the daily look reads a turn (REQ-881, AC-881.9): a
// turn that something with an intake ahead carries (an open pull request, an
// open package, an issue of an open package) waits for that intake. Of the rest,
// a turn without evidence (or with an issue in no package) is read once, after
// the line the daily look read last (after) or, for a session it never read,
// back to notBefore. A turn whose pull request or package is closed is read
// unless a run about one of them read it already, back to the first look at the
// session; subjects are where its reading is recorded.
func (a *assembler) dailyTurn(t sessionturns.Turn, seen store.SessionReadState, after int, notBefore time.Time) ([]string, bool) {
	subjects, ahead := a.turnSubjects(t)
	if ahead {
		return nil, false
	}
	if len(subjects) == 0 {
		if after >= 0 {
			return nil, t.Seq > after
		}
		return nil, notBefore.IsZero() || (!t.At.IsZero() && !t.At.Before(notBefore))
	}
	for _, s := range subjects {
		if seq, ok := seen.Seq[s]; ok && seq >= t.Seq {
			return nil, false
		}
	}
	// Back to the first look at the session, or to this look's window when that
	// reaches further back.
	floor := notBefore
	if first, err := time.Parse(time.RFC3339Nano, seen.FirstAt); err == nil && !floor.IsZero() && first.Add(-unassignedLookBack).Before(floor) {
		floor = first.Add(-unassignedLookBack)
	}
	if !floor.IsZero() && (t.At.IsZero() || t.At.Before(floor)) {
		return nil, false
	}
	return subjects, true
}

// turnSubjects are the subjects of the intake a turn's evidence leads to, as
// check-in keys, and whether one of them still has an intake ahead.
func (a *assembler) turnSubjects(t sessionturns.Turn) (subjects []string, ahead bool) {
	add := func(key string) {
		if !slices.Contains(subjects, key) {
			subjects = append(subjects, key)
		}
	}
	for _, pr := range t.PRs() {
		add(store.SeenKey(store.CheckinPR, strconv.FormatInt(pr, 10)))
		if a.prState(pr) == "open" {
			ahead = true
		}
	}
	pkgs := t.Packages()
	for _, r := range t.Requests() {
		for _, p := range a.requestPackages(r) {
			if !slices.Contains(pkgs, p) {
				pkgs = append(pkgs, p)
			}
		}
	}
	for _, id := range pkgs {
		p, ok := a.packageOf(id)
		if !ok {
			continue
		}
		if p.PR > 0 {
			add(store.SeenKey(store.CheckinPR, strconv.FormatInt(p.PR, 10)))
		} else {
			add(store.SeenKey(store.CheckinPackage, strconv.FormatInt(p.ID, 10)))
		}
		if p.State == "open" || (p.PR > 0 && a.prState(p.PR) == "open") {
			ahead = true
		}
	}
	return subjects, ahead
}

// prState is the state of a pull request of the project, once per run.
func (a *assembler) prState(n int64) string {
	if a.prStates == nil {
		a.prStates = map[int64]string{}
	}
	if s, ok := a.prStates[n]; ok {
		return s
	}
	s := a.st.PullRequestState(a.run.Project, n)
	a.prStates[n] = s
	return s
}

// requestPackages are the packages an issue belongs to, once per run.
func (a *assembler) requestPackages(id int64) []int64 {
	if a.reqPackages == nil {
		a.reqPackages = map[int64][]int64{}
	}
	if ids, ok := a.reqPackages[id]; ok {
		return ids
	}
	var ids []int64
	if list, err := a.st.PackagesOfRequest(id); err == nil {
		for _, p := range list {
			if a.packages == nil {
				a.packages = map[int64]packageState{}
			}
			a.packages[p.ID] = packageState{ID: p.ID, PR: p.PR, State: p.State, ok: true}
			ids = append(ids, p.ID)
		}
	}
	a.reqPackages[id] = ids
	return ids
}

type packageState struct {
	ID, PR int64
	State  string
	ok     bool
}

// packageOf is a package by number, once per run.
func (a *assembler) packageOf(id int64) (packageState, bool) {
	if a.packages == nil {
		a.packages = map[int64]packageState{}
	}
	if p, ok := a.packages[id]; ok {
		return p, p.ok
	}
	p := packageState{ID: id}
	if d, err := a.st.PackageByID(id); err == nil {
		p = packageState{ID: id, PR: d.Package.PR, State: d.Package.State, ok: true}
	}
	a.packages[id] = p
	return p, p.ok
}

// turnsWith are the turns of a session that worked on what the run is about,
// typed message or not (the work before the first message counts too): what a
// session recorded counts for the pull request only from these (AC-881.5). The
// daily look has no subject of its own; for it these are the turns it read.
func (a *assembler) turnsWith(st *sessionTurns) []sessionturns.Turn {
	if a.unassigned {
		return nil
	}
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
