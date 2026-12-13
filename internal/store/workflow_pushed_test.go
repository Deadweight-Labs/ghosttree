package store

import (
	"context"
	"database/sql"
	"testing"
)

func pushedEvents(t *testing.T, st *Store, pr string) int {
	t.Helper()
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM workflow_events WHERE kind=? AND subject_id=?`, EventPRPushed, pr).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A database created before the event existed learns it without losing rows.
func TestADatabaseOfBeforeLearnsThePushEvent(t *testing.T) {
	db, err := sql.Open("sqlite", t.TempDir()+"/old.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// A pool of several connections: all of them must see the new definition.
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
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
	// Every connection of the pool reads the widened definition, and none was
	// left with the schema writable.
	ctx := context.Background()
	var conns []*sql.Conn
	for i := 0; i < 4; i++ {
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		if _, err := c.ExecContext(ctx, `INSERT INTO workflow_events(kind,project) VALUES('pr.pushed','q')`); err != nil {
			t.Fatalf("connection %d: %v", i, err)
		}
		var on int
		if err := c.QueryRowContext(ctx, `PRAGMA writable_schema`).Scan(&on); err != nil || on != 0 {
			t.Fatalf("connection %d writable_schema=%d %v", i, on, err)
		}
	}
	for _, c := range conns {
		c.Close()
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM workflow_events`).Scan(&n); err != nil || n != 6 {
		t.Fatalf("rows: %d %v", n, err)
	}
	if _, err := db.Exec(`INSERT INTO workflow_events(kind,project) VALUES('nonsense','p')`); err == nil {
		t.Fatal("the check no longer holds")
	}
}
