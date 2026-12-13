package store

import (
	"database/sql"
	"testing"
)

// REQ-848: a database that has the tables of the event log from before the
// events of sessions learns them without losing rows, and keeps its check.
func TestADatabaseOfBeforeLearnsTheEventsOfSessions(t *testing.T) {
	db, err := sql.Open("sqlite", t.TempDir()+"/old.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE workflow_events(id INTEGER PRIMARY KEY, kind TEXT NOT NULL CHECK(kind IN ('pr.merged','pr.opened','pr.pushed','idea.created','idea.discussion_closed','schedule')), project TEXT NOT NULL)`,
		`CREATE TABLE workflow_triggers(id INTEGER PRIMARY KEY, event_kind TEXT NOT NULL CHECK(event_kind IN ('pr.merged','pr.opened','pr.pushed','idea.created','idea.discussion_closed','schedule')))`,
		`INSERT INTO workflow_events(kind,project) VALUES('schedule','p')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO workflow_events(kind,project) VALUES('session.ended','p')`); err == nil {
		t.Fatal("the old table already knows the event")
	}
	for i := 0; i < 2; i++ {
		if err := allowEventSession(db); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`INSERT INTO workflow_events(kind,project) VALUES('session.ended','p')`,
		`INSERT INTO workflow_events(kind,project) VALUES('session.idle','p')`,
		`INSERT INTO workflow_triggers(event_kind) VALUES('session.idle')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO workflow_events(kind,project) VALUES('nonsense','p')`); err == nil {
		t.Fatal("the check no longer holds")
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM workflow_events`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("rows: %d %v", n, err)
	}
}

// A new database already has the kinds in its schema, and the widening leaves it alone.
func TestANewDatabaseKnowsTheEventsOfSessions(t *testing.T) {
	st, err := Open(t.TempDir() + "/new.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.db.Exec(`INSERT INTO workflow_events(kind,project,origin_kind,dedupe_key,created_at) VALUES('session.idle','p','system','k1','2026-12-14T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := allowEventSession(st.db); err != nil {
		t.Fatal(err)
	}
}
