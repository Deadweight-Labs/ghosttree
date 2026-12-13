package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/pain"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// A number that is shown is the real one: a count made from a scan that came back full is left out, and no tab,
// sidebar entry or list head ends in "+".
func TestNoCountEndsInAPlusAndACutCountIsLeftOut(t *testing.T) {
	if scanCount(scanTasks, scanTasks) != "" || scanCount(scanTasks-1, scanTasks) != "499" || scanCount(0, scanTasks) != "" {
		t.Error("scanCount: a full scan has a number, or an exact one has not")
	}
	if headCount(scanPains, scanPains) != "" || headCount(0, scanPains) != "0" || headCount(7, scanPains) != "7" {
		t.Error("headCount: a full scan has a number, or an exact one has not")
	}
	if stateCount(50, true) != "" || stateCount(50, false) != "50" || countText(1234) != "1234" {
		t.Error("stateCount or countText")
	}
	e := ovEnv(t)
	pa := tpOwner(e)
	for i := 0; i < scanPains; i++ {
		if _, err := pa.CreatePain(store.CreatePainInput{Project: shellProject, Title: "Pain " + itoa(int64(i)), Body: "b", Actor: pain.Actor{AccountID: 1, Person: "alice"}}); err != nil {
			t.Fatal(err)
		}
	}
	plus := regexp.MustCompile(`>\s*\d[\d.,]*\+\s*<`)
	paths := []string{"", "/issues", "/issues?q=is%3Apain+is%3Aopen", "/issues?q=is%3Aidea+is%3Aopen", "/pulls", "/knowledge", "/review", "/context", "/sessions",
		"/features", "/commits", "/branches", "/tasks", "/packages", "/docs", "/runbooks", "/insights"}
	for _, p := range paths {
		status, page := fetchPage(t, e.Lead, e.Base+"/ui/x/shell"+p)
		if status != http.StatusOK {
			t.Errorf("%s answers %d", p, status)
			continue
		}
		if m := plus.FindString(page); m != "" {
			t.Errorf("%s shows %q", p, m)
		}
	}
	_, page := fetchPage(t, e.Lead, e.Base+"/ui/x/shell/issues")
	if m := regexp.MustCompile(`(?s)data-side="pains".*?</a>`).FindString(page); strings.Contains(m, `class="counter"`) {
		t.Errorf("the pains entry shows a number although its scan was full: %s", m)
	}
	_, page = fetchPage(t, e.Lead, e.Base+"/ui/x/shell/issues?q=is%3Apain+is%3Aopen")
	if m := regexp.MustCompile(`<span class="n">[^<]*</span> Open`).FindString(page); m != "" {
		t.Errorf("the Open tab of the pain list shows a number although its scan was full: %s", m)
	}
}

// The sidebar and its dots follow the rights of the viewer: a guest has no rooms, no review and no agent context,
// nobody is told about an object of a project they have no role in, and a document is offered only to a viewer who may
// read one.
func TestSidebarsAndDotsFollowTheRightsOfTheViewer(t *testing.T) {
	e := newDocsEnv(t)
	fillHidden(t, e.St)
	secret := []string{"SECRET", "band-wait", `class="waits`}
	_, guest := fetchPage(t, e.Guest, e.Base+"/ui/x/shell/knowledge")
	for _, gone := range []string{"rooms", "review", "context"} {
		if strings.Contains(guest, `data-side="`+gone+`"`) {
			t.Errorf("a guest has the %s entry", gone)
		}
	}
	if !strings.Contains(guest, `data-side="docs"`) || !strings.Contains(guest, `data-side="sessions"`) {
		t.Errorf("a guest lacks the entries it may read: %v", sideKeys(guest))
	}
	for _, s := range secret {
		if strings.Contains(guest, s) {
			t.Errorf("a guest page contains %q", s)
		}
	}
	_, member := fetchPage(t, e.Member, e.Base+"/ui/x/shell/knowledge")
	if !strings.Contains(member, `data-side="rooms"`) {
		t.Errorf("a member lacks rooms: %v", sideKeys(member))
	}
	for _, p := range []string{"", "/issues", "/knowledge", "/docs", "/sessions"} {
		_, page := fetchPage(t, e.Member, e.Base+"/ui/x/shell"+p)
		if strings.Contains(page, "SECRET") {
			t.Errorf("a member page %q names an object of another project", p)
		}
	}
	// A project without a role: no page, so no sidebar and no name.
	status, page := fetchPage(t, e.Guest, e.Base+"/ui/x/hidden/knowledge")
	if status != http.StatusNotFound || strings.Contains(page, "data-side=") || strings.Contains(page, "SECRET") {
		t.Errorf("hidden project for a guest: %d, sidebar or name shown", status)
	}
	for _, p := range []string{"/review", "/context"} {
		if status, page := fetchPage(t, e.Guest, e.Base+"/ui/x/shell"+p); status == http.StatusOK && strings.Contains(page, `data-side="`+p[1:]+`"`) {
			t.Errorf("%s: the guest sees it in the sidebar", p)
		}
	}
}

// The old addresses of ideas and pains lead to the issue list and take their own query along.
func TestOldIdeaAndPainAddressesKeepTheirQuery(t *testing.T) {
	e := ovEnv(t)
	c := &http.Client{Transport: e.Lead.Transport, Jar: e.Lead.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, tc := range []struct {
		path      string
		want      []string
		otherOpen bool
	}{
		{"/ideas", []string{"is:idea", "is:open"}, false},
		{"/pains", []string{"is:pain", "is:open"}, false},
		{"/ideas?q=export&label=ux&state=accepted", []string{"is:idea", "export", "label:ux", "is:accepted"}, true},
		{"/pains?q=slow+is%3Aactive", []string{"is:pain", "slow", "is:active"}, true},
	} {
		resp, err := c.Get(e.Base + "/ui/x/shell" + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		loc, _ := url.QueryUnescape(resp.Header.Get("Location"))
		if resp.StatusCode != http.StatusFound || !strings.HasPrefix(loc, "/ui/x/shell/issues?q=") {
			t.Errorf("%s: %d %q", tc.path, resp.StatusCode, loc)
			continue
		}
		flat := strings.ReplaceAll(loc, "+", " ")
		for _, w := range tc.want {
			if !strings.Contains(flat, w) {
				t.Errorf("%s leads to %q, lacks %q", tc.path, loc, w)
			}
		}
		if tc.otherOpen && strings.Contains(flat, "is:open") {
			t.Errorf("%s: an open state was added to %q", tc.path, loc)
		}
	}
}

// The room of a repository keeps the frame: /rooms leads to the room page, and that page shows the tabs and the
// sidebar with Rooms open, so the entry never leaves the repository.
func TestRoomsEntryKeepsTheRepositoryFrame(t *testing.T) {
	e := ovEnv(t)
	resp, err := e.Lead.Get(e.Base + "/ui/x/shell/rooms")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if resp.StatusCode != http.StatusFound || !strings.HasPrefix(loc, "/ui/coord?room=") {
		t.Fatalf("rooms leads to %d %q", resp.StatusCode, loc)
	}
	status, page := fetchPage(t, e.Lead, e.Base+loc)
	if status != http.StatusOK || !strings.Contains(page, `data-side="rooms" href="/ui/x/shell/rooms" aria-current="page"`) || !strings.Contains(page, `<li data-tab="knowledge" class="sel">`) {
		t.Errorf("rooms page: %d, frame or open entry missing (sidebar %v)", status, sideKeys(page))
	}
}
