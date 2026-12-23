package web

import (
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	"github.com/Deadweight-Labs/ghosttree/internal/humantask"
	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	"github.com/Deadweight-Labs/ghosttree/internal/links"
	"github.com/Deadweight-Labs/ghosttree/internal/pain"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/runbook"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

const (
	otherHostProject = "gitlab.example.org/team/app"
	hostlessProject  = "alpha/infra"
	oddProject       = "ai//opt/assistant"
)

// openLink opens an address and goes along its redirects, as a browser does.
func openLink(t *testing.T, c *http.Client, base, address string) (status int, last string) {
	t.Helper()
	fc := *c
	fc.CheckRedirect = nil
	resp, err := fc.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, strings.TrimPrefix(resp.Request.URL.String(), base)
}

func makeProject(t *testing.T, e shellEnv, project string) {
	t.Helper()
	if project == hostlessProject {
		v01Project(t, e)
		return
	}
	if _, err := e.St.ClaimProject("person:1", project, "alpha"); err != nil {
		t.Fatal(err)
	}
}

// linkObjects makes one object of each kind in project and returns the link of each,
// by the name of the method of links.Builder that builds it.
func linkObjects(t *testing.T, e shellEnv, pa *store.ProjectAccess, project string) map[string]string {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", project, err)
		}
	}
	codeSeed(t, e.St, project)
	req := rqMake(t, e.St, rqSpec{Title: "Linked issue", Project: project, Criteria: []string{"one"}})
	task := tpTask(t, e, project, req.Request.ID, humantask.CreateInput{Title: "Linked task"})
	p, err := pa.CreatePain(store.CreatePainInput{Project: project, Title: "Linked pain", Actor: pain.Actor{AccountID: 1, Person: "alice"}})
	must(err)
	i, err := pa.CreateIdea(store.CreateIdeaInput{Project: project, Title: "Linked idea", Body: "b", Actor: idea.Actor{AccountID: 1, Person: "alice"}})
	must(err)
	f, err := pa.CreateFeature(store.CreateFeatureInput{Project: project, Actor: feature.Actor{AccountID: 1, Person: "alice"}, Content: feature.Patch{Name: nStr("Linked"), Summary: nStr("s")}})
	must(err)
	d, err := pa.OpenDecision(store.OpenDecisionInput{Subject: idea.SubjectRequest, SubjectID: req.Request.ID, Question: "Linked?", Way: idea.WayHuman, Actor: agentActor,
		Variants: []idea.VariantInput{{Title: "Yes", Text: "y"}, {Title: "No", Text: "n"}}})
	must(err)
	kn, err := e.St.InsertKnowledge(store.Knowledge{Type: "note", Title: "Linked note", Body: "b", Scope: scope.Axes{Project: project}, Person: "alice", Confidence: "trusted"})
	must(err)
	_, err = e.St.CreateDocument(store.Document{Project: project, Slug: "linked-doc", Kind: "report", Title: "Linked doc", Person: "alice"}, "text\n", "m")
	must(err)
	room := store.RoomKeyForProject(project)
	ovAgent(t, e.St, project, "claude:linked:"+project, "linked-agent", "person:1")
	thread, err := e.St.CoordinationFor(store.Principal{ID: "person:1", Label: "alice", TokenKind: store.WebSessionKind}, "").CreateThread(store.Thread{Project: project, Title: "Linked thread", Question: "q", Person: "alice", AuthorPrincipalID: "person:1"})
	must(err)
	sid, err := e.St.UpsertSession(store.Session{Harness: "claude-code", ExternalID: "linked-" + project, AccountID: 1, Scope: scope.Axes{Project: project}})
	must(err)
	sess, err := e.St.SessionByID(sid)
	must(err)
	pkg, err := e.St.CreatePackage(requestdomain.PackageInput{Project: project, Branch: "feat/linked", Name: "Linked package", Person: "alice"})
	must(err)
	_, err = e.St.WriteRunbook(store.RunbookWrite{Project: project, Name: "linked-book", Person: "alice", AuthorID: 1,
		Spec: runbook.Spec{Purpose: "p", Steps: []runbook.Step{{Title: "s", Command: "true", Check: "ok"}}}})
	must(err)
	_, err = e.St.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: project, Name: "linked-flow", Event: store.EventPRMerged, Uses: workflow.EchoName,
		Text: "---\non: pr.merged\ninputs: [pr.title]\nuses: ghosttree/echo\n---\n"})
	must(err)

	b := links.New(e.Base, project)
	return map[string]string{
		"Inbox": b.Inbox(), "Repo": b.Repo(), "Search": b.Search("is:open"), "Issues": b.Issues("is:open"), "Issue": b.Issue(req.Request.ID),
		"Criterion": b.Criterion(req.Request.ID, 1), "Comment": b.Comment("request", req.Request.ID, 1), "Task": b.Task(task.ID), "Tasks": b.Tasks(), "MyTasks": b.MyTasks(),
		"Pain": b.Pain(p.Pain.ID), "Idea": b.Idea(i.ID), "Feature": b.Feature(f.ID), "Decision": b.Decision(d.ID), "Knowledge": b.Knowledge(kn),
		"Document": b.Document("linked-doc"), "Room": b.Room(thread, 0), "RoomChat": b.RoomChat(room), "Session": b.Session(sess.PublicID),
		"PackageN": b.PackageN(pkg.ID), "Packages": b.Packages(), "Package": b.Package("feat/linked"), "Runbook": b.Runbook("linked-book"),
		"Workflows": b.Workflows(), "Workflow": b.Workflow("linked-flow"),
		"Blob": b.Blob("main", "README.md"), "Tree": b.Tree("main", "internal"), "Preset": b.Preset("builtin", "pr-ergebnis", map[string]string{"pr": "12"}),
	}
}

// Every link the tools hand out opens a page, for every way a project can be named. A
// new kind of link has to be added here: the test counts the methods of the builder.
func TestEveryKindOfLinkOpensAPage(t *testing.T) {
	e, run := workflowEnv(t)
	pa := e.St.Access(store.Principal{ID: "person:1", Label: "alice", TokenKind: store.WebSessionKind})
	for _, p := range []string{otherHostProject, hostlessProject, oddProject} {
		makeProject(t, e, p)
	}
	if _, _, err := e.St.CreateDeviceToken("person:1", "linkbox"); err != nil {
		t.Fatal(err)
	}
	covered := map[string]bool{}
	for _, project := range []string{shellProject, otherHostProject, hostlessProject, oddProject} {
		all := linkObjects(t, e, pa, project)
		b := links.New(e.Base, project)
		all["Machine"] = b.Machine("linkbox")
		if project == shellProject {
			// Commits, pull requests and runs come from GitHub.
			all["Commit"], all["Pull"], all["PullChecklist"], all["WorkflowRun"] = b.Commit(pullShaA), b.Pull(12), b.PullChecklist(12), b.WorkflowRun(run.ID)
		}
		for kind, address := range all {
			covered[kind] = true
			if address == "" {
				t.Errorf("%s: no %s link", project, kind)
				continue
			}
			if status, last := openLink(t, e.Owner, e.Base, address); status != http.StatusOK {
				t.Errorf("%s: %s link %s answers %d at %s", project, kind, strings.TrimPrefix(address, e.Base), status, last)
			}
		}
	}
	typ := reflect.TypeOf(links.Builder{})
	for i := 0; i < typ.NumMethod(); i++ {
		m := typ.Method(i)
		if m.Type.NumOut() == 1 && m.Type.Out(0).Kind() == reflect.String && !covered[m.Name] {
			t.Errorf("links.Builder.%s is not checked against the routes", m.Name)
		}
	}
}

// Links that were handed out before keep working.
func TestOldLinkAddressesLeadToTheNewOnes(t *testing.T) {
	e, _ := pullsEnv(t)
	for old, want := range map[string]string{
		"/ui/x/shell/commit/" + pullShaA:                                    "/ui/x/shell/commits/" + pullShaA,
		"/ui/x/shell/commit/" + pullShaA[:7]:                                "/ui/x/shell/commits/" + pullShaA[:7],
		"/ui/x/shell/pulls/12/checkliste":                                   "/ui/x/shell/pulls/12?tab=checklist",
		"/ui/presets/repo/pr-ergebnis?pr=12&project=x%2Fshell":              "/ui/search?pr=12&preset=pr-ergebnis&project=" + url.QueryEscape(shellProject),
		"/ui/presets/me/fuer-mich":                                          "/ui/search?preset=fuer-mich",
		"/ui/presets/repo/seit?since=2026-11-01&project=gl.example%2Fa%2Fb": "/ui/search?preset=seit&project=gl.example%2Fa%2Fb&since=2026-11-01",
	} {
		if status, last := openLink(t, e.Member, e.Base, e.Base+old); status != http.StatusOK || last != want {
			t.Errorf("%s -> %d %s, want %s", old, status, last, want)
		}
	}
	if status, _ := openLink(t, e.Member, e.Base, e.Base+"/ui/x/hidden/commit/"+pullShaA); status == http.StatusOK {
		t.Error("the old address opens a project the viewer has no role in")
	}
}

// REQ-817: the short address of a task and the old addresses of knowledge and sessions
// lead to the project, also when it has no host.
func TestShortAddressesOfProjectsWithoutAHost(t *testing.T) {
	e, _ := listEnv(t)
	for project, base := range map[string]string{hostlessProject: "/ui/-/alpha/infra", oddProject: "/ui/~/ai~1~1opt~1assistant"} {
		makeProject(t, e, project)
		req := rqMake(t, e.St, rqSpec{Title: "r", Project: project})
		task := tpTask(t, e, project, req.Request.ID, humantask.CreateInput{Title: "Task without a host"})
		kn, err := e.St.InsertKnowledge(store.Knowledge{Type: "note", Title: "n", Body: "b", Scope: scope.Axes{Project: project}, Person: "alice", Confidence: "trusted"})
		if err != nil {
			t.Fatal(err)
		}
		sid, err := e.St.UpsertSession(store.Session{Harness: "claude-code", ExternalID: "s-" + project, AccountID: 1, Scope: scope.Axes{Project: project}})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := e.St.SessionByID(sid)
		if err != nil {
			t.Fatal(err)
		}
		for short, want := range map[string]string{
			"/ui/t/" + itoa(task.ID):        base + "/tasks/" + itoa(task.ID),
			"/ui/r/" + itoa(req.Request.ID): base + "/issues/" + itoa(req.Request.ID),
			"/ui/knowledge/" + itoa(kn):     base + "/knowledge/" + itoa(kn),
			"/ui/sessions/" + sess.PublicID: base + "/sessions/" + sess.PublicID,
		} {
			if status, last := openLink(t, e.Owner, e.Base, e.Base+short); status != http.StatusOK || last != want {
				t.Errorf("%s: %s -> %d %s, want %s", project, short, status, last, want)
			}
		}
		// Somebody without a role still learns nothing.
		if status, _ := openLink(t, e.Guest, e.Base, e.Base+"/ui/t/"+itoa(task.ID)); status != http.StatusNotFound {
			t.Errorf("%s: a guest without a role gets %d", project, status)
		}
	}
}

// PAIN-85: a guest invited into a project with an id like ai//opt/assistant lands on it.
func TestAGuestOfAnOddProjectOpensItAndEveryLinkInItsHead(t *testing.T) {
	e, _ := listEnv(t)
	makeProject(t, e, oddProject)
	if err := e.St.SetProjectRole("person:1", oddProject, "person:3", store.RoleGuest, false, store.RoleViaCLI); err != nil {
		t.Fatal(err)
	}
	status, page := fetchPage(t, e.Guest, e.Base+repoHref(oddProject))
	if status != http.StatusOK {
		t.Fatalf("the project answers %d", status)
	}
	_, crumb, _ := strings.Cut(page, `class="hcrumb"`)
	crumb, _, _ = strings.Cut(crumb, "</div>")
	for _, part := range strings.Split(crumb, `href="`)[1:] {
		href, _, _ := strings.Cut(part, `"`)
		if status, last := openLink(t, e.Guest, e.Base, e.Base+href); status != http.StatusOK {
			t.Errorf("breadcrumb %s answers %d at %s", href, status, last)
		}
	}
}
