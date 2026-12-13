package main

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/humantask"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// seedHome fills an instance the way a long-used one looks (REQ-839): many
// repositories of different age in Robin's own namespace and in the
// organization, a few agents running and a hundred and fifty that long stopped,
// and an inbox with cards from today back to six weeks. Times are set back in a
// second connection once the store is closed; the returned function does it.
func seedHome(st *store.Store, project, room string, orgID int64, out map[string]string) func(path string) {
	robin := st.Access(store.Principal{ID: "person:1", Label: "Robin"})
	ns, err := st.EnsureUserNamespace("person:1")
	must(err)
	out["namespace"] = ns.Slug

	var backdate []func(db *sql.DB)
	ago := func(d time.Duration) string { return time.Now().UTC().Add(-d).Format(time.RFC3339) }

	// Repositories: twelve in the own namespace, each with a request that moved at a different time.
	for i := 1; i <= 12; i++ {
		remote := fmt.Sprintf("github.com/%s/projekt-%02d", ns.Slug, i)
		_, err := st.ClaimProject("person:1", remote, ns.Slug)
		must(err)
		d, err := st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "change", Title: fmt.Sprintf("Arbeit an Projekt %02d", i), Scope: scope.Axes{Project: remote}, Person: "Robin"}, Criteria: []string{"Läuft"}})
		must(err)
		age := time.Duration(i*i) * 7 * time.Hour
		id := d.Request.ID
		backdate = append(backdate, func(db *sql.DB) {
			_, err := db.Exec(`UPDATE requests SET updated_at=? WHERE id=?`, ago(age), id)
			must(err)
		})
	}

	// An open package with progress: four requirements, two of them met.
	var members []requestdomain.PackageMember
	var criteria []int64
	for i := 1; i <= 4; i++ {
		d, err := st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: fmt.Sprintf("Baustein %d des Zuhause-Umbaus", i), Scope: scope.Axes{Project: project}, Person: "Robin"}, Criteria: []string{"Fertig und geprüft"}})
		must(err)
		members = append(members, requestdomain.PackageMember{RequestID: d.Request.ID, Role: requestdomain.RolePflicht})
		criteria = append(criteria, d.Criteria[0].ID)
	}
	_, err = st.CreatePackage(requestdomain.PackageInput{Project: project, Branch: "feat/zuhause", Name: "Zuhause", Members: members, Person: "Robin"})
	must(err)
	for _, id := range criteria[:2] {
		must(st.SetCriterionState(id, "met", requestdomain.Evidence{Kind: "commit", Ref: "3b9fecd", Person: "Robin"}))
	}

	// Agents: six at work now, a hundred and fifty that have not been seen for days.
	long := func(i int) string { return ago(time.Duration(30+i*7) * time.Hour) }
	for i := 0; i < 150; i++ {
		prov := "claude"
		if i%3 == 0 {
			prov = "codex"
		}
		_, err := st.RegisterCoordAgent(store.CoordAgent{ExternalID: fmt.Sprintf("%s:mainex:old%04d-aaaa-4bbb-8ccc-0000000000%02d", prov, i, i%100), Provider: prov, PrincipalID: "person:1",
			Person: "Robin", DisplayName: "robin-alt", Machine: "mainex", Branch: "main", RoomKey: room, HookActivity: true, HookEvent: store.HookTurnEnd, RegisteredAt: long(i)})
		must(err)
	}
	for i, machine := range []string{"mainex", "mainex", "laptop", "apps-vm", "mainex", "laptop"} {
		_, err := st.RegisterCoordAgent(store.CoordAgent{ExternalID: fmt.Sprintf("claude:%s:live%04d-aaaa-4bbb-8ccc-0000000001%02d", machine, i, i), Provider: "claude", PrincipalID: "person:1",
			Person: "Robin", DisplayName: "robin", Machine: machine, Branch: fmt.Sprintf("feat/aufgabe-%d", i+1), RoomKey: room, HookActivity: true, HookEvent: store.HookTurnStart})
		must(err)
	}

	// The inbox: seventy cards, a few of today, some of this week, many of six weeks back.
	req, err := st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "Altlasten im Posteingang", Scope: scope.Axes{Project: project}, Person: "Robin"}, Criteria: []string{"Abgearbeitet"}})
	must(err)
	robinActor := humantask.Actor{AccountID: 1, Person: "Robin"}
	for i := 0; i < 70; i++ {
		t, err := robin.CreateHumanTask(humantask.CreateInput{Project: project, RequestID: req.Request.ID, Kind: "action", Title: fmt.Sprintf("Karte %02d: Entscheidung oder Handgriff", i+1)}, robinActor)
		must(err)
		var age time.Duration
		switch {
		case i < 3:
			age = time.Duration(i+1) * time.Hour
		case i < 9:
			age = time.Duration(2+i-3) * 24 * time.Hour
		case i < 21:
			age = (8 + time.Duration(i-9)/3) * 24 * time.Hour
		default:
			age = (time.Duration(15) + time.Duration(i-21)/2) * 24 * time.Hour
		}
		id := t.ID
		backdate = append(backdate, func(db *sql.DB) {
			_, err := db.Exec(`UPDATE human_tasks SET created_at=? WHERE id=?`, ago(age), id)
			must(err)
		})
	}
	return func(path string) {
		db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(10000)")
		must(err)
		defer db.Close()
		for _, f := range backdate {
			f(db)
		}
	}
}
