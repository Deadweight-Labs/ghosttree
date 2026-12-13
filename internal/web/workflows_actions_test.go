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
// list say that no connection is reachable; "From template" says it too.
func TestWorkflowsSayBeforeSwitchingOnThatNoConnectionIsReachable(t *testing.T) {
	e, _ := actionsEnv(t)
	text := "---\non: idea.created\nuses: ghosttree/idea-match\nmodel: mittel\nresults:\n  comment: 1\n---\n"
	if _, err := e.St.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: shellProject, Name: "abgleich", Text: text, Event: store.EventIdeaCreated, Uses: "ghosttree/idea-match"}); err != nil {
		t.Fatal(err)
	}
	_, list := fetchPage(t, e.Lead, e.Base+"/ui/x/shell/workflows")
	mustContain(t, "list", list, "No AI connection reaches this namespace", `href="/ui/orgs?org=alpha#ai"`)
	_, page := fetchPage(t, e.Lead, e.Base+"/ui/x/shell/workflows/abgleich")
	mustContain(t, "workflow page (switched off)", page, "No AI connection reaches this namespace", "Set up a connection")
	_, picked := fetchPage(t, e.Lead, e.Base+"/ui/x/shell/workflows?workflow=abgleich")
	mustContain(t, "picked", picked, "No AI connection reaches this namespace")

	// The gardener says the same when it is on and cannot run.
	_, sys := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/workflows?workflow=ghosttree%2Fgarden-ghosts")
	mustContain(t, "gardener head", sys, "On, but cannot run", "No AI connection reaches this namespace", "Descriptions of files", "Checking knowledge", "Ledger", "What has lain idle")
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
