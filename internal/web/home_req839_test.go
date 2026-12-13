package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/humantask"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-839 "Zuhause": the dashboard as the start page, one page for the person,
// an honest list of agents, an inbox that can be worked off.

var bellNumber = regexp.MustCompile(`class="top-count"[^>]*>(\d+)<`)

// bellOf is the number on the bell of a page, 0 when there is none.
func bellOf(t *testing.T, page string) int {
	t.Helper()
	m := bellNumber.FindStringSubmatch(page)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// chipAll is the number on the chip "All" of the inbox.
func chipAll(t *testing.T, page string) int {
	t.Helper()
	m := regexp.MustCompile(`data-f="alle"[^>]*>[^<]*<span class="counter">(\d+)</span>`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("the inbox has no chip All: %s", pageSlice(page, "ifilter", "</nav>"))
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func TestProfileAndYourRepositoriesLeadToOnePersonPage(t *testing.T) {
	e := ovEnv(t)
	ns, err := e.St.EnsureUserNamespace("person:2")
	if err != nil {
		t.Fatal(err)
	}
	own := "/ui/" + ns.Slug

	// The old address of the profile leads to the person; the settings stay reachable.
	resp, err := noFollow(e.Member).Get(e.Base + "/ui/profile")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != own {
		t.Errorf("/ui/profile -> %d %q, want a redirect to %s", resp.StatusCode, resp.Header.Get("Location"), own)
	}
	if status, page := fetchPage(t, e.Member, e.Base+"/ui/profile?view=settings"); status != http.StatusOK || !strings.Contains(page, `id="sprache"`) {
		t.Errorf("the account settings are not at /ui/profile?view=settings: %d", status)
	}

	// The person page has the tabs Overview, Repositories, Agents.
	status, page := fetchPage(t, e.Member, e.Base+own)
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d", own, status)
	}
	mustContain(t, "person page", page, `href="`+own+`/repositories"`, `href="`+own+`/agents"`, "Overview", "Repositories", "Agents")
	for _, tab := range []string{"/repositories", "/agents"} {
		if status, _ := fetchPage(t, e.Member, e.Base+own+tab); status != http.StatusOK {
			t.Errorf("GET %s%s = %d", own, tab, status)
		}
	}

	// "Profile" and "Your repositories" in the account menu are the two ends of it.
	_, home := fetchPage(t, e.Member, e.Base+"/ui/")
	mustContain(t, "account menu", home, `data-account="profile" href="`+own+`"`, `data-account="repos" href="`+own+`/repositories"`,
		`data-account="settings" href="/ui/profile?view=settings"`)

	// The organization switcher lists organizations, not the person.
	list := regexp.MustCompile(`(?s)class="org-list">(.*?)</div>`).FindStringSubmatch(home)
	if list == nil {
		t.Fatal("the organization switcher is gone")
	}
	if strings.Contains(list[1], `href="`+own+`"`) {
		t.Errorf("the organization switcher lists the person as an organization: %s", list[1])
	}
	if !strings.Contains(list[1], `href="/ui/alpha"`) {
		t.Errorf("the organization switcher lost the real organization: %s", list[1])
	}
}

func TestOneAgentListGivesTheSameNumbersOnEveryPage(t *testing.T) {
	e := machineEnv(t)
	ns, err := e.St.EnsureUserNamespace("person:1")
	if err != nil {
		t.Fatal(err)
	}
	long := time.Now().UTC().Add(-72 * time.Hour).Format(time.RFC3339)
	for i := 0; i < 5; i++ {
		if _, err := e.St.RegisterCoordAgent(store.CoordAgent{ExternalID: "sess-old-" + strconv.Itoa(i), PrincipalID: "person:1", Person: "alice", Provider: "claude",
			DisplayName: "old", Machine: "mainex", RoomKey: store.RoomKeyForProject(shellProject), HookActivity: true, HookEvent: store.HookTurnStart, RegisteredAt: long}); err != nil {
			t.Fatal(err)
		}
	}
	hookRegister(t, e, "sess-live", "mainex", store.HookTurnStart)

	inactive := regexp.MustCompile(`(?s)class="box agroup asec ainact".*?data-list-count>(\d+)<`)
	for _, path := range []string{"/ui/agents", "/ui/" + ns.Slug + "/agents"} {
		_, page := fetchPage(t, e.Owner, e.Base+path)
		if !strings.Contains(page, "1 active") {
			t.Errorf("%s does not say \"1 active\": %s", path, pageSlice(page, "agroups", "ainact"))
		}
		if m := inactive.FindStringSubmatch(page); m == nil || m[1] != "5" {
			t.Errorf("%s: the folded inactive agents are not counted as 5: %v", path, m)
		}
		if !strings.Contains(page, `class="box agroup asec ainact"`) || strings.Contains(page, `class="box agroup asec ainact" data-list-group open`) {
			t.Errorf("%s: the inactive agents are not folded", path)
		}
		// No agent without a fresh sign of life counts as running.
		for i := 0; i < 5; i++ {
			if got := presenceOfCard(t, page, "sess-old-"+strconv.Itoa(i)); got != "off" {
				t.Errorf("%s: sess-old-%d is %q, want off", path, i, got)
			}
		}
		if got := presenceOfCard(t, page, "sess-live"); got != "work" {
			t.Errorf("%s: the live agent is %q, want work", path, got)
		}
	}
	// The overview of the person says the same number and lists only the running one.
	_, over := fetchPage(t, e.Owner, e.Base+"/ui/"+ns.Slug)
	if !strings.Contains(over, "1 active") || strings.Contains(over, "sess-old-0") {
		t.Errorf("the overview of the person: %s", pageSlice(over, "agroups", "</main>"))
	}
}

func TestBellAndInboxCountTheSameAndBulkDoneLowersBoth(t *testing.T) {
	e := ovEnv(t)
	req := rqMake(t, e.St, rqSpec{Title: "Ship it"})
	var mine []humantask.Task
	for _, title := range []string{"one", "two", "three", "four"} {
		mine = append(mine, tpTask(t, e, shellProject, req.Request.ID, humantask.CreateInput{Title: "Card " + title}))
	}
	// A card of somebody else is not in this inbox and cannot be ticked from it.
	theirs := tpTask(t, e, shellProject, req.Request.ID, humantask.CreateInput{Title: "Card of alice", Assignee: "alice"})

	_, inbox := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	if bell, all := bellOf(t, inbox), chipAll(t, inbox); bell != 4 || all != 4 {
		t.Fatalf("bell=%d, chip All=%d, want 4 and 4", bell, all)
	}
	mustContain(t, "inbox", inbox, "Today", `data-grp="today"`, `name="item" value="task:`+strconv.FormatInt(mine[0].ID, 10)+`"`)
	if strings.Contains(inbox, "Card of alice") {
		t.Fatal("the card of another person is in this inbox")
	}

	// "Done" for the ticked cards: two of the four, and one of alice's that is not in this inbox.
	form := url.Values{"op": {"selected"}, "item": {"task:" + strconv.FormatInt(mine[0].ID, 10), "task:" + strconv.FormatInt(mine[1].ID, 10), "task:" + strconv.FormatInt(theirs.ID, 10)}}
	resp := tpPost(t, e, e.Member, "/ui/inbox/bulk", form)
	resp.Body.Close()
	for i, want := range []string{humantask.Done, humantask.Done, humantask.Open, humantask.Open} {
		if got, _ := e.St.TaskByID(mine[i].ID); got.State != want {
			t.Errorf("card %d is %q, want %q", i, got.State, want)
		}
	}
	if got, _ := e.St.TaskByID(theirs.ID); got.State != humantask.Open {
		t.Errorf("a card of somebody else was finished from this inbox: %q", got.State)
	}
	_, inbox = fetchPage(t, e.Member, e.Base+"/ui/inbox?bulk=2")
	if bell, all := bellOf(t, inbox), chipAll(t, inbox); bell != 2 || all != 2 {
		t.Errorf("after ticking two: bell=%d, chip All=%d, want 2 and 2", bell, all)
	}
	mustContain(t, "inbox", inbox, "2 marked as done")

	// Two weeks later what is left is old: folded, and finished in one step.
	defer func(prev func() time.Time) { overviewNow = prev }(overviewNow)
	overviewNow = func() time.Time { return time.Now().Add(20 * 24 * time.Hour) }
	_, inbox = fetchPage(t, e.Member, e.Base+"/ui/inbox")
	mustContain(t, "inbox", inbox, `class="ibstale"`, "Older than 14 days", "Mark everything older than 14 days as done")
	if strings.Contains(inbox, `<details class="ibstale" open`) {
		t.Error("the old cards are not folded")
	}
	if bell := bellOf(t, inbox); bell != chipAll(t, inbox) || bell != 2 {
		t.Errorf("old cards: bell=%d, chip All=%d, want 2", bell, chipAll(t, inbox))
	}
	resp = tpPost(t, e, e.Member, "/ui/inbox/bulk", url.Values{"op": {"old"}})
	resp.Body.Close()
	for _, task := range mine[2:] {
		if got, _ := e.St.TaskByID(task.ID); got.State != humantask.Done {
			t.Errorf("old card %d is %q after \"everything older\"", task.ID, got.State)
		}
	}
	if got, _ := e.St.TaskByID(theirs.ID); got.State != humantask.Open {
		t.Errorf("\"everything older\" finished a card of somebody else: %q", got.State)
	}
	_, inbox = fetchPage(t, e.Member, e.Base+"/ui/inbox")
	if bell := bellOf(t, inbox); bell != 0 {
		t.Errorf("the bell still says %d after everything was finished", bell)
	}
}

func TestBulkDoneNeedsTheRightToDecide(t *testing.T) {
	e := ovEnv(t)
	req := rqMake(t, e.St, rqSpec{Title: "Ship it"})
	task := tpTask(t, e, shellProject, req.Request.ID, humantask.CreateInput{Title: "Card"})
	// A guest has no such card and no way to tick another's; the form is refused without the token.
	resp := sameOriginPostForm(t, e.Member, e.Base+"/ui/inbox/bulk", url.Values{"op": {"selected"}, "item": {"task:" + strconv.FormatInt(task.ID, 10)}})
	resp.Body.Close()
	if resp.StatusCode == http.StatusSeeOther {
		t.Errorf("a bulk post without the CSRF token was taken: %d", resp.StatusCode)
	}
	if got, _ := e.St.TaskByID(task.ID); got.State != humantask.Open {
		t.Errorf("the card was finished without a token: %q", got.State)
	}
}

func TestInboxGroupsByAgeAndFoldsWhatIsOlderThanTwoWeeks(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) inboxRow { return inboxRow{at: now.Add(-d), Pick: "task:1"} }
	rows := []inboxRow{ago(time.Hour), ago(30 * time.Hour), ago(6 * 24 * time.Hour), ago(10 * 24 * time.Hour), ago(30 * 24 * time.Hour), {}}
	got := groupInbox(rows, now)
	if len(got) != 3 {
		t.Fatalf("groups = %+v", got)
	}
	want := []struct {
		key        string
		rows, fold int
	}{{"today", 2, 0}, {"week", 2, 0}, {"older", 1, 1}}
	for i, w := range want {
		if got[i].Key != w.key || len(got[i].Rows) != w.rows || len(got[i].Stale) != w.fold {
			t.Errorf("group %d = %s with %d rows and %d folded, want %s %d %d", i, got[i].Key, len(got[i].Rows), len(got[i].Stale), w.key, w.rows, w.fold)
		}
	}
	if got[2].StalePickable() != 1 || got[2].Total() != 2 {
		t.Errorf("older: %d pickable folded, %d in all", got[2].StalePickable(), got[2].Total())
	}
	if len(groupInbox(nil, now)) != 0 {
		t.Error("nothing to group makes no group")
	}
}

func TestDashboardShowsAtMostFiveCardsAndTheNumberOfTheBell(t *testing.T) {
	e := ovEnv(t)
	req := rqMake(t, e.St, rqSpec{Title: "Ship it"})
	for i := 0; i < 8; i++ {
		tpTask(t, e, shellProject, req.Request.ID, humantask.CreateInput{Title: "Dash card " + strconv.Itoa(i)})
	}
	status, page := fetchPage(t, e.Member, e.Base+"/ui/")
	if status != http.StatusOK {
		t.Fatalf("GET /ui/ = %d", status)
	}
	if !strings.Contains(page, `class="dgrid"`) {
		t.Fatalf("the dashboard is not on /ui/: %.1500s", page)
	}
	if n := strings.Count(page, `class="row nrow`); n != 5 {
		t.Errorf("the dashboard shows %d cards, want 5", n)
	}
	mustContain(t, "dashboard", page, "Waiting for you", "All 8", `href="/ui/inbox"`, "shell", "Repositories")
	if bellOf(t, page) != 8 {
		t.Errorf("the bell on the dashboard says %d, want 8", bellOf(t, page))
	}
	// The repository list names the repositories the viewer has a role in, none other.
	mustNotContain(t, "dashboard", page, "x/hidden")
	mustContain(t, "dashboard", page, "x/shell")
	// The brand and the login lead here, the bell to the inbox.
	mustContain(t, "dashboard", page, `class="shell-brand" href="/ui/"`, `data-top="inbox" href="/ui/inbox"`)
}

func TestProjectActivityIsTheNewestSignOfWork(t *testing.T) {
	e := ovEnv(t)
	rqMake(t, e.St, rqSpec{Title: "Something happened"})
	got, err := e.St.ProjectActivity([]string{shellProject, shellHiddenProject, "github.com/x/none"})
	if err != nil {
		t.Fatal(err)
	}
	if got[shellProject] == "" {
		t.Errorf("no activity for the project with a request: %v", got)
	}
	if _, ok := got["github.com/x/none"]; ok {
		t.Errorf("a project without any work has an entry: %v", got)
	}
	if empty, err := e.St.ProjectActivity(nil); err != nil || len(empty) != 0 {
		t.Errorf("no projects: %v, %v", empty, err)
	}
}
