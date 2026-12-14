package store

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

const (
	hdA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hdB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	hdC = "cccccccccccccccccccccccccccccccccccccccc"
	hdD = "dddddddddddddddddddddddddddddddddddddddd"
)

func prEventAt(number int64, action, state, head, sha string) PullRequestChange {
	c := prEvent(number, action, state, head)
	c.HeadSHA, c.HeadAt = sha, time.Now().UTC().Format(time.RFC3339)
	return c
}

func eventsOf(t *testing.T, st *Store, kind, pr string) []string {
	t.Helper()
	rows, err := st.db.Query(`SELECT COALESCE(json_extract(data,'$.head_sha'),'') FROM workflow_events WHERE kind=? AND subject_id=? ORDER BY id`, kind, pr)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// backdate moves every event of a pull request and its pending push out of the
// window, as if the time had passed.
func backdate(t *testing.T, st *Store, pr string) {
	t.Helper()
	old := time.Now().UTC().Add(-PRPushedWindow - time.Minute).Format(time.RFC3339)
	if _, err := st.db.Exec(`UPDATE workflow_events SET created_at=? WHERE subject_id=?`, old, pr); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE pr_review_pending SET due_at=? WHERE pr=?`, old, pr); err != nil {
		t.Fatal(err)
	}
}

// AC-838.1: opening and reopening make pr.opened, pushes make pr.pushed, with
// one event per head commit and at most one per pull request in the window; a
// push inside the window is kept, the youngest head wins and becomes the event
// when the window has passed.
func TestOpenedAndPushedShareOneWindowAndTheYoungestHeadWins(t *testing.T) {
	st := prFixture(t)
	record := func(action, state, sha string) {
		t.Helper()
		if _, err := st.RecordPullRequest(prEventAt(7, action, state, "feat/x", sha)); err != nil {
			t.Fatal(err)
		}
	}
	record("opened", "open", hdA)
	record("edited", "open", hdA)
	if got := eventsOf(t, st, EventPROpened, "7"); len(got) != 1 || got[0] != hdA {
		t.Fatalf("opened events: %v", got)
	}
	// Three pushes inside the window: no event yet, one pending entry.
	record("synchronize", "open", hdB)
	record("synchronize", "open", hdC)
	record("synchronize", "open", hdD)
	if got := eventsOf(t, st, EventPRPushed, "7"); len(got) != 0 {
		t.Fatalf("pushes inside the window made events: %v", got)
	}
	var pendingHead string
	if err := st.db.QueryRow(`SELECT head_sha FROM pr_review_pending WHERE pr=7`).Scan(&pendingHead); err != nil || pendingHead != hdD {
		t.Fatalf("pending head %q (%v): the youngest head wins", pendingHead, err)
	}
	// Not due yet: dispatching changes nothing.
	mustDispatch(t, st)
	if got := eventsOf(t, st, EventPRPushed, "7"); len(got) != 0 {
		t.Fatalf("flushed before the window passed: %v", got)
	}
	if events, _ := st.WorkflowWorkPending(); events {
		t.Fatal("work is pending although nothing is due")
	}
	// Another pull request has its own window.
	if _, err := st.RecordPullRequest(prEventAt(8, "synchronize", "open", "feat/y", hdA)); err != nil {
		t.Fatal(err)
	}
	if got := eventsOf(t, st, EventPRPushed, "8"); len(got) != 1 {
		t.Fatalf("second pull request: %v", got)
	}
	// After the window the pending head becomes the one event.
	backdate(t, st, "7")
	if events, _ := st.WorkflowWorkPending(); !events {
		t.Fatal("a due push is work for the dispatcher")
	}
	mustDispatch(t, st)
	if got := eventsOf(t, st, EventPRPushed, "7"); len(got) != 1 || got[0] != hdD {
		t.Fatalf("flushed events: %v", got)
	}
	var left int
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM pr_review_pending`).Scan(&left)
	if left != 0 {
		t.Fatalf("pending entries left: %d", left)
	}
	// Dedupe per head commit: the same push delivered again makes nothing, not
	// even a pending entry that would flush into a duplicate.
	backdate(t, st, "7")
	record("synchronize", "open", hdD)
	mustDispatch(t, st)
	if got := eventsOf(t, st, EventPRPushed, "7"); len(got) != 1 {
		t.Fatalf("a redelivery made an event: %v", got)
	}
	// A reopened pull request at a new head is an opened event again.
	backdate(t, st, "7")
	record("reopened", "open", hdB)
	if got := eventsOf(t, st, EventPROpened, "7"); len(got) != 2 {
		t.Fatalf("reopened: %v", got)
	}
	// A push after the merge makes no event, and a pending one is dropped.
	record("synchronize", "open", hdC)
	record("closed", "merged", hdC)
	backdate(t, st, "7")
	mustDispatch(t, st)
	record("synchronize", "open", hdA)
	if got := eventsOf(t, st, EventPRPushed, "7"); len(got) != 1 {
		t.Fatalf("after the merge: %v", got)
	}
}

// A database that knows pr.pushed but not pr.opened learns it without losing rows.
func TestADatabaseWithoutOpenedLearnsThePROpenedEvent(t *testing.T) {
	db, err := sql.Open("sqlite", t.TempDir()+"/old.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(4)
	for _, q := range []string{
		`CREATE TABLE workflow_events(id INTEGER PRIMARY KEY, kind TEXT NOT NULL CHECK(kind IN ('pr.merged','pr.pushed','idea.created','idea.discussion_closed','schedule')), project TEXT NOT NULL)`,
		`CREATE TABLE workflow_triggers(id INTEGER PRIMARY KEY, event_kind TEXT NOT NULL CHECK(event_kind IN ('pr.merged','pr.pushed','idea.created','idea.discussion_closed','schedule')))`,
		`INSERT INTO workflow_events(kind,project) VALUES('pr.pushed','p')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO workflow_events(kind,project) VALUES('pr.opened','p')`); err == nil {
		t.Fatal("the old database took the new kind")
	}
	if err := allowEventPROpened(db); err != nil {
		t.Fatal(err)
	}
	if err := allowEventPROpened(db); err != nil {
		t.Fatalf("a second pass: %v", err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM workflow_events`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows after the change: %d (%v)", n, err)
	}
	for _, q := range []string{`INSERT INTO workflow_events(kind,project) VALUES('pr.opened','q')`, `INSERT INTO workflow_triggers(event_kind) VALUES('pr.opened')`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func reviewItems() []ReviewItem {
	return []ReviewItem{
		{Ref: "AC-1.1", RequestID: 1, Number: 1, State: "open", Required: true, Verdict: VerdictProven, Where: "a.go", Quote: "func Do()"},
		{Ref: "AC-1.2", RequestID: 1, Number: 2, State: "open", Required: true, Verdict: VerdictOpen},
		{Ref: "AC-2.1", RequestID: 2, Number: 1, State: "open", Required: false, Verdict: VerdictOpen},
	}
}

// AC-838.5: the gate is released, blocked or pending by the review of the head
// commit; an owner overrides a blocked head commit with a reason, which is kept
// and shown, and a new commit needs a new decision.
func TestTheGateFollowsTheReviewOfTheHeadAndAnOwnerCanOverrideIt(t *testing.T) {
	st := prFixture(t)
	req := pkgRequestIn(t, st, prProject, "Anforderung")
	if _, err := st.CreatePackage(requestdomain.PackageInput{Project: prProject, Branch: "feat/x", Members: []requestdomain.PackageMember{{RequestID: req}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordPullRequest(prEventAt(7, "opened", "open", "feat/x", hdA)); err != nil {
		t.Fatal(err)
	}
	if g, err := st.PRGateFor(prProject, 7); err != nil || g.State != GateNone {
		t.Fatalf("no review yet: %+v %v", g, err)
	}
	rv, err := st.BeginPRReview(prProject, 7, hdA, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := st.PRGateFor(prProject, 7); g.State != GatePending {
		t.Fatalf("running: %+v", g)
	}
	if _, err := st.FinishPRReview(rv.ID, ReviewBlock, reviewItems(), ""); err != nil {
		t.Fatal(err)
	}
	g, _ := st.PRGateFor(prProject, 7)
	if g.State != GateBlocked || len(g.Blocking) != 1 || g.Blocking[0].Ref != "AC-1.2" {
		t.Fatalf("blocked: %+v", g)
	}
	if g.Review.Proven != 1 || g.Review.Open != 2 || g.Review.Blocked != 1 {
		t.Fatalf("counts: %+v", g.Review)
	}
	// A reason is needed; a person without the right is refused.
	if _, err := st.OverridePRGate("person:1", prProject, 7, hdA, revAt(t, st, hdA), "kurz"); !errors.Is(err, ErrOverrideRefused) {
		t.Fatalf("override without a reason: %v", err)
	}
	if _, err := st.OverridePRGate("person:99", prProject, 7, hdA, revAt(t, st, hdA), "Ein ausreichend langer Grund"); err == nil {
		t.Fatal("a stranger overrode the gate")
	}
	// The request of the package gets the activity.
	o, err := st.OverridePRGate("person:1", prProject, 7, hdA, revAt(t, st, hdA), "Ein ausreichend langer Grund")
	if err != nil || o.HeadSHA != hdA || o.Reason == "" {
		t.Fatalf("override: %+v %v", o, err)
	}
	g, _ = st.PRGateFor(prProject, 7)
	if g.State != GateOverridden || g.Override == nil || !strings.Contains(g.Override.Reason, "Grund") {
		t.Fatalf("overridden: %+v", g)
	}
	var acts int
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM request_activity WHERE request_id=? AND kind='gate.overridden' AND data LIKE '%Grund%'`, req).Scan(&acts)
	if acts != 1 {
		t.Fatalf("activity entries: %d", acts)
	}
	// The override belongs to the commit: a new head is pending again.
	if _, err := st.RecordPullRequest(prEventAt(7, "synchronize", "open", "feat/x", hdB)); err != nil {
		t.Fatal(err)
	}
	if g, _ := st.PRGateFor(prProject, 7); g.State != GatePending {
		t.Fatalf("new head: %+v", g)
	}
	rv2, _ := st.BeginPRReview(prProject, 7, hdB, 2, false)
	if _, err := st.FinishPRReview(rv2.ID, ReviewPass, nil, ""); err != nil {
		t.Fatal(err)
	}
	if g, _ := st.PRGateFor(prProject, 7); g.State != GateReleased {
		t.Fatalf("released: %+v", g)
	}
	// Nothing to override on a review that passes.
	if _, err := st.OverridePRGate("person:1", prProject, 7, hdB, revAt(t, st, hdB), "Ein ausreichend langer Grund"); !errors.Is(err, ErrOverrideRefused) {
		t.Fatalf("override of a passing review: %v", err)
	}
	// A review that did not run through blocks like a failure.
	rv3, _ := st.BeginPRReview(prProject, 7, hdB, 3, false)
	if _, err := st.FinishPRReview(rv3.ID, ReviewFailed, nil, ""); err != nil {
		t.Fatal(err)
	}
	if g, _ := st.PRGateFor(prProject, 7); g.State != GateBlocked {
		t.Fatalf("failed review: %+v", g)
	}
	// The owner saw hdB; a push to hdC before the click moves the head, and
	// the override of the commit nobody looked at is refused.
	if _, err := st.RecordPullRequest(prEventAt(7, "synchronize", "open", "feat/x", hdC)); err != nil {
		t.Fatal(err)
	}
	rv4, _ := st.BeginPRReview(prProject, 7, hdC, 4, false)
	if _, err := st.FinishPRReview(rv4.ID, ReviewBlock, reviewItems(), ""); err != nil {
		t.Fatal(err)
	}
	const why = "Ein ausreichend langer Grund"
	if _, err := st.OverridePRGate("person:1", prProject, 7, hdB, revAt(t, st, hdB), why); !errors.Is(err, ErrOverrideRefused) || !strings.Contains(err.Error(), "moved") {
		t.Fatalf("override of a head that was left: %v", err)
	}
	if _, err := st.OverridePRGate("person:1", prProject, 7, hdC, revAt(t, st, hdB), why); !errors.Is(err, ErrOverrideRefused) {
		t.Fatalf("override with another review: %v", err)
	}
	if _, err := st.OverridePRGate("person:1", prProject, 7, "", 0, why); !errors.Is(err, ErrOverrideRefused) {
		t.Fatalf("override without what was seen: %v", err)
	}
	if g, _ := st.PRGateFor(prProject, 7); g.State != GateBlocked || g.Override != nil {
		t.Fatalf("a refused override moved the gate: %+v", g)
	}
	if _, err := st.OverridePRGate("person:1", prProject, 7, hdC, revAt(t, st, hdC), why); err != nil {
		t.Fatalf("override of what was seen: %v", err)
	}
}

// A criterion holds the merge when it is contradicted, or open in a mandatory
// request and neither proven nor met nor waived.
func TestWhichCriteriaHoldTheMerge(t *testing.T) {
	for _, c := range []struct {
		item  ReviewItem
		block bool
	}{
		{ReviewItem{Verdict: VerdictProven, Required: true, State: "open"}, false},
		{ReviewItem{Verdict: VerdictOpen, Required: true, State: "open"}, true},
		{ReviewItem{Verdict: VerdictOpen, Required: true, State: "met"}, false},
		{ReviewItem{Verdict: VerdictOpen, Required: true, State: "waived"}, false},
		{ReviewItem{Verdict: VerdictOpen, Required: false, State: "open"}, false},
		{ReviewItem{Verdict: VerdictContradicted, Required: false, State: "met"}, true},
	} {
		if got := c.item.Blocks(); got != c.block {
			t.Errorf("%+v blocks=%v, want %v", c.item, got, c.block)
		}
	}
}

func revAt(t *testing.T, st *Store, head string) int64 {
	t.Helper()
	all, err := st.PRReviewsOf(prProject, 7)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		if r.HeadSHA == head {
			return r.Rev
		}
	}
	return 0
}
