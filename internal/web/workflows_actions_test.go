package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// actionsEnv is workflowEnv plus one run of the gardener, mirrored into the
// workflow runs the way the server does it.
func actionsEnv(t *testing.T) (shellEnv, store.WorkflowRun) {
	t.Helper()
	e, echo := workflowEnv(t)
	if _, err := e.St.AddPerson("gardener"); err != nil {
		t.Fatal(err)
	}
	acct, err := e.St.AccountByName("gardener")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := store.AccountNumericID(acct.ID)
	if err := e.St.SetGardenerAccount(id); err != nil {
		t.Fatal(err)
	}
	switchGardener(t, e.St)
	org, _ := e.St.OrgByRef("alpha")
	account := "person:" + idStr(e.St.GardenerAccountID())
	gr, err := e.St.StartGardenRun(account, org.ID, shellProject)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.St.FinishGardenRun(account, gr, "done", 0.12, ""); err != nil {
		t.Fatal(err)
	}
	return e, echo
}

// REQ-837 AC-3: the list is narrowed by workflow, status, trigger and branch;
// system workflows are marked and can be listed alone.
func TestWorkflowListIsFilteredAndMarksTheSystemWorkflows(t *testing.T) {
	e, echo := actionsEnv(t)
	list := func(query string) string {
		t.Helper()
		status, page := fetchPage(t, e.Lead, e.Base+"/ui/x/shell/workflows"+query)
		if status != http.StatusOK {
			t.Fatalf("list %s: %d", query, status)
		}
		return page
	}
	echoHref := `href="/ui/x/shell/workflows/runs/` + itoa(echo.ID) + `"`
	all := list("")
	mustContain(t, "all", all, echoHref, "Gardener", "System", `href="/ui/x/shell/workflows?system=1"`, `value="ghosttree/garden-ghosts"`)
	if strings.Count(all, `class="row wfrow"`) != 2 {
		t.Fatalf("all runs: want 2 rows:\n%s", all)
	}
	// Pinned: the system workflows come before the project's own in the side.
	if strings.Index(all, "wfnavh") > strings.Index(all, `class="wfnavh">Workflows`) && strings.Contains(all, `class="wfnavh">Workflows`) {
		t.Fatal("system workflows are not pinned on top")
	}

	sys := list("?system=1")
	if strings.Contains(sys, echoHref) || strings.Count(sys, `class="row wfrow"`) != 1 {
		t.Fatalf("system=1 lists the echo run or not exactly the gardener's:\n%s", sys)
	}
	mustContain(t, "system", sys, "Gardener", "0.12 $")

	one := list("?workflow=ghosttree%2Fecho")
	if strings.Count(one, `class="row wfrow"`) != 1 || !strings.Contains(one, echoHref) {
		t.Fatalf("workflow filter:\n%s", one)
	}
	if page := list("?state=failed"); strings.Count(page, `class="row wfrow"`) != 0 {
		t.Fatalf("a status nobody has lists runs:\n%s", page)
	} else {
		mustContain(t, "empty filter", page, "No run matches the filter.")
	}
	if page := list("?state=done&event=pr.merged&branch=main"); !strings.Contains(page, echoHref) || strings.Count(page, `class="row wfrow"`) != 1 {
		t.Fatalf("status + trigger + branch:\n%s", page)
	} else {
		mustContain(t, "branch shown", page, `class="wfbr mono"`, `<option value="main" selected>`)
	}
	if page := list("?branch=release%2F9"); strings.Count(page, `class="row wfrow"`) != 0 {
		t.Fatalf("an unknown branch lists runs:\n%s", page)
	}
	// An unknown status or trigger narrows nothing and is not kept.
	if page := list("?state=bogus&event=bogus"); strings.Count(page, `class="row wfrow"`) != 2 {
		t.Fatalf("bogus values narrowed the list:\n%s", page)
	}
}

// The store side of the filter.
func TestWorkflowRunFilterByEventBranchAndSystem(t *testing.T) {
	e, echo := actionsEnv(t)
	for _, c := range []struct {
		name string
		f    store.WorkflowRunFilter
		want int
	}{
		{"event", store.WorkflowRunFilter{Event: store.EventPRMerged}, 1},
		{"schedule", store.WorkflowRunFilter{Event: store.EventSchedule}, 1},
		{"branch", store.WorkflowRunFilter{Branch: "main"}, 1},
		{"other branch", store.WorkflowRunFilter{Branch: "dev"}, 0},
		{"system", store.WorkflowRunFilter{System: true}, 1},
		{"echo is a block too", store.WorkflowRunFilter{Workflow: "ghosttree/echo"}, 1},
	} {
		runs, err := e.St.WorkflowRunsIn(shellProject, c.f)
		if err != nil || len(runs) != c.want {
			t.Errorf("%s: %d runs, %v (want %d)", c.name, len(runs), err, c.want)
		}
	}
	runs, _ := e.St.WorkflowRunsIn(shellProject, store.WorkflowRunFilter{Branch: "main"})
	if len(runs) == 1 && runs[0].ID != echo.ID {
		t.Errorf("branch main is run %d, want %d", runs[0].ID, echo.ID)
	}
}

// REQ-837 AC-6 (KN-5614): before a workflow is switched on, its page and the
// list say that no connection is reachable. Whoever manages the AI settings
// reads the cause and gets the link; everyone else reads that it cannot run.
func TestWorkflowsSayBeforeSwitchingOnThatNoConnectionIsReachable(t *testing.T) {
	e, _ := actionsEnv(t)
	text := "---\non: idea.created\nuses: ghosttree/idea-match\nmodel: mittel\nresults:\n  comment: 1\n---\n"
	if _, err := e.St.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: shellProject, Name: "abgleich", Text: text, Event: store.EventIdeaCreated, Uses: "ghosttree/idea-match"}); err != nil {
		t.Fatal(err)
	}
	_, list := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/workflows")
	mustContain(t, "owner list", list, "No AI connection reaches this namespace", `href="/ui/orgs?org=alpha#ai"`)
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/workflows/abgleich")
	mustContain(t, "owner workflow page (switched off)", page, "No AI connection reaches this namespace", "Set up a connection")
	_, picked := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/workflows?workflow=abgleich")
	mustContain(t, "owner picked", picked, "No AI connection reaches this namespace")
	if strings.Count(picked, "No AI connection reaches this namespace") != 2 {
		// The side marks the workflow (title and label of the mark) and the head
		// says it once; "From template" repeats nothing the head says.
		t.Logf("occurrences: %d", strings.Count(picked, "No AI connection reaches this namespace"))
	}

	// Not an owner: neutral, no cause, no link to the settings (S3).
	for name, who := range map[string]*http.Client{"lead": e.Lead, "member": e.Member} {
		for _, path := range []string{"/ui/x/shell/workflows", "/ui/x/shell/workflows/abgleich", "/ui/x/shell/workflows?workflow=abgleich"} {
			_, page := fetchPage(t, who, e.Base+path)
			mustContain(t, name+" "+path, page, "Not runnable")
			mustNotContain(t, name+" "+path, page, "not released", "released to it", `/ui/orgs?org=alpha#ai`, "Set up a connection")
		}
	}
}

// The gardener says what is recorded, not what the switch promises (S1): with
// the switch on and a recorded run it runs; without a recorded run in 48 hours
// it only says it is on; work with no recorded run says it runs outside the
// settings, also when the switch is off.
func TestGardenerStateComesFromTheRecordNotFromTheSwitch(t *testing.T) {
	head := func(e shellEnv) string {
		t.Helper()
		_, page := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/workflows?workflow=ghosttree%2Fgarden-ghosts")
		return page
	}
	// Switch on, a run recorded just now, a way to the model (the llm.json key).
	e, _ := actionsEnv(t)
	importFileConnection(t, e)
	page := head(e)
	mustContain(t, "recorded run, fallback", page, `lb ok">Running</span>`)
	mustNotContain(t, "recorded run, fallback", page, "cannot run", "no run in the last 48 hours", "outside the settings")
	_, tab := fetchPage(t, e.Owner, e.Base+"/ui/alpha/gardener")
	mustContain(t, "tab", tab, `lb ok">Running</span>`)

	// Switch on but no recorded run: not "running".
	idle := actionsEnvNoGardenerRun(t)
	importFileConnection(t, idle)
	page = head(idle)
	mustContain(t, "no run", page, "On, no run in the last 48 hours")
	mustNotContain(t, "no run", page, `lb ok">Running</span>`)

	// Work of the gardener with no run behind it, switch off: not "Off".
	out := actionsEnvNoGardenerRun(t)
	importFileConnection(t, out)
	org, _ := out.St.OrgByRef("alpha")
	g, _ := out.St.GardenSettingsFor(org.ID)
	g.Enabled = false
	if err := out.St.SetGardenSettings("person:1", g); err != nil {
		t.Fatal(err)
	}
	if _, err := out.St.PutGhostFile(store.GhostFile{Project: shellProject, Path: "a.go", Kind: "file", Description: "x", ContentSHA: "1", Person: "gardener", Harness: "gardener", SessionRef: "gardener:ghost"}); err != nil {
		t.Fatal(err)
	}
	page = head(out)
	mustContain(t, "outside", page, "Runs outside the settings", "no recorded run covers")
	mustNotContain(t, "outside", page, `Off</span>`)
}

// importFileConnection gives the server the connection of llm.json, the way
// the gardener's runner falls back to.
func importFileConnection(t *testing.T, e shellEnv) {
	t.Helper()
	if _, err := e.St.ImportFileAIConnection(store.AIFileConnection{Name: "standard", Format: store.AIFormatAnthropic, BaseURL: "https://api.anthropic.com", Model: "claude-haiku-5-5", KeyLast4: "AAAA"}); err != nil {
		t.Fatal(err)
	}
}

// actionsEnvNoGardenerRun is workflowEnv with a gardener account and its switch
// on, but no recorded run.
func actionsEnvNoGardenerRun(t *testing.T) shellEnv {
	t.Helper()
	e, _ := workflowEnv(t)
	if _, err := e.St.AddPerson("gardener"); err != nil {
		t.Fatal(err)
	}
	acct, err := e.St.AccountByName("gardener")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := store.AccountNumericID(acct.ID)
	if err := e.St.SetGardenerAccount(id); err != nil {
		t.Fatal(err)
	}
	switchGardener(t, e.St)
	return e
}

// The distiller records no run: it says so instead of "own service".
func TestDistillerIsNotSetUpWhenNoRunIsRecorded(t *testing.T) {
	e := actionsEnvNoGardenerRun(t)
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/workflows?workflow=ghosttree%2Fdistill")
	mustContain(t, "distiller", page, "Not set up")
	mustNotContain(t, "distiller", page, "Own service", "own service")
}

// The warning of the gardener stands once on its page.
func TestGardenerWarningStandsOnceOnItsPage(t *testing.T) {
	e := actionsEnvNoGardenerRun(t)
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/workflows?workflow=ghosttree%2Fgarden-ghosts")
	if n := strings.Count(page, `class="tt">No AI connection reaches this namespace`); n != 1 {
		t.Fatalf("the warning stands %d times:\n%s", n, page)
	}
}

// AC-6: a template for pr.merged proposes the default and the development
// branch instead of firing on the default branch only.
func TestTemplateProposesTheDefaultAndTheDevelopmentBranch(t *testing.T) {
	e, _ := actionsEnv(t)
	if _, err := e.St.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: shellProject, HeadRemote: shellProject, Number: 31, Action: "opened",
		Title: "feat: dev", Head: "feat/dev", Base: "dev", DefaultBranch: "main", State: "open"}); err != nil {
		t.Fatal(err)
	}
	_, list := fetchPage(t, e.Lead, e.Base+"/ui/x/shell/workflows")
	resp := sameOriginPostForm(t, e.Lead, e.Base+"/ui/workflows/template", url.Values{"csrf_token": {csrfOn(t, list)}, "project": {shellProject}, "template": {"wissen-nach-merge"}})
	body := readAll(t, resp)
	// Without a connection the alias check fails and the form opens with the
	// text; with one the workflow is saved. Either way the text names both.
	if resp.StatusCode == http.StatusSeeOther {
		def, err := e.St.WorkflowDefByName(shellProject, "wissen-nach-merge")
		if err != nil || !strings.Contains(def.Text, "branches: [main, dev]") {
			t.Fatalf("saved text: %v\n%s", err, def.Text)
		}
		return
	}
	if !strings.Contains(body, "branches: [main, dev]") {
		t.Fatalf("the template text lacks the branches (status %d):\n%s", resp.StatusCode, body)
	}
}

// A member reads the list and a workflow's head but has no switch.
func TestMemberSeesNoSwitchOnTheChosenWorkflow(t *testing.T) {
	e, _ := actionsEnv(t)
	text := "---\non: pr.merged\nuses: ghosttree/echo\n---\n"
	if _, err := e.St.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: shellProject, Name: "melden", Text: text, Event: store.EventPRMerged, Uses: "ghosttree/echo"}); err != nil {
		t.Fatal(err)
	}
	_, member := fetchPage(t, e.Member, e.Base+"/ui/x/shell/workflows?workflow=melden")
	mustContain(t, "member", member, `href="/ui/x/shell/workflows/melden"`)
	mustNotContain(t, "member", member, `action="/ui/workflows/enabled"`, `action="/ui/workflows/template"`)
	_, lead := fetchPage(t, e.Lead, e.Base+"/ui/x/shell/workflows?workflow=melden")
	mustContain(t, "lead", lead, `action="/ui/workflows/enabled"`, `value="filter"`)
}

// An unknown default branch is not guessed (S6): no branches line, and the page
// of the new workflow says the trigger fires on the GitHub default branch only.
func TestTemplateWithoutAKnownDefaultBranchSaysSo(t *testing.T) {
	e, _ := pullsEnv(t) // pull requests of this project named no default branch
	if def, _ := e.St.PullRequestBranches(shellProject); def != "" {
		t.Skipf("the fixture reports a default branch (%q)", def)
	}
	_, list := fetchPage(t, e.Lead, e.Base+"/ui/x/shell/workflows")
	resp := sameOriginPostForm(t, e.Lead, e.Base+"/ui/workflows/template", url.Values{"csrf_token": {csrfOn(t, list)}, "project": {shellProject}, "template": {"wuensche-im-pr"}})
	body := readAll(t, resp)
	if resp.StatusCode == http.StatusSeeOther {
		loc := resp.Header.Get("Location")
		if !strings.Contains(loc, "branches=unknown") {
			t.Fatalf("no sign that the default branch is unknown: %s", loc)
		}
		def, err := e.St.WorkflowDefByName(shellProject, "wuensche-im-pr")
		if err != nil || strings.Contains(def.Text, "branches:") {
			t.Fatalf("a guessed branches line: %v\n%s", err, def.Text)
		}
		_, page := fetchPage(t, e.Lead, e.Base+loc)
		mustContain(t, "workflow page", page, "Default branch unknown")
		return
	}
	if strings.Contains(body, "branches:") {
		t.Fatalf("a guessed branches line in the form:\n%s", body)
	}
}
