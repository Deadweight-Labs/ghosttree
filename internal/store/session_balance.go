package store

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// The balance of a session (REQ-167) and its outcome signal (REQ-85): what a
// session changed, derived from rows of the database, and a coarse signal
// computed from the same rows. Nothing here asks a model and nothing here says
// that a goal was reached: whether work is done is for a person (KN-5670 a).
// Every number of the balance is the length of a list of rows the caller gets
// next to it, so a number can always be resolved to what it counts.

// Outcome kinds. There is deliberately no "reached" and no "failed": a session
// whose last turn ended cleanly but changed nothing is "empty", not a success.
const (
	// OutcomeOpen: work of the session on a request was left active or paused.
	OutcomeOpen = "open"
	// OutcomeChanged: the session left rows behind (knowledge, criteria, issues,
	// ideas, pains, commits) and no work stays open.
	OutcomeChanged = "changed"
	// OutcomeEmpty: nothing in ledger, knowledge or git points at the session.
	OutcomeEmpty = "empty"
	// OutcomeUnknown: the viewer may not read the transcript, so the commits are
	// hidden from them and "empty" would not be true. It depends on the viewer's
	// right only, never on a hidden row.
	OutcomeUnknown = "unknown"
)

// balanceActivityMax bounds the list of ledger activity rows of a balance.
const balanceActivityMax = 200

// narrativeMax bounds the one connecting sentence, in runes.
const narrativeMax = 280

// derivedSentenceMarker is the line of a derived handover (workflow between.go)
// that carries the sentence of the small model.
const derivedSentenceMarker = "Summary (small model, derived, may be wrong): "

// derivedHandoverMarker starts every handover that a workflow wrote.
const derivedHandoverMarker = "Derived handover"

// BalanceWork is a work assignment of the session.
type BalanceWork struct {
	WorkID, RequestID int64
	Role, State       string
	StartedAt         string
	EndedAt           string
	Summary           string
}

// BalanceActivity is a row of the ledger of a request that names the session.
type BalanceActivity struct {
	ID, RequestID int64
	Kind, At      string
}

// BalanceNarrative is the connecting sentence of a session on one request. It is
// the only part of the balance that is told and not derived; Derived says that a
// workflow wrote it from facts (a small model) and not the agent.
type BalanceNarrative struct {
	WorkID, RequestID int64
	Text              string
	Derived           bool
}

// SessionBalance is what a session changed. Each count is the length of the list
// beside it. Activity keeps the newest balanceActivityMax visible rows;
// ActivityCut says the list was cut, without telling how many rows were left out.
type SessionBalance struct {
	Knowledge   []SessionKnowledgeEntry
	Criteria    []SessionCriterion
	Requests    []SessionRequest
	Ideas       []SessionIdea
	Pains       []SessionPain
	Work        []BalanceWork
	Activity    []BalanceActivity
	ActivityCut bool
	Commits     []SessionCommitRow
	Narrative   []BalanceNarrative
}

// Facts is how many rows the session left that count as a change: knowledge,
// criteria, issues, ideas, pains and commits. Ledger activity and work
// assignments are not a change; they only tell where the session was.
func (b SessionBalance) Facts() int {
	return len(b.Knowledge) + len(b.Criteria) + len(b.Requests) + len(b.Ideas) + len(b.Pains) + len(b.Commits)
}

// Empty says the session changed nothing. It is an honest answer, not a missing
// one (REQ-167): a session that only read has an empty balance.
func (b SessionBalance) Empty() bool { return b.Facts() == 0 }

// OpenWork lists the work assignments the session left active or paused.
func (b SessionBalance) OpenWork() []BalanceWork {
	var out []BalanceWork
	for _, w := range b.Work {
		if w.State == "active" || w.State == "paused" {
			out = append(out, w)
		}
	}
	return out
}

// Outcome is the derived signal of the balance. The rows behind it are the
// balance itself; the signal adds no information of its own.
func (b SessionBalance) Outcome() string {
	switch {
	case len(b.OpenWork()) > 0:
		return OutcomeOpen
	case !b.Empty():
		return OutcomeChanged
	}
	return OutcomeEmpty
}

// SessionBalanceRaw reads the balance of a session without any check for a
// viewer; the access rules are applied by ProjectAccess.SessionBalance.
func (s *Store) SessionBalanceRaw(sess Session) (SessionBalance, error) {
	if s.reader != nil {
		return s.reader.SessionBalanceRaw(sess)
	}
	var b SessionBalance
	if sess.ID <= 0 {
		return b, nil
	}
	res, err := s.SessionResults(sess)
	if err != nil {
		return b, err
	}
	b.Knowledge, b.Criteria, b.Requests, b.Ideas, b.Pains = res.Knowledge, res.Criteria, res.Requests, res.Ideas, res.Pains

	rows, err := s.db.QueryContext(s.ctx(), `SELECT id, request_id, role, state, started_at, ended_at, summary FROM request_work WHERE session_id=? ORDER BY id`, sess.ID)
	if err != nil {
		return b, err
	}
	for rows.Next() {
		var w BalanceWork
		if err := rows.Scan(&w.WorkID, &w.RequestID, &w.Role, &w.State, &w.StartedAt, &w.EndedAt, &w.Summary); err != nil {
			rows.Close()
			return b, err
		}
		b.Work = append(b.Work, w)
		if n, ok := narrativeOf(w); ok {
			b.Narrative = append(b.Narrative, n)
		}
	}
	if err := closeRows(rows); err != nil {
		return b, err
	}

	rows, err = s.db.QueryContext(s.ctx(), `SELECT id, request_id, kind, created_at FROM request_activity WHERE session_id=? ORDER BY id DESC`, sess.ID)
	if err != nil {
		return b, err
	}
	for rows.Next() {
		var a BalanceActivity
		if err := rows.Scan(&a.ID, &a.RequestID, &a.Kind, &a.At); err != nil {
			rows.Close()
			return b, err
		}
		b.Activity = append(b.Activity, a)
	}
	if err := closeRows(rows); err != nil {
		return b, err
	}

	b.Commits, err = s.SessionCommits(sess.ID)
	return b, err
}

// narrativeOf takes the connecting sentence out of the summary of a work
// assignment. A derived handover contributes only the sentence of the model (its
// facts are the balance); a summary the agent wrote is told as it is, cut to one
// short passage.
func narrativeOf(w BalanceWork) (BalanceNarrative, bool) {
	text := strings.TrimSpace(w.Summary)
	if text == "" {
		return BalanceNarrative{}, false
	}
	n := BalanceNarrative{WorkID: w.WorkID, RequestID: w.RequestID}
	if strings.HasPrefix(text, derivedHandoverMarker) {
		n.Derived = true
		i := strings.Index(text, derivedSentenceMarker)
		if i < 0 {
			return BalanceNarrative{}, false
		}
		text = text[i+len(derivedSentenceMarker):]
	}
	text, _, _ = strings.Cut(text, "\n")
	text = strings.TrimSpace(text)
	if text == "" {
		return BalanceNarrative{}, false
	}
	if utf8.RuneCountInString(text) > narrativeMax {
		text = string([]rune(text)[:narrativeMax-1]) + "…"
	}
	n.Text = text
	return n, true
}

// canReadRequest is the read check of a request for the viewer.
func (a *ProjectAccess) canReadRequest(id int64) bool {
	ref, err := a.st.RequestRef(RefRequest, id)
	if err != nil {
		return false
	}
	obj, visible := a.RequestObject(ref)
	return visible && a.Check(ref.Project, ResRequest, ActRead, obj) == nil
}

// SessionBalance is the balance of a session as the viewer may see it: rows of
// requests, knowledge and commits the viewer cannot read stay out, so a count
// never reveals a row the viewer could not open. Commits belong to the
// transcript (KN-5650: a private session shows ledger facts only to others), so
// they need the right to read it.
func (a *ProjectAccess) SessionBalance(sess Session) (SessionBalance, error) {
	raw, err := a.st.SessionBalanceRaw(sess)
	if err != nil {
		return raw, err
	}
	var b SessionBalance
	seen := map[int64]bool{}
	readable := func(id int64) bool {
		ok, known := seen[id]
		if !known {
			ok = a.canReadRequest(id)
			seen[id] = ok
		}
		return ok
	}
	for _, k := range raw.Knowledge {
		if a.CanSeeKnowledge(k.Knowledge) {
			b.Knowledge = append(b.Knowledge, k)
		}
	}
	for _, c := range raw.Criteria {
		if readable(c.RequestID) {
			b.Criteria = append(b.Criteria, c)
		}
	}
	for _, r := range raw.Requests {
		if readable(r.ID) {
			b.Requests = append(b.Requests, r)
		}
	}
	// Ideas and pains carry no request; they follow the right to read the project.
	for _, i := range raw.Ideas {
		if !a.heldBack(HeldIdea, i.ID, i.Project, ResIdea) && a.Allow(i.Project, ResIdea, ActRead, Object{HeldAuthor: a.heldAuthor(HeldIdea, i.ID)}) {
			b.Ideas = append(b.Ideas, i)
		}
	}
	for _, p := range raw.Pains {
		if !a.heldBack(HeldPain, p.ID, p.Project, ResPain) && a.Allow(p.Project, ResPain, ActRead, Object{HeldAuthor: a.heldAuthor(HeldPain, p.ID)}) {
			b.Pains = append(b.Pains, p)
		}
	}
	for _, w := range raw.Work {
		if readable(w.RequestID) {
			b.Work = append(b.Work, w)
		}
	}
	// The narrative hangs on the right to read its request only. The session is
	// already visible to the viewer, and the sentence is what the work of the
	// session on that request says; the transcript is not quoted in it, and a
	// private session gets no model sentence (writeHandover).
	for _, n := range raw.Narrative {
		if readable(n.RequestID) {
			b.Narrative = append(b.Narrative, n)
		}
	}
	for _, act := range raw.Activity {
		if readable(act.RequestID) {
			b.Activity = append(b.Activity, act)
		}
	}
	// Only visible rows are cut and counted: the cut is made after the filter, so
	// neither a count nor the flag depends on rows the viewer cannot read.
	if len(b.Activity) > balanceActivityMax {
		b.Activity, b.ActivityCut = b.Activity[:balanceActivityMax], true
	}
	if a.CanSeeTranscript(sess) {
		b.Commits = raw.Commits
	}
	sort.SliceStable(b.Work, func(i, j int) bool { return b.Work[i].WorkID < b.Work[j].WorkID })
	return b, nil
}

// Outcome is the outcome of the balance for this viewer. Without the right to
// read the transcript the commits are hidden, so an empty balance is "unknown"
// and not "empty".
func (a *ProjectAccess) Outcome(sess Session, b SessionBalance) string {
	o := b.Outcome()
	if o == OutcomeEmpty && !a.CanSeeTranscript(sess) {
		return OutcomeUnknown
	}
	return o
}

// OutcomeCount is how many sessions of a harness ended with an outcome.
type OutcomeCount struct {
	Harness string
	Outcome string
	Count   int
}

// SessionOutcomeCounts answers "how many sessions ended with which outcome",
// grouped by harness, over the sessions the viewer may see that are over (the
// filter's LiveWithin decides what still runs; the sessions that run have no
// outcome yet). Each outcome is that of the balance the viewer gets for the
// session, with exactly its rights: no count tells of a row the viewer cannot
// read. At most limit sessions, the newest first; cut says there were more.
func (s *Store) SessionOutcomeCounts(pa *ProjectAccess, f SessionFilter, limit int) (counts []OutcomeCount, cut bool, err error) {
	if s.reader != nil {
		return s.reader.SessionOutcomeCounts(pa, f, limit)
	}
	all, err := s.allSessions()
	if err != nil {
		return nil, false, err
	}
	var kept []Session
	for _, sess := range all {
		if pa.CanSeeSessionMeta(sess) && pa.matchFilter(sess, f, dimAll) {
			kept = append(kept, sess)
		}
	}
	if f.LiveWithin > 0 {
		f.State = "closed"
		kept, _, _ = s.splitByState(kept, f)
	}
	if limit > 0 && len(kept) > limit {
		kept, cut = kept[:limit], true
	}
	n := map[[2]string]int{}
	for _, sess := range kept {
		b, err := pa.SessionBalance(sess)
		if err != nil {
			return nil, false, err
		}
		n[[2]string{sess.Harness, pa.Outcome(sess, b)}]++
	}
	for k, c := range n {
		counts = append(counts, OutcomeCount{Harness: k[0], Outcome: k[1], Count: c})
	}
	sort.Slice(counts, func(i, j int) bool {
		if counts[i].Harness != counts[j].Harness {
			return counts[i].Harness < counts[j].Harness
		}
		return counts[i].Outcome < counts[j].Outcome
	})
	return counts, cut, nil
}
