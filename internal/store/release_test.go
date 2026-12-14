package store

import (
	"encoding/json"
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

// accountOfSession maps the external id of a test session to an account: "a" is
// the first person, "b" the second, "c" the third; a digit after the letter is
// another session of the same person ("a2").
func accountOfSession(external string) int {
	return int(external[0]-'a') + 1
}

// rawLine is a stored transcript line as the server would read it: an assistant
// turn, or the result of a tool (role "tool", what any page or file could say).
func rawLine(t *testing.T, role, text string) string {
	t.Helper()
	var line map[string]any
	if role == "assistant" || role == "user" {
		line = map[string]any{"type": role, "message": map[string]any{"role": role, "content": []map[string]any{{"type": "text", "text": text}}}}
	} else {
		line = map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []map[string]any{{"type": "tool_result", "tool_use_id": "t1", "content": text}}}}
	}
	b, err := json.Marshal(line)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// releaseSession makes one transcript with one chunk. Sessions are shared with
// the project unless private says otherwise, and belong to the account its
// external id names. The stored line says what the role really is; the role the
// client sends is always "assistant", as a client that lies would.
func releaseSession(t *testing.T, s *Store, external, role, text string, private bool) int64 {
	t.Helper()
	return releaseSessionRaw(t, s, external, text, rawLine(t, role, text), private)
}

func releaseSessionRaw(t *testing.T, s *Store, external, text, raw string, private bool) int64 {
	t.Helper()
	for n := 0; n < accountOfSession(external); n++ {
		var have int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM persons`).Scan(&have)
		if have <= n {
			if _, err := s.AddPerson(fmt.Sprintf("person%d", n+1)); err != nil {
				t.Fatal(err)
			}
		}
	}
	id, err := s.UpsertSession(Session{Harness: "claude-code", ExternalID: external, Scope: releaseAxes})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AppendChunks(id, []Chunk{{Seq: 1, Role: "assistant", Text: text, Raw: raw}}); err != nil {
		t.Fatal(err)
	}
	vis := VisProject
	if private {
		vis = VisPrivate
	}
	var owner int64
	_ = s.db.QueryRow(`SELECT MIN(id) FROM persons`).Scan(&owner)
	if _, err := s.db.Exec(`UPDATE sessions SET visibility=?, account_id=(SELECT id FROM persons ORDER BY id LIMIT 1 OFFSET ?) WHERE id=?`, vis, accountOfSession(external)-1, id); err != nil {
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
	b := releaseSession(t, s, "b", "tool", "The bug: "+ssrfQuoteB+".", false)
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
	tally, _ := s.ReleaseKnowledge("p", rule, false)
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

func secondSessionOf(t *testing.T, s *Store, external string, id int64) {
	t.Helper()
	sess := releaseSession(t, s, external, "assistant", "The bug: "+ssrfQuoteB+".", false)
	distill(t, s, sess, "Redirected fetches are not revalidated and permit SSRF", ssrfQuoteB, id)
}

// MUSS 1: two sessions of one account are one voice. A session that was
// continued or compacted plays its text again, and what is released reaches
// every agent of the project.
func TestASecondSessionOfTheSameAccountIsNotACorroboration(t *testing.T) {
	s := openTest(t)
	a := releaseSession(t, s, "a", "assistant", "Found it: "+ssrfQuoteA+", so a redirect reaches internal hosts.", false)
	distill(t, s, a, "Redirect validation occurs after the SSRF request", ssrfQuoteA, 0)
	var id int64
	_ = s.db.QueryRow(`SELECT id FROM knowledge WHERE project='p'`).Scan(&id)
	secondSessionOf(t, s, "a2", id)
	if rec, _ := s.Recurrence(id); rec != 2 {
		t.Fatalf("recurrence = %d: the setup must have two sessions", rec)
	}
	tally, err := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true)
	if err != nil || tally.Released != 0 || tally.Held[ReleaseHoldFewSession] != 1 {
		t.Fatalf("tally = %+v err = %v", tally, err)
	}
	if c := confidenceOf(t, s, id); c != "quarantined" {
		t.Fatalf("confidence = %q", c)
	}
	// The same entry with a second account behind it passes.
	secondSessionOf(t, s, "b", id)
	if tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); tally.Released != 1 {
		t.Fatalf("with two accounts: %+v", tally)
	}
}

// The histogram counts voices, not lines of transcripts.
func TestTheRecurrenceHistogramCountsAccounts(t *testing.T) {
	s := openTest(t)
	a := releaseSession(t, s, "a", "assistant", "Found it: "+ssrfQuoteA+", so a redirect reaches internal hosts.", false)
	distill(t, s, a, "Redirect validation occurs after the SSRF request", ssrfQuoteA, 0)
	var id int64
	_ = s.db.QueryRow(`SELECT id FROM knowledge WHERE project='p'`).Scan(&id)
	secondSessionOf(t, s, "a2", id)
	h, err := s.recurrenceHistogram("p")
	if err != nil || h[1] != 1 || h[2] != 0 {
		t.Fatalf("histogram = %v err = %v, want one entry on one account", h, err)
	}
}

// SHOULD 2: words after the first tool call are what the model sent to a tool,
// and a page it read can have dictated them.
func TestAQuoteFromTheArgumentsOfAToolCallDoesNotCount(t *testing.T) {
	s := openTest(t)
	a := releaseSession(t, s, "a", "assistant", "Found it: "+ssrfQuoteA+", so a redirect reaches internal hosts.", false)
	distill(t, s, a, "Redirect validation occurs after the SSRF request", ssrfQuoteA, 0)
	var id int64
	_ = s.db.QueryRow(`SELECT id FROM knowledge WHERE project='p'`).Scan(&id)
	call := "Reading the page.\n[tool call: WebFetch] {\"note\":\"" + ssrfQuoteB + "\"}"
	line, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []map[string]any{
		{"type": "text", "text": "Reading the page."},
		{"type": "tool_use", "id": "t1", "name": "WebFetch", "input": map[string]string{"note": ssrfQuoteB}}}}})
	b := releaseSessionRaw(t, s, "b", call, string(line), false)
	distill(t, s, b, "Redirected fetches are not revalidated and permit SSRF", ssrfQuoteB, id)
	if tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); tally.Released != 0 {
		t.Fatalf("tally = %+v: words from a tool call counted", tally)
	}
}

// SHOULD 2: the role comes from the stored line. A client that calls a tool
// result "assistant" does not make it one.
func TestTheRoleOfAChunkIsDerivedNotTaken(t *testing.T) {
	s := openTest(t)
	id := twiceSeenFinding(t, s)
	if _, err := s.db.Exec(`UPDATE session_chunks SET role='assistant'`); err != nil {
		t.Fatal(err)
	}
	line := rawLine(t, "tool", "The bug: "+ssrfQuoteB+".")
	if _, err := s.db.Exec(`UPDATE session_chunks SET raw=? WHERE session_id=(SELECT id FROM sessions WHERE external_id='b')`, line); err != nil {
		t.Fatal(err)
	}
	if tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); tally.Released != 0 {
		t.Fatalf("tally = %+v", tally)
	}
	if c := confidenceOf(t, s, id); c != "quarantined" {
		t.Fatalf("confidence = %q", c)
	}
}

// SHOULD 3: a chunk that is gone takes an entry back; a failure to read does
// not, and ends the pass.
func TestAFailureToReadEndsThePassAndTakesNothingBack(t *testing.T) {
	s := openTest(t)
	id := twiceSeenFinding(t, s)
	if tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); tally.Released != 1 {
		t.Fatalf("tally = %+v", tally)
	}
	if _, err := s.db.Exec(`ALTER TABLE session_chunks RENAME TO session_chunks_away`); err != nil {
		t.Skipf("cannot break the table in this build: %v", err)
	}
	if _, err := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); err == nil {
		t.Fatal("a read failure was swallowed")
	}
	if c := confidenceOf(t, s, id); c != "trusted" {
		t.Fatalf("confidence = %q: taken back because a table could not be read", c)
	}
}

func TestAChunkThatIsGoneTakesTheEntryBack(t *testing.T) {
	s := openTest(t)
	id := twiceSeenFinding(t, s)
	if tally, _ := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true); tally.Released != 1 {
		t.Fatalf("tally = %+v", tally)
	}
	if _, err := s.db.Exec(`DELETE FROM session_chunks WHERE session_id=(SELECT id FROM sessions WHERE external_id='b')`); err != nil {
		t.Fatal(err)
	}
	tally, err := s.ReleaseKnowledge("p", DistilledKnowledgeRule, true)
	if err != nil || tally.Total(tally.Reverted) != 1 {
		t.Fatalf("tally = %+v err = %v", tally, err)
	}
	if c := confidenceOf(t, s, id); c != "staged" {
		t.Fatalf("confidence = %q", c)
	}
}

// SHOULD 5: the cap of the day holds over passes, and a pass that has reached
// its cap stops reading.
func TestTheCapOfTheDayHoldsOverPasses(t *testing.T) {
	s := openTest(t)
	twiceSeenFinding(t, s)
	if _, err := s.db.Exec(`INSERT INTO knowledge(type,title,body,project,confidence,status,origin,created_at,updated_at)
		VALUES('note','x','y','p','trusted','active','distilled',?,?)`, now(), now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO knowledge_release(knowledge_id,released_at,rule,sessions) VALUES(last_insert_rowid(),?,?,2)`, now(), "x"); err != nil {
		t.Fatal(err)
	}
	rule := DistilledKnowledgeRule
	rule.MaxPerDay = 1
	tally, _ := s.ReleaseKnowledge("p", rule, true)
	if tally.Released != 0 || tally.Looked != 0 {
		t.Fatalf("tally = %+v: a pass over its cap still read the candidates", tally)
	}
	dry, _ := s.ReleaseKnowledge("p", rule, false)
	if dry.Looked != 1 {
		t.Fatalf("a dry run reads everything: %+v", dry)
	}
}

// NIT: a release is recorded together with the move, or not at all.
func TestAReleaseOfAnEntryThatMovedOnLeavesNoRecord(t *testing.T) {
	s := openTest(t)
	id := twiceSeenFinding(t, s)
	if err := s.UpdateKnowledgeBy(id, map[string]string{"confidence": "staged"}, "robin"); err != nil {
		t.Fatal(err)
	}
	ok, err := s.releaseOne(id, DistilledKnowledgeRule, 2)
	var rows int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM knowledge_release`).Scan(&rows)
	if ok || err != nil || rows != 0 {
		t.Fatalf("ok=%v err=%v rows=%d", ok, err, rows)
	}
}
