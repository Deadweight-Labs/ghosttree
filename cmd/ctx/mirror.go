package main

import (
	"os"
	"path/filepath"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/ghost"
	"github.com/Deadweight-Labs/ghosttree/internal/mirror"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// doneRequestsShown begrenzt, wie viel Erledigtes im Spiegel steht. Der Ledger
// wächst, das Verzeichnis soll es nicht: was fertig ist, braucht man selten,
// und der Index sagt, wie viele zurückgehalten wurden.
const doneRequestsShown = 25

// WriteMirror schreibt Wissen, Dokumente und den Auftragsspeicher als Dateien
// unter .ghosttree/. Die drei Verzeichnisse werden je für sich vollständig neu
// gebaut — der Ghost-Baum daneben bleibt unberührt, er hat seinen eigenen
// Durchlauf.
//
// Sitzungsprotokolle werden nicht einmal abgefragt: sie sind Hunderte Megabyte
// und haben trotz Schwärzung in einem Repo-Verzeichnis nichts zu suchen.
func WriteMirror(c *client.Client, ax scope.Axes, repoRoot string) error {
	project := ax.Project
	if project == "" || repoRoot == "" {
		return nil
	}
	if ax.Machine == "" {
		ax.Machine = c.Machine()
	}
	knowledge, err := c.DeliverableKnowledge(ax)
	if err != nil {
		return err
	}
	// Nur unbeschränkte Themen: der Spiegel liegt im Repo und wird von jedem
	// gelesen, der es auscheckt. Ein aus einem privaten Gespräch übernommenes
	// Thema hätte hier seinen sichersten Weg nach draußen — deshalb fragt der
	// Spiegel ohne Teilnehmerkennung, und die Sichtbarkeitsprüfung liefert ihm
	// dann ausschließlich projektweite.
	threads, err := c.PublicSearchThreads(project, "", false, 100)
	if err != nil {
		return err
	}
	views := make([]mirror.ThreadView, 0, len(threads))
	for _, t := range threads {
		v := mirror.ThreadView{Thread: t}
		if sum, err := c.PublicThreadSummary(t.ID); err == nil && sum.Body != "" {
			v.Summary = sum
			v.HasSummary = true
			// Wie viele Beiträge die Karte nicht mehr kennt. Ohne diese Zahl
			// liest sich eine alte Zusammenfassung wie der heutige Stand.
			if posts, err := c.PublicCoordInbox(store.DestinationDiscussion,
				store.ThreadDestinationID(t.ID), sum.CoversThrough, 200); err == nil {
				for _, p := range posts {
					if p.Sequence > sum.CoversThrough {
						v.NewPosts++
					}
				}
			}
		}
		if links, err := c.PublicThreadLinks(t.ID); err == nil {
			v.Links = links
		}
		if outcomes, err := c.PublicThreadOutcomes(t.ID); err == nil {
			v.Outcomes = outcomes
		}
		views = append(views, v)
	}

	documentHeaders, err := c.Documents(project, "", true)
	if err != nil {
		return err
	}
	documents := make([]mirror.PublishedDocument, 0, len(documentHeaders))
	for _, document := range documentHeaders {
		revision, err := c.DocumentRevision(document.ID, document.HeadRevision)
		if err != nil {
			return err
		}
		documents = append(documents, mirror.PublishedDocument{Document: document, Body: revision.Body})
	}
	open, _, err := requestPage(c, project, "open", 0)
	if err != nil {
		return err
	}
	done, doneTotal, err := requestPage(c, project, "done", doneRequestsShown)
	if err != nil {
		return err
	}

	// Pains: a failure here must not stop the rest of the mirror.
	var pains []mirror.PainView
	if list, err := c.SearchPainDetails(project, "all", 200); err == nil {
		for _, d := range list {
			pains = append(pains, mirror.PainView{Pain: d.Pain, Motivates: d.Motivates, Events: d.Events})
		}
	}

	// Wie voll der Baum daneben ist. Fehlschlagen darf das: eine Zahl weniger im
	// Index ist hinnehmbar, ein nicht geschriebener Spiegel nicht.
	described, paths := treeFill(c, project, repoRoot)

	docs := mirror.Build(mirror.Input{
		Project:       project,
		Machine:       c.Machine(),
		Knowledge:     knowledge,
		Documents:     documents,
		Requests:      append(open, done...),
		DoneShown:     len(done),
		DoneTotal:     doneTotal,
		Threads:       views,
		Pains:         pains,
		TreeDescribed: described,
		TreePaths:     paths,
		At:            time.Now().UTC().Format(time.RFC3339),
	})
	return writeMirrorDocs(filepath.Join(repoRoot, ".ghosttree"), repoRoot, docs)
}

// treeFill zählt, zu wie vielen Pfaden des Repos eine Beschreibung vorliegt.
// Beide Zahlen sind 0, wenn eine davon nicht zu haben ist — eine halbe Angabe
// ("39 von 0") wäre schlechter als gar keine.
func treeFill(c *client.Client, project, repoRoot string) (described, paths int) {
	entries, err := ghost.RepoEntries(repoRoot)
	if err != nil {
		return 0, 0
	}
	stored, err := c.GhostTree(project, "")
	if err != nil {
		return 0, 0
	}
	known := make(map[string]bool, len(stored))
	for _, g := range stored {
		known[g.Path] = true
	}
	for _, e := range entries {
		paths++
		if known[e.Path] {
			described++
		}
	}
	return described, paths
}

// requestPage holt eine Zustandsseite des Ledgers. limit 0 heisst: alles, denn
// was offen ist, gehört vollständig in den Spiegel. Zurück kommt zusätzlich die
// Gesamtzahl, damit der Index sagen kann, was er zurückhält.
func requestPage(c *client.Client, project, state string, limit int) ([]requestdomain.SearchHit, int, error) {
	var out []requestdomain.SearchHit
	cursor := ""
	total := 0
	for {
		// FullDescription, weil der Spiegel das Dokument zeigt und nicht die
		// Trefferliste: eine Beschreibung, die nach 200 Zeichen mitten im Wort
		// endet, liest sich dort nicht als gekürzt, sondern als beschädigt.
		page, err := c.SearchRequests(requestdomain.SearchFilter{
			Scope: scope.Axes{Project: project}, State: state, Limit: 25, Cursor: cursor,
			FullDescription: true,
		})
		if err != nil {
			return nil, 0, err
		}
		for _, hit := range page.Results {
			total++
			if limit == 0 || len(out) < limit {
				out = append(out, hit)
			}
		}
		if page.NextCursor == "" {
			return out, total, nil
		}
		cursor = page.NextCursor
	}
}

// writeMirrorDocs verteilt die Dokumente auf ihre obersten Verzeichnisse und
// schreibt jedes davon vollständig neu. Ein Durchlauf über .ghosttree als
// Ganzes würde den Ghost-Baum mitlöschen, der dort ebenfalls liegt.
func writeMirrorDocs(root, repoRoot string, docs []mirror.Doc) error {
	if err := ghost.EnsureExcluded(repoRoot); err != nil {
		return err
	}
	rel, err := filepath.Rel(repoRoot, root)
	if err != nil {
		return err
	}
	rel = filepath.ToSlash(rel)
	byDir := map[string][]ghost.Doc{}
	for _, d := range docs {
		dir, rest := split(d.Path)
		// Nur die Verzeichnisse, die der Spiegel selbst besitzt: edit/, workflows/,
		// snapshots/ und tree/ haben eigene Schreiber und werden nie ersetzt.
		if dir != "" && !mirrorDirs[dir] {
			continue
		}
		byDir[dir] = append(byDir[dir], ghost.Doc{Path: rest, Body: d.Body})
	}
	// Bleibt vom Wissen nichts übrig, muss auch das alte weg: der Index nennt dann
	// null Einträge. Nur hier, denn Pains fehlen auch nach einem Abruffehler.
	if _, ok := byDir["knowledge"]; !ok {
		if _, err := os.Lstat(filepath.Join(root, "knowledge")); err == nil {
			byDir["knowledge"] = nil
		}
	}
	for dir, group := range byDir {
		if dir == "" {
			for _, d := range group {
				if err := ghost.WriteFile(repoRoot, rel+"/"+d.Path, []byte(d.Body)); err != nil {
					return err
				}
			}
			continue
		}
		if err := ghost.Materialize(repoRoot, rel+"/"+dir, group); err != nil {
			return err
		}
	}
	return nil
}

// mirrorDirs sind die obersten Verzeichnisse, die mirror.Build füllt.
var mirrorDirs = map[string]bool{"knowledge": true, "docs": true, "requests": true, "pains": true, "threads": true}

// split trennt das oberste Verzeichnis vom Rest. Eine Datei direkt unter
// .ghosttree/ — INDEX.md — bekommt das leere Verzeichnis.
func split(path string) (string, string) {
	for i := 0; i < len(path); i++ {
		if path[i] == '/' {
			return path[:i], path[i+1:]
		}
	}
	return "", path
}
