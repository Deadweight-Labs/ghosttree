// Package mirror projiziert Wissen, Dokumente und den Auftragsspeicher als
// lesbare Dateien unter .ghosttree/, damit ein Agent nachsehen kann, ohne ein
// Werkzeug aufzurufen — und damit eine Harness ohne MCP und ohne Hooks
// überhaupt einen Kanal hat.
//
// Nur die Leserichtung. Zurückgeschrieben wird nichts: die Datenbank bleibt die
// Wahrheit, alles hier ist Abbild. Zwei Schreiber hätten Konflikte, ein Pfad
// kann den Scope eines Eintrags nicht ausdrücken, und ein toter Beobachter
// hiesse stiller Datenverlust statt stiller Stille.
package mirror

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	docwork "github.com/Deadweight-Labs/ghosttree/internal/doc"
	"github.com/Deadweight-Labs/ghosttree/internal/knref"
	"github.com/Deadweight-Labs/ghosttree/internal/pain"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Doc ist ein Stück Text an einem Pfad unterhalb von .ghosttree/.
type Doc struct {
	Path string
	Body string
}

type PublishedDocument struct {
	Document store.Document
	Body     string
}

// Input ist alles, was der Spiegel zeigt. Was hier nicht steht, wird auch nicht
// geschrieben — Sitzungsprotokolle etwa werden gar nicht erst geholt.
type Input struct {
	Project   string
	Machine   string
	Knowledge []store.Knowledge // die Scope-Vereinigung, die eine Sitzung hier liest
	Documents []PublishedDocument
	Requests  []requestdomain.SearchHit // offene und die jüngsten erledigten
	DoneShown int                       // wie viele erledigte Aufträge im Spiegel stehen
	DoneTotal int                       // wie viele es insgesamt gibt

	// Pains sind die festgehaltenen Probleme ohne Lösung, alle Zustände, so wie
	// der Betrachter des Spiegels sie lesen darf. Aufgaben für Menschen stehen
	// nicht hier: sie sind kurzlebig und tragen Notizen.
	Pains []PainView

	// Wie voll der Ghost-Baum ist. Ungezählt liest sich "eine Beschreibung je
	// Datei" als Zusage, und die vielen unbeschriebenen Pfade wirken dann wie
	// ein Mangel des Baums statt wie sein Füllstand.
	TreeDescribed int
	TreePaths     int

	// Threads sind die laufenden Untersuchungen. Nur unbeschränkte: der
	// Spiegel liegt im Repo und wird von jedem gelesen, der es auscheckt.
	Threads []ThreadView

	// At ist der Zeitpunkt dieses Durchlaufs. Ohne ihn sieht der Spiegel frisch
	// aus, egal wie alt er ist — und auf einer Umgebung ohne Hook schreibt ihn
	// niemand von allein.
	At string
}

const projectionNote = "Projection from ghosttree. Edits to this file are lost on the next write."

// PainView is a pain with the edges and history the viewer may read.
type PainView struct {
	Pain      pain.Pain
	Motivates []pain.Link
	Events    []pain.Event
}

// Build erzeugt den ganzen Spiegel. Reine Funktion: sie liest keine Datei und
// schreibt keine, damit der Inhalt ohne Dateisystem prüfbar bleibt.
func Build(in Input) []Doc {
	knowledge, gardenerNotes := deliverable(in.Knowledge)
	mentions := backlinks(knowledge, in.Requests)
	motivated := motivators(in.Pains)

	docs := make([]Doc, 0, len(knowledge)+len(in.Documents)+len(in.Requests)+1)
	for _, k := range knowledge {
		path := fmt.Sprintf("knowledge/%s/%d-%s.md", pathPart(k.Type), k.ID, slug(k.Title))
		docs = append(docs, Doc{Path: path, Body: knowledgeBody(k, mentions[mentionKey(knref.Prefix, k.ID)], motivated[mentionKey(knref.Prefix, k.ID)])})
	}
	for _, document := range in.Documents {
		docs = append(docs, Doc{Path: documentPath(document), Body: documentBody(document)})
	}
	for _, hit := range in.Requests {
		docs = append(docs, Doc{Path: requestPath(hit.Request), Body: requestBody(hit, mentions[mentionKey("REQ-", hit.Request.ID)], motivated[mentionKey("REQ-", hit.Request.ID)])})
	}
	for _, p := range in.Pains {
		docs = append(docs, Doc{Path: painPath(p.Pain), Body: painBody(p)})
	}
	docs = append(docs, threadDocs(in.Threads)...)
	docs = append(docs, Doc{Path: "INDEX.md", Body: index(in, len(knowledge), gardenerNotes)})
	return docs
}

// deliverable hält zurück, was eine Sitzung auch nicht bekäme. Ein Dateisystem
// hat keine Vertrauensstufen: nebeneinander sieht ungeprüft aus wie geprüft,
// und wer den Unterschied nicht sieht, handelt nach dem Ungeprüften.
//
// Notizen des Gärtners fehlen ebenso: sie sind Vorschläge zu anderen Einträgen,
// kein Wissen über das Projekt, und keine Zustellung bringt sie (dieselbe Regel
// wie im Store, notGardener). Ihre Zahl steht im Index.
func deliverable(entries []store.Knowledge) (out []store.Knowledge, gardenerNotes int) {
	out = make([]store.Knowledge, 0, len(entries))
	for _, k := range entries {
		if k.Confidence == "quarantined" || k.Status == "archived" {
			continue
		}
		if k.Harness == store.GardenerHarness {
			gardenerNotes++
			continue
		}
		out = append(out, k)
	}
	return out, gardenerNotes
}

func knowledgeBody(k store.Knowledge, mentionedBy, motivatedBy []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s %s\n\n", knref.Format(k.ID), k.Title)
	fmt.Fprintf(&b, "%s | %s | %s", scopeLabel(k.Scope), k.Type, k.Confidence)
	if provenance := store.KnowledgeProvenance(k); provenance != "" {
		fmt.Fprintf(&b, " | %s", provenance)
	}
	if k.ObservedAt != "" {
		fmt.Fprintf(&b, " | observed %s", k.ObservedAt)
	}
	b.WriteString("\n\n")
	b.WriteString(strings.TrimRight(k.Body, "\n"))
	b.WriteString("\n")
	b.WriteString(motivatedSection(motivatedBy))
	b.WriteString(backlinkSection(mentionedBy))
	b.WriteString(footer())
	return b.String()
}

func documentPath(p PublishedDocument) string {
	day := p.Document.CreatedAt
	if len(day) >= 10 {
		day = day[:10]
	}
	if day == "" {
		day = "ohne-datum"
	}
	dir, err := docwork.KindDir(p.Document.Kind)
	if err != nil {
		dir = "other"
	}
	return fmt.Sprintf("docs/%s/%s-%s.md", dir, day, slug(p.Document.Slug))
}

func documentBody(p PublishedDocument) string {
	var b strings.Builder
	b.WriteString(strings.TrimRight(p.Body, "\n"))
	b.WriteString("\n")
	b.WriteString(footer())
	return b.String()
}

func requestPath(r requestdomain.Request) string {
	state := "open"
	if r.State != "open" {
		state = "done"
	}
	return fmt.Sprintf("requests/%s/REQ-%d-%s.md", state, r.ID, slug(r.Title))
}

func requestBody(hit requestdomain.SearchHit, mentionedBy, motivatedBy []string) string {
	r := hit.Request
	var b strings.Builder
	fmt.Fprintf(&b, "# REQ-%d %s\n\n", r.ID, r.Title)
	fmt.Fprintf(&b, "%s | %s | %s", scopeLabel(r.Scope), r.Type, r.State)
	if r.Priority != "" {
		fmt.Fprintf(&b, " | priority %s", r.Priority)
	}
	if hit.OpenCriteria > 0 {
		fmt.Fprintf(&b, " | %d open criteria", hit.OpenCriteria)
	}
	b.WriteString("\n\n")
	b.WriteString(strings.TrimRight(r.Description, "\n"))
	b.WriteString("\n")
	if hit.LatestHandoff != "" {
		fmt.Fprintf(&b, "\n## Last handoff\n\n%s\n", strings.TrimRight(hit.LatestHandoff, "\n"))
	}
	// Der Spiegel zeigt die Beschreibung, nicht die Kriterien mit ihren Belegen:
	// die hängen an Zuständen, die sich im Lauf einer Sitzung ändern, und ein
	// veralteter Haken ist schlimmer als gar keiner.
	fmt.Fprintf(&b, "\nCriteria, evidence and history: `request action=get request_id=%d`\n", r.ID)
	b.WriteString(motivatedSection(motivatedBy))
	b.WriteString(backlinkSection(mentionedBy))
	b.WriteString(footer())
	return b.String()
}

// index ist der Einstieg, und er ist bewusst eine Bestandsliste und keine
// Abwesenheitsliste.
//
// Bis zum 2026-08-25 stand hier ein Abschnitt "Was hier NICHT steht" mit vier
// Punkten. Der Einwand des Betreibers, und er trägt: eine Liste von
// Abwesenheiten ist schwer zu verwerten, kostet Platz, und "hier steht kein X"
// liest sich für ein kleines Modell leicht als "X gibt es nicht". Was gebraucht
// wird, ist der Bestand mit Zahlen, der Weg zum Suchen — und ein Satz, der sagt,
// wo mehr liegt. Die Ehrlichkeit steckt in den Zahlen: "descriptions for 39 of
// 264 paths" sagt dasselbe wie ein Absatz über Unvollständigkeit, nur kürzer.
//
// Englisch, weil das der Text ist, den Modelle lesen — kleine am
// zuverlässigsten. Was in den Einträgen steht, bleibt in seiner Sprache.
// plural hält die Zahl und ihr Wort zusammen. "1 plans" ist eine Kleinigkeit,
// aber es ist die Sorte Kleinigkeit, an der ein Leser merkt, dass hier eine
// Maschine schreibt und niemand hinsieht.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func index(in Input, knowledgeCount, gardenerNotes int) string {
	var b strings.Builder
	b.WriteString("# .ghosttree — what is known here\n\n")
	fmt.Fprintf(&b, "Project %s, machine %s.\n", in.Project, in.Machine)
	if in.At != "" {
		fmt.Fprintf(&b, "Written %s — refresh with `ctx mirror`.\n", in.At)
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "- `knowledge/` — %d entries: pitfalls, decisions and notes. What a session in this repository can search.\n", knowledgeCount)
	if gardenerNotes > 0 {
		fmt.Fprintf(&b, "  Not here: %d %s of the gardener, suggestions about other entries. Find them with `context_search` and `author:gardener`, or on the review page.\n", gardenerNotes, plural(gardenerNotes, "note", "notes"))
	}
	fmt.Fprintf(&b, "- `docs/` — %d %s, in full. This is a generated projection; local edits are overwritten.\n", len(in.Documents), plural(len(in.Documents), "document", "documents"))
	b.WriteString("- `edit/` — local document worktree. Edit these files and publish them with `ctx doc push`; the mirror never writes here.\n")
	b.WriteString("- `workflows/` — local worktree of the workflows of this repository, one `<name>.md` each (the truth is on the server). Pull them with `ctx workflow pull`, edit, publish with `ctx workflow push <name> -m \"...\"`; the mirror never writes here.\n")
	fmt.Fprintf(&b, "- `requests/open/` and `requests/done/` — the work ledger; %d of %d finished ones are kept here.\n", in.DoneShown, in.DoneTotal)
	if len(in.Threads) > 0 {
		open := 0
		for _, v := range in.Threads {
			if v.Thread.State == store.ThreadOpen {
				open++
			}
		}
		fmt.Fprintf(&b, "- `threads/` — %d discussion%s, %d still open. What is being investigated, as opposed to what is settled.\n",
			len(in.Threads), plural(len(in.Threads), "", "s"), open)
	}
	if len(in.Pains) > 0 {
		fmt.Fprintf(&b, "- `pains/` — %d %s: problems recorded without a solution, by state (active, mitigated, accepted, resolved, obsolete), with what they motivate.\n",
			len(in.Pains), plural(len(in.Pains), "pain", "pains"))
	}
	fmt.Fprintf(&b, "- `tree/` — descriptions for %d of %d paths in this repository, one file each.\n\n",
		in.TreeDescribed, in.TreePaths)

	// Der werkzeuglose Weg zuerst: dieses Verzeichnis ist für Umgebungen ohne
	// MCP und ohne Hooks gebaut, und die haben kein context_search.
	b.WriteString("## How to search\n\n")
	b.WriteString("    grep -ril \"topic\" .ghosttree/knowledge/        # what is known about it\n")
	b.WriteString("    grep -l \"## Last handoff\" .ghosttree/requests/open/*.md   # what was started\n")
	b.WriteString("    ls .ghosttree/requests/open/                   # what is open\n")
	b.WriteString("    cat .ghosttree/tree/<path>.md                  # what a file does\n\n")
	b.WriteString("Each file names its scope, its type and who wrote it. Entry `KN-42` is `knowledge/*/42-*.md`; `REQ-7` is `requests/*/REQ-7-*.md`.\n\n")
	b.WriteString("Where ghosttree is available as a tool, it sees more than this directory: session transcripts (`context_search action=sessions`), unreviewed knowledge (`context_search`; superseded or retired entries stay readable by id with `knowledge_id`), and the criteria and evidence behind each request (`request action=get`).\n")
	b.WriteString(footer())
	return b.String()
}

// backlinkSection zeigt, wer diesen Eintrag nennt. Abgeleitet aus den Nennungen
// in den Texten, nicht aus gepflegten Beziehungen — und das steht dran, weil
// eine Heuristik, die sich wie ein Datenmodell liest, zum falschen Vertrauen
// verführt. Ein `#1` in einem Codeblock greift daneben.
func backlinkSection(mentionedBy []string) string {
	if len(mentionedBy) == 0 {
		return ""
	}
	return "\n## Mentioned by\n\n" + strings.Join(mentionedBy, "\n") +
		"\n\n(derived from mentions in the texts, not a curated relation)\n"
}

func mentionKey(prefix string, id int64) string { return prefix + strconv.FormatInt(id, 10) }

// backlinks sammelt für jeden nennbaren Eintrag die Texte, die ihn nennen.
func backlinks(knowledge []store.Knowledge, requests []requestdomain.SearchHit) map[string][]string {
	type source struct{ label, text string }
	var sources []source
	for _, k := range knowledge {
		sources = append(sources, source{fmt.Sprintf("- %s %s", knref.Format(k.ID), k.Title), k.Title + "\n" + k.Body})
	}
	for _, hit := range requests {
		r := hit.Request
		sources = append(sources, source{fmt.Sprintf("- REQ-%d %s", r.ID, r.Title), r.Title + "\n" + r.Description + "\n" + hit.LatestHandoff})
	}
	var targets []string
	for _, k := range knowledge {
		targets = append(targets, mentionKey(knref.Prefix, k.ID))
	}
	for _, hit := range requests {
		targets = append(targets, mentionKey("REQ-", hit.Request.ID))
	}
	out := map[string][]string{}
	for _, t := range targets {
		for _, s := range sources {
			if strings.HasPrefix(s.label, "- "+t+" ") {
				continue // sich selbst zu nennen ist kein Rückverweis
			}
			if mentions(s.text, t) || (strings.HasPrefix(t, knref.Prefix) && mentions(s.text, "#"+strings.TrimPrefix(t, knref.Prefix))) {
				out[t] = append(out[t], s.label)
			}
		}
		sort.Strings(out[t])
	}
	return out
}

// mentions prüft auf eine Nennung mit Wortgrenze: KN-4 darf nicht in KN-42 treffen.
// Wissen steht in älteren Texten als #4; backlinks zählt auch diese Nennung.
func mentions(text, token string) bool {
	for i := 0; ; {
		j := strings.Index(text[i:], token)
		if j < 0 {
			return false
		}
		end := i + j + len(token)
		if end >= len(text) || !isDigit(text[end]) {
			return true
		}
		i = end
	}
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func footer() string { return "\n---\n" + projectionNote + "\n" }

func scopeLabel(ax scope.Axes) string { return ax.Label() }

// slug macht aus einem Titel einen Dateinamen, der sich in einem `ls` noch
// lesen lässt. Umlaute werden ausgeschrieben statt weggeworfen, sonst wird aus
// "Auslöser" ein "ausl-ser".
func slug(title string) string {
	replacer := strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss",
		"Ä", "ae", "Ö", "oe", "Ü", "ue")
	s := replacer.Replace(strings.ToLower(title))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 60 {
		out = strings.Trim(out[:60], "-")
	}
	if out == "" {
		out = "ohne-titel"
	}
	return out
}

// pathPart macht aus einem Wert des Servers (Typ, Zustand) ein Verzeichnisstück.
// Ein ehrlicher Server liefert nur kleine Wörter aus fester Liste; alles andere
// wird nicht bereinigt, sondern durch "other" ersetzt, damit ein Wert wie
// "../../x" den Spiegel nicht verlassen kann.
func pathPart(v string) string {
	if v == "" || len(v) > 40 {
		return "other"
	}
	for _, r := range v {
		if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' && r != '_' {
			return "other"
		}
	}
	return v
}

func painPath(p pain.Pain) string {
	return fmt.Sprintf("pains/%s/PAIN-%d-%s.md", pathPart(p.State), p.ID, slug(p.Title))
}

// painBody shows title, state, what remains, the text, what the pain motivates
// and the evidence references. No notes, no person, no account ids, and no
// session references (a number there would name a transcript).
func painBody(v PainView) string {
	p := v.Pain
	var b strings.Builder
	fmt.Fprintf(&b, "# PAIN-%d %s\n\n", p.ID, p.Title)
	fmt.Fprintf(&b, "%s | %s\n", scopeLabel(scope.Axes{Project: p.Project}), p.State)
	if strings.TrimSpace(p.Remaining) != "" {
		fmt.Fprintf(&b, "\nRemaining: %s\n", strings.TrimSpace(p.Remaining))
	}
	if strings.TrimSpace(p.AcceptedReason) != "" {
		fmt.Fprintf(&b, "\nAccepted because: %s\n", strings.TrimSpace(p.AcceptedReason))
	}
	if body := strings.TrimRight(p.Body, "\n"); body != "" {
		b.WriteString("\n" + body + "\n")
	}
	if len(v.Motivates) > 0 {
		b.WriteString("\n## Motivates\n\n")
		for _, l := range v.Motivates {
			switch l.Kind {
			case "request":
				fmt.Fprintf(&b, "- REQ-%d %s\n", l.RequestID, l.Title)
			case "knowledge":
				fmt.Fprintf(&b, "- %s %s\n", knref.Format(l.KnowledgeID), l.Title)
			default:
				fmt.Fprintf(&b, "- %s\n", l.ExternalRef)
			}
		}
	}
	var evidence []string
	for _, e := range v.Events {
		if e.Kind == "state" && e.EvidenceKind != "" && e.EvidenceKind != "session" {
			evidence = append(evidence, fmt.Sprintf("- %s: %s (%s)", e.EvidenceKind, e.EvidenceRef, e.ToState))
		}
	}
	if len(evidence) > 0 {
		b.WriteString("\n## Evidence\n\n" + strings.Join(evidence, "\n") + "\n")
	}
	b.WriteString(footer())
	return b.String()
}

// motivators maps a request ("REQ-n") or knowledge entry ("KN-n") to the pains
// that motivate it.
func motivators(pains []PainView) map[string][]string {
	out := map[string][]string{}
	for _, v := range pains {
		line := fmt.Sprintf("- PAIN-%d %s (%s)", v.Pain.ID, v.Pain.Title, v.Pain.State)
		for _, l := range v.Motivates {
			switch l.Kind {
			case "request":
				key := mentionKey("REQ-", l.RequestID)
				out[key] = append(out[key], line)
			case "knowledge":
				key := mentionKey(knref.Prefix, l.KnowledgeID)
				out[key] = append(out[key], line)
			}
		}
	}
	for k := range out {
		sort.Strings(out[k])
	}
	return out
}

func motivatedSection(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return "\n## Motivated by\n\n" + strings.Join(lines, "\n") + "\n"
}
