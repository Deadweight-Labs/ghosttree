package main

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// seedChronicle fills the chronicle of the project (REQ-836): entries and chapters on main and dev
// that name the pull requests, packages and features the other seeds made, one entry that a run
// applied by itself ("automatic, unchecked"), one that an owner edited, and the choices of who
// follows what: Lena follows main, Ben the releases, Robin the package of the pull request tab.
// The times are set back in a second connection once the store is closed.
func seedChronicle(st *store.Store, project string) func(path string) {
	robin := st.Access(store.Principal{ID: "person:1", Label: "Robin"})
	var pkgs, feats []int64
	if list, err := robin.PackagesOfProject(project, ""); err == nil {
		for _, p := range list {
			pkgs = append(pkgs, p.ID)
		}
	}
	if list, err := robin.SearchFeatures(feature.Filter{Project: project, Limit: 20}); err == nil {
		for _, f := range list {
			feats = append(feats, f.ID)
		}
	}
	// The pull requests the pull seed records.
	prs := []int64{184, 180}
	pick := func(list []int64, i int) int64 {
		if len(list) == 0 {
			return 0
		}
		return list[i%len(list)]
	}
	refs := func(pr, pkg, feat int64) []string {
		var out []string
		if pr > 0 {
			out = append(out, fmt.Sprintf("PR#%d", pr))
		}
		if pkg > 0 {
			out = append(out, fmt.Sprintf("PKG-%d", pkg))
		}
		if feat > 0 {
			out = append(out, fmt.Sprintf("FEAT-%d", feat))
		}
		return out
	}
	type seeded struct {
		id  int64
		age time.Duration
	}
	var made []seeded
	add := func(branch, kind, headline, body string, open []string, r []string, age time.Duration, auto bool, run int64) int64 {
		var pr int64
		if len(r) > 0 {
			fmt.Sscanf(r[0], "PR#%d", &pr)
		}
		id, err := st.InsertChronicle(store.ChronicleEntryRow{Project: project, Branch: branch, Kind: kind, Headline: headline, Body: body, OpenAfter: open, Refs: r, PR: pr, RunID: run, Auto: auto})
		must(err)
		made = append(made, seeded{id, age})
		return id
	}
	day := 24 * time.Hour
	add("main", store.ChronicleEntry, "Pull Requests und Commits haben eigene Reiter",
		"Die Oberfläche folgt jetzt dem Aufbau von GitHub. Ein Pull Request zeigt Prüfstand, Paket und Features auf einen Blick.",
		[]string{"Prüfungen mit Namen fehlen noch"}, refs(pick(prs, 0), pick(pkgs, 0), pick(feats, 0)), 9*day, false, 0)
	add("main", store.ChronicleEntry, "Der Posteingang räumt Altes in einem Zug weg",
		"Hinweise und Übergaben lassen sich gesammelt erledigen. Aufgaben und Fragen bleiben stehen, bis jemand sie beantwortet.",
		nil, refs(pick(prs, 1), 0, pick(feats, 1)), 6*day, false, 0)
	add("main", store.ChronicleChapter, "Kapitel: Die Oberfläche folgt GitHub",
		"Aus drei Anforderungen wurde ein Paket: eine Startseite, eine Palette und sieben feste Reiter je Repo. Wer GitHub kennt, findet sich zurecht. Offen bleibt, was Agenten und Menschen gemeinsam sehen sollen.",
		[]string{"Check-Runs mit Namen", "Workflows wie bei Actions"}, refs(pick(prs, 0), pick(pkgs, 0), pick(feats, 0)), 5*day, false, 0)
	add("main", store.ChronicleEntry, "Arbeitspakete stehen in der Seitenleiste",
		"Issues, Ideen, Pains, Pakete und Pull Requests zeigen dieselbe Spalte. Wer ein Paket beobachtet, bekommt neue Einträge der Chronik in den Posteingang.",
		[]string{"Abos je Idee und Pain"}, refs(pick(prs, 0), pick(pkgs, 1), 0), 1*day, true, 0)
	add("dev", store.ChronicleEntry, "Handstart und Trockenlauf für Workflows",
		"Ein Workflow lässt sich von Hand an einem gemergten Pull Request starten. Der Trockenlauf zeigt, was er täte, und schreibt nichts.",
		nil, refs(pick(prs, 2), pick(pkgs, 1), pick(feats, 2)), 8*day, false, 0)
	edited := add("dev", store.ChronicleEntry, "Der Intake erfasst Wünsche aus Sessions",
		"Was Menschen in Sessions sagen, wird einmal beurteilt: erledigt, neu oder schon erfasst. Neues wird zur Idee, zum Pain oder zum Issue.",
		[]string{"Mini-Check-ins beim Pushen"}, refs(pick(prs, 3), 0, pick(feats, 0)), 4*day, false, 0)
	add("dev", store.ChronicleEntry, "Insights zeigen Zahlen aus dem Bestand",
		"Erledigt, neu und Durchlaufzeit je Woche, ohne Modellaufruf. Jede Zahl führt zur Liste dahinter.",
		[]string{"Chronik und Abos"}, refs(pick(prs, 1), 0, 0), 3*day, false, 0)
	add("dev", store.ChronicleChapter, "Kapitel: Workflows tragen die Arbeit",
		"Handstart, Trockenlauf und Intake machen aus Workflows ein Werkzeug, dem man vertrauen kann. Die nächste Etappe sind Abos und die Chronik des Repos.",
		[]string{"Release als eigenes Ereignis"}, refs(0, pick(pkgs, 1), pick(feats, 2)), 2*day, false, 0)
	add("dev", store.ChronicleEntry, "Die Chronik des Repos beginnt",
		"Jeder Merge nach dev oder main schreibt einen kurzen Eintrag. Wer ein Repo beobachtet, wählt die Branches, die ihn betreffen.",
		[]string{"Rückwirkend die letzten Merges nachtragen", "Kapitel bei Releases"}, refs(pick(prs, 0), pick(pkgs, 0), 0), 6*time.Hour, false, 0)
	must(st.EditChronicle(edited, "Robin", "Der Intake erfasst Wünsche aus Sessions und PRs",
		"Was Menschen in Sessions sagen, wird einmal beurteilt: erledigt, neu oder schon erfasst. Neues wird zur Idee, zum Pain oder zum Issue, mit Beleg.",
		[]string{"Mini-Check-ins beim Pushen"}))

	must(st.SetRepoWatch("person:2", project, store.RepoWatch{Level: store.WatchBranches, Branches: []string{"main"}}))
	must(st.SetRepoWatch("person:3", project, store.RepoWatch{Level: store.WatchReleases}))
	if p := pick(pkgs, 0); p > 0 {
		must(st.SetObjectWatch("person:1", project, store.WatchPackage, p, true))
	}
	return func(path string) {
		db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(10000)")
		must(err)
		defer db.Close()
		for _, m := range made {
			at := time.Now().UTC().Add(-m.age).Format(time.RFC3339)
			_, err := db.Exec(`UPDATE chronicle_entries SET created_at=?, updated_at=? WHERE id=?`, at, at, m.id)
			must(err)
			_, err = db.Exec(`UPDATE chronicle_versions SET at=? WHERE entry_id=? AND revision=1`, at, m.id)
			must(err)
		}
	}
}
