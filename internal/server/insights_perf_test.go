package server

import (
	"fmt"
	"net/url"
	"testing"
	"time"
)

// A large project answers in well under a second for a member: the per-object
// read filter must not cost a query per object.
func TestInsightsStaysFastOnALargeProject(t *testing.T) {
	f := accessAPI(t, true)
	tx, err := f.st.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	at := "2026-11-10T10:00:00Z"
	for i := 0; i < 4000; i++ {
		state, done := "open", ""
		if i%2 == 0 {
			state, done = "done", at
		}
		if _, err := tx.Exec(`INSERT INTO requests(type,title,state,project,person,created_at,updated_at,done_at) VALUES('feature','r',?,?,?,?,?,?)`, state, accProject, "mia", at, at, done); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2000; i++ {
		if _, err := tx.Exec(`INSERT INTO ideas(project,title,state,reason,created_at,updated_at) VALUES(?,'i','open','',?,?)`, accProject, at, at); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO pains(project,title,state,created_at,updated_at) VALUES(?,'p','active',?,?)`, accProject, at, at); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3000; i++ {
		if _, err := tx.Exec(`INSERT INTO knowledge(type,title,body,project,confidence,person,created_at,updated_at) VALUES('note',?,'b',?,'trusted','mia',?,?)`, fmt.Sprint("k", i), accProject, at, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	path := "/api/projects/" + url.PathEscape(accProject) + "/insights?bucket=month"
	for _, who := range []string{"mia", "gus"} {
		start := time.Now()
		f.expect(t, who, 200, "GET", path, nil)
		t.Logf("%s: %v", who, time.Since(start))
		if d := time.Since(start); d > time.Second && !raceEnabled {
			t.Errorf("%s: insights took %v on a project with ~11000 objects", who, d)
		}
	}
}
