package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func chronicleStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, n := range []string{"robin", "gus"} {
		if _, err := st.AddPerson(n); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

const chronProject = "github.com/x/y"

func addChron(t *testing.T, st *Store, branch, kind, headline string, refs ...string) int64 {
	t.Helper()
	id, err := st.InsertChronicle(ChronicleEntryRow{Project: chronProject, Branch: branch, Kind: kind, Headline: headline, Body: "Ein Satz.", Refs: refs})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// AC-836.2: a headline of at most 90 characters, at most four sentences, at most three open
// points; a reference has the form FEAT-n, PKG-n or PR#n.
func TestAChronicleTextKeepsItsLimits(t *testing.T) {
	long := strings.Repeat("ä", ChronicleHeadlineMax+1)
	for _, c := range []struct {
		name, head, body string
		open             []string
		bad              bool
	}{
		{"fits", strings.Repeat("ä", ChronicleHeadlineMax), "Eins. Zwei. Drei. Vier.", []string{"a", "b", "c"}, false},
		{"headline too long", long, "x", nil, true},
		{"no headline", "  ", "x", nil, true},
		{"two lines", "a\nb", "x", nil, true},
		{"five sentences", "h", "Eins. Zwei. Drei! Vier? Fünf.", nil, true},
		{"four open", "h", "x", []string{"a", "b", "c", "d"}, true},
		{"empty open point", "h", "x", []string{" "}, true},
		{"escape in headline", "h\x1b[2J", "x", nil, true},
		{"bidi override in body", "h", "gut \u202Eevil", nil, true},
		{"zero width in open point", "h", "x", []string{"a\u200Bb"}, true},
		{"line break in body is fine", "h", "Eins.\nZwei.", nil, false},
		{"version number is no stop", "h", "Version 1.2 kommt. Dann 2.0 danach", nil, false},
	} {
		err := CheckChronicleText(c.head, c.body, c.open)
		if (err != nil) != c.bad || (err != nil && !errors.Is(err, ErrChronicle)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if n := ChronicleSentences("Eins. Zwei! Drei"); n != 3 {
		t.Errorf("sentences = %d", n)
	}
	for ref, ok := range map[string]bool{"FEAT-5": true, "PKG-12": true, "PR#7": true, "REQ-1": false, "FEAT-": false, "PR#x": false, "feat-1": false} {
		if ChronicleRefOK(ref) != ok {
			t.Errorf("ref %q", ref)
		}
	}
}

// AC-836.4: an edit is a new version, the first text stays, an owner's edit clears the mark
// "automatic, unchecked", and an entry of a run is written once.
func TestEditingAnEntryKeepsEveryVersion(t *testing.T) {
	st := chronicleStore(t)
	id, err := st.InsertChronicle(ChronicleEntryRow{Project: chronProject, Branch: "main", Kind: ChronicleEntry, Headline: "Erste Fassung", Body: "Text.", RunID: 7, Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := st.InsertChronicle(ChronicleEntryRow{Project: chronProject, Branch: "main", Kind: ChronicleEntry, Headline: "Doppelt", RunID: 7}); again != id {
		t.Fatalf("a run wrote a second entry: %d != %d", again, id)
	}
	if err := st.EditChronicle(id, "robin", "Zweite Fassung", "Neuer Text.", []string{"noch offen"}); err != nil {
		t.Fatal(err)
	}
	if err := st.EditChronicle(id, "gus", "Zweite Fassung", "Neuer Text.", []string{"noch offen"}); err != nil {
		t.Fatal(err)
	}
	e, _ := st.ChronicleByID(id)
	if e.Headline != "Zweite Fassung" || e.Revision != 2 || e.EditedBy != "robin" || e.Auto || len(e.OpenAfter) != 1 {
		t.Fatalf("entry: %+v", e)
	}
	vs, _ := st.ChronicleVersions(id)
	if len(vs) != 2 || vs[1].Headline != "Erste Fassung" || vs[0].By != "robin" || vs[1].By != "" {
		t.Fatalf("versions: %+v", vs)
	}
	if err := st.EditChronicle(id, "robin", strings.Repeat("x", 91), "", nil); !errors.Is(err, ErrChronicle) {
		t.Fatalf("an edit past the limits: %v", err)
	}
	if err := st.EditChronicle(999, "robin", "h", "", nil); !errors.Is(err, ErrChronicleNotFound) {
		t.Fatalf("unknown entry: %v", err)
	}
}

// AC-836.1: the default is "participating"; a level and its branches are stored per person;
// "branches" needs a branch.
func TestWatchLevelsArePerPersonAndDefaultToParticipating(t *testing.T) {
	st := chronicleStore(t)
	if w, _ := st.RepoWatchOf("person:1", chronProject); w.Level != WatchParticipating || len(w.Branches) != 0 {
		t.Fatalf("default: %+v", w)
	}
	if err := st.SetRepoWatch("person:1", chronProject, RepoWatch{Level: WatchBranches}); !errors.Is(err, ErrWatch) {
		t.Fatalf("branches without a branch: %v", err)
	}
	if err := st.SetRepoWatch("person:1", chronProject, RepoWatch{Level: "everything"}); !errors.Is(err, ErrWatch) {
		t.Fatalf("an unknown level: %v", err)
	}
	if err := st.SetRepoWatch("person:1", chronProject, RepoWatch{Level: WatchBranches, Branches: []string{"main", " main ", ""}}); err != nil {
		t.Fatal(err)
	}
	if w, _ := st.RepoWatchOf("person:1", chronProject); w.Level != WatchBranches || len(w.Branches) != 1 || w.Branches[0] != "main" {
		t.Fatalf("stored: %+v", w)
	}
	if w, _ := st.RepoWatchOf("person:2", chronProject); w.Level != WatchParticipating {
		t.Fatalf("another person's choice moved: %+v", w)
	}
	if err := st.SetRepoWatch("person:1", chronProject, RepoWatch{Level: WatchParticipating}); err != nil {
		t.Fatal(err)
	}
	if w, _ := st.RepoWatchOf("person:1", chronProject); w.Level != WatchParticipating {
		t.Fatalf("back to the default: %+v", w)
	}
}

func headlines(list []ChronicleEntryRow) string {
	var h []string
	for _, e := range list {
		h = append(h, e.Headline)
	}
	return strings.Join(h, "|")
}

// AC-836.1: an entry reaches the inbox of a person only by what they follow: the chosen
// branches only, the chapters for "releases", nothing for "off", and a followed package or
// pull request by the references an entry names; a card that is read does not come back.
func TestAnEntryIsDeliveredOnlyForWhatAPersonFollows(t *testing.T) {
	st := chronicleStore(t)
	addChron(t, st, "main", ChronicleEntry, "auf main", "PR#1")
	addChron(t, st, "dev", ChronicleEntry, "auf dev", "PR#2", "PKG-4")
	addChron(t, st, "dev", ChronicleChapter, "Kapitel dev")
	deliver := func(who string) string {
		t.Helper()
		l, err := st.ChronicleDeliveries(who, 14, 50)
		if err != nil {
			t.Fatal(err)
		}
		return headlines(l)
	}
	// Participating: nothing without an object one follows.
	if got := deliver("person:1"); got != "" {
		t.Fatalf("participating delivers %q", got)
	}
	// Only main.
	if err := st.SetRepoWatch("person:1", chronProject, RepoWatch{Level: WatchBranches, Branches: []string{"main"}}); err != nil {
		t.Fatal(err)
	}
	if got := deliver("person:1"); got != "auf main" {
		t.Fatalf("branch main delivers %q", got)
	}
	// Only dev: the entry and the chapter, newest first.
	if err := st.SetRepoWatch("person:1", chronProject, RepoWatch{Level: WatchBranches, Branches: []string{"dev"}}); err != nil {
		t.Fatal(err)
	}
	if got := deliver("person:1"); got != "Kapitel dev|auf dev" {
		t.Fatalf("branch dev delivers %q", got)
	}
	// Releases: the chapters of any branch.
	if err := st.SetRepoWatch("person:1", chronProject, RepoWatch{Level: WatchReleases}); err != nil {
		t.Fatal(err)
	}
	if got := deliver("person:1"); got != "Kapitel dev" {
		t.Fatalf("releases deliver %q", got)
	}
	// A package one follows delivers the entries that name it, also on participating.
	if err := st.SetRepoWatch("person:1", chronProject, RepoWatch{Level: WatchParticipating}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetObjectWatch("person:1", chronProject, WatchPackage, 4, true); err != nil {
		t.Fatal(err)
	}
	if got := deliver("person:1"); got != "auf dev" {
		t.Fatalf("a followed package delivers %q", got)
	}
	// Off: nothing, also not from the package.
	if err := st.SetRepoWatch("person:1", chronProject, RepoWatch{Level: WatchOff}); err != nil {
		t.Fatal(err)
	}
	if got := deliver("person:1"); got != "" {
		t.Fatalf("off delivers %q", got)
	}
	// Somebody else follows nothing.
	if got := deliver("person:2"); got != "" {
		t.Fatalf("another person got %q", got)
	}
	// Read cards stay away.
	if err := st.SetRepoWatch("person:1", chronProject, RepoWatch{Level: WatchBranches, Branches: []string{"main", "dev"}}); err != nil {
		t.Fatal(err)
	}
	all, _ := st.ChronicleDeliveries("person:1", 14, 50)
	if len(all) != 3 {
		t.Fatalf("all: %d", len(all))
	}
	if err := st.MarkChronicleSeen("person:1", all[0].ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := st.ChronicleDeliveries("person:1", 14, 50); len(left) != 2 {
		t.Fatalf("after reading one: %d", len(left))
	}
	if err := st.SetObjectWatch("person:1", chronProject, "branch", 1, true); !errors.Is(err, ErrWatch) {
		t.Fatalf("an unknown kind: %v", err)
	}
}

// AC-836.3: the entries after the last chapter are what the next chapter sums up.
func TestChapterSumsUpTheEntriesAfterTheLastChapter(t *testing.T) {
	st := chronicleStore(t)
	addChron(t, st, "main", ChronicleEntry, "eins")
	addChron(t, st, "dev", ChronicleEntry, "dev eins")
	addChron(t, st, "main", ChronicleEntry, "zwei")
	addChron(t, st, "main", ChronicleChapter, "Kapitel")
	addChron(t, st, "main", ChronicleEntry, "drei")
	list, err := st.ChronicleSinceChapter(chronProject, "main", 50)
	if err != nil || headlines(list) != "drei" {
		t.Fatalf("since the chapter: %q %v", headlines(list), err)
	}
	if list, _ = st.ChronicleSinceChapter(chronProject, "dev", 50); headlines(list) != "dev eins" {
		t.Fatalf("a branch without a chapter: %q", headlines(list))
	}
	timeline, _ := st.ChronicleList(chronProject, ChronicleFilter{Branch: "main"})
	if headlines(timeline) != "drei|Kapitel|zwei|eins" {
		t.Fatalf("timeline: %q", headlines(timeline))
	}
}

// A chapter sums up only entries a person accepted: one that an older version applied by itself and nobody
// confirmed is not among them.
func TestAChapterLeavesOutUncheckedEntries(t *testing.T) {
	st := chronicleStore(t)
	addChron(t, st, "main", ChronicleEntry, "angenommen")
	if _, err := st.InsertChronicle(ChronicleEntryRow{Project: chronProject, Branch: "main", Kind: ChronicleEntry, Headline: "ungeprüft", Auto: true}); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ChronicleSinceChapter(chronProject, "main", 50)
	if headlines(list) != "angenommen" {
		t.Fatalf("recent: %q", headlines(list))
	}
}

// The deliveries are filtered first and limited after: a busy repository nobody follows, and many entries of
// branches one does not follow, cannot push out the one entry that is for the person.
func TestDeliveriesAreFilteredBeforeTheyAreLimited(t *testing.T) {
	st := chronicleStore(t)
	if _, err := st.InsertChronicle(ChronicleEntryRow{Project: "github.com/x/quiet", Branch: "main", Kind: ChronicleEntry, Headline: "der eine"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 250; i++ {
		if _, err := st.InsertChronicle(ChronicleEntryRow{Project: "github.com/x/quiet", Branch: "dev", Kind: ChronicleEntry, Headline: "dev"}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 700; i++ {
		if _, err := st.InsertChronicle(ChronicleEntryRow{Project: "github.com/x/busy", Branch: "main", Kind: ChronicleEntry, Headline: "busy"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetRepoWatch("person:1", "github.com/x/quiet", RepoWatch{Level: WatchBranches, Branches: []string{"main"}}); err != nil {
		t.Fatal(err)
	}
	list, err := st.ChronicleDeliveries("person:1", 14, 10)
	if err != nil || headlines(list) != "der eine" {
		t.Fatalf("deliveries: %q %v", headlines(list), err)
	}
	// Gegenprobe: following the busy repository too delivers up to the limit.
	if err := st.SetRepoWatch("person:1", "github.com/x/busy", RepoWatch{Level: WatchBranches, Branches: []string{"main"}}); err != nil {
		t.Fatal(err)
	}
	if list, _ = st.ChronicleDeliveries("person:1", 14, 10); len(list) != 10 {
		t.Fatalf("limit: %d", len(list))
	}
}
