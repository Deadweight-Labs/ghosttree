package web

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/garden"
	"github.com/Deadweight-Labs/ghosttree/internal/query"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// Tests shared by the lists of REQ-842: the numbers of the state switch are the
// numbers of the list, the filters and the search field say the same thing, and
// what the list does not understand is said, not shown as an empty list.

var (
	stateTabRE = regexp.MustCompile(`<a class="tab( on)?" href="([^"]*)"[^>]*>(?:<svg.*?</svg>)?<span>(?:<span class="n">([^<]*)</span> )?([^<]+)</span></a>`)
	rowRE      = regexp.MustCompile(`class="row irow"`)
)

// stateTab is one tab of the state switch of a list page.
type stateTab struct {
	On                 bool
	Href, Count, Label string
}

func stateTabs(page string) []stateTab {
	var out []stateTab
	for _, m := range stateTabRE.FindAllStringSubmatch(page, -1) {
		out = append(out, stateTab{On: m[1] != "", Href: html.UnescapeString(m[2]), Count: m[3], Label: m[4]})
	}
	return out
}

func rowCount(page string) int { return len(rowRE.FindAllString(page, -1)) }

type knowledgeWorld struct {
	shellEnv
	list string
}

func newKnowledgeWorld(t *testing.T) knowledgeWorld {
	t.Helper()
	e := ovEnv(t)
	knInsert(t, e.St, store.Knowledge{Type: "pitfall", Title: "Alpha pitfall", Confidence: "trusted"})
	knInsert(t, e.St, store.Knowledge{Type: "decision", Title: "Beta decision", Confidence: "verified"})
	knInsert(t, e.St, store.Knowledge{Type: "note", Title: "Gamma staged note", Confidence: "staged"})
	// A suggestion of the gardener and one of a workflow: they wait under "Prüfen".
	knInsert(t, e.St, store.Knowledge{Type: "note", Title: "[Gärtner] Korrektur? KN-1: Alpha", Confidence: "staged", Harness: garden.Harness, Origin: "distilled"})
	knInsert(t, e.St, store.Knowledge{Type: "note", Title: "Workflow finding", Confidence: "staged", Harness: workflow.Harness, Origin: "distilled"})
	old := knInsert(t, e.St, store.Knowledge{Type: "pitfall", Title: "Old retired pitfall", Confidence: "trusted"})
	if err := e.St.RetireKnowledge(old, "no longer true", "alice"); err != nil {
		t.Fatal(err)
	}
	return knowledgeWorld{shellEnv: e, list: e.Base + "/ui/x/shell/knowledge"}
}

// The numbers beside Open and Closed are what the list behind each shows, for
// every viewer; a guest sees less and the numbers follow.
func TestKnowledgeStateSwitchCountsWhatTheListShows(t *testing.T) {
	w := newKnowledgeWorld(t)
	for name, c := range map[string]*http.Client{"owner": w.Owner, "member": w.Member, "guest": w.Guest} {
		_, open := fetchPage(t, c, w.list)
		tabs := stateTabs(open)
		if len(tabs) != 2 || !tabs[0].On || tabs[1].On {
			t.Fatalf("%s: tabs = %+v", name, tabs)
		}
		if tabs[0].Label != "Open" || tabs[1].Label != "Closed" {
			t.Errorf("%s: labels %q / %q", name, tabs[0].Label, tabs[1].Label)
		}
		if n := rowRE.FindAllString(open, -1); strconvAtoi(tabs[0].Count) != len(n) {
			t.Errorf("%s: Open says %s, the list has %d rows", name, tabs[0].Count, len(n))
		}
		_, closed := fetchPage(t, c, w.Base+tabs[1].Href)
		if got, want := rowCount(closed), strconvAtoi(tabs[1].Count); got != want {
			t.Errorf("%s: Closed says %s, the list has %d rows", name, tabs[1].Count, got)
		}
		if tabs2 := stateTabs(closed); len(tabs2) != 2 || !tabs2[1].On || tabs2[0].Count != tabs[0].Count {
			t.Errorf("%s: on the closed list %+v", name, tabs2)
		}
		if !strings.Contains(closed, "Old retired pitfall") || strings.Contains(open, "Old retired pitfall") {
			t.Errorf("%s: the retired entry is on the wrong half", name)
		}
		if name == "guest" && strings.Contains(open, "Gamma staged note") {
			t.Error("a guest sees an entry that waits for review")
		}
	}
	_, member := fetchPage(t, w.Member, w.list)
	_, guest := fetchPage(t, w.Guest, w.list)
	if mt, gt := stateTabs(member)[0].Count, stateTabs(guest)[0].Count; strconvAtoi(gt) >= strconvAtoi(mt) {
		t.Errorf("the guest sees %s open entries, the member %s", gt, mt)
	}
}

// Suggestions of the gardener and of workflows are not entries of the list (AC-842.4).
func TestKnowledgeListHasNoSuggestionsOfGardenerOrWorkflows(t *testing.T) {
	w := newKnowledgeWorld(t)
	for _, q := range []string{"", "?q=is:staged", "?q=Korrektur", "?q=is:closed", "?level=staged"} {
		_, page := fetchPage(t, w.Owner, w.list+q)
		for _, bad := range []string{"[Gärtner] Korrektur?", "Workflow finding"} {
			if strings.Contains(page, bad) {
				t.Errorf("%q: the list shows the suggestion %q", q, bad)
			}
		}
	}
	// A staged note of a person is not a suggestion: it stays.
	_, page := fetchPage(t, w.Owner, w.list+"?q=is:staged")
	if !strings.Contains(page, "Gamma staged note") {
		t.Error("a note of a person that waits is gone from the list")
	}
}

// The buttons write the search text, the text sets the buttons (AC-842.2).
func TestKnowledgeFiltersAndSearchFieldAreOneThing(t *testing.T) {
	w := newKnowledgeWorld(t)
	_, page := fetchPage(t, w.Owner, w.list)
	// A type menu item is a link whose address carries the qualifier.
	m := regexp.MustCompile(`href="([^"]*type%3Adecision[^"]*)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no menu item for type:decision in %.400s", page)
	}
	target := strings.ReplaceAll(m[1], "&amp;", "&")
	_, byType := fetchPage(t, w.Owner, w.Base+target)
	if !strings.Contains(byType, `value="type:decision"`) {
		t.Error("the search field does not show the filter the button set")
	}
	if !strings.Contains(byType, "Beta decision") || strings.Contains(byType, "Alpha pitfall") {
		t.Error("the button did not filter by type")
	}
	// And the other way: the typed text selects the item and keeps the other words.
	_, typed := fetchPage(t, w.Owner, w.list+"?q="+url.QueryEscape("type:pitfall is:closed"))
	if !strings.Contains(typed, "Old retired pitfall") || strings.Contains(typed, "Alpha pitfall") {
		t.Error("type:pitfall is:closed did not list the closed pitfalls only")
	}
	if !regexp.MustCompile(`class="opt cur" href="[^"]*" aria-current="true"><span class="chk">[^/]*?</span>Pitfall`).MatchString(typed) && !strings.Contains(typed, "aria-current=\"true\"") {
		t.Error("the type menu does not mark the typed value")
	}
	// A state tab keeps the other qualifiers of the text.
	for _, tab := range stateTabs(typed) {
		if !strings.Contains(tab.Href, "type%3Apitfall") {
			t.Errorf("the tab %q dropped type:pitfall: %s", tab.Label, tab.Href)
		}
	}
	// The language is the shared one: an old link still works and shows up in the field.
	_, legacy := fetchPage(t, w.Owner, w.list+"?type=decision")
	if !strings.Contains(legacy, `value="type:decision"`) || strings.Contains(legacy, "Alpha pitfall") {
		t.Error("the old type= parameter no longer filters or is not shown in the field")
	}
	// Words of the language that are not part of the list's own filters still count.
	_, byLevel := fetchPage(t, w.Owner, w.list+"?q=is:verified")
	if !strings.Contains(byLevel, "Beta decision") || strings.Contains(byLevel, "Alpha pitfall") {
		t.Error("is:verified did not filter by level")
	}
}

// A value the list does not understand is named in a banner; the list is not
// silently empty.
func TestKnowledgeNamesWhatItDoesNotUnderstand(t *testing.T) {
	w := newKnowledgeWorld(t)
	for q, bad := range map[string]string{
		"type:foo":       "<code>type:foo</code>",
		"is:oen":         "<code>is:oen</code>",
		"wat:x":          "<code>wat:x</code>",
		"label:bug":      "<code>label:bug</code>",
		"area:../../etc": "<code>area:../../etc</code>",
	} {
		_, page := fetchPage(t, w.Owner, w.list+"?q="+url.QueryEscape(q))
		if !strings.Contains(page, "Not understood") || !strings.Contains(page, bad) {
			t.Errorf("%q: no banner naming %s", q, bad)
		}
		if !strings.Contains(page, "Alpha pitfall") {
			t.Errorf("%q: the list is empty instead of showing what the rest of the text asks for", q)
		}
	}
	_, ok := fetchPage(t, w.Owner, w.list+"?q=type:note")
	if strings.Contains(ok, "Not understood") {
		t.Error("a good value shows the banner")
	}
}

func strconvAtoi(s string) int {
	n := 0
	for _, r := range strings.TrimSuffix(s, "+") {
		if r < '0' || r > '9' {
			return -1
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// The words of the list language are known to internal/query, so the same line
// means the same thing in the search page and the CLI.
func TestListLanguageUsesTheQueryPackage(t *testing.T) {
	ll := parseListLine("is:retired type:pitfall,note author:robin hello", knowledgeListSpec, overviewNow())
	if ll.State != "closed" {
		t.Errorf("is:retired should pick the closed state, got %q", ll.State)
	}
	if ll.Q.Text != "hello" || len(ll.Problems) != 0 {
		t.Errorf("text %q problems %v", ll.Q.Text, ll.Problems)
	}
	if got := ll.Values(query.KeyType); len(got) != 2 {
		t.Errorf("type alternatives = %v", got)
	}
	bad := parseListLine("-is:open type:x label:y since:oops", knowledgeListSpec, overviewNow())
	if len(bad.Problems) != 4 {
		t.Errorf("problems = %v, want four", bad.Problems)
	}
}

// ---- sessions ---------------------------------------------------------------

// ageSession moves the last activity of a session back, so that it counts as ended.
func ageSession(t *testing.T, st *store.Store, id int64, stamp string) {
	t.Helper()
	if _, err := st.DB().Exec(`UPDATE sessions SET last_seen_at=? WHERE id=?`, stamp, id); err != nil {
		t.Fatal(err)
	}
}

func TestSessionStateSwitchCountsWhatTheListShows(t *testing.T) {
	e := seedSessions(t)
	ageSession(t, e.St, e.id["alice-private"], "2025-03-04T10:00:00Z")
	ageSession(t, e.St, e.id["anna-project"], "2026-12-01T10:00:00Z")
	for name, c := range map[string]*http.Client{"owner": e.Owner, "member": e.Member, "guest": e.Guest} {
		_, running := e.get(t, c, "/ui/sessions?q=is:open")
		tabs := stateTabs(running)
		if len(tabs) != 2 || !tabs[0].On || tabs[0].Label != "Running" || tabs[1].Label != "Ended" {
			t.Fatalf("%s: tabs %+v", name, tabs)
		}
		if got, want := strings.Count(running, `class="row srow`), strconvAtoi(tabs[0].Count); got != want {
			t.Errorf("%s: Running says %s, the list has %d rows", name, tabs[0].Count, got)
		}
		_, ended := e.get(t, c, "/ui/sessions?q=is:closed")
		if got, want := strings.Count(ended, `class="row srow`), strconvAtoi(tabs[1].Count); got != want {
			t.Errorf("%s: Ended says %s, the list has %d rows", name, tabs[1].Count, got)
		}
		if name == "guest" && strings.Contains(running+ended, e.pid["anna-private"]) {
			t.Error("a guest sees a private session")
		}
	}
	_, owner := e.get(t, e.Owner, "/ui/sessions?q=is:closed")
	if ot := stateTabs(owner); strconvAtoi(ot[1].Count) < 2 {
		t.Errorf("the owner has two ended sessions, the switch says %s", ot[1].Count)
	}
	// A date group of another year carries the year.
	if !strings.Contains(owner, "2025") {
		t.Error("the group of 2025 has no year")
	}
	// The time of a row is a <time> with the full date in the tooltip.
	if !regexp.MustCompile(`<time class="age" datetime="2025-03-04T10:00:00Z" data-local="title" title="2025-03-04 10:00 UTC">[^<]+</time>`).MatchString(owner) {
		t.Errorf("row time: %.600s", owner)
	}
	// Nothing runs and nothing is named: the list opens on the ended sessions, not on an empty half.
	for _, name := range []string{"alice-private", "anna-project", "anna-guests", "hidden-project"} {
		ageSession(t, e.St, e.id[name], "2026-11-01T10:00:00Z")
	}
	_, fallback := e.get(t, e.Owner, "/ui/sessions")
	if got := strings.Count(fallback, `class="row srow`); got < 3 {
		t.Errorf("with nothing running the list shows %d rows", got)
	}
	if ft := stateTabs(fallback); len(ft) != 2 || !ft[1].On {
		t.Errorf("the fallback should show the ended half: %+v", ft)
	}
}

func TestSessionFiltersAndSearchFieldAreOneThing(t *testing.T) {
	e := seedSessions(t)
	ageSession(t, e.St, e.id["alice-private"], "2026-11-01T10:00:00Z")
	_, page := e.get(t, e.Owner, "/ui/sessions")
	m := regexp.MustCompile(`href="([^"]*machine%3Alaptop[^"]*)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no menu item for machine:laptop in %.300s", page)
	}
	_, byMachine := e.get(t, e.Owner, html.UnescapeString(m[1]))
	if !strings.Contains(byMachine, "machine:laptop") {
		t.Error("the field does not show the filter of the button")
	}
	if strings.Contains(byMachine, e.pid["hidden-project"]) || !strings.Contains(byMachine, e.pid["anna-project"]) {
		t.Error("the machine filter did not narrow the list")
	}
	// An old link is folded into the text.
	_, legacy := e.get(t, e.Owner, "/ui/sessions?machine=laptop&agent=claude-code")
	if !strings.Contains(legacy, "machine:laptop") || !strings.Contains(legacy, "harness:claude-code") {
		t.Error("the old parameters are not shown in the field")
	}
	// A state tab keeps the other words.
	for _, tab := range stateTabs(byMachine) {
		if !strings.Contains(tab.Href, "machine%3Alaptop") {
			t.Errorf("tab %q dropped the machine: %s", tab.Label, tab.Href)
		}
	}
	// What the list does not understand is named; a guest has no machine filter.
	for _, c := range []struct {
		who  *http.Client
		q    string
		want string
	}{
		{e.Owner, "since:oops", "<code>since:oops</code>"},
		{e.Owner, "is:oen", "<code>is:oen</code>"},
		{e.Owner, "author:robin", "<code>author:robin</code>"},
		{e.Owner, "type:bug", "<code>type:bug</code>"},
		{e.Guest, "machine:laptop", "<code>machine:laptop</code>"},
	} {
		_, p := e.get(t, c.who, "/ui/sessions?q="+url.QueryEscape(c.q))
		if !strings.Contains(p, "Not understood") || !strings.Contains(p, c.want) {
			t.Errorf("%q: no banner naming %s", c.q, c.want)
		}
	}
}
