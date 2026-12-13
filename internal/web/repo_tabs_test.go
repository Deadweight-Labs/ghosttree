package web

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// REQ-841: at most seven tabs in a fixed order, the other pages of a repository stand in the sidebar of the tab
// they belong to, only open things carry a number, and every old address still answers.

var sideEntryRe = regexp.MustCompile(`data-side="([a-z]+)"`)

func sideKeys(page string) []string {
	var out []string
	for _, m := range sideEntryRe.FindAllStringSubmatch(page, -1) {
		out = append(out, m[1])
	}
	return out
}

func tabKeys(t *testing.T, page string) []string {
	t.Helper()
	var out []string
	for _, tab := range bandOf(t, page) {
		key, _, _ := strings.Cut(tab, ":")
		out = append(out, key)
	}
	return out
}

func TestRepoBandHasAtMostSevenTabsInOneOrderAndNoMore(t *testing.T) {
	e := ovEnv(t)
	for name, c := range map[string]*http.Client{"lead": e.Lead, "owner": e.Owner, "member": e.Member, "guest": e.Guest} {
		_, code := fetchPage(t, c, e.Base+"/ui/x/shell")
		got := tabKeys(t, code)
		if len(got) > 7 || len(got) < 4 {
			t.Errorf("%s: %d tabs: %v", name, len(got), got)
		}
		order := []string{"code", "issues", "pulls", "knowledge", "workflows", "insights", "settings"}
		last := -1
		for _, k := range got {
			i := slices.Index(order, k)
			if i <= last {
				t.Errorf("%s: tab %s is out of order or unknown: %v", name, k, got)
			}
			last = i
		}
		for _, gone := range []string{"commits", "sessions", "rooms", "features", "tasks", "packages", "runbooks", "docs"} {
			if slices.Contains(got, gone) {
				t.Errorf("%s: %s is a tab, it belongs in a sidebar", name, gone)
			}
		}
		for _, mark := range []string{`class="tsep"`, "tmore", `aux"`, "data-more-menu"} {
			if strings.Contains(code, mark) && mark != "data-more-menu" {
				t.Errorf("%s: the band still has a second group (%s)", name, mark)
			}
		}
		// The band is the same on every page of the repository; the open tab is only marked.
		for _, p := range []string{"/issues", "/pulls", "/knowledge", "/sessions", "/commits", "/insights"} {
			if status, page := fetchPage(t, c, e.Base+"/ui/x/shell"+p); status == http.StatusOK && !slices.Equal(tabKeys(t, page), got) {
				t.Errorf("%s %s: the band reads %v, want %v", name, p, tabKeys(t, page), got)
			}
		}
	}
}

func TestRepoSidebarsHoldTheOtherAreas(t *testing.T) {
	e := ovEnv(t)
	for path, want := range map[string][]string{
		"/issues?q=is%3Aidea+is%3Aopen": {"issues", "ideas", "pains", "packages", "tasks"},
		"/packages":                     {"issues", "ideas", "pains", "packages", "tasks"},
		"/tasks":                        {"issues", "ideas", "pains", "packages", "tasks"},
		"/commits":                      {"code", "commits", "branches"},
		"/branches":                     {"code", "commits", "branches"},
		"/sessions":                     {"knowledge", "review", "context", "features", "runbooks", "sessions", "rooms"},
		"/features":                     {"knowledge", "review", "context", "features", "runbooks", "sessions", "rooms"},
		"/review":                       {"knowledge", "review", "context", "features", "runbooks", "sessions", "rooms"},
		"/knowledge":                    {"knowledge", "review", "context", "features", "runbooks", "sessions", "rooms"},
	} {
		status, page := fetchPage(t, e.Lead, e.Base+"/ui/x/shell"+path)
		if status != http.StatusOK {
			t.Errorf("%s: %d", path, status)
			continue
		}
		if got := sideKeys(page); !slices.Equal(got, want) {
			t.Errorf("%s: sidebar %v, want %v", path, got, want)
		}
	}
	// A tab with one page has no sidebar.
	for _, path := range []string{"/pulls", "/insights", "/settings", "/workflows"} {
		if status, page := fetchPage(t, e.Lead, e.Base+"/ui/x/shell"+path); status == http.StatusOK && len(sideKeys(page)) > 0 {
			t.Errorf("%s: a sidebar %v", path, sideKeys(page))
		}
	}
	// The sidebar marks the open page and the tab above it stays the one of the area.
	_, page := fetchPage(t, e.Lead, e.Base+"/ui/x/shell/sessions")
	if !strings.Contains(page, `data-side="sessions" href="/ui/x/shell/sessions" aria-current="page"`) || !strings.Contains(page, `<li data-tab="knowledge" class="sel">`) {
		t.Error("the open page is not marked in the sidebar, or its tab is not open")
	}
	_, page = fetchPage(t, e.Lead, e.Base+"/ui/x/shell/issues?q=is%3Apain+is%3Aopen")
	if !strings.Contains(page, `data-side="pains" href="`) || !strings.Contains(page[strings.Index(page, `data-side="pains"`):][:200], `aria-current="page"`) {
		t.Error("the pain segment is not the open entry")
	}
}

func TestOldRepoAddressesStillAnswer(t *testing.T) {
	e := ovEnv(t)
	for _, p := range []string{"", "/issues", "/ideas", "/pains", "/pulls", "/knowledge", "/review", "/context", "/docs", "/features", "/runbooks", "/ablaeufe",
		"/sessions", "/commits", "/branches", "/tasks", "/packages", "/insights", "/settings", "/workflows", "/rooms"} {
		c := &http.Client{Transport: e.Lead.Transport, Jar: e.Lead.Jar}
		resp, err := c.Get(e.Base + "/ui/x/shell" + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode >= 400 {
			t.Errorf("%s answers %d", p, resp.StatusCode)
		}
	}
}

func TestTabCountsAreOpenThingsInFullAndThereIsNoNinetyNinePlus(t *testing.T) {
	e := ovEnv(t)
	for i := 0; i < 120; i++ {
		rqMake(t, e.St, rqSpec{Title: "Open " + itoa(int64(i))})
	}
	_, page := fetchPage(t, e.Lead, e.Base+"/ui/x/shell")
	if !strings.Contains(page, `<span>Issues</span><span class="counter">120</span>`) {
		t.Errorf("the issues tab lacks the full number of open issues: %v", regexp.MustCompile(`Issues</span><span class="counter">[^<]*`).FindString(page))
	}
	for _, path := range []string{"", "/issues", "/pulls", "/knowledge", "/sessions", "/commits", "/tasks", "/packages", "/features", "/issues?q=is%3Aidea+is%3Aopen", "/docs"} {
		_, page := fetchPage(t, e.Lead, e.Base+"/ui/x/shell"+path)
		if strings.Contains(page, "99+") {
			t.Errorf("%s shows 99+", path)
		}
		// Only issues and pull requests carry a number in the row of tabs.
		band := page[strings.Index(page, `class="utabs"`):]
		band = band[:strings.Index(band, "</ul>")]
		for _, m := range regexp.MustCompile(`<li data-tab="([a-z]+)"[^>]*>(?s:.*?)</li>`).FindAllStringSubmatch(band, -1) {
			if has := strings.Contains(m[0], `class="counter"`); has && m[1] != "issues" && m[1] != "pulls" {
				t.Errorf("%s: the %s tab carries a number", path, m[1])
			}
		}
	}
	// What is not open stays out of the sidebar: no total of knowledge, sessions, commits or documents.
	_, page = fetchPage(t, e.Lead, e.Base+"/ui/x/shell/knowledge")
	side := page[strings.Index(page, `class="rside-nav"`):]
	side = side[:strings.Index(side, "</aside>")]
	for _, k := range []string{"knowledge", "docs", "features", "runbooks", "sessions"} {
		if m := regexp.MustCompile(`(?s)data-side="` + k + `".*?</a>`).FindString(side); strings.Contains(m, `class="counter"`) {
			t.Errorf("the %s entry carries a number: %s", k, m)
		}
	}
}

func TestPaletteOffersTheSamePagesAsTheTabsAndSidebars(t *testing.T) {
	known := map[string]bool{}
	for _, ar := range repoAreas {
		known[ar.Tab] = true
		for _, p := range ar.Pages {
			known[p] = true
		}
	}
	for _, k := range []string{"pulls", "workflows", "insights", "settings"} {
		known[k] = true
	}
	offered := map[string]bool{}
	for _, p := range paletteRepoPages {
		offered[p.key] = true
		if !known[p.key] {
			t.Errorf("the palette offers %s, which is neither a tab nor a page of one", p.key)
		}
	}
	for k := range known {
		if !offered[k] {
			t.Errorf("the palette does not know %s", k)
		}
	}
}
