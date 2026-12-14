package store

import (
	"strings"
	"testing"
	"time"

	actordomain "github.com/Deadweight-Labs/ghosttree/internal/actor"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// balanceFixture is an open store with one session and one request in a project.
type balanceFixture struct {
	st      *Store
	sess    Session
	request int64
	crit    []int64
}

func newBalanceFixture(t *testing.T, ext string) balanceFixture {
	t.Helper()
	st := accessFixture(t)
	st.SetAccessMode(AccessMode{Enforce: true})
	sess := addSession(t, st, ext, 1, roleProject, "mainex", "", nil)
	d, err := st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "T", Scope: scope.Axes{Project: roleProject}, Person: "robin"}, Criteria: []string{"one", "two"}})
	if err != nil {
		t.Fatal(err)
	}
	f := balanceFixture{st: st, sess: sess, request: d.Request.ID}
	for _, c := range d.Criteria {
		f.crit = append(f.crit, c.ID)
	}
	return f
}

func (f balanceFixture) balance(t *testing.T) SessionBalance {
	t.Helper()
	b, err := f.st.Access(Principal{ID: "person:1", Label: "robin"}).SessionBalance(f.sess)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A session that only read has an empty balance, and the outcome says so: it is
// not reported as a success because its last turn ended cleanly (REQ-85 AC-4,
// REQ-167 AC-5).
func TestSessionBalanceOfASessionWithoutChangesIsEmpty(t *testing.T) {
	f := newBalanceFixture(t, "quiet")
	b := f.balance(t)
	if !b.Empty() || b.Facts() != 0 || b.Outcome() != OutcomeEmpty {
		t.Fatalf("balance = %+v outcome %q", b, b.Outcome())
	}
	if len(b.Narrative) != 0 || len(b.Work) != 0 {
		t.Errorf("nothing told, nothing assigned: %+v", b)
	}
}

// Every number is a list of rows: knowledge by its stamp, criteria with their
// request, commits of the session. The outcome of the balance and the outcome
// counted by one query agree.
func TestSessionBalanceListsTheRowsBehindEachNumber(t *testing.T) {
	f := newBalanceFixture(t, "busy")
	if err := f.st.SetCriterionState(f.crit[0], "met", requestdomain.Evidence{Kind: "commit", Ref: "abcdef1234567890", Person: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RecordActor(actordomain.Criterion, f.crit[0], actordomain.Actor{Kind: actordomain.Agent, Harness: "claude-code", SessionID: f.sess.ID}); err != nil {
		t.Fatal(err)
	}
	k, err := f.st.InsertKnowledge(Knowledge{Type: "pitfall", Title: "Found", Body: "b", Scope: scope.Axes{Project: roleProject}, Person: "robin", Confidence: "trusted"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.RecordActor(actordomain.Knowledge, k, actordomain.Actor{Kind: actordomain.Agent, Harness: "claude-code", SessionID: f.sess.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.db.Exec(`INSERT INTO session_commits(session_id,project,sha,source,recorded_at) VALUES(?,?,?,'reported',?)`, f.sess.ID, roleProject, "0123456789abcdef", time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	b := f.balance(t)
	if len(b.Criteria) != 1 || len(b.Knowledge) != 1 || len(b.Commits) != 1 || b.Facts() != 3 {
		t.Fatalf("balance = %+v", b)
	}
	if b.Knowledge[0].ID != k || b.Criteria[0].RequestID != f.request || b.Commits[0].SHA != "0123456789abcdef" {
		t.Errorf("rows do not point at what was written: %+v", b)
	}
	if b.Outcome() != OutcomeChanged {
		t.Errorf("outcome = %q", b.Outcome())
	}
	assertOutcomeAgrees(t, f, OutcomeChanged)
}

// Work left active or paused makes the outcome "open", whatever else was done;
// finished work does not. Nothing here ever says "reached".
func TestSessionOutcomeIsOpenWhileWorkIsLeft(t *testing.T) {
	f := newBalanceFixture(t, "work")
	w, _, err := f.st.StartRequestWork(f.request, f.sess.ID, "primary", "a")
	if err != nil {
		t.Fatal(err)
	}
	if got := f.balance(t).Outcome(); got != OutcomeOpen {
		t.Fatalf("active work: outcome %q", got)
	}
	assertOutcomeAgrees(t, f, OutcomeOpen)
	if _, err := f.st.FinishRequestWork(w.ID, "paused", "Derived handover (written by a ghosttree workflow, not by the agent): x.\nRecorded: nothing in the ledger.\nSummary (small model, derived, may be wrong): Worked on T, one criterion left.", "workflow:test"); err != nil {
		t.Fatal(err)
	}
	b := f.balance(t)
	if b.Outcome() != OutcomeOpen || len(b.OpenWork()) != 1 {
		t.Fatalf("paused work: %+v", b)
	}
	if len(b.Narrative) != 1 || !b.Narrative[0].Derived || b.Narrative[0].Text != "Worked on T, one criterion left." {
		t.Errorf("only the sentence of the model is told, marked derived: %+v", b.Narrative)
	}
	assertOutcomeAgrees(t, f, OutcomeOpen)
	if _, err := f.st.db.Exec(`UPDATE request_work SET state='completed' WHERE id=?`, w.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.balance(t).Outcome(); got != OutcomeEmpty {
		t.Errorf("finished work with no changes: outcome %q", got)
	}
}

// A summary the agent wrote is told as one short passage and not marked derived;
// a derived handover without a sentence tells nothing.
func TestSessionBalanceNarrativeIsOneShortPassage(t *testing.T) {
	long := strings.Repeat("wort ", 200)
	n, ok := narrativeOf(BalanceWork{WorkID: 1, RequestID: 2, Summary: "Erst das.\nDann das.\n" + long})
	if !ok || n.Derived || n.Text != "Erst das." {
		t.Fatalf("agent summary = %+v %v", n, ok)
	}
	n, ok = narrativeOf(BalanceWork{Summary: long})
	if !ok || len([]rune(n.Text)) > narrativeMax {
		t.Errorf("not cut: %d runes", len([]rune(n.Text)))
	}
	if _, ok := narrativeOf(BalanceWork{Summary: "Derived handover (x): ended.\nRecorded: nothing in the ledger."}); ok {
		t.Error("the facts of a derived handover are the balance, not a narrative")
	}
}

// Rows the viewer cannot read stay out of the counts: a private session of
// another account has no balance for a member at all, and its owner sees it.
func TestSessionBalanceFollowsTheVisibilityOfTheSession(t *testing.T) {
	f := newVisFixture(t)
	if _, err := f.st.db.Exec(`INSERT INTO session_commits(session_id,project,sha,source,recorded_at) VALUES(?,?,?,'reported',?)`, f.b.ID, roleProject, "fedcba9876543210", tsz); err != nil {
		t.Fatal(err)
	}
	mia, rex := viewer(f.st, "person:3", "mia"), viewer(f.st, "person:4", "rex")
	if rex.CanSeeSessionMeta(f.b) {
		t.Fatal("a private session of mia must not show for rex")
	}
	b, err := mia.SessionBalance(f.b)
	if err != nil || len(b.Commits) != 1 {
		t.Fatalf("owner: %+v %v", b, err)
	}
	counts, err := f.st.SessionOutcomeCounts(rex, SessionFilter{Project: roleProject})
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, c := range counts {
		total += c.Count
	}
	if total != 3 { // c, d (shared with rex) and e (his own); a and b are private to others
		t.Errorf("rex counts %d sessions: %+v", total, counts)
	}
}

// The outcome counts group by harness over finished sessions only.
func TestSessionOutcomeCountsGroupByHarness(t *testing.T) {
	st := accessFixture(t)
	st.SetAccessMode(AccessMode{Enforce: true})
	for _, h := range []struct{ harness, ext string }{{"claude-code", "c1"}, {"claude-code", "c2"}, {"codex", "x1"}} {
		if _, err := st.UpsertSession(Session{Harness: h.harness, ExternalID: h.ext, AccountID: 1, Scope: scope.Axes{Project: roleProject}}); err != nil {
			t.Fatal(err)
		}
	}
	// c2 was seen just now and still runs; the others are over.
	if _, err := st.db.Exec(`UPDATE sessions SET last_seen_at=? WHERE external_id='c2'`, time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE sessions SET last_seen_at='2026-01-01T00:00:00Z' WHERE external_id IN ('c1','x1')`); err != nil {
		t.Fatal(err)
	}
	counts, err := st.SessionOutcomeCounts(viewer(st, "person:1", "robin"), SessionFilter{LiveWithin: 30 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, c := range counts {
		got[c.Harness+"/"+c.Outcome] += c.Count
	}
	if got["claude-code/empty"] != 1 || got["codex/empty"] != 1 || len(got) != 2 {
		t.Errorf("counts = %v", got)
	}
}

func assertOutcomeAgrees(t *testing.T, f balanceFixture, want string) {
	t.Helper()
	got, err := f.st.sessionOutcome(f.sess, instanceOwnerID(f.st.db))
	if err != nil || got != want {
		t.Errorf("query outcome = %q %v, balance says %q", got, err, want)
	}
}
