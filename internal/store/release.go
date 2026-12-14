package store

import (
	"database/sql"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/chunktext"
	"github.com/Deadweight-Labs/ghosttree/internal/knowdup"
	"github.com/Deadweight-Labs/ghosttree/internal/rawcodec"
)

// Release of distilled knowledge by evidence (REQ-95, KN-5670).
//
// A distilled entry starts quarantined and nothing delivers it. The only door
// out used to be a person judging each entry, which does not scale and, worse,
// checks less than the machine that already ran: the distiller drops every item
// whose quote is not in its chunk. This file lets an entry out when the
// evidence says so, by a rule that is written down (ReleaseRule), with a way
// back (the same pass takes an entry back when it was never of use, or when its
// grounding or its peace is gone).
//
// What it never does:
//   - release anything that comes from a session its owner did not open to the
//     members, or has even one such session among its evidence (KN-5650);
//   - mark an entry verified: verified stays a single person's decision;
//   - release an entry that a duplicate or contradiction note of the gardener
//     is open about: two entries that may cancel each other are for a person;
//   - close or delete anything because of its age.

// ReleaseRule is what lets a quarantined, distilled entry become trusted.
type ReleaseRule struct {
	Name string
	// MinSessions is the number of sessions whose quote counts, MinAccounts the
	// number of different accounts those sessions belong to. Sessions are lines
	// of one transcript archive: a second session of the same account, or a
	// session that was continued or compacted and plays its text again, is the
	// same person saying it twice, and what is released reaches every agent of
	// the project. Only distinct accounts count as independent.
	MinSessions int
	MinAccounts int
	// MinQuoteRunes is the shortest quote that counts: a few words are found in
	// every transcript.
	MinQuoteRunes int
	// MinSupport is how many content words a quote must share with the entry
	// (title and body). A verbatim quote proves the transcript says the words,
	// not that they support the claim; sharing nothing with it is the plain case
	// of a quote that does not; a handful of shared words is chance in a text of
	// a few lines, so the bar is four.
	MinSupport int
	// MaxPerRun bounds how many entries one pass of one project releases, so that
	// a first run over a large backlog does not flood the delivery budget in one
	// night; the rest waits for the next run.
	MaxPerRun int
	// MaxPerDay bounds the releases of one project in 24 hours, whatever the
	// number of passes: the cap of one run alone does not bound a schedule that
	// runs often.
	MaxPerDay int
}

// DistilledKnowledgeRule is the rule for knowledge a distiller wrote from
// sessions. Written as data so that it is read, argued about and changed in one
// place.
var DistilledKnowledgeRule = ReleaseRule{Name: "distilled-corroborated", MinSessions: 2, MinAccounts: 2, MinQuoteRunes: 40, MinSupport: 4, MaxPerRun: 25, MaxPerDay: 50}

// Reasons an entry is held back or taken back. They are codes, never text.
const (
	ReleaseHoldPrivate    = "private"     // an evidence session was not opened to the members
	ReleaseHoldFewSession = "few_session" // fewer independent sessions than the rule asks
	ReleaseHoldConflict   = "conflict"    // a duplicate or contradiction note is open about it
	ReleaseHoldUngrounded = "ungrounded"  // a quote is no longer in its chunk
	ReleaseHoldNoSupport  = "no_support"  // the quote says nothing about the claim
	ReleaseHoldCap        = "cap"         // over the cap of this pass, next time
	// Reasons for taking back.
	ReleaseBackUnused = "unused"
)

// Usage of the thresholds of the way back. The floor keeps a young entry that
// was delivered a few times from being taken back; the age keeps an entry
// that was just released from being judged on days of data; MinUsedForP90 is
// how many entries with a real use there must be for their delivery counts to
// be a yardstick at all.
const (
	DemoteFloorDeliveries = 10
	DemoteMinAge          = 14 * 24 * time.Hour
	DemoteMinUsed         = 10
	// DemotePercentile is the position in the delivery counts of the entries that
	// were searched for or used at least once. Those counts are totals up to now,
	// not the deliveries before the first use, so they say how often an entry
	// that proved useful has been delivered altogether: an entry that was
	// delivered more often than nine in ten of them and was never searched for or
	// used has had more chances than nearly all useful ones, and counts as
	// ballast.
	DemotePercentile = 0.90
)

const releaseSchema = `
CREATE TABLE IF NOT EXISTS knowledge_release(
  knowledge_id INTEGER NOT NULL,
  released_at TEXT NOT NULL,
  rule TEXT NOT NULL,
  sessions INTEGER NOT NULL,
  reverted_at TEXT NOT NULL DEFAULT '',
  revert_reason TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(knowledge_id, released_at));
CREATE INDEX IF NOT EXISTS knowledge_release_open ON knowledge_release(knowledge_id) WHERE reverted_at='';
`

func ensureKnowledgeRelease(db *sql.DB) error {
	_, err := db.Exec(releaseSchema)
	return err
}

// ReleaseTally is the lasting account of one pass: numbers and codes, no text.
type ReleaseTally struct {
	Looked   int            `json:"looked"`
	Released int            `json:"released"`
	Held     map[string]int `json:"held,omitempty"`
	Reverted map[string]int `json:"reverted,omitempty"`
	// IDs are the entries released and taken back, for a dry run to show.
	ReleasedIDs []int64 `json:"released_ids,omitempty"`
	RevertedIDs []int64 `json:"reverted_ids,omitempty"`
	// Threshold is the number of deliveries from which an entry that was never
	// used is taken back, and UsedEntries the entries it was measured on; zero
	// Threshold means there were too few to measure and nothing is taken back.
	Threshold   int `json:"threshold"`
	UsedEntries int `json:"used_entries"`

	toRelease []plannedRelease
	toBack    []plannedBack
}

// ReleaseEditor is the name under which the release pass changes an entry; the
// history of the entry shows it next to the person's own edits.
const ReleaseEditor = "release"

// Total adds the numbers of a held or reverted count.
func (t ReleaseTally) Total(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

// ReleaseKnowledge runs one pass over a project: it releases what the rule lets
// out and takes back what the rule no longer holds up. With apply false it
// counts and writes nothing (a dry run, and the measurement on a copy).
func (s *Store) ReleaseKnowledge(project string, rule ReleaseRule, apply bool) (ReleaseTally, error) {
	if s.writer != nil {
		// A dry run takes the same way: it reads a good deal, and the one
		// connection the writer owns is the one that sees a consistent state.
		return queueValue(s, []any{project, rule, apply}, func(d *Store, p []any) (ReleaseTally, error) {
			return d.releaseKnowledge(p[0].(string), p[1].(ReleaseRule), p[2].(bool))
		})
	}
	return s.releaseKnowledge(project, rule, apply)
}

// releaseKnowledge plans the pass by reading (planRelease), and writes only
// when apply is set. The split keeps what a measurement runs free of every
// write path.
func (s *Store) releaseKnowledge(project string, rule ReleaseRule, apply bool) (ReleaseTally, error) {
	t, err := s.planRelease(project, rule, !apply)
	if err != nil || !apply {
		return t, err
	}
	// First take back, so that the count of what is delivered only grows by what
	// stood the check.
	for _, b := range t.toBack {
		if err := s.takeBackOne(b.id, b.reason); err != nil {
			return t, err
		}
	}
	released := t.ReleasedIDs[:0:0]
	for _, r := range t.toRelease {
		ok, err := s.releaseOne(r.id, rule, r.sessions)
		if err != nil {
			return t, err
		}
		if ok {
			released = append(released, r.id)
		}
	}
	t.Released, t.ReleasedIDs = len(released), released
	return t, nil
}

type plannedRelease struct {
	id       int64
	sessions int
}

type plannedBack struct {
	id     int64
	reason string
}

// planRelease reads and judges; it writes nothing. A pass that will write stops
// looking when its cap is reached (full false): what is left waits for the next
// pass and costs no reading now. A dry run looks at everything, so that its
// counts say what is waiting (full true).
func (s *Store) planRelease(project string, rule ReleaseRule, full bool) (ReleaseTally, error) {
	t := ReleaseTally{Held: map[string]int{}, Reverted: map[string]int{}}
	conflicts, err := s.openRelationIDs(project)
	if err != nil {
		return t, err
	}
	if err := s.planTakeBack(project, rule, conflicts, &t); err != nil {
		return t, err
	}
	capNow, err := s.releaseCapNow(project, rule)
	if err != nil {
		return t, err
	}
	rows, err := s.db.Query(`SELECT k.id, k.title, k.body FROM knowledge k
		WHERE k.project=? AND k.status='active' AND k.confidence='quarantined' AND k.origin='distilled'
		  AND k.harness NOT IN ('workflow','gardener') AND k.session_ref LIKE 'session:%'
		ORDER BY (SELECT COUNT(DISTINCT e.session_id) FROM knowledge_evidence e WHERE e.knowledge_id=k.id) DESC, k.id`, project)
	if err != nil {
		return t, err
	}
	type cand struct {
		id          int64
		title, body string
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.title, &c.body); err != nil {
			rows.Close()
			return t, err
		}
		cands = append(cands, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return t, err
	}
	rows.Close()
	for _, c := range cands {
		if !full && t.Released >= capNow {
			break
		}
		t.Looked++
		sessions, hold, err := s.judgeRelease(c.id, c.title, c.body, rule, conflicts)
		if err != nil {
			return t, err
		}
		if hold != "" {
			// A single session is the ordinary state of a new finding, not a
			// finding about it; it is counted, and waits for a second sighting.
			t.Held[hold]++
			continue
		}
		if t.Released >= capNow {
			t.Held[ReleaseHoldCap]++
			continue
		}
		t.Released++
		t.ReleasedIDs = append(t.ReleasedIDs, c.id)
		t.toRelease = append(t.toRelease, plannedRelease{c.id, sessions})
	}
	return t, nil
}

// judgeRelease says whether an entry stands the rule: the number of accounts
// that count and, when it does not stand, why not. A failure to read is an
// error that ends the pass; only a chunk or a session that is really gone is a
// reason to hold an entry or take it back.
func (s *Store) judgeRelease(id int64, title, body string, rule ReleaseRule, conflicts map[int64]bool) (int, string, error) {
	if conflicts[id] {
		return 0, ReleaseHoldConflict, nil
	}
	if s.HeldFromMembers(HeldKnowledge, id) {
		return 0, ReleaseHoldPrivate, nil
	}
	ev, err := s.EvidenceFor(id)
	if err != nil {
		return 0, "", err
	}
	owner := instanceOwnerID(s.db)
	accounts := map[int64]bool{}
	sessions := map[int64]bool{}
	ungrounded, unsupported := false, false
	for _, e := range ev {
		sess, err := s.SessionByID(e.SessionID)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ReleaseHoldPrivate, nil
		}
		if err != nil {
			return 0, "", err
		}
		if !(sess.Shared || sess.Visibility == VisGuests) {
			return 0, ReleaseHoldPrivate, nil
		}
		role, text, found, err := s.evidenceChunk(sess.Harness, e.SessionID, e.ChunkSeq)
		if err != nil {
			return 0, "", err
		}
		// The role is the server's own reading of the stored line, not what the
		// uploading client said. Text of a tool, or of anything but the people
		// and agents of the session, is whatever a web page or a file said and
		// counts as no evidence (KN-4923).
		if !found || (role != "user" && role != "assistant") || !strings.Contains(text, e.Quote) {
			ungrounded = true
			continue
		}
		if utf8.RuneCountInString(e.Quote) < rule.MinQuoteRunes || knowdup.Shared(e.Quote, title+" "+body) < rule.MinSupport {
			unsupported = true
			continue
		}
		account := sess.AccountID
		if account == 0 {
			account = owner
		}
		accounts[account] = true
		sessions[e.SessionID] = true
	}
	switch {
	case len(accounts) >= rule.MinAccounts && len(sessions) >= rule.MinSessions:
		return len(accounts), "", nil
	case ungrounded && len(accounts) == 0:
		return len(accounts), ReleaseHoldUngrounded, nil
	case unsupported && len(accounts) == 0 && !ungrounded:
		return len(accounts), ReleaseHoldNoSupport, nil
	}
	return len(accounts), ReleaseHoldFewSession, nil
}

// toolCallMark opens the lines that render a tool call into the text of a turn.
// Their arguments are whatever the model sent to a tool, which a page or a file
// it had read can have dictated; a quote counts only from the words before.
const toolCallMark = "[tool call:"

// evidenceChunk reads one chunk the way the server reads it: role and text
// derived from the stored line, cut at the first tool call. found is false only
// when the chunk is gone; any other failure to read is an error.
func (s *Store) evidenceChunk(harness string, sessionID int64, seq int) (role, text string, found bool, err error) {
	var raw rawcodec.Value
	err = s.db.QueryRow(`SELECT raw FROM session_chunks WHERE session_id=? AND seq=?`, sessionID, seq).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	line, err := s.rawState().line(s.ctx(), s.db, raw)
	if err != nil {
		return "", "", false, err
	}
	role, text = chunktext.Derive(harness, line)
	if i := strings.Index(text, toolCallMark); i >= 0 {
		text = text[:i]
	}
	return role, text, true, nil
}

// releaseCapNow is how many entries this pass may still release: the cap of a
// run, and what is left of the cap of the day.
func (s *Store) releaseCapNow(project string, rule ReleaseRule) (int, error) {
	capNow := rule.MaxPerRun
	if rule.MaxPerDay > 0 && s.tableExists("knowledge_release") {
		var today int
		since := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM knowledge_release r JOIN knowledge k ON k.id=r.knowledge_id
			WHERE k.project=? AND r.released_at>=?`, project, since).Scan(&today); err != nil {
			return 0, err
		}
		capNow = min(capNow, max(rule.MaxPerDay-today, 0))
	}
	return capNow, nil
}

// takeBackOne returns an entry to staged and closes its release record in one
// transaction.
func (s *Store) takeBackOne(id int64, reason string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	patch := map[string]string{"confidence": "staged", "confirmed_by": ""}
	sets, args := patchColumns(patch)
	if err := updateKnowledgeTx(tx, id, patch, sets, args, ReleaseEditor, false); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE knowledge_release SET reverted_at=?, revert_reason=? WHERE knowledge_id=? AND reverted_at=''`, now(), reason, id); err != nil {
		return err
	}
	return tx.Commit()
}

// releaseOne records the release and moves the entry in one transaction: an
// entry that is trusted without a record would have no way back, and a record
// without the move would claim a release that did not happen. It reports false
// when the entry is no longer waiting (somebody judged it meanwhile).
func (s *Store) releaseOne(id int64, rule ReleaseRule, accounts int) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var cur string
	err = tx.QueryRow(`SELECT confidence FROM knowledge WHERE id=? AND status='active'`, id).Scan(&cur)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && cur != "quarantined") {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(`INSERT INTO knowledge_release(knowledge_id,released_at,rule,sessions) VALUES(?,?,?,?)`, id, now(), rule.Name, accounts); err != nil {
		return false, err
	}
	patch := map[string]string{"confidence": "trusted", "confirmed_by": ""}
	sets, args := patchColumns(patch)
	if err := updateKnowledgeTx(tx, id, patch, sets, args, ReleaseEditor, false); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// planTakeBack finds the entries to return this mechanism released to staged when they no
// longer stand the rule, or were given a fair chance and never used. Only an
// entry that is still trusted, still active and was never confirmed by a person
// is touched: a person's decision is not this job's to undo.
func (s *Store) planTakeBack(project string, rule ReleaseRule, conflicts map[int64]bool, t *ReleaseTally) error {
	thr, used, err := s.demoteThreshold()
	if err != nil {
		return err
	}
	t.Threshold, t.UsedEntries = thr, used
	// A database that has not seen the server with this table yet (a copy read
	// for a measurement) has released nothing by this mechanism.
	if !s.tableExists("knowledge_release") || !s.tableExists("knowledge_usage") {
		return nil
	}
	rows, err := s.db.Query(`SELECT k.id, k.title, k.body, r.released_at, k.search_hits, COALESCE(u.delivered_sessions,0), COALESCE(u.used_sessions,0)
		FROM knowledge_release r JOIN knowledge k ON k.id=r.knowledge_id
		LEFT JOIN knowledge_usage u ON u.knowledge_id=k.id
		WHERE r.reverted_at='' AND k.project=? AND k.status='active' AND k.confidence='trusted' AND k.confirmed_by=''`, project)
	if err != nil {
		return err
	}
	type back struct {
		id                 int64
		title, body, since string
		hits, delivered    int
		usedSessions       int
	}
	var all []back
	for rows.Next() {
		var b back
		if err := rows.Scan(&b.id, &b.title, &b.body, &b.since, &b.hits, &b.delivered, &b.usedSessions); err != nil {
			rows.Close()
			return err
		}
		all = append(all, b)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, b := range all {
		reason := ""
		if _, hold, err := s.judgeRelease(b.id, b.title, b.body, rule, conflicts); err != nil {
			return err
		} else if hold != "" && hold != ReleaseHoldCap {
			reason = hold
		}
		if reason == "" && thr > 0 && b.delivered >= thr && b.usedSessions == 0 && b.hits == 0 {
			if at, err := time.Parse(time.RFC3339, b.since); err == nil && time.Since(at) >= DemoteMinAge {
				reason = ReleaseBackUnused
			}
		}
		if reason == "" {
			continue
		}
		t.Reverted[reason]++
		t.RevertedIDs = append(t.RevertedIDs, b.id)
		t.toBack = append(t.toBack, plannedBack{b.id, reason})
	}
	return nil
}

// demoteThreshold is the number of deliveries an entry may have without ever
// being used. It is measured, not set: the DemotePercentile of the delivery
// counts of the entries that were used at least once, never below
// DemoteFloorDeliveries. With fewer than DemoteMinUsed such entries there is no
// yardstick and the threshold is zero, which takes nothing back.
func (s *Store) demoteThreshold() (threshold, usedEntries int, err error) {
	if !s.tableExists("knowledge_usage") {
		return 0, 0, nil
	}
	rows, err := s.db.Query(`SELECT u.delivered_sessions FROM knowledge k JOIN knowledge_usage u ON u.knowledge_id=k.id
		WHERE k.status='active' AND k.confidence IN ('trusted','verified') AND (u.used_sessions>0 OR k.search_hits>0)
		ORDER BY u.delivered_sessions`)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	var counts []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return 0, 0, err
		}
		counts = append(counts, n)
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	if len(counts) < DemoteMinUsed {
		return 0, len(counts), nil
	}
	sort.Ints(counts)
	p := counts[int(float64(len(counts)-1)*DemotePercentile)]
	return max(p, DemoteFloorDeliveries), len(counts), nil
}

func (s *Store) tableExists(name string) bool {
	var n int
	return s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n) == nil && n > 0
}

// openRelationIDs are the entries of a project that an open duplicate or
// contradiction note of the gardener is about. The note's reference carries the
// kind and the ids: "gardener:relation:contradiction:12-45".
func (s *Store) openRelationIDs(project string) (map[int64]bool, error) {
	rows, err := s.db.Query(`SELECT session_ref FROM knowledge WHERE project=? AND harness='gardener'
		AND session_ref LIKE 'gardener:relation:%' AND status='active' AND confidence IN ('staged','quarantined')`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, err
		}
		parts := strings.Split(ref, ":")
		if len(parts) != 4 {
			continue
		}
		for _, f := range strings.Split(parts[3], "-") {
			if id, err := strconv.ParseInt(f, 10, 64); err == nil {
				out[id] = true
			}
		}
	}
	return out, rows.Err()
}

// UsageSpread is the measurement behind the way back, for the command that
// runs on a copy of real data: how often entries were delivered, by whether
// they were ever used.
type UsageSpread struct {
	Used, Unused           int
	UsedP50, UsedP90       int
	UnusedP50, UnusedP90   int
	UnusedOverThreshold    int
	Threshold, UsedEntries int
}

// KnowledgeUsageSpread measures the delivery counts of active trusted and
// verified entries, split by whether the entry was ever used or searched for.
func (s *Store) KnowledgeUsageSpread() (UsageSpread, error) {
	if s.reader != nil {
		return s.reader.KnowledgeUsageSpread()
	}
	var out UsageSpread
	thr, used, err := s.demoteThreshold()
	if err != nil {
		return out, err
	}
	out.Threshold, out.UsedEntries = thr, used
	if !s.tableExists("knowledge_usage") {
		return out, nil
	}
	rows, err := s.db.Query(`SELECT u.delivered_sessions, (u.used_sessions>0 OR k.search_hits>0) FROM knowledge k
		JOIN knowledge_usage u ON u.knowledge_id=k.id WHERE k.status='active' AND k.confidence IN ('trusted','verified')`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var usedC, unusedC []int
	for rows.Next() {
		var n int
		var was bool
		if err := rows.Scan(&n, &was); err != nil {
			return out, err
		}
		if was {
			usedC = append(usedC, n)
		} else {
			unusedC = append(unusedC, n)
			if thr > 0 && n >= thr {
				out.UnusedOverThreshold++
			}
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	pct := func(c []int, p float64) int {
		if len(c) == 0 {
			return 0
		}
		sort.Ints(c)
		return c[int(float64(len(c)-1)*p)]
	}
	out.Used, out.Unused = len(usedC), len(unusedC)
	out.UsedP50, out.UsedP90 = pct(usedC, 0.5), pct(usedC, 0.9)
	out.UnusedP50, out.UnusedP90 = pct(unusedC, 0.5), pct(unusedC, 0.9)
	return out, nil
}
