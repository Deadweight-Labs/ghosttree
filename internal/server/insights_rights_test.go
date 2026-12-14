package server

import (
	"encoding/json"
	"fmt"
	"net/url"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// insightsHeldFixture hides a request, an idea and a pain of robin from everyone
// else (held entries) and adds a distilled request from robin's private session.
func insightsHeldFixture(t *testing.T, f *accessAPIFixture) {
	t.Helper()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.st.DB().Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	at := "2026-12-01T10:00:00Z"
	exec(`INSERT INTO ideas(id,project,title,state,reason,created_at,updated_at) VALUES(1,?,'open idea','open','',?,?),(2,?,'held idea','open','',?,?)`, accProject, at, at, accProject, at, at)
	exec(`INSERT INTO idea_authors(idea_id,account_id) VALUES(1,3),(2,1)`)
	exec(`INSERT INTO pains(id,project,title,state,created_at,updated_at) VALUES(1,?,'open pain','active',?,?),(2,?,'held pain','active',?,?)`, accProject, at, at, accProject, at, at)
	exec(`INSERT INTO pain_authors(pain_id,account_id) VALUES(1,3),(2,1)`)
	exec(`INSERT INTO held_entries(kind,entry_id,project,author_id,held_at) VALUES('request',?,?,1,?),('idea',2,?,1,?),('pain',2,?,1,?)`,
		f.id["r-robin"], accProject, at, accProject, at, accProject, at)
	exec(`INSERT INTO requests(id,type,title,state,project,origin,person,session_ref,created_at,updated_at) VALUES(900,'feature','distilled','open',?,'distilled','',?,?,?)`,
		accProject, fmt.Sprintf("session:%d", f.id["s-robin"]), at, at)
}

func TestInsightsCountExactlyWhatTheViewerMayRead(t *testing.T) {
	f := accessAPI(t, true)
	insightsHeldFixture(t, f)
	path := "/api/projects/" + url.PathEscape(accProject) + "/insights?bucket=month&from=2026-01-01&to=2026-12-31"
	type view struct {
		who             string
		req, idea, pain int
	}
	// robin (owner) sees everything; mia (member) neither robin's held entries nor
	// his private distilled request; gus (guest) the same.
	for _, w := range []view{{"robin", 3, 2, 2}, {"mia", 1, 1, 1}, {"gus", 1, 1, 1}} {
		var in store.Insights
		if err := json.Unmarshal([]byte(f.expect(t, w.who, 200, "GET", path, nil)), &in); err != nil {
			t.Fatal(err)
		}
		for kind, want := range map[string]int{"request": w.req, "idea": w.idea, "pain": w.pain} {
			c := in.Total.Created[kind]
			if c.N != want {
				t.Errorf("%s sees %d created %ss, want %d", w.who, c.N, kind, want)
			}
			// The linked list holds exactly what was counted.
			out := f.expect(t, w.who, 200, "GET", "/api/search?project="+accProject+"&q="+url.QueryEscape(c.Query), nil)
			var res map[string]json.RawMessage
			if err := json.Unmarshal([]byte(out), &res); err != nil {
				t.Fatal(err)
			}
			var list []json.RawMessage
			if err := json.Unmarshal(res[kind+"s"], &list); err != nil {
				t.Fatal(err)
			}
			if got := len(list); got != c.N {
				t.Errorf("%s: the list of %q has %d, the number says %d", w.who, c.Query, got, c.N)
			}
		}
		if in.Total.Open.N != w.req {
			t.Errorf("%s: %d open requests, want %d", w.who, in.Total.Open.N, w.req)
		}
	}
}

func TestInsightsOmitSourcesTheViewerMayNotRead(t *testing.T) {
	f := accessAPI(t, true)
	path := "/api/projects/" + url.PathEscape(accProject) + "/insights"
	var mia, gus map[string]any
	if err := json.Unmarshal([]byte(f.expect(t, "mia", 200, "GET", path, nil)), &mia); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(f.expect(t, "gus", 200, "GET", path, nil)), &gus); err != nil {
		t.Fatal(err)
	}
	has := func(doc map[string]any, key string) bool {
		_, ok := doc["pulse"].([]any)[0].(map[string]any)[key]
		return ok
	}
	// A guest reads packages and pull requests (request.read, project.read) but no sessions.
	for key, guestSees := range map[string]bool{"open_packages": true, "merged_prs": true, "active_agents": false} {
		if !has(mia, key) {
			t.Errorf("a member lacks %s", key)
		}
		if has(gus, key) != guestSees {
			t.Errorf("a guest sees %s: %v, want %v", key, has(gus, key), guestSees)
		}
	}
	total := func(doc map[string]any) map[string]any { return doc["total"].(map[string]any) }
	if _, ok := total(mia)["workflows"]; !ok {
		t.Error("a member lacks the workflow figures")
	}
	if _, ok := total(gus)["workflows"]; ok {
		t.Error("a guest sees the workflow figures")
	}
	if _, ok := total(gus)["created"].(map[string]any)["request"]; !ok {
		t.Error("a guest lacks the request figures")
	}
	f.expect(t, "gus", 400, "GET", path+"?branch=feat/x", nil)
	f.expect(t, "gus", 400, "GET", path+"?package=1", nil)
}
