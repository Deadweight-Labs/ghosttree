package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// KN-5767: the owner switches the machine check on per kind, in the settings of
// the namespace; a member cannot. A proposal of the gardener the check took over
// shows on the run page as machine checked with its reason, and a reviewer takes
// it back there; a member cannot.
func TestTheOwnerSwitchesTheGardenerCheckOnAndAReviewerUndoesATakeover(t *testing.T) {
	e, _ := workflowEnv(t)
	if r := postForm(t, e, e.Owner, "/ui/orgs/workflow-policy", url.Values{"org": {"alpha"}, "check_gardener": {"stale", "nonsense"}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("policy: %d", r.StatusCode)
	}
	if p := e.St.WorkflowPolicyOfProject(shellProject); len(p.CheckGardener) != 1 || !p.CheckKind(store.CheckKindStale) {
		t.Fatalf("policy = %+v", p)
	}
	if r := postForm(t, e, e.Member, "/ui/orgs/workflow-policy", url.Values{"org": {"alpha"}, "check_gardener": {"stale", "test", "description"}}); r.StatusCode == http.StatusSeeOther && len(e.St.WorkflowPolicyOfProject(shellProject).CheckGardener) != 1 {
		t.Fatal("a member switched the check on")
	}
	_, settings := fetchPage(t, e.Owner, e.Base+"/ui/orgs?org=alpha&notice=workflow_policy")
	mustContain(t, "settings", settings, `name="check_gardener" value="description"`, `name="check_gardener" value="stale" checked`)

	store.GardenerCheckStaleDelay = 0
	t.Cleanup(func() { store.GardenerCheckStaleDelay = 24 * time.Hour })
	// The gardener files a note and a run of its own settles it as a result.
	if _, err := e.St.AddPerson("gardener"); err != nil {
		t.Fatal(err)
	}
	acct, err := e.St.AccountByName("gardener")
	if err != nil {
		t.Fatal(err)
	}
	gid, _ := store.AccountNumericID(acct.ID)
	if err := e.St.SetGardenerAccount(gid); err != nil {
		t.Fatal(err)
	}
	p, _ := e.St.ProjectByRemote(shellProject)
	g := store.DefaultGardenSettings(p.OrgID)
	g.Enabled, g.Repos = true, []string{shellProject}
	if err := e.St.SetGardenSettings("person:1", g); err != nil {
		t.Fatal(err)
	}
	run, err := e.St.StartGardenRun(acct.ID, p.OrgID, shellProject)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := e.St.InsertKnowledge(store.Knowledge{Type: "note", Title: "Parser", Body: "Der Parser liegt in `a/b.go`.", Scope: scope.Axes{Project: shellProject}, Person: "anna", Confidence: "trusted", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	note, err := e.St.InsertKnowledge(store.Knowledge{Type: "note", Title: "[Gärtner] Veraltet? KN-" + itoa(entry) + ": Parser", Body: "Urteil: Veraltet?", Scope: scope.Axes{Project: shellProject},
		Person: "gardener", Harness: store.GardenerHarness, SessionRef: "gardener:check-knowledge:" + itoa(entry), Confidence: "staged", AuthorID: gid})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.St.FinishGardenRun(acct.ID, run, "done", 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.AcceptByCheck(e.St, store.GardenerCheckApply{Project: shellProject, NoteID: note, Kind: store.CheckKindStale, Check: "named_reference_gone",
		Quote: "Der Parser liegt in `a/b.go`.", Model: "second", Commit: "abc", EntryID: entry}); err != nil {
		t.Fatal(err)
	}
	var result store.WorkflowResult
	runs, _ := e.St.WorkflowRunsIn(shellProject, store.WorkflowRunFilter{})
	for _, r := range runs {
		if res, _ := e.St.WorkflowResultsOf(r.ID); len(res) == 1 && res[0].NoteID == note {
			result = res[0]
		}
	}
	if result.State != store.ResultAuto {
		t.Fatalf("result = %+v", result)
	}
	runHref := "/ui/x/shell/workflows/runs/" + itoa(result.RunID)
	_, page := fetchPage(t, e.Lead, e.Base+runHref)
	mustContain(t, "run page", page, "Applied automatically", "Machine checked: named_reference_gone. Quote: Der Parser liegt in", `action="/ui/workflows/undo"`)
	_, member := fetchPage(t, e.Member, e.Base+runHref)
	mustNotContain(t, "member run page", member, `action="/ui/workflows/undo"`)
	if r := postForm(t, e, e.Member, "/ui/workflows/undo", url.Values{"id": {itoa(result.ID)}}); r.StatusCode != http.StatusNotFound {
		t.Fatalf("a member undoes: %d", r.StatusCode)
	}
	if k, _ := e.St.KnowledgeByID(entry); k.Status != "stale" {
		t.Fatalf("the entry is %s", k.Status)
	}
	if r := postForm(t, e, e.Lead, "/ui/workflows/undo", url.Values{"id": {itoa(result.ID)}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("undo: %d", r.StatusCode)
	}
	if k, _ := e.St.KnowledgeByID(entry); k.Status != "active" {
		t.Fatalf("the entry is %s", k.Status)
	}
	if k, _ := e.St.KnowledgeByID(note); k.Confidence != "staged" {
		t.Fatalf("the note is %s", k.Confidence)
	}
	_, page = fetchPage(t, e.Lead, e.Base+runHref)
	mustContain(t, "after the undo", page, "Undone")
	if strings.Contains(page, `action="/ui/workflows/undo"`) {
		t.Fatal("an undone takeover offers undo again")
	}
}
