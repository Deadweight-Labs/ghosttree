package server

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-836 (AC-836.5, AC-836.6): the chronicle over the API and as an Atom feed, for the readers of the
// repository, on the branches they see.
func TestTheChronicleAPIAndFeedFollowTheRightsOfTheViewer(t *testing.T) {
	f := accessAPI(t, true)
	add := func(project, branch, kind, headline string) {
		t.Helper()
		if _, err := f.st.InsertChronicle(store.ChronicleEntryRow{Project: project, Branch: branch, Kind: kind, Headline: headline, Body: "Text.", Refs: []string{"PR#1"}}); err != nil {
			t.Fatal(err)
		}
	}
	add(accProject, "main", store.ChronicleEntry, "Auf main")
	add(accProject, "main", store.ChronicleChapter, "Kapitel auf main")
	add(accProject, "feat/geheim", store.ChronicleEntry, "GEHEIM-AUF-BRANCH")
	add(accOther, "main", store.ChronicleEntry, "SECRET-OTHER-PROJECT")
	path := "/api/projects/" + url.PathEscape(accProject) + "/chronicle"
	var out struct {
		Project string                    `json:"project"`
		Entries []store.ChronicleEntryRow `json:"entries"`
	}
	read := func(who, q string) (string, int) {
		t.Helper()
		code, body := f.call(t, who, "GET", path+q, nil)
		if code == 200 {
			if err := json.Unmarshal([]byte(body), &out); err != nil {
				t.Fatalf("%s: %v %s", who, err, body)
			}
		}
		return body, code
	}
	for _, who := range []string{"robin", "lena", "mia", "rex"} {
		body, code := read(who, "")
		if code != 200 || len(out.Entries) != 3 || !strings.Contains(body, "GEHEIM-AUF-BRANCH") {
			t.Errorf("%s: %d %s", who, code, body)
		}
	}
	// The references of the entries (PR#1 is no pull request of this repository) are not readable: none leaves.
	read("robin", "")
	for _, e := range out.Entries {
		if len(e.Refs) != 0 {
			t.Errorf("entry %d shows the references %v", e.ID, e.Refs)
		}
	}
	// Newest first, narrowed by branch and kind.
	read("robin", "?branch=main")
	if len(out.Entries) != 2 || out.Entries[0].Headline != "Kapitel auf main" {
		t.Errorf("main: %+v", out.Entries)
	}
	read("robin", "?branch=main&kind=chapter")
	if len(out.Entries) != 1 || out.Entries[0].Kind != store.ChronicleChapter {
		t.Errorf("chapters: %+v", out.Entries)
	}
	read("robin", "?since=1d&limit=1")
	if len(out.Entries) != 1 {
		t.Errorf("limit: %+v", out.Entries)
	}
	read("robin", "?since=2999-01-01")
	if len(out.Entries) != 0 {
		t.Errorf("since: %+v", out.Entries)
	}
	// A guest reads the default branch only.
	body, code := read("gus", "")
	if code != 200 || strings.Contains(body, "GEHEIM-AUF-BRANCH") || len(out.Entries) != 2 {
		t.Errorf("guest: %d %s", code, body)
	}
	if body, code = read("gus", "?branch=feat/geheim"); code != 200 || strings.Contains(body, "GEHEIM-AUF-BRANCH") {
		t.Errorf("guest asks for the branch: %d %s", code, body)
	}
	// Somebody with no role in the project gets nothing, and the other project's entries never mix in.
	for _, who := range []string{"nora"} {
		if body, code = read(who, ""); code != 404 || strings.Contains(body, "Auf main") {
			t.Errorf("%s: %d %s", who, code, body)
		}
	}
	for _, who := range []string{"robin", "mia"} {
		if body, _ := read(who, ""); strings.Contains(body, "SECRET-OTHER-PROJECT") {
			t.Errorf("%s reads another project's chronicle", who)
		}
	}
	for _, bad := range []string{"?since=gestern", "?limit=0", "?limit=999", "?kind=news"} {
		if _, code = read("robin", bad); code != 400 {
			t.Errorf("%s = %d", bad, code)
		}
	}
	if code, _ = f.call(t, "", "GET", path, nil); code != 401 {
		t.Errorf("without a token = %d", code)
	}
	// The feed: Atom for the readers, nothing for others; every text is text.
	add(accProject, "main", store.ChronicleEntry, "<b>fett</b> & so")
	feedPath := path + ".atom?branch=main"
	feed := f.expect(t, "mia", 200, "GET", feedPath, nil)
	for _, want := range []string{`<feed xmlns="http://www.w3.org/2005/Atom">`, "Kapitel auf main", "&lt;b&gt;fett&lt;/b&gt; &amp; so", `rel="self"`, `/chronicle?branch=main#e`} {
		if !strings.Contains(feed, want) {
			t.Errorf("feed lacks %q:\n%s", want, feed)
		}
	}
	if strings.Contains(feed, "PR#1") {
		t.Errorf("the feed names a reference that is not readable:\n%s", feed)
	}
	if strings.Contains(feed, "<b>") || strings.Contains(feed, "GEHEIM-AUF-BRANCH") {
		t.Errorf("feed leaks or carries markup:\n%s", feed)
	}
	f.expect(t, "nora", 404, "GET", feedPath, nil)
	if guestFeed := f.expect(t, "gus", 200, "GET", path+".atom", nil); strings.Contains(guestFeed, "GEHEIM-AUF-BRANCH") {
		t.Errorf("guest feed:\n%s", guestFeed)
	}
	f.expect(t, "", 401, "GET", feedPath, nil)
}
