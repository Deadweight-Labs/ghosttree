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

	// /ui/profile stays the account settings (old links with anchors like #sprache
	// keep working) and points to the person page; only the account menu's "Profile" is the person.
	for _, path := range []string{"/ui/profile", "/ui/profile?view=settings"} {
		status, page := fetchPage(t, e.Member, e.Base+path)
		if status != http.StatusOK || !strings.Contains(page, `id="sprache"`) || !strings.Contains(page, `href="`+own+`"`) {
			t.Errorf("%s is not the account settings with a link to %s: %d", path, own, status)
		}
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
	list := regexp.MustCompile(`(?s)class="org-list"[^>]*>(.*?)</div>`).FindStringSubmatch(home)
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

func TestBellAndInboxCountTheSameAndSelectedCardsAreDroppedAfterConfirming(t *testing.T) {
	e := ovEnv(t)
	req := rqMake(t, e.St, rqSpec{Title: "Ship it"})
	var mine []humantask.Task
	// The first two are assigned to the member by name, the others are for everyone.
	for i, title := range []string{"one", "two", "three", "four"} {
		in := humantask.CreateInput{Title: "Card " + title}
		if i < 2 {
			in.Assignee = "anna"
		}
		mine = append(mine, tpTask(t, e, shellProject, req.Request.ID, in))
	}
	// A card of somebody else is not in this inbox and cannot be reached from it.
	theirs := tpTask(t, e, shellProject, req.Request.ID, humantask.CreateInput{Title: "Card of alice", Assignee: "alice"})
	// A question to alice: the attention of another person, whose number the form must not be able to name.
	if _, err := e.St.AppendCoordMessage(store.CoordMessage{DestinationKind: store.DestinationRoom, DestinationID: store.RoomKeyForProject(shellProject),
		SenderExternalID: "person:2", ClientID: "q-alice", Body: "Alice, may we ship?", Intent: store.IntentQuestion, Mentions: []string{"person:1"}}); err != nil {
		t.Fatal(err)
	}
	items, err := e.St.CoordinationFor(store.Principal{ID: "person:1", Label: "alice", TokenKind: store.WebSessionKind}, "").Attention()
	if err != nil || len(items) == 0 {
		t.Fatalf("no question for alice: %v %v", items, err)
	}
	foreign := "attention:" + strconv.FormatInt(items[0].ID, 10)

	_, inbox := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	if bell, all := bellOf(t, inbox), chipAll(t, inbox); bell != 4 || all != 4 {
		t.Fatalf("bell=%d, chip All=%d, want 4 and 4", bell, all)
	}
	mustContain(t, "inbox", inbox, "Today", `data-grp="today"`, `name="item" value="task:`+strconv.FormatInt(mine[0].ID, 10)+`"`)
	if strings.Contains(inbox, "Card of alice") || strings.Contains(inbox, "may we ship") {
		t.Fatal("a card of another person is in this inbox")
	}

	id := func(i int) string { return "task:" + strconv.FormatInt(mine[i].ID, 10) }
	form := func(confirm bool) url.Values {
		f := url.Values{"op": {"selected"}, "item": {id(0), id(1), id(2), "task:" + strconv.FormatInt(theirs.ID, 10), foreign, "attention:999999"}}
		if confirm {
			f.Set("confirm", "1")
		}
		return f
	}
	// The first answer is a page that names the number and changes nothing; foreign and unknown cards are not counted.
	resp := tpPost(t, e, e.Member, "/ui/inbox/bulk", form(false))
	page := body(t, resp)
	mustContain(t, "confirm page", page, "3 cards will leave your inbox", "dropped, not counted as done")
	for _, task := range mine {
		if got, _ := e.St.TaskByID(task.ID); got.State != humantask.Open {
			t.Fatalf("a task changed before the confirmation: %q", got.State)
		}
	}
	// After the confirmation the member's own two tasks are dropped, never "done"; the task for everyone
	// only leaves this inbox; nothing of anybody else moves.
	resp = tpPost(t, e, e.Member, "/ui/inbox/bulk", form(true))
	resp.Body.Close()
	for i, want := range []string{humantask.Dropped, humantask.Dropped, humantask.Open, humantask.Open} {
		if got, _ := e.St.TaskByID(mine[i].ID); got.State != want {
			t.Errorf("card %d is %q, want %q", i, got.State, want)
		}
	}
	if got, _ := e.St.TaskByID(mine[0].ID); !strings.Contains(got.StateNote, inboxDroppedNote) {
		t.Errorf("the dropped task carries no note: %+v", got)
	}
	// The task for everyone is gone for the member, still there for alice.
	_, after := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	if strings.Contains(after, "Card three") || !strings.Contains(after, "Card four") {
		t.Error("the hidden task is still in the member's inbox, or too much left it")
	}
	if _, owner := fetchPage(t, e.Owner, e.Base+"/ui/inbox"); !strings.Contains(owner, "Card three") {
		t.Error("the task for everyone is gone for alice, too")
	}
	if got, _ := e.St.TaskByID(theirs.ID); got.State != humantask.Open {
		t.Errorf("a card of somebody else was cleared from this inbox: %q", got.State)
	}
	open, err := e.St.CoordinationFor(store.Principal{ID: "person:1", Label: "alice", TokenKind: store.WebSessionKind}, "").Attention()
	if err != nil || len(open) == 0 || open[0].State != store.AttentionOpen {
		t.Errorf("the question of alice was closed from another inbox: %+v %v", open, err)
	}
	_, inbox = fetchPage(t, e.Member, e.Base+"/ui/inbox?bulk=3")
	if bell, all := bellOf(t, inbox), chipAll(t, inbox); bell != 1 || all != 1 {
		t.Errorf("after clearing three: bell=%d, chip All=%d, want 1 and 1", bell, all)
	}
	mustContain(t, "inbox", inbox, "3 marked as done")
}

// "Everything older" never touches a task or a question: they ask for an action.
func TestEverythingOlderNeverClearsTasks(t *testing.T) {
	e := ovEnv(t)
	req := rqMake(t, e.St, rqSpec{Title: "Ship it"})
	var tasks []humantask.Task
	for _, title := range []string{"one", "two"} {
		tasks = append(tasks, tpTask(t, e, shellProject, req.Request.ID, humantask.CreateInput{Title: "Old card " + title}))
	}
	defer func(prev func() time.Time) { overviewNow = prev }(overviewNow)
	overviewNow = func() time.Time { return time.Now().Add(20 * 24 * time.Hour) }
	_, inbox := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	mustContain(t, "inbox", inbox, `class="ibstale"`, "Older than 14 days")
	if strings.Contains(inbox, `<details class="ibstale" open`) {
		t.Error("the old cards are not folded")
	}
	if strings.Contains(inbox, `name="op" value="old"`) {
		t.Error("an inbox of old tasks offers \"everything older\"")
	}
	resp := tpPost(t, e, e.Member, "/ui/inbox/bulk", url.Values{"op": {"old"}})
	resp.Body.Close()
	for _, task := range tasks {
		if got, _ := e.St.TaskByID(task.ID); got.State != humantask.Open {
			t.Errorf("old task %d is %q after \"everything older\"", task.ID, got.State)
		}
	}
	_, inbox = fetchPage(t, e.Member, e.Base+"/ui/inbox")
	if bell := bellOf(t, inbox); bell != 2 || chipAll(t, inbox) != 2 {
		t.Errorf("bell=%d, chip=%d, want 2 and 2", bell, chipAll(t, inbox))
	}
}

func TestOnlyHandoffsAndNoticesAreQuiet(t *testing.T) {
	for mark, want := range map[string]bool{"handoff": true, "ask": false, "approve": false, "warn": false} {
		if got := inboxQuiet(forYouRow{attentionID: 3, Mark: mark}); got != want {
			t.Errorf("%s: quiet=%v, want %v", mark, got, want)
		}
	}
	if inboxQuiet(forYouRow{taskID: 3}) || inboxQuiet(forYouRow{decisionID: 3}) {
		t.Error("a task or a decision is never quiet")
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
	ago := func(d time.Duration) inboxRow { return inboxRow{at: now.Add(-d), Pick: "attention:1", Quiet: true} }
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

func TestDashboardCountsAndRepoLinkMatchTheirTargets(t *testing.T) {
	e := ovEnv(t)
	ns, err := e.St.EnsureUserNamespace("person:2")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		if _, err := e.St.CreateNamedProject("person:2", name, ""); err != nil {
			t.Fatal(err)
		}
	}
	req := rqMake(t, e.St, rqSpec{Title: "Ship it"})
	tpTask(t, e, shellProject, req.Request.ID, humantask.CreateInput{Title: "A card"})
	_, dash := fetchPage(t, e.Member, e.Base+"/ui/")
	_, inbox := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	// The same heading has the same number on both pages.
	head := regexp.MustCompile(`Waiting for you</h2><span class="counter">(\d+)</span>`)
	d, i := head.FindStringSubmatch(dash), head.FindStringSubmatch(inbox)
	if d == nil || i == nil || d[1] != i[1] {
		t.Errorf("\"Waiting for you\" counts %v on the dashboard and %v in the inbox", d, i)
	}
	// "All 2" leads to a list of exactly two repositories.
	mustContain(t, "dashboard", dash, `href="/ui/`+ns.Slug+`/repositories">All 2<`)
	_, repos := fetchPage(t, e.Member, e.Base+"/ui/"+ns.Slug+"/repositories")
	mustContain(t, "repositories", repos, "2 repositories")
}

func TestPersonTitleShowsTheAddressOnlyWhenItDiffersFromTheName(t *testing.T) {
	e := ovEnv(t)
	ns, _ := e.St.EnsureUserNamespace("person:2")
	_, page := fetchPage(t, e.Member, e.Base+"/ui/"+ns.Slug)
	h1 := regexp.MustCompile(`(?s)<h1>(.*?)</h1>`).FindStringSubmatch(page)
	if h1 == nil {
		t.Fatal("no title")
	}
	if strings.EqualFold(strings.TrimSpace(strings.ReplaceAll(strings.Split(h1[1], "<")[0], "\n", "")), ns.Slug) && strings.Contains(h1[1], `class="muted"`) {
		t.Errorf("the title says the same twice: %s", h1[1])
	}
}

// Clearing a card must not let a member discard somebody else's work or a task the
// whole project waits on: only the task of the person (or one they may edit) is dropped.
func TestDiscardingATaskOnlyDropsWhatIsTheActors(t *testing.T) {
	e := ovEnv(t)
	req := rqMake(t, e.St, rqSpec{Title: "Ship it"})
	forAlice := tpTask(t, e, shellProject, req.Request.ID, humantask.CreateInput{Title: "For alice", Assignee: "alice"})
	forEveryone := tpTask(t, e, shellProject, req.Request.ID, humantask.CreateInput{Title: "For everyone"})
	own := tpTask(t, e, shellProject, req.Request.ID, humantask.CreateInput{Title: "For anna", Assignee: "anna"})
	anna := e.St.Access(store.Principal{ID: "person:2", Label: "anna"})
	actor := humantask.Actor{AccountID: 2, Person: "anna", Web: true}

	if dropped, err := anna.DiscardTask(forAlice.ID, "nope", actor); dropped {
		t.Errorf("a task of alice was dropped by anna (err %v)", err)
	}
	if got, _ := e.St.TaskByID(forAlice.ID); got.State != humantask.Open {
		t.Errorf("the task of alice is %q, want open", got.State)
	}
	dropped, err := anna.DiscardTask(forEveryone.ID, "nope", actor)
	if err != nil || dropped {
		t.Fatalf("a task for everyone: dropped=%v err=%v, want hidden only", dropped, err)
	}
	if got, _ := e.St.TaskByID(forEveryone.ID); got.State != humantask.Open {
		t.Errorf("the task for everyone is %q, want open", got.State)
	}
	if hidden, _ := e.St.HiddenTasks(2); !hidden[forEveryone.ID] {
		t.Error("the task for everyone is not hidden for anna")
	}
	if hidden, _ := e.St.HiddenTasks(1); hidden[forEveryone.ID] {
		t.Error("the task for everyone is hidden for alice, too")
	}
	if dropped, err := anna.DiscardTask(own.ID, "weg", actor); err != nil || !dropped {
		t.Fatalf("her own task: dropped=%v err=%v", dropped, err)
	}
	if got, _ := e.St.TaskByID(own.ID); got.State != humantask.Dropped || got.StateNote != "weg" {
		t.Errorf("her own task = %+v, want dropped with the note", got)
	}
}
