package web

import (
	"errors"
	"fmt"
	"html"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/query"
	"github.com/Deadweight-Labs/ghosttree/internal/redact"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/transcript"
)

// Sessions (REQ-435 P10): Liste mit Suche und Filtern, Trefferliste, lesbares
// Transkript. Jede Zahl, jeder Treffer und jeder Ausschnitt stammt aus der für
// den Betrachter lesbaren Menge (store.BrowseSessions / SearchTranscripts);
// diese Datei bildet keine zweite Zählung.

const (
	pageSize = 50
	// listAreas is how many folder pills a session row shows.
	listAreas     = 3
	resultLines   = 12
	liveWindow    = 3 * time.Minute
	promptsShown  = 30
	maxQueryRunes = 200
	titleArgRunes = 110
	windowChunks  = 200
	// maxRenderedRows begrenzt die Zeilen (Codezeilen, Diffzeilen, Blöcke) einer
	// Seite; maxBlockLines und maxBlockBytes den Text eines einzelnen Blocks.
	// Was darüber liegt, bleibt gespeichert und wird als gekürzt markiert.
	maxRenderedRows = 5000
	maxBlockLines   = 2000
	maxBlockBytes   = 256 << 10
)

// maxBlocksPerPage begrenzt die Blöcke einer Seite hart, auch innerhalb einer
// gespeicherten Zeile. Eine Variable, damit der Test sie senken oder heben kann.
var maxBlocksPerPage = 2000

// ------------------------------------------------------------- Ansichtsmodelle

type chip struct {
	Href, Text string
	// Pill is the reference as a pill (pill.go); when it is set, the template writes it instead of Text.
	Pill template.HTML
}

type filterOption struct {
	Value, Label, Title string
	Selected            bool
}

type filterSelect struct {
	Name, Label string // Label ist der Text der "alle"-Option
	Options     []filterOption
}

type kindTab struct {
	Label, Href string
	Current     bool
}

type listRow struct {
	Href, Title, Meta, Messages, Duration, Time, Stamp string
	Private, Live                                      bool
	Linked                                             []chip
	// Kind is the avatar of the agent (claude, codex, system), Machine and Branch
	// the second line, Project the repository's short name.
	Kind, Machine, Branch, Project string
	// Owner is the person the session belongs to, as far as the viewer may know
	// it; the picture of the owner sits in the corner of the agent's avatar.
	Owner string
	// MachineHref is the machine page, empty when the viewer cannot reach it.
	MachineHref string
	// Areas are the folders the session worked in ("internal/web"), heaviest first.
	Areas []string
}

type dayGroup struct {
	Label string
	Rows  []uiRow
}

type partView struct {
	Text string
	Hit  bool
	// CodeStart and CodeEnd open and close a piece between backticks; the
	// backticks themselves are not shown. A hit inside stays inside the code.
	CodeStart, CodeEnd bool
}

// codePieces cuts the pieces of a snippet at its backticks: what stands between
// two of them is code, even when a hit lies inside. A backtick without a partner
// (an odd number: the last one) stays a character.
func codePieces(parts []partView) []partView {
	total := 0
	for _, p := range parts {
		total += strings.Count(p.Text, "`")
	}
	var out []partView
	code, seen := false, 0
	for _, p := range parts {
		for i, seg := range strings.Split(p.Text, "`") {
			if i > 0 {
				seen++
				switch {
				case total%2 == 1 && seen == total:
					seg = "`" + seg
				case code:
					code = false
					if n := len(out); n > 0 {
						out[n-1].CodeEnd = true
					}
				default:
					code = true
					if seg != "" {
						out = append(out, partView{Text: seg, Hit: p.Hit, CodeStart: true})
						seg = ""
					} else {
						out = append(out, partView{CodeStart: true})
					}
				}
			}
			if seg != "" {
				out = append(out, partView{Text: seg, Hit: p.Hit})
			}
		}
	}
	return out
}

type hitView struct {
	Href, Kind, Label string
	Seq               int
	Parts             []partView
}

type groupView struct {
	PID, Href, Title, Meta, Count string
	// Time is a <time> element: the day label and the clock in the reader's zone.
	Time               template.HTML
	Hits               []hitView
	MoreHref, MoreText string
}

type sessionsView struct {
	Q, Kind   string
	Searching bool
	Guest     bool
	// Tabs2 is the switch between running and ended sessions with its numbers,
	// Menus the filters; both write into the search text (Q).
	Tabs2       []issueStateTab
	Menus       []issueMenu
	Unsupported []string
	Tabs        []kindTab
	Days        []dayGroup
	Groups      []groupView
	Found       string
	SortLabel   string
	SortHref    string
	Next        string
	Empty       bool // keine Sitzung, nichts gefiltert
	// EmptyHint says, for an empty list, what is missing: nothing is connected,
	// or a machine is, and its transcripts have not arrived.
	EmptyHint    emptyHint
	NoMatch      bool // Filter ohne Zeilen
	NoResults    bool
	ClearHref    string
	ClearFilters string
	Indexing     string
	FiltersOn    bool
	// HasLinked: at least one listed session links a request or knowledge entry;
	// without any, the column is left out.
	HasLinked bool
}

type levelOption struct {
	Value, Label, Title string
	Current             bool
}

type promptView struct {
	N                 int
	Text, Time, Tools string
	Hits              string
	Href              string
	Current           bool
}

type diffLineView struct {
	Class string
	Sign  string
	HTML  template.HTML
}

type diffView struct {
	Path  string
	Lines []diffLineView
}

type codeLine struct {
	N    int
	HTML template.HTML
}

type codeView struct {
	Label     string
	Total     string
	Head      []codeLine
	Rest      []codeLine
	RestLabel string
}

type blockView struct {
	Kind         string // user | assistant | thinking | tool | result | note
	ID           string
	Seq          int
	Time, Who    string
	Body         template.HTML
	Summary      string
	Open, Target bool
	Failed       bool
	Tool         string
	Arg          template.HTML
	Result       string
	Extra        []string // weitere Anker (Sequenz des Ergebnisses)
	Input        *codeView
	Output       *codeView
	Diffs        []diffView
	Trunc        string // gesetzt, wenn Eingabe, Ausgabe oder Diff gekürzt wurde
	Stamp        string
	Notes        []chip
	NoteLabel    string
}

type shareConfirm struct {
	Action, Level, Text, Back string
	// Secrets: the transcript looks like it holds credentials; the button then says "anyway".
	Secrets bool
}

type levelForm struct {
	Action string
	Levels []levelOption
}

type sessionView struct {
	Confirm             *shareConfirm
	PID, Title          string
	Live                bool
	Meta                template.HTML
	BackResults         chip
	Created             []chip
	Share               *levelForm
	FindAction          string
	Q                   string
	Hidden              []chip // verborgene Felder (Name in Text, Wert in Href)
	HasFind             bool
	FindPos, FindCount  string
	PrevHref, NextHref  string
	ToolsOn, ThinkingOn bool
	ToolsHref           string
	ThinkingHref        string
	ExpandHref          string
	Expanded            bool
	Prompts             []promptView
	MorePrompts         chip
	Blocks              []blockView
	Earlier, Later      chip
	WindowError         bool
	RetryHref           string
	Empty               bool
	// The head of the page: avatar of the agent, machine, branch, how long it ran.
	Kind, Machine, Branch, Project, Duration string
	Owner                                    string
	Messages                                 int
	MachineHref                              string
	// RawView is the raw log; otherwise the page shows the ghosttree view
	// (session_ghost.go). GhostHref and RawHref are the two tabs. Side holds the
	// results of the session for the side bar, Items the entries of the view.
	RawView            bool
	GhostHref, RawHref string
	Side               sessionGhost
}

// ------------------------------------------------------------------- Helfer

var kindKeys = []string{"", "messages", "output", "commands", "thinking"}

func kindLabelKey(k string) string {
	switch k {
	case "messages":
		return "sessions.kind.messages"
	case "output":
		return "sessions.kind.output"
	case "commands":
		return "sessions.kind.commands"
	case "thinking":
		return "sessions.kind.thinking"
	}
	return "sessions.kind.everything"
}

func agentName(harness string) string {
	switch harness {
	case "codex":
		return "Codex"
	case "claude-code":
		return "Claude Code"
	}
	return harness
}

func agentShort(harness string) string {
	switch harness {
	case "codex":
		return "codex"
	case "claude-code":
		return "claude"
	}
	return harness
}

func projectName(remote string) string {
	if remote == "" {
		return ""
	}
	return path.Base(remote)
}

// sessionMeta ist die Zeile unter dem Titel: Agent@Maschine, Projekt, Branch.
// Ohne Maschine (Gast) steht der Name der Plattform.
func sessionMeta(s store.Session) string {
	var parts []string
	if s.Scope.Machine != "" {
		parts = append(parts, agentShort(s.Harness)+"@"+s.Scope.Machine)
	} else {
		parts = append(parts, agentName(s.Harness))
	}
	if p := projectName(s.Scope.Project); p != "" {
		parts = append(parts, p)
	}
	if s.Scope.Branch != "" {
		parts = append(parts, s.Scope.Branch)
	}
	return strings.Join(parts, " · ")
}

// parseStamp liest einen Zeitstempel der Datenbank (UTC) in der Zeitzone des
// Servers. Jede Uhrzeit der Seiten geht hierüber, damit Zeilen, Gruppen und
// Kopf dieselbe Zeit zeigen.
func parseStamp(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	if t.IsZero() {
		return t
	}
	return t.In(time.Local)
}

func formatDuration(l lang, from, to string) string {
	a, b := parseStamp(from), parseStamp(to)
	if a.IsZero() || b.IsZero() || b.Before(a) {
		return ""
	}
	d := b.Sub(a)
	switch {
	case d < time.Minute:
		return l.msg("sessions.dur_short")
	case d < time.Hour:
		return l.msg("age.short.min", int(d.Minutes()))
	case int(d.Minutes())%60 == 0:
		return l.msg("age.short.hours", int(d.Hours()))
	}
	return l.msg("sessions.dur_hm", int(d.Hours()), int(d.Minutes())%60)
}

func dayLabel(l lang, t, now time.Time) string { return dayHeading(l, t, now) }

func clock(stamp string) string {
	if t := parseStamp(stamp); !t.IsZero() {
		return t.Format("15:04")
	}
	return ""
}

func sessionURL(pid string, q url.Values, fragment string) string {
	u := "/ui/sessions/" + pid
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	if fragment != "" {
		u += "#" + fragment
	}
	return u
}

// terms zerlegt eine Suche in die Wörter, die im Text markiert werden.
func highlightTerms(q string) []string {
	var out []string
	for f := range strings.FieldsSeq(strings.ToLower(q)) {
		f = strings.Trim(strings.ReplaceAll(f, `"`, ""), ".,;:!?()[]{}")
		if utf8.RuneCountInString(f) >= 2 {
			out = append(out, f)
		}
	}
	return out
}

type highlighter struct {
	re *regexp.Regexp
}

func newHighlighter(q string) highlighter {
	terms := highlightTerms(q)
	if len(terms) == 0 {
		return highlighter{}
	}
	quoted := make([]string, len(terms))
	for i, t := range terms {
		quoted[i] = regexp.QuoteMeta(t)
	}
	return highlighter{re: regexp.MustCompile(`(?i)` + strings.Join(quoted, "|"))}
}

// html escaped text and wraps matches in <mark>.
func (h highlighter) html(s string, current bool) template.HTML {
	if h.re == nil {
		return template.HTML(html.EscapeString(s))
	}
	open := "<mark>"
	if current {
		open = `<mark class="cur">`
	}
	var b strings.Builder
	last := 0
	for _, m := range h.re.FindAllStringIndex(s, -1) {
		if m[0] == m[1] {
			continue
		}
		b.WriteString(html.EscapeString(s[last:m[0]]))
		b.WriteString(open + html.EscapeString(s[m[0]:m[1]]) + "</mark>")
		last = m[1]
	}
	b.WriteString(html.EscapeString(s[last:]))
	return template.HTML(b.String())
}

func ellipsize(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

// ------------------------------------------------------------------- Liste

// sessionsListSpec is what the search field of the sessions list understands
// (REQ-842): open (still running) and closed (ended) as the states, the agent,
// the machine, the owner (author:me) and a time since. The free text is the
// search in the transcripts. Guests have no machine and no owner filter: both
// would say something about the stock they may not know.
func sessionsListSpec(guest bool) listSpec {
	keys := []string{query.KeyHarness, query.KeySince}
	if !guest {
		keys = append(keys, query.KeyMachine, query.KeyAuthor)
	}
	return listSpec{Keys: keys, States: []string{"open", "closed"}, Allowed: map[string][]string{query.KeyAuthor: {"me", "@me"}}}
}

// sessionsLine is the text of the search field. The old parameters of the
// filters (agent, machine, owner, period) are folded into it, so an old link
// shows the same list and the field says why.
func sessionsLine(r *http.Request) string {
	q := r.URL.Query()
	line := strings.TrimSpace(q.Get("q"))
	if utf8.RuneCountInString(line) > maxQueryRunes {
		line = string([]rune(line)[:maxQueryRunes])
	}
	line = foldParam(line, "harness", q.Get("agent"))
	line = foldParam(line, "machine", q.Get("machine"))
	if q.Get("owner") == "mine" {
		line = foldParam(line, "author", "me")
	}
	switch q.Get("period") {
	case "today":
		line = foldParam(line, "since", sessionsToday(time.Now()))
	case "7d", "30d":
		line = foldParam(line, "since", q.Get("period"))
	}
	return line
}

// sessionsToday is midnight of the day as a time with its zone: "today" means
// since midnight, not the last 24 hours.
func sessionsToday(now time.Time) string {
	now = now.In(time.Local)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local).Format(time.RFC3339)
}

// sessionFilterOf is the filter of the store for a read search text.
func sessionFilterOf(ll listLine, guest bool) store.SessionFilter {
	f := store.SessionFilter{Harness: ll.Value(query.KeyHarness)}
	if !guest {
		f.Machine = strings.ToLower(ll.Value(query.KeyMachine))
		f.Mine = ll.Value(query.KeyAuthor) != ""
	}
	for _, t := range ll.Q.Terms {
		if t.Key == query.KeySince && !t.Neg && len(t.Spans) > 0 {
			if at, err := time.Parse(time.RFC3339, t.Spans[0].From); err == nil {
				f.Since = at
			}
		}
	}
	return f
}

func (a *app) sessionsPage(w http.ResponseWriter, r *http.Request) {
	l := a.langFor(r)
	pa := a.access(r)
	who := a.viewerOf(r, pa)
	guest := who.kind == viewerGuest
	now := time.Now().UTC()
	ll := parseListLine(sessionsLine(r), sessionsListSpec(guest), now)
	filter := sessionFilterOf(ll, guest)
	// Das Projekt kommt aus dem Repo der Seite oder der Auswahl im Kopf, nicht aus
	// einem eigenen Filter (projectParam; auf Repo-Seiten ist die Auswahl leer).
	filter.Project = a.projectParam(r)
	r = a.repoScoped(r, filter.Project, "sessions")
	text := ll.Q.Text
	kind := r.URL.Query().Get("kind")
	if !slices.Contains(kindKeys, kind) {
		kind = ""
	}
	sortBy := "best"
	if r.URL.Query().Get("sort") == "newest" {
		sortBy = "newest"
	}
	cursor := r.URL.Query().Get("cursor")
	base := "/ui/sessions"
	if rv := repoFrom(r); rv != nil {
		base = rv.Href + "/sessions"
	}

	v := &sessionsView{Q: ll.Raw, Kind: kind, Guest: guest, Searching: text != "", Unsupported: ll.Problems}
	v.FiltersOn = len(ll.Q.Terms) > 0 || len(ll.Problems) > 0
	if !guest {
		if p := a.store.IndexProgress(); !p.Done {
			v.Indexing = l.msg("sessions.indexing", fmt.Sprintf("%d %%", p.Percent))
		}
	}
	var facets store.Facets

	linkURL := func(extra url.Values) string {
		if len(extra) == 0 {
			return "/ui/sessions"
		}
		return "/ui/sessions?" + extra.Encode()
	}
	withQuery := func(extra url.Values) url.Values {
		q := url.Values{}
		if ll.Raw != "" {
			q.Set("q", ll.Raw)
		}
		if kind != "" {
			q.Set("kind", kind)
		}
		for k, vs := range extra {
			q[k] = vs
		}
		return q
	}

	if v.Searching {
		// The search of transcripts is as long a read as the search page's: it
		// takes a place among the searches too, so that the hooks and the other
		// pages keep their connection.
		release, ok := a.store.AcquireSearchSlotFor(r.Context(), browserPrincipal(r).ID, sessionsSearchWait)
		if !ok {
			if r.Context().Err() == nil {
				w.Header().Set("Retry-After", "2")
				http.Error(w, "the server is busy with other searches, try again in a moment", http.StatusServiceUnavailable)
			}
			return
		}
		if ll.namesState() {
			filter.LiveWithin, filter.State = liveWindow, ll.State
		}
		page, err := a.store.SearchTranscripts(pa, store.SearchQuery{Q: text, Kind: kind, Filter: filter, Sort: sortBy, Cursor: cursor, Limit: pageSize})
		release()
		if err != nil {
			http.Error(w, "search failed", http.StatusInternalServerError)
			return
		}
		facets = page.Facets
		if !guest {
			v.Found = foundText(l, page.Matches, page.Sessions)
		}
		for _, g := range page.Groups {
			gv := a.groupView(l, g, text, kind, now)
			if guest {
				gv.Count, gv.MoreText = "", ""
			}
			v.Groups = append(v.Groups, gv)
		}
		if page.Next != "" {
			v.Next = linkURL(withQuery(url.Values{"cursor": {page.Next}, "sort": {sortBy}}))
		}
		other, cur := "newest", l.msg("sessions.sort_best")
		if sortBy == "newest" {
			other, cur = "best", l.msg("sessions.sort_newest")
		}
		v.SortLabel = l.msg("sessions.sort", cur)
		v.SortHref = linkURL(withQuery(url.Values{"sort": {other}}))
		v.NoResults = len(page.Groups) == 0
		for _, k := range kindKeys {
			ex := url.Values{"sort": {sortBy}}
			if k != "" {
				ex.Set("kind", k)
			}
			q := url.Values{"q": {ll.Raw}}
			for key, vs := range ex {
				q[key] = vs
			}
			v.Tabs = append(v.Tabs, kindTab{Label: l.msg(kindLabelKey(k)), Href: linkURL(q), Current: k == kind})
		}
		v.ClearHref = linkURL(nil)
	} else {
		filter.LiveWithin = liveWindow
		filter.State = ll.State
		page, err := a.store.BrowseSessions(pa, filter, cursor, pageSize)
		if err != nil {
			http.Error(w, "listing failed", http.StatusInternalServerError)
			return
		}
		// With nothing running the list opens on the ended sessions, not on an
		// empty half: a state the text names is always respected.
		if page.Open == 0 && page.Closed > 0 && ll.State == "open" && !ll.namesState() {
			ll.State, filter.State = "closed", "closed"
			if page, err = a.store.BrowseSessions(pa, filter, cursor, pageSize); err != nil {
				http.Error(w, "listing failed", http.StatusInternalServerError)
				return
			}
		}
		facets = page.Facets
		var readableIDs []int64
		for _, row := range page.Rows {
			if row.Readable {
				readableIDs = append(readableIDs, row.Session.ID)
			}
		}
		links, _ := a.store.SessionLinks(pa, readableIDs)
		var readable []store.Session
		for _, row := range page.Rows {
			if row.Readable {
				readable = append(readable, row.Session)
			}
		}
		areas := a.store.SessionAreas(readable, listAreas)
		machineLink := a.machineLinker(r)
		var lastDay string
		rowIDs := make([]int64, len(page.Rows))
		for i, row := range page.Rows {
			rowIDs[i] = row.Session.ID
		}
		ended := a.endedSessions(rowIDs)
		for _, row := range page.Rows {
			lr := a.listRow(l, row, links[row.Session.ID], now, ended)
			lr.Areas = areas[row.Session.ID]
			lr.MachineHref = machineLink(lr.Machine)
			v.HasLinked = v.HasLinked || len(lr.Linked) > 0
			label := dayLabel(l, parseStamp(row.Session.LastSeenAt), now)
			if label != lastDay || len(v.Days) == 0 {
				v.Days = append(v.Days, dayGroup{Label: label})
				lastDay = label
			}
			v.Days[len(v.Days)-1].Rows = append(v.Days[len(v.Days)-1].Rows, sessionUIRow(l, lr, base, ll, now))
		}
		if page.Next != "" {
			v.Next = linkURL(url.Values{"q": {ll.Raw}, "cursor": {page.Next}})
		}
		v.Tabs2 = []issueStateTab{
			{Icon: "play", Label: "sessions.tab.open", Count: strconv.Itoa(page.Open), Href: ll.stateHref(base, "open"), On: ll.State == "open"},
			{Icon: "done", Label: "sessions.tab.closed", Count: strconv.Itoa(page.Closed), Href: ll.stateHref(base, "closed"), On: ll.State == "closed"},
		}
		v.Empty = page.Open+page.Closed == 0 && !v.FiltersOn && cursor == ""
		if v.Empty && !guest {
			v.EmptyHint = a.sessionsEmptyHint(r, pa, l, now)
		}
		v.NoMatch = len(page.Rows) == 0 && !v.Empty
		v.ClearFilters = base
	}

	// The filter menus write into the search text; the choices are what the
	// sessions of the list know (the facets), the number beside each as before.
	if !guest && len(facets.Machines) > 0 || ll.Value(query.KeyMachine) != "" {
		v.Menus = append(v.Menus, ll.keyMenu(base, query.KeyMachine, l.msg("sessions.menu.machine"), l.msg("sessions.all_machines"), facetChoices(facets.Machines, func(s string) string { return s }, !guest)))
	}
	v.Menus = append(v.Menus, ll.keyMenu(base, query.KeyHarness, l.msg("sessions.menu.agent"), l.msg("sessions.any_agent"), facetChoices(facets.Harnesses, agentName, !guest)))
	v.Menus = append(v.Menus, ll.keyMenu(base, query.KeySince, l.msg("sessions.menu.period"), l.msg("sessions.any_time"), []listChoice{
		{Value: sessionsToday(now), Label: l.msg("sessions.period.today")}, {Value: "7d", Label: l.msg("sessions.period.7d")}, {Value: "30d", Label: l.msg("sessions.period.30d")}}))
	if !guest {
		v.Menus = append(v.Menus, ll.keyMenu(base, query.KeyAuthor, l.msg("sessions.menu.owner"), l.msg("sessions.everyone"), []listChoice{{Value: "me", Label: l.msg("sessions.mine")}}))
	}
	a.renderBrowser(w, r, "sessions", pageData{Title: l.msg("nav.sessions"), SessionsV: v})
}

// namesState says whether the text picks a state itself (is:open or is:closed).
func (ll listLine) namesState() bool {
	for _, w := range strings.Fields(strings.ToLower(ll.Raw)) {
		if w == "is:open" || w == "is:closed" {
			return true
		}
	}
	return false
}

// facetChoices are the options of a facet as choices of a menu: the value that
// goes into the text and the words with the number beside them (none for guests).
func facetChoices(opts []store.FacetOption, display func(string) string, counts bool) []listChoice {
	var out []listChoice
	for _, o := range opts {
		label := display(o.Value)
		if counts {
			label = fmt.Sprintf("%s (%d)", label, o.Count)
		}
		out = append(out, listChoice{Value: o.Value, Label: label})
	}
	return out
}

// sessionUIRow is a session as a row of the list component: the state icon (running or
// ended), the title, in line two the agent and the owner, the machine, the
// branch, the duration and the folders it worked in; the time at the right place
// of every list.
func sessionUIRow(l lang, s listRow, base string, ll listLine, now time.Time) uiRow {
	row := uiRow{Icon: "done", Tone: "closed", StateLabel: l.msg("sessions.state.done"), Title: s.Title, Href: s.Href, Class: "srow",
		Person: agentName(s.Kind), Actor: actorView{Agent: true, Kind: s.Kind, Label: agentName(s.Kind), Person: s.Owner}}
	if s.Live {
		row.Icon, row.Tone, row.StateLabel = "play", "open", l.msg("sessions.live")
	}
	if s.Private {
		row.Class = "srow is-private"
	}
	if at := parseStamp(s.Stamp); !at.IsZero() {
		row.setAge(l, now, at)
	}
	var meta []template.HTML
	if s.Machine != "" {
		m := html.EscapeString(s.Machine)
		if s.MachineHref != "" {
			meta = append(meta, template.HTML(`<a class="mono" href="`+html.EscapeString(s.MachineHref)+`">`+m+`</a>`))
		} else {
			meta = append(meta, template.HTML(`<span class="mono">`+m+`</span>`))
		}
	}
	if s.Branch != "" {
		meta = append(meta, branchPill(l, s.Branch, ""))
	}
	if s.Duration != "" {
		meta = append(meta, template.HTML(`<span class="dur">`+string(mockIcon("clock"))+html.EscapeString(s.Duration)+`</span>`))
	}
	if s.Machine == "" && s.Branch == "" && s.Meta != "" {
		meta = append(meta, template.HTML("<span>"+html.EscapeString(s.Meta)+"</span>"))
	}
	for _, area := range s.Areas {
		meta = append(meta, kindPill(l, "folder", area+"/", "", pillCard{Title: area}))
	}
	for _, c := range s.Linked {
		switch {
		case c.Pill != "":
			meta = append(meta, c.Pill)
		case c.Href != "":
			meta = append(meta, template.HTML(`<a class="chip ar" href="`+html.EscapeString(c.Href)+`">`+html.EscapeString(c.Text)+`</a>`))
		default:
			meta = append(meta, template.HTML(`<span class="chip ar">`+html.EscapeString(c.Text)+`</span>`))
		}
	}
	row.Meta = meta
	return row
}

func foundText(l lang, matches, sessions int) string {
	m := l.msg("sessions.matches_many", matches)
	if matches == 1 {
		m = l.msg("sessions.matches_one")
	}
	s := l.msg("sessions.in_sessions_many", sessions)
	if sessions == 1 {
		s = l.msg("sessions.in_sessions_one")
	}
	return m + " " + s
}

// endedSessions names the sessions among ids that an agent closed (the SessionEnd hook): the transcript of such a
// run keeps arriving for a minute or two, which the age of the last upload alone would read as "running".
func (a *app) endedSessions(ids []int64) map[int64]bool {
	out := map[int64]bool{}
	states, err := a.store.SessionRunStates(ids)
	if err != nil {
		return out
	}
	for id, st := range states {
		if st.Ended {
			out[id] = true
		}
	}
	return out
}

func (a *app) listRow(l lang, row store.SessionRow, links []store.SessionLink, now time.Time, ended map[int64]bool) listRow {
	s := row.Session
	lr := listRow{
		Meta:     sessionMeta(s),
		Duration: formatDuration(l, s.StartedAt, s.LastSeenAt),
		Time:     clock(s.LastSeenAt),
		Stamp:    s.LastSeenAt,
		Private:  !row.Readable,
		Kind:     harnessKind(s.Harness), Machine: s.Scope.Machine, Branch: s.Scope.Branch, Project: projectName(s.Scope.Project),
		Owner: s.Owner,
	}
	if t := parseStamp(s.LastSeenAt); !t.IsZero() && now.Sub(t) < liveWindow && !ended[s.ID] {
		lr.Live = true
		lr.Time = l.msg("sessions.live")
	}
	if !row.Readable {
		lr.Title = l.msg("sessions.private")
		return lr
	}
	lr.Href = sessionPageHref(s.Scope.Project, s.PublicID)
	lr.Title = s.Title
	if lr.Title == "" {
		lr.Title = l.msg("sessions.untitled")
	}
	lr.Messages = strconv.Itoa(s.Messages)
	lr.Linked = linkChips(l, links)
	return lr
}

// linkChips fasst die Verknüpfungen für die Liste zusammen: bis zu zwei
// Requests, dazu die Zahl der Wissenseinträge.
func linkChips(lg lang, links []store.SessionLink) []chip {
	l := lg
	var out []chip
	knowledge, requests := 0, 0
	for _, l := range links {
		switch l.Kind {
		case "request":
			requests++
			if requests <= 2 {
				href := "/ui/requests/" + strconv.FormatInt(l.ID, 10)
				out = append(out, chip{Href: href, Text: fmt.Sprintf("REQ-%d", l.ID), Pill: refHTML(lg, "request", l.ID, href)})
			}
		case "knowledge":
			knowledge++
		}
	}
	if requests > 2 {
		out = append(out, chip{Text: fmt.Sprintf("+%d", requests-2)})
	}
	if knowledge > 0 {
		out = append(out, chip{Href: "/ui/knowledge", Text: l.msg("sessions.n_knowledge", knowledge)})
	}
	return out
}

func hitLabel(l lang, kind, harness string) string {
	switch kind {
	case "user":
		return l.msg("sessions.who.you")
	case "assistant":
		if harness == "codex" {
			return "Codex"
		}
		return "Claude"
	case "thinking":
		return l.msg("sessions.who.thinking")
	case "command":
		return l.msg("sessions.who.command")
	case "output":
		return l.msg("sessions.who.output")
	}
	return kind
}

func (a *app) groupView(l lang, g store.SearchGroup, query, kind string, now time.Time) groupView {
	s := g.Session
	title := s.Title
	if title == "" {
		title = l.msg("sessions.untitled")
	}
	count := l.msg("sessions.matches_many", g.Total)
	if g.Total == 1 {
		count = l.msg("sessions.matches_one")
	}
	if g.Match == store.MatchSemantic {
		// Found by meaning: no word of the query is in it to be counted.
		count = ""
	}
	gv := groupView{PID: s.PublicID, Href: sessionPageHref(s.Scope.Project, s.PublicID), Title: title, Meta: sessionMeta(s), Count: count, Time: dayAndClock(l, s.LastSeenAt, now)}
	for _, h := range g.Hits {
		q := url.Values{"at": {strconv.Itoa(h.Seq)}, "q": {query}, "back": {"1"}}
		if kind != "" {
			q.Set("kind", kind)
		}
		hv := hitView{Href: sessionURL(s.PublicID, q, "c"+strconv.Itoa(h.Seq)), Kind: h.Kind, Label: hitLabel(l, h.Kind, s.Harness), Seq: h.Seq}
		for _, p := range h.Parts {
			hv.Parts = append(hv.Parts, partView{Text: p.Text, Hit: p.Hit})
		}
		hv.Parts = codePieces(hv.Parts)
		gv.Hits = append(gv.Hits, hv)
	}
	if more := g.Total - len(g.Hits); more > 0 {
		q := url.Values{"q": {query}, "back": {"1"}}
		if kind != "" {
			q.Set("kind", kind)
		}
		gv.MoreHref = sessionURL(s.PublicID, q, "")
		gv.MoreText = l.msg("sessions.more_in_session", more)
	}
	return gv
}

// dayAndClock is the day and clock of a stamp as a <time> element. The text is
// the server's zone and stays when scripts are off; app.js rewrites it in the
// reader's zone, with the same "Today"/"Yesterday" words.
func dayAndClock(l lang, stamp string, now time.Time) template.HTML {
	t := parseStamp(stamp)
	if t.IsZero() {
		return ""
	}
	label := dayLabel(l, t, now)
	return template.HTML(`<time datetime="` + html.EscapeString(t.UTC().Format(time.RFC3339)) + `" data-local="daytime" data-today="` +
		html.EscapeString(l.msg("sessions.today")) + `" data-yesterday="` + html.EscapeString(l.msg("sessions.yesterday")) + `">` +
		html.EscapeString(label+" "+t.Format("15:04")) + `</time>`)
}

// ------------------------------------------------------------------ Detail

// sessionMissing answers for a session that is not there and for one the viewer may not
// read, the same: the plain 404 becomes the error page of the shell (errorViewFor).
func (a *app) sessionMissing(w http.ResponseWriter, r *http.Request) {
	http.NotFound(w, r)
}

// lookupSession löst die Adresse auf. Nur die zufällige Adresse führt zu einer
// Session, und nur, wenn der Betrachter das Transkript lesen darf; sonst ist
// sie nicht von einer unbekannten zu unterscheiden.
func (a *app) lookupSession(r *http.Request, pa *store.ProjectAccess) (store.Session, bool) {
	s, err := a.store.SessionByPublicID(r.PathValue("id"))
	if err != nil || !pa.CanSeeTranscript(s) {
		return store.Session{}, false
	}
	return s, true
}

func (a *app) sessionPage(w http.ResponseWriter, r *http.Request) {
	l := a.langFor(r)
	pa := a.access(r)
	sess, ok := a.lookupSession(r, pa)
	if !ok {
		a.sessionMissing(w, r)
		return
	}
	// The old address leads to the page in the repository of the session.
	if r.PathValue("a") == "" && sess.Scope.Project != "" && a.canOpenRepo(r, pa, sess.Scope.Project) {
		http.Redirect(w, r, withRawQuery(sessionPageHref(sess.Scope.Project, sess.PublicID), r), http.StatusFound)
		return
	}
	r = a.repoScoped(r, sess.Scope.Project, "sessions")
	qv := r.URL.Query()
	q := strings.TrimSpace(qv.Get("q"))
	if utf8.RuneCountInString(q) > maxQueryRunes {
		q = string([]rune(q)[:maxQueryRunes])
	}
	at, _ := strconv.Atoi(qv.Get("at"))
	from := -1
	if f, err := strconv.Atoi(qv.Get("from")); err == nil && qv.Get("from") != "" {
		from = f
	}
	// Denkblöcke sind nur auf Wunsch da (thinking=1), Werkzeuge standardmäßig.
	toolsOn, thinkingOn := qv.Get("tools") != "0", qv.Get("thinking") == "1"
	expanded := qv.Get("open") == "1"
	kind := qv.Get("kind")
	if !slices.Contains(kindKeys, kind) {
		kind = ""
	}
	raw := rawWanted(qv)

	if !a.store.IndexProgress().Done && pageView(r) {
		if err := a.store.IndexSessionContext(r.Context(), sess.ID); err != nil && r.Context().Err() == nil {
			slog.Warn("session_index_on_demand", "error", err.Error())
		}
	}
	view := pa.SessionView(sess)
	v := &sessionView{
		PID: sess.PublicID, Title: sess.Title, Q: q, ToolsOn: toolsOn, ThinkingOn: thinkingOn, Expanded: expanded,
	}
	if v.Title == "" {
		v.Title = l.msg("sessions.untitled")
	}
	v.Kind, v.Machine, v.Branch, v.Project = harnessKind(sess.Harness), view.Scope.Machine, view.Scope.Branch, projectName(sess.Scope.Project)
	v.Owner = view.Owner
	v.Duration, v.Messages = formatDuration(l, sess.StartedAt, sess.LastSeenAt), sess.Messages
	v.MachineHref = a.machineLinker(r)(v.Machine)
	if t := parseStamp(sess.LastSeenAt); !t.IsZero() && time.Since(t) < liveWindow && !a.endedSessions([]int64{sess.ID})[sess.ID] {
		v.Live = true
	}
	v.Meta = detailMeta(l, view)

	// Zustand der Seite, der in jedem Link erhalten bleibt.
	state := func(extra url.Values, drop ...string) url.Values {
		out := url.Values{}
		if raw {
			out.Set("view", viewRaw)
		}
		if q != "" {
			out.Set("q", q)
		}
		if !toolsOn {
			out.Set("tools", "0")
		}
		if thinkingOn {
			out.Set("thinking", "1")
		}
		if kind != "" {
			out.Set("kind", kind)
		}
		if expanded {
			out.Set("open", "1")
		}
		if qv.Get("back") == "1" {
			out.Set("back", "1")
		}
		for _, d := range drop {
			out.Del(d)
		}
		for k, vs := range extra {
			out[k] = vs
		}
		return out
	}
	sessURL := func(extra url.Values, fragment string, drop ...string) string {
		return sessionURL(sess.PublicID, state(extra, drop...), fragment)
	}

	if qv.Get("back") == "1" && q != "" {
		bq := url.Values{"q": {q}}
		if kind != "" {
			bq.Set("kind", kind)
		}
		v.BackResults = chip{Href: "/ui/sessions?" + bq.Encode(), Text: l.msg("sessions.back_to_results", q)}
	}

	// Freigabe: nur der Besitzer der Session und der Owner des Projekts.
	if pa.CanShareSession(sess) {
		form := &levelForm{Action: "/ui/sessions/" + sess.PublicID + "/share"}
		for _, lv := range []struct{ v, k, title string }{{store.VisPrivate, "sessions.level.private", "sessions.level.private.title"}, {store.VisProject, "sessions.level.project", "sessions.level.project.title"}, {store.VisGuests, "sessions.level.guests", "sessions.level.guests.title"}} {
			// Ohne Projekt gibt es niemanden, mit dem sich teilen ließe: nur "privat",
			// und das nur, um eine frühere Freigabe zurückzunehmen.
			if sess.Scope.Project == "" && lv.v != store.VisPrivate {
				continue
			}
			form.Levels = append(form.Levels, levelOption{Value: lv.v, Label: l.msg(lv.k), Title: l.msg(lv.title), Current: sess.Visibility == lv.v})
		}
		if sess.Scope.Project != "" || (sess.Visibility != "" && sess.Visibility != store.VisPrivate) {
			v.Share = form
		}
	}

	// Rückfrage vor dem Teilen mit Gästen, wenn das Transkript Zugangsdaten
	// zu enthalten scheint; nur dem, der teilen darf.
	if level := qv.Get("confirm"); (level == store.VisGuests || level == store.VisProject) && v.Share != nil && shareWidens(sess.Visibility, level) {
		text := l.msg("sessions.share_ask_project")
		if level == store.VisGuests {
			text = l.msg("sessions.share_ask_guests")
		}
		n := a.countSecrets(sess.ID)
		switch {
		case n == 1:
			text += " " + l.msg("sessions.secrets_one")
		case n > 1:
			text += " " + l.msg("sessions.secrets_many", n)
		}
		// The question stands over the session itself, as a dialog; the session is not replaced by it (S17).
		back := "/ui/sessions/" + sess.PublicID
		v.Confirm = &shareConfirm{Action: back + "/share", Level: level, Text: text, Back: back, Secrets: n > 0}
	}

	// Verknüpfungen: nur Ziele, die der Betrachter sehen darf.
	links, _ := a.store.SessionLinks(pa, []int64{sess.ID})
	created := links[sess.ID]
	for _, link := range created {
		v.Created = append(v.Created, linkChip(l, link))
	}
	v.RawView = raw
	v.GhostHref = sessionURL(sess.PublicID, url.Values{"view": {viewGhost}}, "")
	v.RawHref = sessionURL(sess.PublicID, url.Values{"view": {viewRaw}}, "")
	v.Side = a.ghostView(l, pa, sess, view, created, !raw)
	if !raw {
		a.renderBrowser(w, r, "session", pageData{Title: v.Title, SessionV: v})
		return
	}

	// Suche in der Session: Positionen gelten für die ganze Session.
	hlKind := kind
	if kind == "" && thinkingOn {
		hlKind = "all"
	}
	var hits []int
	if q != "" {
		hits, _ = a.store.SessionHits(pa, sess, q, hlKind)
	}
	v.HasFind = q != ""
	v.FindAction = "/ui/sessions/" + sess.PublicID
	v.Hidden = nil
	for _, key := range []string{"view", "tools", "thinking", "open", "back", "kind"} {
		if val := state(nil).Get(key); val != "" {
			v.Hidden = append(v.Hidden, chip{Text: key, Href: val})
		}
	}
	cur := -1
	if q != "" && len(hits) > 0 {
		for i, h := range hits {
			if h == at {
				cur = i
			}
		}
		n := len(hits)
		v.FindCount = l.msg("sessions.find_count", n)
		if cur >= 0 {
			v.FindPos = fmt.Sprintf("%d / %d", cur+1, n)
		}
		next, prev := 0, n-1
		if cur >= 0 {
			next, prev = (cur+1)%n, (cur-1+n)%n
		}
		v.NextHref = sessURL(url.Values{"at": {strconv.Itoa(hits[next])}}, "c"+strconv.Itoa(hits[next]), "from")
		v.PrevHref = sessURL(url.Values{"at": {strconv.Itoa(hits[prev])}}, "c"+strconv.Itoa(hits[prev]), "from")
	} else if q != "" {
		v.FindCount = l.msg("sessions.find_none")
	}

	v.ToolsHref = sessURL(toggleParam("tools", toolsOn), "")
	if thinkingOn {
		v.ThinkingHref = sessURL(nil, "", "thinking")
	} else {
		v.ThinkingHref = sessURL(url.Values{"thinking": {"1"}}, "")
	}
	if expanded {
		v.ExpandHref = sessURL(nil, "", "open")
	} else {
		v.ExpandHref = sessURL(url.Values{"open": {"1"}}, "")
	}

	// Fenster mit Transkript.
	around := 0
	if at > 0 {
		around = at
	}
	win, err := a.store.SessionWindow(sess.ID, from, around, windowChunks)
	if err != nil {
		v.WindowError = true
		v.RetryHref = sessURL(nil, "")
		a.renderBrowser(w, r, "session", pageData{Title: v.Title, SessionV: v})
		return
	}
	v.Empty = len(win.Chunks) == 0
	hl := newHighlighter(q)
	blocks, cut := buildBlocks(l, sess, win.Chunks, hl, at, expanded, toolsOn, thinkingOn, created)
	v.Blocks = blocks
	if win.Earlier {
		v.Earlier = chip{Href: sessURL(url.Values{"from": {strconv.Itoa(win.EarlierFrom)}}, "", "at"), Text: l.msg("sessions.show_earlier", windowChunks)}
	}
	if cut > 0 {
		rest := 0
		for _, c := range win.Chunks {
			if c.Seq >= cut {
				rest++
			}
		}
		v.Later = chip{Href: sessURL(url.Values{"from": {strconv.Itoa(cut)}}, "", "at"), Text: l.msg("sessions.show_later", rest)}
	} else if win.Later {
		v.Later = chip{Href: sessURL(url.Values{"from": {strconv.Itoa(win.LaterFrom)}}, "", "at"), Text: l.msg("sessions.show_later", windowChunks)}
	}

	// Gliederung: die Prompts der Session.
	outline, _ := a.store.SessionOutline(sess.ID)
	first, last := -1, -1
	if len(win.Chunks) > 0 {
		first, last = win.Chunks[0].Seq, win.Chunks[len(win.Chunks)-1].Seq
	}
	focus := at
	if focus == 0 && last >= 0 && from < 0 {
		focus = last
	} else if focus == 0 && first >= 0 {
		focus = first
	}
	allPrompts := qv.Get("prompts") == "all"
	for i, p := range outline {
		pv := promptView{N: i + 1, Text: plainSnippet(l, p.Text, 140), Time: clock(p.Time), Tools: l.msg("sessions.tool_calls", p.ToolCalls)}
		if p.ToolCalls == 1 {
			pv.Tools = l.msg("sessions.tool_call_one")
		}
		nextSeq := 1 << 30
		if i+1 < len(outline) {
			nextSeq = outline[i+1].Seq
		}
		if q != "" {
			n := 0
			for _, h := range hits {
				if h >= p.Seq && h < nextSeq {
					n++
				}
			}
			if n > 0 {
				pv.Hits = l.msg("sessions.n_hits", n)
			}
		}
		pv.Current = p.Seq <= focus && focus < nextSeq
		if p.Seq >= first && p.Seq <= last && first >= 0 {
			pv.Href = "#c" + strconv.Itoa(p.Seq)
		} else {
			pv.Href = sessURL(url.Values{"at": {strconv.Itoa(p.Seq)}}, "c"+strconv.Itoa(p.Seq), "from")
		}
		if !allPrompts && i >= promptsShown && !pv.Current {
			continue
		}
		v.Prompts = append(v.Prompts, pv)
	}
	if !allPrompts && len(outline) > promptsShown {
		v.MorePrompts = chip{Href: sessURL(url.Values{"prompts": {"all"}}, ""), Text: l.msg("sessions.show_all_prompts", len(outline))}
	}
	a.renderBrowser(w, r, "session", pageData{Title: v.Title, SessionV: v})
}

func toggleParam(name string, on bool) url.Values {
	if on {
		return url.Values{name: {"0"}}
	}
	return url.Values{name: {"1"}}
}

func linkChip(l lang, link store.SessionLink) chip {
	switch link.Kind {
	case "request":
		href := "/ui/requests/" + strconv.FormatInt(link.ID, 10)
		return chip{Href: href, Text: fmt.Sprintf("REQ-%d %s", link.ID, ellipsize(link.Label, 40)), Pill: numberedPill(l, "request", link.ID, href, ellipsize(link.Label, 40))}
	}
	href := "/ui/knowledge/" + strconv.FormatInt(link.ID, 10)
	return chip{Href: href, Text: l.msg("sessions.knowledge_ref", link.ID), Pill: numberedPill(l, "knowledge", link.ID, href, "")}
}

// detailMeta is the start time of a session under the title, a <time> element
// that localtime.js shows in the reader's zone. Agent, machine, branch and
// duration are pills of their own and are not said again.
func detailMeta(l lang, s store.Session) template.HTML {
	t := parseStamp(s.StartedAt)
	if t.IsZero() {
		return ""
	}
	return template.HTML(`<time datetime="` + html.EscapeString(t.UTC().Format(time.RFC3339)) + `" data-local="datetime">` + html.EscapeString(clockText(l, t, time.Now())) + `</time>`)
}

// sessionShare stellt die Freigabestufe ein (POST, CSRF; eine Token-Sitzung darf, was ihr Token darf).
func (a *app) sessionShare(w http.ResponseWriter, r *http.Request) {
	pa := a.access(r)
	sess, ok := a.lookupSession(r, pa)
	if !ok {
		a.sessionMissing(w, r)
		return
	}
	level := r.FormValue("level")
	switch level {
	case store.VisPrivate, store.VisProject, store.VisGuests:
	default:
		http.Error(w, "unknown level", http.StatusBadRequest)
		return
	}
	// Wer mehr Leute lesen lässt, wird vorher gefragt (REQ-688): eine Session ist alles, was
	// der Agent und der Mensch darin gesagt und getan haben. Die Frage kommt nur dem, der
	// teilen darf; weniger Leute lesen zu lassen geht ohne Frage.
	if shareWidens(sess.Visibility, level) && sess.Scope.Project != "" && r.FormValue("confirm") != "1" && pa.CanShareSession(sess) {
		// Post/Redirect/Get: die Frage ist eine Seite für sich, die man
		// neu laden kann, ohne den Wechsel erneut zu senden.
		http.Redirect(w, r, "/ui/sessions/"+sess.PublicID+"?confirm="+level, http.StatusSeeOther)
		return
	}
	if err := a.store.SetSessionVisibility(sess.ID, pa, level); err != nil {
		switch {
		case errors.Is(err, store.ErrAccessForbidden):
			http.Error(w, "forbidden", http.StatusForbidden)
		case errors.Is(err, store.ErrAccessNotFound):
			a.sessionMissing(w, r)
		case errors.Is(err, store.ErrShareNeedsProject):
			http.Error(w, err.Error(), http.StatusConflict)
		default:
			http.Error(w, "could not change the setting", http.StatusInternalServerError)
		}
		return
	}
	http.Redirect(w, r, "/ui/sessions/"+sess.PublicID, http.StatusSeeOther)
}

// shareWidens says whether the level lets more people read than the session has now.
func shareWidens(current, level string) bool {
	rank := map[string]int{store.VisPrivate: 0, store.VisProject: 1, store.VisGuests: 2}
	if current == "" {
		current = store.VisPrivate
	}
	return rank[level] > rank[current]
}

// countSecrets zählt mögliche Zugangsdaten im Rohtranskript. Es ist dieselbe
// Erkennung, mit der der Server beim Speichern schwärzt (redact), auf die
// JSON-Zeile angewandt: neue Chunks haben nichts mehr zu melden, die Frage gilt
// dem Bestand, den ctx redact-sessions noch nicht erreicht hat.
func (a *app) countSecrets(id int64) int {
	n := 0
	for from := 0; ; {
		chunks, err := a.store.ReadSession(id, from, 500)
		if err != nil || len(chunks) == 0 {
			return n
		}
		for _, c := range chunks {
			n += len(redact.FindSecretsIn(c.Raw, redact.JSON))
			from = c.Seq + 1
		}
	}
}

// --------------------------------------------------------- Blöcke aufbauen

var fenceRe = regexp.MustCompile("(?s)```[a-zA-Z0-9_+-]*\n?(.*?)(?:```|$)")

// capText kürzt den Text eines Blocks auf maxBlockBytes und maxBlockLines. Es
// schneidet an einer Zeilen- oder Zeichengrenze und sagt, ob gekürzt wurde.
func capText(s string) (string, bool) {
	cut := false
	if len(s) > maxBlockBytes {
		s, cut = strings.ToValidUTF8(s[:maxBlockBytes], ""), true
		if i := strings.LastIndexByte(s, '\n'); i > 0 {
			s = s[:i]
		}
	}
	lines := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			if lines++; lines >= maxBlockLines {
				return s[:i], true
			}
		}
	}
	return s, cut
}

// messageHTML formatiert Fließtext: Absätze und umzäunte Codeblöcke.
func messageHTML(l lang, text string, hl highlighter, current bool) template.HTML {
	text, cut := capText(text)
	var b strings.Builder
	pos := 0
	para := func(s string) {
		for _, p := range strings.Split(strings.TrimSpace(s), "\n\n") {
			if strings.TrimSpace(p) != "" {
				b.WriteString("<p>" + inlineHTML(strings.TrimSpace(p), hl, current) + "</p>")
			}
		}
	}
	for _, m := range fenceRe.FindAllStringSubmatchIndex(text, -1) {
		para(text[pos:m[0]])
		code := strings.TrimRight(text[m[2]:m[3]], "\n")
		b.WriteString(`<pre class="code">` + string(hl.html(code, current)) + "</pre>")
		pos = m[1]
	}
	para(text[pos:])
	if cut {
		b.WriteString(`<p class="trunc">` + html.EscapeString(l.msg("sessions.truncated")) + "</p>")
	}
	return template.HTML(b.String())
}

// inlineHTML formats `code` spans inside a paragraph.
func inlineHTML(p string, hl highlighter, current bool) string {
	parts := strings.Split(p, "`")
	if len(parts)%2 == 0 {
		// Unbalanced backticks stay as they are.
		return string(hl.html(p, current))
	}
	var b strings.Builder
	for i, part := range parts {
		if i%2 == 1 {
			b.WriteString("<code>" + string(hl.html(part, current)) + "</code>")
		} else {
			b.WriteString(string(hl.html(part, current)))
		}
	}
	return b.String()
}

// codeLines zerlegt Text in nummerierte Zeilen, höchstens maxBlockLines; der
// zweite Wert sagt, ob gekürzt wurde, der dritte nennt die echte Zeilenzahl.
func codeLines(text string, hl highlighter, current bool) ([]codeLine, bool, int) {
	text = strings.TrimRight(text, "\n")
	total := strings.Count(text, "\n") + 1
	text, cut := capText(text)
	lines := strings.Split(text, "\n")
	out := make([]codeLine, len(lines))
	for i, l := range lines {
		out[i] = codeLine{N: i + 1, HTML: hl.html(l, current)}
	}
	return out, cut, total
}

// outputCode zeigt die ersten Zeilen und legt den Rest hinter einen Schalter.
func outputCode(l lang, label, text string, hl highlighter, current, all bool) (*codeView, bool) {
	lines, cut, total := codeLines(text, hl, current)
	cv := &codeView{Label: label, Total: l.msg("sessions.n_lines", total)}
	if total == 1 {
		cv.Total = l.msg("sessions.one_line")
	}
	if all || len(lines) <= resultLines+2 {
		cv.Head = lines
		return cv, cut
	}
	cv.Head, cv.Rest = lines[:resultLines], lines[resultLines:]
	cv.RestLabel = l.msg("sessions.show_all_lines", len(lines))
	return cv, cut
}

func diffStat(files []transcript.DiffFile) (add, del int) {
	for _, f := range files {
		for _, l := range f.Lines {
			switch l.Op {
			case '+':
				add++
			case '-':
				del++
			}
		}
	}
	return
}

// blockRows zählt die Zeilen, die ein Block auf der Seite belegt.
func blockRows(bv blockView) int {
	n := 1
	for _, cv := range []*codeView{bv.Input, bv.Output} {
		if cv != nil {
			n += len(cv.Head) + len(cv.Rest)
		}
	}
	for _, d := range bv.Diffs {
		n += len(d.Lines)
	}
	return n
}

// buildBlocks baut die Blöcke eines Fensters, zusammen höchstens
// maxRenderedRows Zeilen. cut ist die Sequenz, ab der die Seite endet und ein
// weiteres Fenster nötig ist (0: nichts abgeschnitten). Das Ziel eines
// Treffers steht immer auf der Seite.
func buildBlocks(l lang, sess store.Session, chunks []store.Chunk, hl highlighter, at int, expanded, toolsOn, thinkingOn bool, links []store.SessionLink) (out []blockView, cut int) {
	var raw []transcript.Block
	for _, c := range chunks {
		parsed := transcript.Parse(sess.Harness, c.Seq, c.Raw).Blocks
		// A line the parser does not know but the collector extracted text from
		// still belongs in the transcript.
		if len(parsed) == 0 && strings.TrimSpace(c.Text) != "" && (c.Role == "user" || c.Role == "assistant") {
			kind := transcript.KindUser
			if c.Role == "assistant" {
				kind = transcript.KindAssistant
			}
			parsed = []transcript.Block{{Seq: c.Seq, Kind: kind, Text: strings.TrimSpace(c.Text)}}
		}
		raw = append(raw, parsed...)
	}
	blocks := transcript.Pair(raw)
	notes := slices.Clone(links)
	slices.SortStableFunc(notes, func(x, y store.SessionLink) int { return x.Seq - y.Seq })
	ni := 0
	if len(blocks) > 0 {
		// Notizen vor diesem Fenster stehen in einem anderen Fenster.
		for ni < len(notes) && notes[ni].Seq < blocks[0].Seq {
			ni++
		}
	}
	seen := map[int]bool{}
	rows, last, shown, capped := 0, -1, 0, -1
	for i, b := range blocks {
		if bv, ok := blockFor(l, sess, b, hl, at, expanded, toolsOn, thinkingOn); ok {
			n := blockRows(bv)
			// Harte Obergrenze an Blöcken je Seite, auch innerhalb einer
			// gespeicherten Zeile (die Seite endet sonst nie): der Rest der Zeile
			// bleibt weg, mit Hinweis, und das Ziel eines Treffers bleibt.
			if shown >= maxBlocksPerPage && b.Seq == last && !bv.Target {
				if capped != b.Seq {
					out = append(out, blockView{Kind: "note", NoteLabel: l.msg("sessions.truncated")})
					capped = b.Seq
				}
				continue
			}
			// Die Seite endet zwischen zwei gespeicherten Zeilen, nie in einer:
			// das nächste Fenster beginnt bei einer Zeile und könnte die übrigen
			// Blöcke dieser Zeile nicht mehr erreichen.
			if !bv.Target && len(out) > 0 && (rows+n > maxRenderedRows || shown >= maxBlocksPerPage) && b.Seq != last {
				return out, b.Seq
			}
			rows += n
			last = b.Seq
			// Several blocks can come from one stored line; the first carries
			// the address of the line, the others are reached through it.
			if seen[b.Seq] && bv.Kind != "tool" && bv.Kind != "result" {
				bv.ID = ""
			}
			seen[b.Seq] = true
			shown++
			out = append(out, bv)
		}
		// Eine Notiz steht hinter dem Block, in dessen Spanne die Session das
		// Ziel angelegt oder gesichtet hat.
		next := 1 << 30
		if i+1 < len(blocks) {
			next = blocks[i+1].Seq
		}
		var chips []chip
		for ni < len(notes) && notes[ni].Seq < next {
			chips = append(chips, linkChip(l, notes[ni]))
			ni++
		}
		if len(chips) > 0 {
			out = append(out, blockView{Kind: "note", NoteLabel: l.msg("sessions.created"), Notes: chips})
		}
	}
	return out, 0
}

func blockFor(l lang, sess store.Session, b transcript.Block, hl highlighter, at int, expanded, toolsOn, thinkingOn bool) (blockView, bool) {
	target := at > 0 && (b.Seq == at || (b.ResultSeq != 0 && b.ResultSeq == at))
	bv := blockView{Seq: b.Seq, ID: "c" + strconv.Itoa(b.Seq), Time: clock(b.Time), Stamp: b.Time, Target: target}
	switch b.Kind {
	case transcript.KindUser:
		bv.Kind, bv.Who = "user", l.msg("sessions.who.you")
		bv.Body = messageHTML(l, b.Text, hl, target)
	case transcript.KindAssistant:
		bv.Kind = "assistant"
		bv.Who = hitLabel(l, "assistant", sess.Harness)
		bv.Body = messageHTML(l, b.Text, hl, target)
	case transcript.KindThinking:
		if !thinkingOn && !target {
			return bv, false
		}
		bv.Kind = "thinking"
		bv.Summary = l.msg("sessions.thinking_words", len(strings.Fields(b.Text)))
		bv.Open = expanded || target
		bv.Body = messageHTML(l, b.Text, hl, target)
	case transcript.KindTool, transcript.KindResult:
		if !toolsOn && !target {
			return bv, false
		}
		bv = toolBlock(l, b, hl, target, expanded)
		bv.Seq, bv.Time, bv.Stamp, bv.ID, bv.Target = b.Seq, clock(b.Time), b.Time, "c"+strconv.Itoa(b.Seq), target
		if b.ResultSeq != 0 && b.ResultSeq != b.Seq {
			bv.Extra = []string{"c" + strconv.Itoa(b.ResultSeq)}
		}
	default:
		return bv, false
	}
	return bv, true
}

func toolBlock(l lang, b transcript.Block, hl highlighter, target, expanded bool) blockView {
	bv := blockView{Kind: "tool", Tool: b.Tool, Open: target || expanded, Failed: b.Failed}
	if b.Kind == transcript.KindResult {
		bv.Kind = "result"
		bv.Tool = l.msg("sessions.who.output")
		bv.Result = resultSummary(l, b)
		if b.HasOutput {
			var cut bool
			bv.Output, cut = outputCode(l, "", b.Output, hl, target, false)
			bv.Output.Label = l.msg("sessions.who.output")
			if cut {
				bv.Trunc = l.msg("sessions.truncated")
			}
		}
		return bv
	}
	arg := ellipsize(firstLine(b.Input), titleArgRunes)
	if add, del := diffStat(b.Diff); add+del > 0 {
		arg += fmt.Sprintf("  +%d −%d", add, del)
	}
	bv.Arg = hl.html(arg, false)
	bv.Result = resultSummary(l, b)
	switch {
	case len(b.Diff) > 0:
		budget := maxBlockLines
		for _, f := range b.Diff {
			dv := diffView{Path: f.Path}
			for _, dl := range f.Lines {
				if budget == 0 {
					bv.Trunc = l.msg("sessions.truncated")
					break
				}
				budget--
				cls, sign := "dl", " "
				switch dl.Op {
				case '+':
					cls, sign = "dl dl-add", "+"
				case '-':
					cls, sign = "dl dl-del", "−"
				case '@':
					cls, sign = "dl dl-hunk", "@"
				}
				dv.Lines = append(dv.Lines, diffLineView{Class: cls, Sign: sign, HTML: hl.html(dl.Text, target)})
			}
			bv.Diffs = append(bv.Diffs, dv)
		}
	case b.Input != "" && strings.Contains(b.Input, "\n"), b.Input != "" && b.Tool == "Bash" || b.Tool == "exec_command":
		lines, cut, _ := codeLines(b.Input, hl, target)
		bv.Input = &codeView{Label: l.msg("sessions.who.command"), Head: lines}
		if cut {
			bv.Trunc = l.msg("sessions.truncated")
		}
	}
	if b.HasOutput {
		var cut bool
		bv.Output, cut = outputCode(l, l.msg("sessions.who.output"), b.Output, hl, target, false)
		if cut {
			bv.Trunc = l.msg("sessions.truncated")
		}
	}
	return bv
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func resultSummary(l lang, b transcript.Block) string {
	switch {
	case b.Failed:
		if b.Status != "" && b.Status != "error" {
			return b.Status
		}
		return l.msg("sessions.failed")
	case !b.HasOutput:
		return ""
	}
	n := len(strings.Split(strings.TrimRight(b.Output, "\n"), "\n"))
	switch {
	case strings.TrimSpace(b.Output) == "":
		return l.msg("sessions.ok")
	case n == 1:
		return l.msg("sessions.one_line")
	}
	return l.msg("sessions.n_lines", n)
}
