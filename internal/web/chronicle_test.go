package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-836: the chronicle page, its edit with versions, the feed, the menu Watch, the cards of the
// inbox and the switch in the sidebar.

func chronEntry(t *testing.T, st *store.Store, branch, kind, headline string, refs ...string) int64 {
	t.Helper()
	id, err := st.InsertChronicle(store.ChronicleEntryRow{Project: shellProject, Branch: branch, Kind: kind, Headline: headline, Body: "Ein kurzer Satz.", Refs: refs,
		OpenAfter: []string{"Noch offen: Beispiel"}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func chronBase() string { return "/ui/x/shell/chronicle" }

// AC-836.4: the page shows one branch at a time, newest first, with a switch between main and dev;
// chapters are set apart; the entry names its run and its last editor.
func TestTheChroniclePageShowsOneBranchNewestFirstWithChaptersAndTheirRun(t *testing.T) {
	e := ovEnv(t)
	chronEntry(t, e.St, "main", store.ChronicleEntry, "Erster Eintrag auf main")
	if _, err := e.St.InsertChronicle(store.ChronicleEntryRow{Project: shellProject, Branch: "main", Kind: store.ChronicleChapter, Headline: "Kapitel auf main", Body: "Zusammenfassung.", RunID: 7}); err != nil {
		t.Fatal(err)
	}
	chronEntry(t, e.St, "main", store.ChronicleEntry, "Dritter Eintrag auf main")
	chronEntry(t, e.St, "dev", store.ChronicleEntry, "Eintrag auf dev")
	code, page := fetchPage(t, e.Owner, e.Base+chronBase()+"?branch=main")
	if code != http.StatusOK {
		t.Fatalf("chronicle = %d", code)
	}
	mustContain(t, "main", page, "ui-chronicle", "Erster Eintrag auf main", "Kapitel auf main", `class="chr-e chapter"`, "Chapter", "Run #7", `href="/ui/x/shell/workflows/runs/7"`,
		"Noch offen: Beispiel", `href="/ui/x/shell/chronicle?branch=dev"`, `aria-current="page"`, "Atom feed")
	mustNotContain(t, "main", page, "Eintrag auf dev")
	if i, j := strings.Index(page, "Dritter Eintrag"), strings.Index(page, "Erster Eintrag"); i < 0 || j < 0 || i > j {
		t.Errorf("not newest first: %d %d", i, j)
	}
	_, dev := fetchPage(t, e.Owner, e.Base+chronBase()+"?branch=dev")
	mustContain(t, "dev", dev, "Eintrag auf dev")
	mustNotContain(t, "dev", dev, "Erster Eintrag auf main")
	// The page stands in the sidebar of the Insights tab.
	_, side := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/insights")
	mustContain(t, "insights sidebar", side, `href="/ui/x/shell/chronicle"`)
	// Without a branch the first one there is something for opens.
	if code, _ := fetchPage(t, e.Owner, e.Base+chronBase()); code != http.StatusOK {
		t.Fatalf("without branch = %d", code)
	}
}

// AC-836.6: a project the viewer has no role in answers like one that does not exist; a guest
// reads the default branch only, never the story of another one.
func TestTheChronicleIsForReadersOfTheRepoOnAVisibleBranchOnly(t *testing.T) {
	e := ovEnv(t)
	chronEntry(t, e.St, "main", store.ChronicleEntry, "Sichtbar für Gäste")
	chronEntry(t, e.St, "feat/geheim", store.ChronicleEntry, "GEHEIMER-BRANCH-EINTRAG")
	_, owner := fetchPage(t, e.Owner, e.Base+chronBase()+"?branch=feat/geheim")
	mustContain(t, "owner", owner, "GEHEIMER-BRANCH-EINTRAG")
	_, guest := fetchPage(t, e.Guest, e.Base+chronBase()+"?branch=feat/geheim")
	mustNotContain(t, "guest", guest, "GEHEIMER-BRANCH-EINTRAG", "feat/geheim")
	_, guestMain := fetchPage(t, e.Guest, e.Base+chronBase()+"?branch=main")
	mustContain(t, "guest main", guestMain, "Sichtbar für Gäste")
	_, feed := fetchPage(t, e.Guest, e.Base+chronBase()+".atom")
	mustNotContain(t, "guest feed", feed, "GEHEIMER-BRANCH-EINTRAG", "feat/geheim")
	// A repository the viewer has no role in: no page, and nothing of it in the answer.
	if _, err := e.St.InsertChronicle(store.ChronicleEntryRow{Project: shellHiddenProject, Branch: "main", Kind: store.ChronicleEntry, Headline: "SECRET-CHRONICLE"}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/ui/x/hidden/chronicle", "/ui/x/hidden/chronicle.atom"} {
		code, page := fetchPage(t, e.Member, e.Base+path)
		if code != http.StatusNotFound && code != http.StatusForbidden || strings.Contains(page, "SECRET-CHRONICLE") {
			t.Fatalf("%s = %d", path, code)
		}
	}
}

// AC-836.5: the feed of a branch is Atom, newest first, with the link of each entry; AC-836: no
// text is markup (XSS).
func TestTheFeedIsAtomAndEscapesEveryText(t *testing.T) {
	e := ovEnv(t)
	id := chronEntry(t, e.St, "main", store.ChronicleEntry, `<script>alert(1)</script> & "x"`)
	resp, err := e.Owner.Get(e.Base + chronBase() + ".atom?branch=main")
	if err != nil {
		t.Fatal(err)
	}
	feed := body(t, resp)
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/atom+xml") || resp.StatusCode != http.StatusOK {
		t.Fatalf("feed: %d %s", resp.StatusCode, ct)
	}
	mustContain(t, "feed", feed, `<feed xmlns="http://www.w3.org/2005/Atom">`, `type="text"`, "urn:ghosttree:chronicle:"+itoa(id), "&lt;script&gt;alert(1)&lt;/script&gt;", `#e`+itoa(id))
	mustNotContain(t, "feed", feed, "<script>")
	_, page := fetchPage(t, e.Owner, e.Base+chronBase()+"?branch=main")
	mustContain(t, "page", page, "&lt;script&gt;alert(1)&lt;/script&gt;")
	mustNotContain(t, "page", page, "<script>alert(1)")
}

// AC-836.4: an owner edits an entry, every edit is a version, and the entry names the last editor; a lead
// (below owner) sees no form and cannot post one; an edit past the limits changes nothing.
func TestAnOwnerEditsAnEntryAndTheHistoryKeepsEveryVersion(t *testing.T) {
	e := ovEnv(t)
	id := chronEntry(t, e.St, "main", store.ChronicleEntry, "Alter Titel")
	_, lead := fetchPage(t, e.Lead, e.Base+chronBase()+"?branch=main")
	mustNotContain(t, "lead", lead, `action="/ui/chronicle/`+itoa(id)+`/edit"`)
	_, owner := fetchPage(t, e.Owner, e.Base+chronBase()+"?branch=main")
	mustContain(t, "owner", owner, `action="/ui/chronicle/`+itoa(id)+`/edit"`, `maxlength="90"`)
	form := func() url.Values {
		return url.Values{"headline": {"Neuer Titel"}, "body": {"Neuer Text. Zweiter Satz."}, "open_after": {"Eins\n\nZwei"}}
	}
	if resp := postForm(t, e, e.Lead, "/ui/chronicle/"+itoa(id)+"/edit", form()); resp.StatusCode == http.StatusSeeOther && !strings.Contains(resp.Header.Get("Location"), "limits") {
		if got, _ := e.St.ChronicleByID(id); got.Headline != "Alter Titel" {
			t.Fatalf("a lead edited the entry: %+v", got)
		}
	}
	if got, _ := e.St.ChronicleByID(id); got.Headline != "Alter Titel" {
		t.Fatalf("a lead edited the entry: %+v", got)
	}
	resp := postForm(t, e, e.Owner, "/ui/chronicle/"+itoa(id)+"/edit", form())
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("edit = %d", resp.StatusCode)
	}
	got, _ := e.St.ChronicleByID(id)
	if got.Headline != "Neuer Titel" || got.Revision != 2 || got.EditedBy != "alice" || len(got.OpenAfter) != 2 {
		t.Fatalf("entry: %+v", got)
	}
	_, after := fetchPage(t, e.Owner, e.Base+chronBase()+"?branch=main")
	mustContain(t, "after", after, "Neuer Titel", "Last edited by alice", "History", "Version 2", "Version 1", "Alter Titel")
	// Past the limits: nothing changes, the page says why.
	bad := form()
	bad.Set("headline", strings.Repeat("x", 91))
	resp = postForm(t, e, e.Owner, "/ui/chronicle/"+itoa(id)+"/edit", bad)
	if loc := resp.Header.Get("Location"); !strings.Contains(loc, "edit=limits") {
		t.Fatalf("location %q", loc)
	}
	if got, _ := e.St.ChronicleByID(id); got.Revision != 2 {
		t.Fatalf("an edit past the limits was stored: %+v", got)
	}
	_, failed := fetchPage(t, e.Owner, e.Base+chronBase()+"?branch=main&edit=limits")
	mustContain(t, "limits", failed, "Headline up to 90 chars")
}

// KN-4923: an entry applied by the automatic approval is marked; an owner confirms it.
func TestAnAutomaticEntryIsMarkedUntilAnOwnerConfirmsIt(t *testing.T) {
	e := ovEnv(t)
	id, err := e.St.InsertChronicle(store.ChronicleEntryRow{Project: shellProject, Branch: "main", Kind: store.ChronicleEntry, Headline: "Automatisch", Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	_, member := fetchPage(t, e.Member, e.Base+chronBase()+"?branch=main")
	mustContain(t, "member", member, "Automatic, unchecked")
	mustNotContain(t, "member", member, "/confirm")
	_, owner := fetchPage(t, e.Owner, e.Base+chronBase()+"?branch=main")
	mustContain(t, "owner", owner, `action="/ui/chronicle/`+itoa(id)+`/confirm"`)
	if resp := postForm(t, e, e.Owner, "/ui/chronicle/"+itoa(id)+"/confirm", url.Values{}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirm = %d", resp.StatusCode)
	}
	if got, _ := e.St.ChronicleByID(id); got.Auto || got.Revision != 1 {
		t.Fatalf("entry after confirm: %+v", got)
	}
}

// KN-5766: entries are published without acceptance, so an owner can take one back; a member cannot.
func TestAnOwnerWithdrawsAnEntry(t *testing.T) {
	e := ovEnv(t)
	id, err := e.St.InsertChronicle(store.ChronicleEntryRow{Project: shellProject, Branch: "main", Kind: store.ChronicleEntry, Headline: "Raus damit"})
	if err != nil {
		t.Fatal(err)
	}
	_, member := fetchPage(t, e.Member, e.Base+chronBase()+"?branch=main")
	mustNotContain(t, "member", member, "/withdraw")
	_, owner := fetchPage(t, e.Owner, e.Base+chronBase()+"?branch=main")
	mustContain(t, "owner", owner, `action="/ui/chronicle/`+itoa(id)+`/withdraw"`, "Withdraw")
	if resp := postForm(t, e, e.Member, "/ui/chronicle/"+itoa(id)+"/withdraw", url.Values{}); resp.StatusCode == http.StatusSeeOther {
		t.Fatalf("a member withdrew an entry: %d", resp.StatusCode)
	}
	if _, err := e.St.ChronicleByID(id); err != nil {
		t.Fatalf("entry after a member's attempt: %v", err)
	}
	if resp := postForm(t, e, e.Owner, "/ui/chronicle/"+itoa(id)+"/withdraw", url.Values{}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("withdraw = %d", resp.StatusCode)
	}
	if _, err := e.St.ChronicleByID(id); err == nil {
		t.Fatal("the entry is still there after the owner withdrew it")
	}
}

// AC-836.1: the menu Watch stands in the band of the repository with the level of the viewer; the form stores
// the level and the branches per person.
func TestTheWatchMenuStoresLevelAndBranchesPerPerson(t *testing.T) {
	e := ovEnv(t)
	_, page := fetchPage(t, e.Member, e.Base+"/ui/x/shell")
	mustContain(t, "band", page, `class="dd watch"`, "Watch", "Participating", `action="/ui/watch"`, `value="participating" selected`)
	for _, lv := range []string{"branches", "releases", "off"} {
		mustContain(t, "levels", page, `<option value="`+lv+`"`)
	}
	// Only main.
	resp := postForm(t, e, e.Member, "/ui/watch", url.Values{"project": {shellProject}, "level": {"branches"}, "branch": {"main"}, "back": {"/ui/x/shell"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("watch = %d", resp.StatusCode)
	}
	if w, _ := e.St.RepoWatchOf("person:2", shellProject); w.Level != store.WatchBranches || len(w.Branches) != 1 || w.Branches[0] != "main" {
		t.Fatalf("stored: %+v", w)
	}
	if w, _ := e.St.RepoWatchOf("person:1", shellProject); w.Level != store.WatchParticipating {
		t.Fatalf("another person's choice moved: %+v", w)
	}
	_, again := fetchPage(t, e.Member, e.Base+"/ui/x/shell")
	mustContain(t, "band again", again, `value="branches" selected`, `value="main" checked`)
	// Branches without a branch is no choice.
	postForm(t, e, e.Member, "/ui/watch", url.Values{"project": {shellProject}, "level": {"branches"}})
	if w, _ := e.St.RepoWatchOf("person:2", shellProject); w.Level != store.WatchBranches || w.Branches[0] != "main" {
		t.Fatalf("an empty choice replaced the old one: %+v", w)
	}
	// A repository one has no role in cannot be watched.
	postForm(t, e, e.Member, "/ui/watch", url.Values{"project": {shellHiddenProject}, "level": {"off"}})
	if w, _ := e.St.RepoWatchOf("person:2", shellHiddenProject); w.Level != store.WatchParticipating {
		t.Fatalf("a hidden repository was watched: %+v", w)
	}
	// A way back that leaves the site is not followed.
	resp = postForm(t, e, e.Member, "/ui/watch", url.Values{"project": {shellProject}, "level": {"off"}, "back": {"//evil.example/x"}})
	if loc := resp.Header.Get("Location"); strings.Contains(loc, "evil") {
		t.Fatalf("redirect to %q", loc)
	}
}

// AC-836.1: new entries of the chosen branches stand in the inbox with their own reason, as quiet cards that
// can be switched off like the other kinds and cleared in bulk; the other branch stays away.
func TestTheInboxShowsSubscriptionCardsOfTheChosenBranchesOnly(t *testing.T) {
	e := ovEnv(t)
	main := chronEntry(t, e.St, "main", store.ChronicleEntry, "Karte von main")
	chronEntry(t, e.St, "dev", store.ChronicleEntry, "Karte von dev")
	_, none := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	mustNotContain(t, "default", none, "Karte von main", "Karte von dev")
	if err := e.St.SetRepoWatch("person:2", shellProject, store.RepoWatch{Level: store.WatchBranches, Branches: []string{"main"}}); err != nil {
		t.Fatal(err)
	}
	_, inbox := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	mustContain(t, "inbox", inbox, "Karte von main", "Subscription", `/ui/x/shell/chronicle?branch=main#e`+itoa(main), `action="/ui/inbox/chronicle-seen"`)
	mustNotContain(t, "inbox", inbox, "Karte von dev")
	// Off like the other kinds.
	if err := e.St.SetNotify("person:2", store.NotifyWatch, false); err != nil {
		t.Fatal(err)
	}
	_, off := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	mustNotContain(t, "off", off, "Karte von main")
	if err := e.St.SetNotify("person:2", store.NotifyWatch, true); err != nil {
		t.Fatal(err)
	}
	// The bulk "selected" clears the quiet card behind a page that names the number.
	resp := postForm(t, e, e.Member, "/ui/inbox/bulk", url.Values{"op": {"selected"}, "item": {"chronicle:" + itoa(main)}, "confirm": {"1"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("bulk = %d", resp.StatusCode)
	}
	_, cleared := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	mustNotContain(t, "cleared", cleared, "Karte von main")
	// The chronicle keeps the entry.
	if _, err := e.St.ChronicleByID(main); err != nil {
		t.Fatal(err)
	}
	// A repo one may not read delivers nothing.
	if !inboxQuiet(forYouRow{chronicleID: 3}) || inboxPick(forYouRow{chronicleID: 3}) != "chronicle:3" || notifyKindOf(forYouRow{chronicleID: 3}) != store.NotifyWatch {
		t.Error("a card of a subscription is quiet, can be ticked and is its own kind")
	}
	if cats := inboxCats(forYouRow{chronicleID: 3}); len(cats) != 0 {
		t.Errorf("cats %v", cats)
	}
}

// AC-843.1: the sidebar of an issue shows "Subscription" through sideBar.watch; the switch follows
// and unfollows, and an issue one may not read cannot be followed.
func TestTheSidebarOfAnIssueSwitchesTheSubscription(t *testing.T) {
	e := ovEnv(t)
	d := rqMake(t, e.St, rqSpec{Title: "Folge mir"})
	id := d.Request.ID
	page := e.Base + "/ui/x/shell/issues/" + itoa(id)
	_, before := fetchPage(t, e.Member, page)
	mustContain(t, "before", before, `id="side-watch"`, "Not subscribed", "Subscribe", `action="/ui/watch/object"`)
	form := url.Values{"project": {shellProject}, "kind": {"request"}, "id": {itoa(id)}, "on": {"1"}, "back": {"/ui/x/shell/issues/" + itoa(id)}}
	if resp := postForm(t, e, e.Member, "/ui/watch/object", form); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("watch = %d", resp.StatusCode)
	}
	if !e.St.ObjectWatched("person:2", shellProject, store.WatchRequest, id) || e.St.ObjectWatched("person:1", shellProject, store.WatchRequest, id) {
		t.Fatal("the subscription is per person")
	}
	_, after := fetchPage(t, e.Member, page)
	mustContain(t, "after", after, "Subscribed", "Unsubscribe")
	form.Set("on", "0")
	postForm(t, e, e.Member, "/ui/watch/object", form)
	if e.St.ObjectWatched("person:2", shellProject, store.WatchRequest, id) {
		t.Fatal("still followed")
	}
	// An object of another repository, and an unknown kind, are not followed.
	hidden := rqMake(t, e.St, rqSpec{Title: "Verborgen", Project: shellHiddenProject})
	postForm(t, e, e.Member, "/ui/watch/object", url.Values{"project": {shellHiddenProject}, "kind": {"request"}, "id": {itoa(hidden.Request.ID)}, "on": {"1"}})
	postForm(t, e, e.Member, "/ui/watch/object", url.Values{"project": {shellProject}, "kind": {"request"}, "id": {itoa(hidden.Request.ID)}, "on": {"1"}})
	postForm(t, e, e.Member, "/ui/watch/object", url.Values{"project": {shellProject}, "kind": {"idea"}, "id": {itoa(id)}, "on": {"1"}})
	for _, k := range []string{store.WatchRequest, "idea"} {
		if e.St.ObjectWatched("person:2", shellHiddenProject, k, hidden.Request.ID) || e.St.ObjectWatched("person:2", shellProject, k, id) && k == "idea" {
			t.Fatalf("followed %s of somewhere else", k)
		}
	}
}

// A followed package delivers the entries that name it, also when the person only participates.
func TestAFollowedPackageDeliversTheEntriesThatNameIt(t *testing.T) {
	e := ovEnv(t)
	chronEntry(t, e.St, "dev", store.ChronicleEntry, "Karte mit Paket", "PKG-41")
	if err := e.St.SetObjectWatch("person:2", shellProject, store.WatchPackage, 41, true); err != nil {
		t.Fatal(err)
	}
	_, inbox := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	mustContain(t, "inbox", inbox, "Karte mit Paket")
}

// REQ-836: every way out of the chronicle shows only the references the viewer may read: the list of the
// store (which page, API, feed, MCP, CLI and inbox use), the page and the feed. A reference to something that is
// not there, or not readable, is left out; one that is readable stays.
func TestOnlyReadableReferencesLeaveTheChronicle(t *testing.T) {
	e, _ := pullsEnv(t)
	hiddenPull := int64(99) // a pull request of the other repository
	if _, err := e.St.InsertChronicle(store.ChronicleEntryRow{Project: shellProject, Branch: "main", Kind: store.ChronicleEntry, Headline: "Mit Verweisen",
		Refs: []string{"PR#13", "PR#999", "PKG-9999", "FEAT-9999", "PR#" + itoa(hiddenPull)}}); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"person:1", "person:2", "person:3"} {
		pa := e.St.Access(store.Principal{ID: who, Label: who, TokenKind: store.WebSessionKind})
		list, err := pa.ChronicleList(shellProject, store.ChronicleFilter{})
		if err != nil || len(list) != 1 {
			t.Fatalf("%s: %v %v", who, list, err)
		}
		if got := strings.Join(list[0].Refs, ","); got != "PR#13" {
			t.Errorf("%s reads the references %q", who, got)
		}
		one, err := pa.ChronicleEntry(list[0].ID)
		if err != nil || strings.Join(one.Refs, ",") != "PR#13" {
			t.Errorf("%s reads one entry with %v %v", who, one.Refs, err)
		}
	}
	if err := e.St.SetRepoWatch("person:2", shellProject, store.RepoWatch{Level: store.WatchBranches, Branches: []string{"main"}}); err != nil {
		t.Fatal(err)
	}
	pa := e.St.Access(store.Principal{ID: "person:2", Label: "anna", TokenKind: store.WebSessionKind})
	if cards, err := pa.ChronicleInbox(14, 10); err != nil || len(cards) != 1 || strings.Join(cards[0].Refs, ",") != "PR#13" {
		t.Errorf("inbox: %+v %v", cards, err)
	}
	_, feed := fetchPage(t, e.Member, e.Base+chronBase()+".atom?branch=main")
	if !strings.Contains(feed, "PR#13") || strings.Contains(feed, "9999") || strings.Contains(feed, "PR#999") {
		t.Errorf("feed:\n%s", feed)
	}
	_, page := fetchPage(t, e.Member, e.Base+chronBase()+"?branch=main")
	if strings.Contains(page, "9999") || strings.Contains(page, "PKG-") {
		t.Errorf("page shows an unreadable reference")
	}
}

// The history of an entry is for owners: a member reads the entry, not the earlier texts, and the store refuses them.
func TestTheHistoryOfAnEntryIsForOwners(t *testing.T) {
	e := ovEnv(t)
	id := chronEntry(t, e.St, "main", store.ChronicleEntry, "Erster Wortlaut")
	if err := e.St.EditChronicle(id, "alice", "Zweiter Wortlaut", "Text.", nil); err != nil {
		t.Fatal(err)
	}
	_, owner := fetchPage(t, e.Owner, e.Base+chronBase()+"?branch=main")
	mustContain(t, "owner", owner, "History", "Erster Wortlaut", "Zweiter Wortlaut")
	for name, c := range map[string]*http.Client{"member": e.Member, "lead": e.Lead, "guest": e.Guest} {
		_, page := fetchPage(t, c, e.Base+chronBase()+"?branch=main")
		mustContain(t, name, page, "Zweiter Wortlaut")
		mustNotContain(t, name, page, "Erster Wortlaut", "History", "Version 1")
	}
	if _, err := e.St.Access(store.Principal{ID: "person:2", Label: "anna", TokenKind: store.WebSessionKind}).ChronicleVersions(id); err == nil {
		t.Error("a member read the versions")
	}
	if vs, err := e.St.Access(store.Principal{ID: "person:1", Label: "alice", TokenKind: store.WebSessionKind}).ChronicleVersions(id); err != nil || len(vs) != 2 {
		t.Errorf("the owner reads %v %v", vs, err)
	}
}

// A card of a subscription is quiet: the bell and the count of "waiting" do not count it, and its "Open" is no
// main button; the switches say in a few words what they deliver.
func TestSubscriptionCardsAreQuietAndTheSwitchesSayWhatTheyDeliver(t *testing.T) {
	e := ovEnv(t)
	chronEntry(t, e.St, "main", store.ChronicleEntry, "Stille Karte")
	if err := e.St.SetRepoWatch("person:2", shellProject, store.RepoWatch{Level: store.WatchBranches, Branches: []string{"main"}}); err != nil {
		t.Fatal(err)
	}
	_, inbox := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	mustContain(t, "inbox", inbox, "Stille Karte", "Subscription")
	mustNotContain(t, "inbox", inbox, `class="top-count"`, `pri" href="/ui/x/shell/chronicle`)
	if strings.Contains(inbox, `<span class="counter">1</span>`) && strings.Contains(inbox, `id="waiting-h">Waiting for you</h2><span class="counter">1`) {
		t.Error("the card counts as waiting")
	}
	d := rqMake(t, e.St, rqSpec{Title: "Etwas"}) // the switch of an issue says what it delivers
	_, page := fetchPage(t, e.Member, e.Base+"/ui/x/shell")
	mustContain(t, "band", page, `title="Participating: entries about the issues, packages and pull requests you follow"`)
	_, issue := fetchPage(t, e.Member, e.Base+"/ui/x/shell/issues/"+itoa(d.Request.ID))
	mustContain(t, "issue", issue, `title="Entries about the packages that hold this issue"`)
}
