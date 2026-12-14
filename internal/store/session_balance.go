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
// beside it, except ActivityTotal, which counts all rows of which the list keeps
// the newest balanceActivityMax.
type SessionBalance struct {
	Knowledge     []SessionKnowledgeEntry
	Criteria      []SessionCriterion
	Requests      []SessionRequest
	Ideas         []SessionIdea
	Pains         []SessionPain
	Work          []BalanceWork
	Activity      []BalanceActivity
	ActivityTotal int
	Commits       []SessionCommitRow
	Narrative     []BalanceNarrative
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

	if err := s.db.QueryRowContext(s.ctx(), `SELECT COUNT(*) FROM request_activity WHERE session_id=?`, sess.ID).Scan(&b.ActivityTotal); err != nil {
		return b, err
	}
	rows, err = s.db.QueryContext(s.ctx(), `SELECT id, request_id, kind, created_at FROM request_activity WHERE session_id=? ORDER BY id DESC LIMIT ?`, sess.ID, balanceActivityMax)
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
	// The total of the viewer is what the visible rows add up to when the list
	// was not cut; for a cut list the raw total is only used when nothing was hidden.
	b.ActivityTotal = len(b.Activity)
	if len(raw.Activity) == balanceActivityMax && len(b.Activity) == len(raw.Activity) {
		b.ActivityTotal = raw.ActivityTotal
	}
	if a.CanSeeTranscript(sess) {
		b.Commits = raw.Commits
	}
	sort.SliceStable(b.Work, func(i, j int) bool { return b.Work[i].WorkID < b.Work[j].WorkID })
	return b, nil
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
// outcome yet). It reads facts that do not depend on the viewer's right to
// open the rows: the viewer sees the session, so only that it left rows is
// told, never which.
func (s *Store) SessionOutcomeCounts(pa *ProjectAccess, f SessionFilter) ([]OutcomeCount, error) {
	if s.reader != nil {
		return s.reader.SessionOutcomeCounts(pa, f)
	}
	all, err := s.allSessions()
	if err != nil {
		return nil, err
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
	owner := instanceOwnerID(s.db)
	counts := map[[2]string]int{}
	for _, sess := range kept {
		kind, err := s.sessionOutcome(sess, owner)
		if err != nil {
			return nil, err
		}
		counts[[2]string{sess.Harness, kind}]++
	}
	var out []OutcomeCount
	for k, n := range counts {
		out = append(out, OutcomeCount{Harness: k[0], Outcome: k[1], Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Harness != out[j].Harness {
			return out[i].Harness < out[j].Harness
		}
		return out[i].Outcome < out[j].Outcome
	})
	return out, nil
}

// sessionOutcome is Outcome of the balance of the session, asked as one query of
// EXISTS tests instead of reading the rows. Both must agree; the test
// TestSessionOutcomeAgreesWithBalance holds them to it.
func (s *Store) sessionOutcome(sess Session, owner int64) (string, error) {
	stamp := `(ea.session_id=? OR (ea.session_ref<>'' AND ea.session_ref=? AND ea.session_id IS NULL AND ea.account_id=?))`
	acc := effectiveOwner(sess.AccountID, owner)
	var open, changed int
	err := s.db.QueryRowContext(s.ctx(), `SELECT
		EXISTS(SELECT 1 FROM request_work WHERE session_id=? AND state IN ('active','paused')),
		EXISTS(SELECT 1 FROM entry_actors ea JOIN request_criteria c ON c.id=ea.entry_id
			WHERE ea.kind='criterion' AND c.state IN ('met','waived') AND `+stamp+`)
		OR EXISTS(SELECT 1 FROM entry_actors ea JOIN knowledge k ON k.id=ea.entry_id WHERE ea.kind='knowledge' AND `+stamp+`)
		OR EXISTS(SELECT 1 FROM entry_actors ea JOIN requests r ON r.id=ea.entry_id WHERE ea.kind='request' AND `+stamp+`)
		OR EXISTS(SELECT 1 FROM entry_actors ea JOIN ideas i ON i.id=ea.entry_id WHERE ea.kind='idea' AND `+stamp+`)
		OR EXISTS(SELECT 1 FROM entry_actors ea JOIN pains p ON p.id=ea.entry_id WHERE ea.kind='pain' AND `+stamp+`)
		OR EXISTS(SELECT 1 FROM session_commits WHERE session_id=?)`,
		sess.ID,
		sess.ID, sess.ExternalID, acc,
		sess.ID, sess.ExternalID, acc,
		sess.ID, sess.ExternalID, acc,
		sess.ID, sess.ExternalID, acc,
		sess.ID, sess.ExternalID, acc,
		sess.ID).Scan(&open, &changed)
	if err != nil {
		return "", err
	}
	switch {
	case open == 1:
		return OutcomeOpen, nil
	case changed == 1:
		return OutcomeChanged, nil
	}
	return OutcomeEmpty, nil
}
