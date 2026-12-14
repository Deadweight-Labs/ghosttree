package store

import (
	"fmt"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

const (
	ssrfQuoteA = "the redirect chain is followed before the target host is checked"
	ssrfQuoteB = "httpx follows redirects first and validates the destination host only afterwards"
)

var releaseAxes = scope.Axes{Project: "p"}

// session makes one transcript with one chunk of the given role. Sessions are
// shared with the project unless private says otherwise.
func releaseSession(t *testing.T, s *Store, external, role, text string, private bool) int64 {
	t.Helper()
	id, err := s.UpsertSession(Session{Harness: "claude-code", ExternalID: external, Scope: releaseAxes})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AppendChunks(id, []Chunk{{Seq: 1, Role: role, Text: text, Raw: `{}`}}); err != nil {
		t.Fatal(err)
	}
	vis := VisProject
	if private {
		vis = VisPrivate
	}
	if _, err := s.db.Exec(`UPDATE sessions SET visibility=? WHERE id=?`, vis, id); err != nil {
		t.Fatal(err)
	}
	return id
}

func distill(t *testing.T, s *Store, session int64, title, quote string, sameAs int64) {
	t.Helper()
	items := []SessionDistilledItem{{Type: "pitfall", Title: title, Body: "The redirect chain of the client is followed before the host of the target is validated, so an internal address is fetched.",
		Quote: quote, ChunkSeq: 1, SameAs: sameAs}}
	if _, err := s.ApplySessionDistillation(session, fmt.Sprintf("d%d", session), "v5", releaseAxes, items); err != nil {
		t.Fatal(err)
	}
}

// The two entries REQ-88 began with: one defect found in two sessions under two
// titles. The model says "same as", the evidence of both sits on one entry, and
// only then does the release rule see two sessions.
func twiceSeenFinding(t *testing.T, s *Store) int64 {
	t.Helper()
	a := releaseSession(t, s, "a", "assistant", "Found it: "+ssrfQuoteA+", so a redirect reaches internal hosts.", false)
	distill(t, s, a, "Redirect validation occurs after the SSRF request", ssrfQuoteA, 0)
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM knowledge WHERE project='p' ORDER BY id LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	b := releaseSession(t, s, "b", "assistant", "The bug: "+ssrfQuoteB+".", false)
	distill(t, s, b, "Redirected fetches are not revalidated and permit SSRF", ssrfQuoteB, id)
	return id
}

func confidenceOf(t *testing.T, s *Store, id int64) string {
	t.Helper()
	var c string
	if err := s.db.QueryRow(`SELECT confidence FROM knowledge WHERE id=?`, id).Scan(&c); err != nil {
		t.Fatal(err)
	}
	return c
}

// AC-88.3: the chosen way holds on the two known items. Two titles, two
// sessions, one entry with recurrence two; it is not two rows.
func TestTheTwoSSRFTitlesAreOneEntryWithTwoSightings(t *testing.T) {
	s := openTest(t)
	id := twiceSeenFinding(t, s)
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM knowledge WHERE project='p' AND status='active'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("entries = %d (%v), want one", n, err)
	}
	if rec, _ := s.Recurrence(id); rec != 2 {
		t.Fatalf("recurrence = %d, want 2", rec)
	}
}

func TestACorroboratedGroundedFindingIsReleasedAndNeverVerified(t *testing.T) {
	s := openTest(t)
	id := twiceSeenFinding(t, s)
	tally, err := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true)
	if err != nil || tally.Released != 1 {
		t.Fatalf("tally = %+v err = %v", tally, err)
	}
	if c := confidenceOf(t, s, id); c != "trusted" {
		t.Fatalf("confidence = %q, want trusted (never verified)", c)
	}
	var by string
	_ = s.db.QueryRow(`SELECT confirmed_by FROM knowledge WHERE id=?`, id).Scan(&by)
	if by != "" {
		t.Fatalf("confirmed_by = %q: a release is nobody's confirmation", by)
	}
	// A second pass finds nothing left to do.
	if again, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); again.Released != 0 || again.Looked != 0 {
		t.Fatalf("second pass = %+v", again)
	}
}

func TestADryRunWritesNothing(t *testing.T) {
	s := openTest(t)
	id := twiceSeenFinding(t, s)
	tally, err := s.ReleaseKnowledge("p", DistilledKnowledgeRule, false)
	if err != nil || tally.Released != 1 || len(tally.ReleasedIDs) != 1 {
		t.Fatalf("tally = %+v err = %v", tally, err)
	}
	if c := confidenceOf(t, s, id); c != "quarantined" {
		t.Fatalf("a dry run changed the entry to %q", c)
	}
	var rows int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM knowledge_release`).Scan(&rows)
	if rows != 0 {
		t.Fatalf("a dry run wrote %d release rows", rows)
	}
}

func TestOneSessionIsAnAnecdoteAndStaysInTheQueue(t *testing.T) {
	s := openTest(t)
	a := releaseSession(t, s, "a", "assistant", "Found it: "+ssrfQuoteA+", so a redirect reaches internal hosts.", false)
	distill(t, s, a, "Redirect validation occurs after the SSRF request", ssrfQuoteA, 0)
	tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true)
	if tally.Released != 0 || tally.Held[ReleaseHoldFewSession] != 1 {
		t.Fatalf("tally = %+v", tally)
	}
}

// KN-5650: nothing that rests on a private session is taken over by itself,
// not even with two sessions, and not when only one of the two is private.
func TestNothingFromAPrivateSessionIsReleased(t *testing.T) {
	s := openTest(t)
	id := twiceSeenFinding(t, s)
	if _, err := s.db.Exec(`UPDATE sessions SET visibility=? WHERE external_id='b'`, VisPrivate); err != nil {
		t.Fatal(err)
	}
	tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true)
	if tally.Released != 0 || tally.Held[ReleaseHoldPrivate] != 1 {
		t.Fatalf("tally = %+v", tally)
	}
	if c := confidenceOf(t, s, id); c != "quarantined" {
		t.Fatalf("confidence = %q", c)
	}
}

// KN-4923: what a tool or a web page said is no evidence; only the words of the
// session's people and agents are.
func TestAQuoteFromToolTextDoesNotCount(t *testing.T) {
	s := openTest(t)
	a := releaseSession(t, s, "a", "assistant", "Found it: "+ssrfQuoteA+", so a redirect reaches internal hosts.", false)
	distill(t, s, a, "Redirect validation occurs after the SSRF request", ssrfQuoteA, 0)
	var id int64
	_ = s.db.QueryRow(`SELECT id FROM knowledge WHERE project='p'`).Scan(&id)
	b := releaseSession(t, s, "b", "other", "The bug: "+ssrfQuoteB+".", false)
	distill(t, s, b, "Redirected fetches are not revalidated and permit SSRF", ssrfQuoteB, id)
	tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true)
	if tally.Released != 0 {
		t.Fatalf("tally = %+v: text of a tool counted as evidence", tally)
	}
}

// AC-95.1: the quote is in the transcript, word for word, and says nothing
// about the claim. The distiller's own check accepts it; the release does not.
func TestAGroundedQuoteThatSaysNothingAboutTheClaimDoesNotCarry(t *testing.T) {
	s := openTest(t)
	mk := func(ext, quote string) int64 {
		id := releaseSession(t, s, ext, "assistant", "Lunch plan: "+quote+" and then back to the desk.", false)
		return id
	}
	quote := "we could order pizza for everybody on friday afternoon"
	a := mk("a", quote)
	distill(t, s, a, "Redirect validation occurs after the SSRF request", quote, 0)
	var id int64
	_ = s.db.QueryRow(`SELECT id FROM knowledge WHERE project='p'`).Scan(&id)
	b := mk("b", quote+" please")
	distill(t, s, b, "Redirected fetches permit SSRF", quote, id)
	tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true)
	if tally.Released != 0 || tally.Held[ReleaseHoldNoSupport] != 1 {
		t.Fatalf("tally = %+v", tally)
	}
}

func TestAShortQuoteDoesNotCount(t *testing.T) {
	s := openTest(t)
	a := releaseSession(t, s, "a", "assistant", "redirect host checked after", false)
	distill(t, s, a, "Redirect validation occurs after the SSRF request", "redirect host", 0)
	var id int64
	_ = s.db.QueryRow(`SELECT id FROM knowledge WHERE project='p'`).Scan(&id)
	b := releaseSession(t, s, "b", "assistant", "redirect host checked late", false)
	distill(t, s, b, "SSRF", "redirect host", id)
	if tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); tally.Released != 0 {
		t.Fatalf("tally = %+v", tally)
	}
}

func addRelationNote(t *testing.T, s *Store, ref string) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO knowledge(type,title,body,project,confidence,status,origin,harness,session_ref,created_at,updated_at)
		VALUES('note','[Gärtner] Widerspruch?','x','p','staged','active','distilled','gardener',?,?,?)`, ref, now(), now()); err != nil {
		t.Fatal(err)
	}
}

// Two entries that may cancel each other are for a person: an open note of the
// gardener keeps both out, and one that appears later takes a released one back.
func TestAnOpenContradictionKeepsAnEntryInTheQueueAndTakesAReleasedOneBack(t *testing.T) {
	s := openTest(t)
	id := twiceSeenFinding(t, s)
	addRelationNote(t, s, fmt.Sprintf("gardener:relation:contradiction:%d-999", id))
	if tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); tally.Released != 0 || tally.Held[ReleaseHoldConflict] != 1 {
		t.Fatalf("tally = %+v", tally)
	}

	s2 := openTest(t)
	id2 := twiceSeenFinding(t, s2)
	if tally, _ := s2.ReleaseKnowledge("p", DistilledKnowledgeRule, true); tally.Released != 1 {
		t.Fatalf("tally = %+v", tally)
	}
	addRelationNote(t, s2, fmt.Sprintf("gardener:relation:duplicate:5-%d", id2))
	tally, err := s2.ReleaseKnowledge("p", DistilledKnowledgeRule, true)
	if err != nil || tally.Reverted[ReleaseHoldConflict] != 1 {
		t.Fatalf("tally = %+v err = %v", tally, err)
	}
	if c := confidenceOf(t, s2, id2); c != "staged" {
		t.Fatalf("confidence = %q, want staged: the review queue", c)
	}
}

// A person's confirmation is not this job's to undo.
func TestAVerifiedEntryIsLeftAlone(t *testing.T) {
	s := openTest(t)
	id := twiceSeenFinding(t, s)
	if tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); tally.Released != 1 {
		t.Fatalf("tally = %+v", tally)
	}
	if err := s.UpdateKnowledgeBy(id, map[string]string{"confidence": "verified", "confirmed_by": "robin"}, "robin"); err != nil {
		t.Fatal(err)
	}
	addRelationNote(t, s, fmt.Sprintf("gardener:relation:contradiction:%d-999", id))
	if tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); tally.Total(tally.Reverted) != 0 {
		t.Fatalf("tally = %+v", tally)
	}
	if c := confidenceOf(t, s, id); c != "verified" {
		t.Fatalf("confidence = %q", c)
	}
}

func TestTheCapBoundsOnePass(t *testing.T) {
	s := openTest(t)
	twiceSeenFinding(t, s)
	rule := DistilledKnowledgeRule
	rule.MaxPerRun = 0
	tally, _ := s.ReleaseKnowledge("p", rule, true)
	if tally.Released != 0 || tally.Held[ReleaseHoldCap] != 1 {
		t.Fatalf("tally = %+v", tally)
	}
}

// useRows fills knowledge_usage the way the judge job does.
func useRows(t *testing.T, s *Store, id int64, delivered, used int) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO knowledge_usage(knowledge_id,delivered_sessions,used_sessions,updated_at) VALUES(?,?,?,?)
		ON CONFLICT(knowledge_id) DO UPDATE SET delivered_sessions=excluded.delivered_sessions, used_sessions=excluded.used_sessions`,
		id, delivered, used, now()); err != nil {
		t.Fatal(err)
	}
}

// AC-95.4: the way back. The threshold is the 90th percentile of the delivery
// counts of the entries that proved useful, and nothing is taken back without
// enough of them to measure.
func TestTheWayBackIsMeasuredNotGuessed(t *testing.T) {
	s := openTest(t)
	id := twiceSeenFinding(t, s)
	if tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); tally.Released != 1 {
		t.Fatalf("tally = %+v", tally)
	}
	old := time.Now().Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	if _, err := s.db.Exec(`UPDATE knowledge_release SET released_at=?`, old); err != nil {
		t.Fatal(err)
	}
	useRows(t, s, id, 500, 0)

	// Too few entries with a proven use: no yardstick, nothing taken back.
	tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true)
	if tally.Threshold != 0 || tally.Total(tally.Reverted) != 0 {
		t.Fatalf("without a yardstick: %+v", tally)
	}

	// Ten entries that were used, delivered 1 to 10 times: the yardstick is the
	// 90th percentile, but never under the floor of ten.
	for i := 0; i < 10; i++ {
		var k int64
		res, err := s.db.Exec(`INSERT INTO knowledge(type,title,body,project,confidence,status,origin,created_at,updated_at)
			VALUES('note',?,'b','p','trusted','active','human',?,?)`, fmt.Sprintf("used %d", i), now(), now())
		if err != nil {
			t.Fatal(err)
		}
		k, _ = res.LastInsertId()
		useRows(t, s, k, i+1, 1)
	}
	dry, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, false)
	if dry.Threshold != DemoteFloorDeliveries || dry.UsedEntries != 10 || dry.Total(dry.Reverted) != 1 {
		t.Fatalf("dry run = %+v", dry)
	}
	if c := confidenceOf(t, s, id); c != "trusted" {
		t.Fatalf("a dry run changed the entry to %q", c)
	}
	done, err := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true)
	if err != nil || done.Reverted[ReleaseBackUnused] != 1 {
		t.Fatalf("tally = %+v err = %v", done, err)
	}
	if c := confidenceOf(t, s, id); c != "staged" {
		t.Fatalf("confidence = %q, want staged", c)
	}
	// Taken back once, it is not released again by this mechanism: staged is a
	// person's to decide.
	if again, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); again.Released != 0 {
		t.Fatalf("released again: %+v", again)
	}
}

// An entry that was found by a search, or was young, is not ballast however
// often it was delivered.
func TestAnEntryThatWasUsedOrIsYoungStays(t *testing.T) {
	s := openTest(t)
	id := twiceSeenFinding(t, s)
	_, _ = s.ReleaseKnowledge("p", DistilledKnowledgeRule, true)
	for i := 0; i < 10; i++ {
		res, _ := s.db.Exec(`INSERT INTO knowledge(type,title,body,project,confidence,status,origin,created_at,updated_at)
			VALUES('note',?,'b','p','trusted','active','human',?,?)`, fmt.Sprintf("used %d", i), now(), now())
		k, _ := res.LastInsertId()
		useRows(t, s, k, i+1, 1)
	}
	useRows(t, s, id, 500, 0)
	// Young: released just now.
	if tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); tally.Total(tally.Reverted) != 0 {
		t.Fatalf("young entry taken back: %+v", tally)
	}
	_, _ = s.db.Exec(`UPDATE knowledge_release SET released_at=?`, time.Now().Add(-30*24*time.Hour).UTC().Format(time.RFC3339))
	_, _ = s.db.Exec(`UPDATE knowledge SET search_hits=3 WHERE id=?`, id)
	if tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); tally.Total(tally.Reverted) != 0 {
		t.Fatalf("an entry somebody searched for was taken back: %+v", tally)
	}
}
