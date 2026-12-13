package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// privateProposal makes a run of the project with a staged proposal that was
// taken from the private session of an account (REQ-833, AC-833.10).
func privateProposal(t *testing.T, f *accessAPIFixture, owner int64, title string) int64 {
	t.Helper()
	if _, err := f.st.SetWorkflowTriggerAsOperator(store.WorkflowTrigger{Project: accProject, Workflow: "ghosttree/echo", EventKind: store.EventIdeaCreated, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.st.RecordWorkflowEvent(store.WorkflowEventInput{Kind: store.EventIdeaCreated, Project: accProject, SubjectKind: "idea", SubjectID: "1",
		Origin: store.EventOrigin{Kind: store.OriginHuman, Person: "robin"}, DedupeKey: "idea.created:" + accProject + ":" + title}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DispatchWorkflowEvents(10); err != nil {
		t.Fatal(err)
	}
	run, _, ok, err := f.st.ClaimWorkflowRun()
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	note, err := f.st.InsertKnowledge(store.Knowledge{Type: "note", Title: "[Workflow] Idee? " + title, Body: "Belege:\n> " + title, Scope: scope.Axes{Project: accProject},
		Confidence: "staged", Status: "active", Origin: "distilled", Person: "robin", Harness: "workflow", SessionRef: store.WorkflowRunRefPrefix + strconv.FormatInt(run.ID, 10), AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.RecordWorkflowResult(store.WorkflowResult{RunID: run.ID, Project: accProject, Kind: "idea", State: store.ResultProposed, NoteID: note, Owner: owner}); err != nil {
		t.Fatal(err)
	}
	return note
}

// A proposal from somebody's private session does not show in the API for
// anyone else, not as an entry, in the list or among the entries waiting for
// review; its owner reads it, and so does everybody once it was released.
func TestAProposalFromAPrivateSessionIsInvisibleInTheAPIToEveryoneButItsOwner(t *testing.T) {
	f := accessAPI(t, true)
	const title = "Gehaltsliste im Reiter"
	note := privateProposal(t, f, 3, title)
	path := "/api/knowledge/" + strconv.FormatInt(note, 10)

	for _, who := range []string{"robin", "lena", "rex"} {
		f.expect(t, who, 404, "GET", path, nil)
		for _, list := range []string{"/api/knowledge?project=" + accProject, "/api/knowledge/pending?project=" + accProject, "/api/knowledge?project=" + accProject + "&q=Gehaltsliste"} {
			if out := f.expect(t, who, 200, "GET", list, nil); strings.Contains(out, title) {
				t.Errorf("%s reads the private proposal in %s: %s", who, list, out)
			}
		}
	}
	if out := f.expect(t, "mia", 200, "GET", path, nil); !strings.Contains(out, title) {
		t.Fatalf("the owner does not read it: %s", out)
	}
	// Released by its owner it is everybody's.
	res, err := f.st.WorkflowResultOfNote(note)
	if err != nil || res.Owner != 3 {
		t.Fatalf("result: %+v %v", res, err)
	}
	if err := f.st.ReleaseWorkflowResult(res.ID); err != nil {
		t.Fatal(err)
	}
	if out := f.expect(t, "lena", 200, "GET", path, nil); !strings.Contains(out, title) {
		t.Fatalf("a released proposal: %s", out)
	}
}

// The setting of an organization (REQ-833, AC-833.10): only an owner, only
// from a web session, with the number it shares; it reaches the sessions there
// are and the ones that come, and switching off takes nothing back.
func TestOrgSessionShareIsTheOwnersAndNeedsAWebSession(t *testing.T) {
	f := accessAPI(t, true)
	const api = "/api/account/org-session-sharing"
	old := shareSessionOf(t, f, 3, "mia-old", accProject)
	other := shareSessionOf(t, f, 2, "lena-old", accProject)
	outside := shareSessionOf(t, f, 3, "mia-loose", "")
	elsewhere := shareSessionOf(t, f, 3, "mia-elsewhere", "github.com/not/ours")

	// A token reads nothing about it unless its account owns the organization, and changes nothing.
	f.expect(t, "mia", 403, "GET", api+"?org=alpha", nil)
	out := f.expect(t, "robin", 200, "GET", api+"?org=alpha", nil)
	if !strings.Contains(out, `"on":false`) || !strings.Contains(out, `"private":`) {
		t.Fatalf("state: %s", out)
	}
	var state struct{ Private int }
	if err := json.Unmarshal([]byte(out), &state); err != nil || state.Private < 2 {
		t.Fatalf("private sessions: %s %v", out, err)
	}
	body := map[string]any{"org": "alpha", "default": true, "confirm": state.Private}
	if out := f.expect(t, "robin", 403, "PUT", api, body); !strings.Contains(out, "web_session_required") {
		t.Errorf("a token of the owner: %s", out)
	}
	f.expect(t, "mia", 403, "PUT", api, body)
	if visibilityOf(t, f, old) != store.VisPrivate {
		t.Fatal("a token shared a session")
	}

	a := newAPI(f.st)
	call := func(who, payload string) (int, string) {
		r := httptest.NewRequest("PUT", api, strings.NewReader(payload))
		r = r.WithContext(context.WithValue(r.Context(), personKey{}, store.Principal{ID: who, Label: who, TokenKind: store.WebSessionKind}))
		w := httptest.NewRecorder()
		a.orgSessionShareSet(w, r)
		return w.Code, w.Body.String()
	}
	// A member and a lead, even in a web session, are no owners of the organization.
	if code, _ := call("person:3", `{"org":"alpha","default":true,"confirm":0}`); code != http.StatusForbidden {
		t.Errorf("a member in a web session: %d", code)
	}
	if code, _ := call("person:2", `{"org":"alpha","default":true,"confirm":0}`); code != http.StatusForbidden {
		t.Errorf("a lead in a web session: %d", code)
	}
	// The owner confirms the number they read; another number is a conflict.
	if code, out := call("person:1", `{"org":"alpha","default":true,"confirm":`+strconv.Itoa(state.Private+1)+`}`); code != http.StatusConflict || !strings.Contains(out, "confirm_count") {
		t.Errorf("a wrong number: %d %s", code, out)
	}
	if visibilityOf(t, f, old) != store.VisPrivate {
		t.Fatal("a refused request shared a session")
	}
	code, out := call("person:1", `{"org":"alpha","default":true,"confirm":`+strconv.Itoa(state.Private)+`}`)
	if code != http.StatusOK || !strings.Contains(out, `"count":`+strconv.Itoa(state.Private)) {
		t.Fatalf("switch on: %d %s", code, out)
	}
	// Old sessions of the organization's projects, of every member, are shared; others are not.
	for name, id := range map[string]int64{"old": old, "other member": other} {
		if v := visibilityOf(t, f, id); v != store.VisProject {
			t.Errorf("%s = %q, want project", name, v)
		}
	}
	for name, id := range map[string]int64{"no project": outside, "other project": elsewhere} {
		if v := visibilityOf(t, f, id); v != store.VisPrivate {
			t.Errorf("%s = %q, want private", name, v)
		}
	}
	// New ones are shared on arrival.
	fresh := shareSessionOf(t, f, 4, "rex-new", accProject)
	if v := visibilityOf(t, f, fresh); v != store.VisProject {
		t.Errorf("a new session = %q, want project", v)
	}
	// Switching off takes nothing back, and later sessions stay private.
	if code, _ := call("person:1", `{"org":"alpha","default":false}`); code != http.StatusOK {
		t.Fatalf("switch off: %d", code)
	}
	if v := visibilityOf(t, f, old); v != store.VisProject {
		t.Errorf("switching off took a session back: %q", v)
	}
	if v := visibilityOf(t, f, shareSessionOf(t, f, 4, "rex-later", accProject)); v != store.VisPrivate {
		t.Errorf("a session after switching off = %q, want private", v)
	}
}

// A proposal from a private session that its owner rejects (or that an
// automatic approval was taken back from) stays the owner's: only an
// acceptance or a release shows it to the others.
func TestARejectedPrivateProposalStaysItsOwners(t *testing.T) {
	f := accessAPI(t, true)
	const title = "Wunsch aus der privaten Session"
	note := privateProposal(t, f, 3, title)
	path := "/api/knowledge/" + strconv.FormatInt(note, 10)
	res, err := f.st.WorkflowResultOfNote(note)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SettleWorkflowResult(res.ID, store.ResultProposed, store.ResultRejected, "", 3); err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpdateKnowledgeFromWeb(note, map[string]string{"status": "deprecated"}, "mia"); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.WorkflowResultByID(res.ID); got.Owner != 3 || got.State != store.ResultRejected {
		t.Fatalf("after the rejection: %+v", got)
	}
	if owner := f.st.WorkflowNoteOwner(note); owner != 3 {
		t.Errorf("the owner of a rejected proposal's note: %d", owner)
	}
	for _, who := range []string{"robin", "lena", "rex"} {
		if out := f.expect(t, who, 404, "GET", path, nil); strings.Contains(out, title) {
			t.Errorf("%s reads a rejected private proposal: %s", who, out)
		}
		if out := f.expect(t, who, 200, "GET", "/api/knowledge?project="+accProject+"&status=all", nil); strings.Contains(out, title) {
			t.Errorf("%s finds a rejected private proposal in the list: %s", who, out)
		}
	}
}
