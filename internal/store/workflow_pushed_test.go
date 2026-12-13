package store

import (
	"database/sql"
	"testing"
	"time"
)

func pushedEvents(t *testing.T, st *Store, pr string) int {
	t.Helper()
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM workflow_events WHERE kind=? AND subject_id=?`, EventPRPushed, pr).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// REQ-833, AC-833.7: a push to an open pull request is an event, at most one
// per pull request in the window; opening, editing and the merge are none, and
// neither is a push after the merge.
func TestAPushToAnOpenPullRequestIsOneDebouncedEvent(t *testing.T) {
	st := prFixture(t)
	record := func(action, state string) {
		t.Helper()
		if _, err := st.RecordPullRequest(prEvent(7, action, state, "feat/x")); err != nil {
			t.Fatal(err)
		}
	}
	record("opened", "open")
	record("edited", "open")
	if n := pushedEvents(t, st, "7"); n != 0 {
		t.Fatalf("events before a push: %d", n)
	}
	record("synchronize", "open")
	record("synchronize", "open")
	record("synchronize", "open")
	if n := pushedEvents(t, st, "7"); n != 1 {
		t.Fatalf("three pushes inside the window made %d events", n)
	}
	// Another pull request has its own window.
	if _, err := st.RecordPullRequest(prEvent(8, "synchronize", "open", "feat/y")); err != nil {
		t.Fatal(err)
	}
	if n := pushedEvents(t, st, "8"); n != 1 {
		t.Fatalf("second pull request: %d", n)
	}
	// After the window the next push is an event again.
	old := time.Now().UTC().Add(-PRPushedWindow - time.Minute).Format(time.RFC3339)
	if _, err := st.db.Exec(`UPDATE workflow_events SET created_at=?, dedupe_key=dedupe_key||'-old' WHERE kind=? AND subject_id='7'`, old, EventPRPushed); err != nil {
		t.Fatal(err)
	}
	record("synchronize", "open")
	if n := pushedEvents(t, st, "7"); n != 2 {
		t.Fatalf("push after the window: %d", n)
	}
	// A push after the merge makes no event.
	record("closed", "merged")
	record("synchronize", "open")
	if n := pushedEvents(t, st, "7"); n != 2 {
		t.Fatalf("push after the merge: %d", n)
	}
}

// A database created before the event existed learns it without losing rows.
func TestADatabaseOfBeforeLearnsThePushEvent(t *testing.T) {
	db, err := sql.Open("sqlite", t.TempDir()+"/old.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		`CREATE TABLE workflow_events(id INTEGER PRIMARY KEY, kind TEXT NOT NULL CHECK(kind IN ('pr.merged','idea.created','idea.discussion_closed','schedule')), project TEXT NOT NULL)`,
		`CREATE TABLE workflow_triggers(id INTEGER PRIMARY KEY, event_kind TEXT NOT NULL CHECK(event_kind IN ('pr.merged','idea.created','idea.discussion_closed','schedule')))`,
		`INSERT INTO workflow_events(kind,project) VALUES('pr.merged','p')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO workflow_events(kind,project) VALUES('pr.pushed','p')`); err == nil {
		t.Fatal("the old table already knows the event")
	}
	for i := 0; i < 2; i++ { // twice: the second call leaves it alone
		if err := allowEventPRPushed(db); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{`INSERT INTO workflow_events(kind,project) VALUES('pr.pushed','p')`, `INSERT INTO workflow_triggers(event_kind) VALUES('pr.pushed')`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM workflow_events`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("rows: %d %v", n, err)
	}
	if _, err := db.Exec(`INSERT INTO workflow_events(kind,project) VALUES('nonsense','p')`); err == nil {
		t.Fatal("the check no longer holds")
	}
}
