package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

const shareAPI = "/api/account/session-sharing"

func shareSessionOf(t *testing.T, f *accessAPIFixture, account int64, external, project string) int64 {
	t.Helper()
	id, err := f.st.UpsertSession(store.Session{Harness: "claude-code", ExternalID: external, AccountID: account, Scope: scope.Axes{Project: project}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func visibilityOf(t *testing.T, f *accessAPIFixture, id int64) string {
	t.Helper()
	s, err := f.st.SessionByID(id)
	if err != nil {
		t.Fatal(err)
	}
	return s.Visibility
}

func countOf(t *testing.T, out string) int {
	t.Helper()
	var m struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("answer %q: %v", out, err)
	}
	return m.Count
}

// The setting is the account's own, for a project it belongs to; a new session
// of that account is shared on arrival, nobody else's is.
func TestSessionShareDefaultSharesNewSessionsOfTheAccountOnly(t *testing.T) {
	f := accessAPI(t, true)
	if err := f.st.SetSessionShareDefault("person:3", accProject, true); err != nil {
		t.Fatal(err)
	}

	// A session arriving through the API for mia is shared; lena's is not.
	f.expect(t, "mia", 200, "POST", "/api/sessions", map[string]any{"harness": "claude-code", "external_id": "mia-new", "scope": map[string]string{"project": accProject}})
	f.expect(t, "lena", 200, "POST", "/api/sessions", map[string]any{"harness": "claude-code", "external_id": "lena-new", "scope": map[string]string{"project": accProject}})
	var miaVis, lenaVis string
	rows, err := f.st.DB().Query(`SELECT external_id, visibility, shared FROM sessions`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var ext, vis string
		var shared int
		if err := rows.Scan(&ext, &vis, &shared); err != nil {
			t.Fatal(err)
		}
		switch ext {
		case "mia-new":
			miaVis = vis
			if shared != 1 {
				t.Errorf("shared mirror of the new session = %d, want 1", shared)
			}
		case "lena-new":
			lenaVis = vis
		}
	}
	rows.Close()
	if miaVis != store.VisProject || lenaVis != store.VisPrivate {
		t.Errorf("visibility mia=%q lena=%q, want project and private", miaVis, lenaVis)
	}

	// Switching off leaves what is shared shared and keeps later ones private.
	f.expect(t, "mia", 200, "PUT", shareAPI, map[string]any{"project": accProject, "default": false})
	f.expect(t, "mia", 200, "POST", "/api/sessions", map[string]any{"harness": "claude-code", "external_id": "mia-later", "scope": map[string]string{"project": accProject}})
	var vis string
	_ = f.st.DB().QueryRow(`SELECT visibility FROM sessions WHERE external_id='mia-new'`).Scan(&vis)
	if vis != store.VisProject {
		t.Errorf("turning the setting off took back a shared session: %q", vis)
	}
	_ = f.st.DB().QueryRow(`SELECT visibility FROM sessions WHERE external_id='mia-later'`).Scan(&vis)
	if vis != store.VisPrivate {
		t.Errorf("a session after switching off = %q, want private", vis)
	}
}

func TestSessionShareBackfillTouchesOnlyOwnSessionsOfTheProject(t *testing.T) {
	f := accessAPI(t, true)
	own1 := shareSessionOf(t, f, 3, "mia-1", accProject)
	own2 := shareSessionOf(t, f, 3, "mia-2", accProject)
	alreadyGuests := shareSessionOf(t, f, 3, "mia-guests", accProject)
	if err := f.st.SetSessionVisibility(alreadyGuests, f.st.Access(store.Principal{ID: "person:3"}), store.VisGuests); err != nil {
		t.Fatal(err)
	}
	foreign := shareSessionOf(t, f, 2, "lena-1", accProject)
	noProject := shareSessionOf(t, f, 3, "mia-none", "")
	otherProject := shareSessionOf(t, f, 3, "mia-other", accOther)

	// The preview counts, changes nothing. (The fixture brings a session of mia's own: three.)
	out := f.expect(t, "mia", 200, "POST", shareAPI+"/backfill", map[string]any{"project": accProject})
	if n := countOf(t, out); n != 3 {
		t.Errorf("preview = %d, want 3: %s", n, out)
	}
	if v := visibilityOf(t, f, own1); v != store.VisPrivate {
		t.Errorf("the preview changed a session: %q", v)
	}

	// A token cannot share: that is for a web session (see the test below).
	f.expect(t, "mia", 403, "POST", shareAPI+"/backfill", map[string]any{"project": accProject, "confirm": true})
	if v := visibilityOf(t, f, own1); v != store.VisPrivate {
		t.Fatalf("a token shared a session: %q", v)
	}
	if n, err := f.st.ShareOwnSessions("person:3", accProject); err != nil || n != 3 {
		t.Errorf("shared = %d, %v, want 3", n, err)
	}
	for name, id := range map[string]int64{"own1": own1, "own2": own2} {
		if v := visibilityOf(t, f, id); v != store.VisProject {
			t.Errorf("%s = %q, want project", name, v)
		}
	}
	if v := visibilityOf(t, f, alreadyGuests); v != store.VisGuests {
		t.Errorf("a session shared with guests was changed to %q", v)
	}
	for name, id := range map[string]int64{"foreign": foreign, "no project": noProject, "other project": otherProject} {
		if v := visibilityOf(t, f, id); v != store.VisPrivate {
			t.Errorf("%s = %q, want private", name, v)
		}
	}
	// Each change is audited like a single share, and a second run finds nothing.
	var events int
	_ = f.st.DB().QueryRow(`SELECT COUNT(*) FROM session_share_events WHERE new_level='project' AND actor='person:3'`).Scan(&events)
	if events != 3 {
		t.Errorf("audit events = %d, want 3", events)
	}
	if n := countOf(t, f.expect(t, "mia", 200, "POST", shareAPI+"/backfill", map[string]any{"project": accProject})); n != 0 {
		t.Errorf("second preview counts %d", n)
	}
}

func TestSessionShareRights(t *testing.T) {
	f := accessAPI(t, true)
	other := shareSessionOf(t, f, 3, "mia-other", accOther)
	// Nobody outside the project learns anything: not a member of the org, or
	// not a member of that project, the answer is the one for a project that does not exist.
	for _, who := range []string{"nora", "mia"} {
		proj := accProject
		if who == "mia" {
			proj = accOther
		}
		f.expect(t, who, 404, "PUT", shareAPI, map[string]any{"project": proj, "default": false})
		f.expect(t, who, 404, "POST", shareAPI+"/backfill", map[string]any{"project": proj})
		f.expect(t, who, 403, "PUT", shareAPI, map[string]any{"project": proj, "default": true})
		f.expect(t, who, 403, "POST", shareAPI+"/backfill", map[string]any{"project": proj, "confirm": true})
	}
	if f.st.SessionShareDefault("person:3", accOther) {
		t.Error("a refused request set the setting")
	}
	if v := visibilityOf(t, f, other); v != store.VisPrivate {
		t.Errorf("a refused backfill shared a session: %q", v)
	}
	f.expect(t, "mia", 400, "PUT", shareAPI, map[string]any{"project": "not a remote", "default": false})
	// A guest of the project may switch off their own setting.
	f.expect(t, "gus", 200, "PUT", shareAPI, map[string]any{"project": accProject, "default": false})
	// The list shows the caller's projects only.
	out := f.expect(t, "mia", 200, "GET", shareAPI, nil)
	if strings.Contains(out, accOther) {
		t.Errorf("the list shows a project mia is not a member of: %s", out)
	}
	// Without a token, nothing.
	f.tok["nobody"] = ""
	f.expect(t, "nobody", 401, "GET", shareAPI, nil)
}

// A token bound to one project and to reading (the gardener's) reaches none of it.
func TestSessionShareIsClosedToTheGardenersReadToken(t *testing.T) {
	f := gardenerAPI(t)
	gs := store.DefaultGardenSettings(1)
	gs.Enabled, gs.Repos = true, []string{accProject}
	if err := f.st.SetGardenSettings("person:1", gs); err != nil {
		t.Fatal(err)
	}
	out := f.expect(t, "gardener", 201, "POST", "/api/garden/session-token", map[string]string{"project": accProject})
	if f.tok["session"] = extractToken(out); f.tok["session"] == "" {
		t.Fatalf("answer: %s", out)
	}
	f.expect(t, "session", 403, "GET", shareAPI, nil)
	f.expect(t, "session", 403, "PUT", shareAPI, map[string]any{"project": accProject, "default": true})
	f.expect(t, "session", 403, "POST", shareAPI+"/backfill", map[string]any{"project": accProject, "confirm": true})
	if f.st.SessionShareDefault("person:7", accProject) {
		t.Error("the gardener's session token set the setting")
	}
}

// A session that its owner made private again stays private; one that is
// assigned to the project for the first time is shared.
func TestSessionShareDefaultAppliesOnArrivalNotOnEveryUpload(t *testing.T) {
	f := accessAPI(t, true)
	if err := f.st.SetSessionShareDefault("person:3", accProject, true); err != nil {
		t.Fatal(err)
	}
	id := shareSessionOf(t, f, 3, "mia-x", accProject)
	if v := visibilityOf(t, f, id); v != store.VisProject {
		t.Fatalf("new session = %q", v)
	}
	if err := f.st.SetSessionVisibility(id, f.st.Access(store.Principal{ID: "person:3"}), store.VisPrivate); err != nil {
		t.Fatal(err)
	}
	shareSessionOf(t, f, 3, "mia-x", accProject) // the collector uploads again
	if v := visibilityOf(t, f, id); v != store.VisPrivate {
		t.Errorf("a re-upload shared a session the owner made private: %q", v)
	}
	// First assignment to the project.
	loose := shareSessionOf(t, f, 3, "mia-y", "")
	if v := visibilityOf(t, f, loose); v != store.VisPrivate {
		t.Fatalf("a session without a project = %q", v)
	}
	shareSessionOf(t, f, 3, "mia-y", accProject)
	if v := visibilityOf(t, f, loose); v != store.VisProject {
		t.Errorf("a session assigned to the project = %q, want project", v)
	}
}

// REQ-833: a token (what an agent holds) cannot switch sharing on or share
// existing sessions, however the call is made; off, the count and the list stay
// open. Only a web session passes, which the web pages use through the store.
func TestSessionShareOnAndBackfillNeedAWebSession(t *testing.T) {
	f := accessAPI(t, true)
	own := shareSessionOf(t, f, 3, "mia-tok", accProject)
	body := map[string]any{"project": accProject, "default": true}
	out := f.expect(t, "mia", 403, "PUT", shareAPI, body)
	if !strings.Contains(out, "web_session_required") || !strings.Contains(out, "web page") {
		t.Errorf("the refusal does not point to the web page: %s", out)
	}
	f.expect(t, "mia", 403, "POST", shareAPI+"/backfill", map[string]any{"project": accProject, "confirm": true})
	if f.st.SessionShareDefault("person:3", accProject) || visibilityOf(t, f, own) != store.VisPrivate {
		t.Fatal("a token changed something")
	}
	// Open to tokens: the count, the list, and off.
	f.expect(t, "mia", 200, "POST", shareAPI+"/backfill", map[string]any{"project": accProject})
	f.expect(t, "mia", 200, "GET", shareAPI, nil)
	f.expect(t, "mia", 200, "PUT", shareAPI, map[string]any{"project": accProject, "default": false})

	// A web session passes.
	a := newAPI(f.st)
	call := func(handler func(http.ResponseWriter, *http.Request), payload string) int {
		r := httptest.NewRequest("POST", shareAPI, strings.NewReader(payload))
		r = r.WithContext(context.WithValue(r.Context(), personKey{}, store.Principal{ID: "person:3", Label: "mia", TokenKind: store.WebSessionKind}))
		w := httptest.NewRecorder()
		handler(w, r)
		return w.Code
	}
	if code := call(a.sessionShareSet, `{"project":"`+accProject+`","default":true}`); code != 200 || !f.st.SessionShareDefault("person:3", accProject) {
		t.Errorf("web session switch on = %d", code)
	}
	if code := call(a.sessionShareBackfill, `{"project":"`+accProject+`","confirm":true}`); code != 200 || visibilityOf(t, f, own) != store.VisProject {
		t.Errorf("web session backfill = %d", code)
	}
}
