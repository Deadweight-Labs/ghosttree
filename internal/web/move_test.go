package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func TestKnowledgeMoveFormMovesToProjectMachineAndGlobal(t *testing.T) {
	e := seedSessions(t)
	id := knInsert(t, e.St, store.Knowledge{Title: "Misfiled pitfall", Type: "pitfall"})
	path := "/ui/knowledge/" + strconv.FormatInt(id, 10)
	move := func(c *http.Client, form url.Values) *http.Response {
		return knPost(t, c, e.Base, path, path+"/move", form)
	}

	// The form is there for those who may edit, and offers where they may write.
	_, page := fetchPage(t, e.Owner, e.Base+path)
	for _, want := range []string{`action="` + path + `/move"`, `name="project"`, `name="machine"`, shellHiddenProject} {
		if !strings.Contains(page, want) {
			t.Errorf("owner page lacks %q", want)
		}
	}
	if _, member := fetchPage(t, e.Member, e.Base+path); strings.Contains(member, path+"/move") {
		t.Error("a member who may not edit sees the move form")
	}

	if resp := move(e.Owner, url.Values{"project": {shellHiddenProject}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("project move = %d", resp.StatusCode)
	}
	if k, _ := e.St.KnowledgeByID(id); k.Scope.Project != shellHiddenProject {
		t.Fatalf("scope = %+v", k.Scope)
	}
	if resp := move(e.Owner, url.Values{"machine": {"Media-VM"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("machine move = %d", resp.StatusCode)
	}
	if k, _ := e.St.KnowledgeByID(id); k.Scope.Project != "" || k.Scope.Machine != "media-vm" {
		t.Fatalf("scope = %+v", k.Scope)
	}
	if resp := move(e.Owner, url.Values{"project": {""}, "machine": {""}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("global move = %d", resp.StatusCode)
	}
	if k, _ := e.St.KnowledgeByID(id); !k.Scope.IsGlobal() {
		t.Fatalf("scope = %+v", k.Scope)
	}
	// Refusals: both targets, nothing to change, unknown project, no right.
	// The machine field comes prefilled: a chosen project wins instead of a 400.
	if resp := move(e.Owner, url.Values{"project": {shellProject}, "machine": {"media-vm"}}); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("project and prefilled machine = %d", resp.StatusCode)
	}
	if k, _ := e.St.KnowledgeByID(id); k.Scope.Project != shellProject || k.Scope.Machine != "" {
		t.Errorf("the project did not win: %+v", k.Scope)
	}
	if resp := move(e.Owner, url.Values{}); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("back to global = %d", resp.StatusCode)
	}
	if resp := move(e.Owner, url.Values{}); resp.StatusCode != http.StatusConflict {
		t.Errorf("global to global = %d", resp.StatusCode)
	}
	if resp := move(e.Owner, url.Values{"project": {"github.com/nobody/x"}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown project = %d", resp.StatusCode)
	}
	// The entry is global by now, so it belongs to its author alone: a member does not
	// even get the page, and takes her token from the list.
	if resp := knPost(t, e.Member, e.Base, "/ui/knowledge", path+"/move", url.Values{"project": {shellProject}}); resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
		t.Errorf("member move = %d", resp.StatusCode)
	}
	// The log says who moved it where.
	_, page = fetchPage(t, e.Owner, e.Base+path)
	for _, want := range []string{"Moves", shellProject + " → " + shellHiddenProject, "global"} {
		if !strings.Contains(page, want) {
			t.Errorf("the entry page lacks %q in its move log", want)
		}
	}
}

func TestRequestMoveFormMovesAndLogs(t *testing.T) {
	e := seedSessions(t)
	d := rqMake(t, e.St, rqSpec{Title: "Misfiled request"})
	id := d.Request.ID
	_, page := fetchPage(t, e.Owner, e.Base+rqPath(id, ""))
	for _, want := range []string{`action="` + rqPath(id, "/move") + `"`, `name="project"`, shellHiddenProject} {
		if !strings.Contains(page, want) {
			t.Errorf("owner page lacks %q", want)
		}
	}
	if resp := rqPost(t, e.shellEnv, e.Member, id, "/move", url.Values{"project": {shellProject}, "reason": {"x"}}); resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
		t.Errorf("member move = %d", resp.StatusCode)
	}
	if resp := rqPost(t, e.shellEnv, e.Owner, id, "/move", url.Values{"project": {shellHiddenProject}}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a move without a reason = %d", resp.StatusCode)
	}
	if resp := rqPost(t, e.shellEnv, e.Owner, id, "/move", url.Values{"project": {"github.com/nobody/x"}, "reason": {"x"}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown project = %d", resp.StatusCode)
	}
	resp := rqPost(t, e.shellEnv, e.Owner, id, "/move", url.Values{"project": {shellHiddenProject}, "reason": {"it is about the other repo"}})
	if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "done=moved") {
		t.Fatalf("move = %d -> %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	got, _ := e.St.RequestByID(id)
	if got.Request.Scope.Project != shellHiddenProject {
		t.Fatalf("project = %q", got.Request.Scope.Project)
	}
	if resp := rqPost(t, e.shellEnv, e.Owner, id, "/move", url.Values{"project": {shellHiddenProject}, "reason": {"again"}}); resp.StatusCode != http.StatusConflict {
		t.Errorf("a move to where it is = %d", resp.StatusCode)
	}
	_, page = fetchPage(t, e.Owner, e.Base+resp.Header.Get("Location"))
	for _, want := range []string{"Moved", shellProject + " → " + shellHiddenProject} {
		if !strings.Contains(page, want) {
			t.Errorf("the activity log lacks %q", want)
		}
	}
}

// An entry with project AND machine: the form preselects its project, so submitting
// it unchanged must not drop the machine; moving it to another project does.
func TestKnowledgeMoveFormKeepsTheMachineOfAProjectEntry(t *testing.T) {
	e := seedSessions(t)
	id := knInsert(t, e.St, store.Knowledge{Title: "Deploy on build-1", Type: "pitfall", Scope: scope.Axes{Project: shellProject, Machine: "build-1"}})
	path := "/ui/knowledge/" + strconv.FormatInt(id, 10)
	move := func(form url.Values) *http.Response {
		return knPost(t, e.Owner, e.Base, path, path+"/move", form)
	}
	if resp := move(url.Values{"project": {shellProject}, "machine": {"build-1"}}); resp.StatusCode != http.StatusConflict {
		t.Errorf("the unchanged form = %d, want nothing to change", resp.StatusCode)
	}
	if k, _ := e.St.KnowledgeByID(id); k.Scope.Project != shellProject || k.Scope.Machine != "build-1" {
		t.Fatalf("the unchanged form changed the scope: %+v", k.Scope)
	}
	if resp := move(url.Values{"project": {shellHiddenProject}, "machine": {"build-1"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("move to another project = %d", resp.StatusCode)
	}
	if k, _ := e.St.KnowledgeByID(id); k.Scope.Project != shellHiddenProject || k.Scope.Machine != "" {
		t.Errorf("scope after the move = %+v", k.Scope)
	}
}

// Moving releases an entry agents do not get as much as approving it does. An agent
// can fetch itself a session from a one-time link, so that needs a sign-in with
// proof; other entries it moves as before.
func TestALinkSessionDoesNotMoveAWithheldEntry(t *testing.T) {
	e := seedSessions(t)
	if _, err := e.St.AddAccount("gone", "", false); err != nil {
		t.Fatal(err)
	}
	held := knInsert(t, e.St, store.Knowledge{Title: "held", Person: "gone"})
	reviewed := knInsert(t, e.St, store.Knowledge{Title: "reviewed", Person: "gone", Confidence: "verified", ConfirmedBy: "alice"})
	open := knInsert(t, e.St, store.Knowledge{Title: "open"})
	_, info, err := e.St.CreateDeviceToken("person:1", "laptop")
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := e.St.IssueWebLoginLink("person:1", info.ID, "laptop")
	if err != nil {
		t.Fatal(err)
	}
	link := browser(t)
	sameOriginPostForm(t, link, e.Base+"/ui/login/code", url.Values{"code": {code}}).Body.Close()
	// The link an owner makes for a member signs in as a person, and is a link all the same.
	if err := e.St.SetProjectRole("person:1", shellHiddenProject, "person:4", store.RoleLead, false, store.RoleViaCLI); err != nil {
		t.Fatal(err)
	}
	orgs, err := e.St.ListOrgs("person:1")
	if err != nil || len(orgs) == 0 {
		t.Fatalf("orgs: %v %v", orgs, err)
	}
	issued, _, err := e.St.IssueMemberLoginLink("person:1", orgs[0].ID, "person:4")
	if err != nil {
		t.Fatal(err)
	}
	ownerLink := browser(t)
	sameOriginPostForm(t, ownerLink, e.Base+"/ui/login/code", url.Values{"code": {issued}}).Body.Close()
	for _, c := range []struct {
		name   string
		client *http.Client
		id     int64
		want   int
	}{
		{"link, held", link, held, http.StatusForbidden},
		{"link, only reviewed", link, reviewed, http.StatusForbidden},
		{"owner's link, held", ownerLink, held, http.StatusForbidden},
		{"owner's link, only reviewed", ownerLink, reviewed, http.StatusForbidden},
		{"link, open", link, open, http.StatusSeeOther},
		{"signed in, held", e.Owner, held, http.StatusSeeOther},
	} {
		path := "/ui/knowledge/" + strconv.FormatInt(c.id, 10)
		resp := knPost(t, c.client, e.Base, path, path+"/move", url.Values{"project": {shellHiddenProject}})
		resp.Body.Close()
		k, _ := e.St.KnowledgeByID(c.id)
		if resp.StatusCode != c.want || (k.Scope.Project == shellHiddenProject) != (c.want == http.StatusSeeOther) {
			t.Errorf("%s: %d in %s, want %d", c.name, resp.StatusCode, k.Scope.Project, c.want)
		}
	}
}
