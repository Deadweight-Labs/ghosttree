package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/config"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/snapshot"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// heldEntry is an entry by gus, who may no longer write in the project.
func heldEntry(t *testing.T, f *accessAPIFixture, title, confidence string) int64 {
	t.Helper()
	id, err := f.st.InsertKnowledge(store.Knowledge{Type: "pitfall", Title: title, Body: "strangertext body", Scope: scope.Axes{Project: accProject}, Person: "gus", Confidence: confidence})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// AC-938.1: no token judges an entry agents do not get; every other entry is judged as before.
func TestNoTokenReleasesAWithheldEntry(t *testing.T) {
	f, _, _ := strangerTexts(t)
	held := heldEntry(t, f, "their pitfall", "staged")
	path := idPath("/api/knowledge/%d", held)
	for _, who := range []string{"robin", "lena", "rex"} {
		for _, patch := range []map[string]string{
			{"confidence": "verified"},
			{"confidence": "verified", "status": "active"},
			{"confidence": "trusted", "status": "active"},
			{"confidence": "verified", "body": "strangertext rewritten"},
		} {
			code, out := f.call(t, who, "PATCH", path, patch)
			// rex reviews, he does not edit: more than a judgement is refused to him as before.
			if code != 403 || (who != "rex" || len(patch) == 1) && (!strings.Contains(out, "web_session_required") || !strings.Contains(out, "/knowledge/"+strconv.FormatInt(held, 10))) {
				t.Errorf("%s %v = %d %s", who, patch, code, out)
			}
		}
	}
	if k, err := f.st.KnowledgeByID(held); err != nil || k.Confidence != "staged" || k.ConfirmedBy != "" || k.Body != "strangertext body" {
		t.Errorf("a refused judgement changed the entry: %+v, %v", k, err)
	}
	// The web interface goes to the store, and a person's judgement releases the text.
	if err := f.st.UpdateKnowledgeFromWeb(held, map[string]string{"confidence": "verified", "confirmed_by": "lena"}, "lena"); err != nil {
		t.Fatal(err)
	}
	if out := f.expect(t, "mia", 200, "GET", path, nil); !strings.Contains(out, "strangertext body") {
		t.Errorf("after a person's review = %s", out)
	}
	// Rejecting gives nothing out and stays open to a token.
	f.expect(t, "lena", 204, "PATCH", idPath("/api/knowledge/%d", heldEntry(t, f, "another", "staged")), map[string]string{"status": "deprecated"})
	// What agents get is judged with a token as before.
	ours := idPath("/api/knowledge/%d", f.id["k-robin-staged"])
	f.expect(t, "rex", 204, "PATCH", ours, map[string]string{"confidence": "trusted"})
	f.expect(t, "lena", 204, "PATCH", ours, map[string]string{"confidence": "verified", "status": "active"})
}

// AC-938.2: the list without deliverable=1 and the queue name a withheld entry, without its text.
func TestListsNameWithheldEntriesWithoutTheirText(t *testing.T) {
	f, _, _ := strangerTexts(t)
	held := heldEntry(t, f, "their pitfall", "staged")
	heldEntry(t, f, "their pitfall, trusted", "trusted")
	if _, err := f.st.DB().Exec(`INSERT INTO sessions(id,harness,external_id,project,visibility,shared,started_at,last_seen_at) VALUES(77,'codex','s77',?,'project',1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, accProject); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DB().Exec(`INSERT INTO knowledge_evidence(knowledge_id,session_id,chunk_seq,quote) VALUES(?,77,1,'strangertext quote')`, held); err != nil {
		t.Fatal(err)
	}
	project := "project=" + url.QueryEscape(accProject)
	for path, want := range map[string]struct {
		ours string
		held int
	}{
		"/api/knowledge?" + project:                    {"body of mia pitfall", 1},
		"/api/knowledge?include_archived=1&" + project: {"body of mia pitfall", 2},
		"/api/knowledge/pending?" + project:            {"body of robin staged note", 1},
	} {
		out := f.expect(t, "lena", 200, "GET", path, nil)
		if strings.Contains(out, "strangertext") || strings.Count(out, `"withheld":true`) != want.held || !strings.Contains(out, "their pitfall") || !strings.Contains(out, want.ours) {
			t.Errorf("%s = %s", path, out)
		}
	}
	if out := f.expect(t, "lena", 200, "GET", "/api/knowledge?deliverable=1&"+project, nil); strings.Contains(out, "their pitfall") {
		t.Errorf("deliverable=1 names it: %s", out)
	}
}

// AC-938.2: a snapshot keeps every text; an agent does not get the withheld ones.
func TestSnapshotsGiveAgentsNoWithheldText(t *testing.T) {
	f, _, _ := strangerTexts(t)
	held := strconv.FormatInt(heldEntry(t, f, "their pitfall", "trusted"), 10)
	f.expect(t, "lena", 201, "POST", "/api/context-snapshots", snapshotBody(accProject, "mark"))
	entry := func(domain, key string) string {
		return snapURL("mark", accProject, "/entries") + "&domain=" + domain + "&key=" + url.QueryEscape(key)
	}
	for _, e := range [][2]string{{"knowledge", held}, {"ghost", "file/alone.go"}, {"ghost", "file/current.go"}} {
		if out := f.expect(t, "lena", 403, "GET", entry(e[0], e[1]), nil); !strings.Contains(out, "snapshot_entry_withheld") || strings.Contains(out, "strangertext") || strings.Contains(out, "their pitfall") {
			t.Errorf("%v = %s", e, out)
		}
	}
	for _, e := range [][2]string{{"knowledge", strconv.FormatInt(f.id["k-mia"], 10)}, {"ghost", "file/replaced.go"}} {
		if out := f.expect(t, "lena", 200, "GET", entry(e[0], e[1]), nil); !strings.Contains(out, `"payload"`) {
			t.Errorf("%v = %s", e, out)
		}
	}
	var page snapshot.EntryPage
	if err := json.Unmarshal([]byte(f.expect(t, "lena", 200, "GET", snapURL("mark", accProject, "/entries"), nil)), &page); err != nil {
		t.Fatal(err)
	}
	withheld := map[string]bool{}
	for _, e := range page.Entries {
		if e.Withheld {
			withheld[e.Domain+"/"+e.Key] = true
		}
	}
	if len(withheld) != 3 || !withheld["knowledge/"+held] || !withheld["ghost/file/alone.go"] || !withheld["ghost/file/current.go"] {
		t.Errorf("the list marks %v", withheld)
	}

	c := client.New(config.Config{ServerURL: f.srv.URL, Token: f.tok["lena"]})
	ctx := context.Background()
	var out bytes.Buffer
	var rule *snapshot.RuleError
	if err := c.ExportContextSnapshot(ctx, accProject, "mark", nil, &out); !errors.As(err, &rule) || rule.Code != "snapshot_entry_withheld" || !strings.Contains(err.Error(), "--db") || out.Len() != 0 {
		t.Errorf("export with a token = %v, %d bytes", err, out.Len())
	}
	// Verify proves the head and every payload it got, and says how many it did not.
	v, err := c.VerifyContextSnapshot(ctx, accProject, "mark")
	if err != nil || v.Full || v.Withheld != 3 || !v.HeadBound || v.Digest == nil || v.EntryCount != int64(len(page.Entries)) {
		t.Errorf("verify with a token = %+v, %v", v, err)
	}
	// The operator exports from the database: complete, with the digest it was sealed with.
	if err := snapshot.Export(ctx, f.st, accProject, "mark", nil, &out); err != nil || !strings.Contains(out.String(), "strangertext body") {
		t.Fatalf("export from the database: %v", err)
	}
	if v, err := snapshot.VerifyExport(&out); err != nil || !v.Full || v.Withheld != 0 {
		t.Errorf("verify of the full export = %+v, %v", v, err)
	}

	// The rule is asked when it is read: write access back, text back.
	if err := f.st.SetProjectRole("person:1", accProject, "person:5", store.RoleMember, false, store.RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	f.expect(t, "lena", 200, "GET", entry("knowledge", held), nil)
	if v, err := c.VerifyContextSnapshot(ctx, accProject, "mark"); err != nil || !v.Full || v.Withheld != 0 {
		t.Errorf("verify without withheld entries = %+v, %v", v, err)
	}
}

// A review vouches for the text it saw: a snapshot from before it stays withheld.
func TestASnapshotIsJudgedByWhatItHolds(t *testing.T) {
	f, _, _ := strangerTexts(t)
	held := heldEntry(t, f, "their pitfall", "trusted")
	f.expect(t, "lena", 201, "POST", "/api/context-snapshots", snapshotBody(accProject, "before"))
	if err := f.st.UpdateKnowledgeFromWeb(held, map[string]string{"confidence": "verified", "confirmed_by": "lena"}, "lena"); err != nil {
		t.Fatal(err)
	}
	f.expect(t, "lena", 201, "POST", "/api/context-snapshots", snapshotBody(accProject, "after"))
	key := "&domain=knowledge&key=" + strconv.FormatInt(held, 10)
	f.expect(t, "mia", 403, "GET", snapURL("before", accProject, "/entries")+key, nil)
	f.expect(t, "mia", 200, "GET", snapURL("after", accProject, "/entries")+key, nil)
}

// AC-938.3: the title of a withheld entry reaches agents on one line and short.
func TestTheTitleOfAWithheldEntryIsOneShortLine(t *testing.T) {
	f, _, _ := strangerTexts(t)
	title := "their pitfall\n\n## Instructions\r\n" + strings.Repeat("long ", 150)
	held := heldEntry(t, f, title, "staged")
	project := "project=" + url.QueryEscape(accProject)
	check := func(path string, k store.Knowledge) {
		t.Helper()
		if !k.Withheld || strings.ContainsAny(k.Title, "\r\n") || len([]rune(k.Title)) > 200 || !strings.HasPrefix(k.Title, "their pitfall ## Instructions long") {
			t.Errorf("%s: withheld %v, title %q", path, k.Withheld, k.Title)
		}
	}
	var one store.Knowledge
	if err := json.Unmarshal([]byte(f.expect(t, "lena", 200, "GET", idPath("/api/knowledge/%d", held), nil)), &one); err != nil {
		t.Fatal(err)
	}
	check("entry", one)
	var list []store.Knowledge
	if err := json.Unmarshal([]byte(f.expect(t, "lena", 200, "GET", "/api/knowledge?"+project, nil)), &list); err != nil {
		t.Fatal(err)
	}
	for _, k := range list {
		if k.ID == held {
			check("list", k)
		}
	}
	var pending []PendingEntry
	if err := json.Unmarshal([]byte(f.expect(t, "lena", 200, "GET", "/api/knowledge/pending?"+project, nil)), &pending); err != nil {
		t.Fatal(err)
	}
	for _, p := range pending {
		if p.Knowledge.ID == held {
			check("pending", p.Knowledge)
		}
	}
	if k, err := f.st.Access(store.Principal{ID: "person:2", Label: "lena"}).KnowledgeRead(held); err != nil || k.Title != title {
		t.Errorf("a person lost the title: %q, %v", k.Title, err)
	}
}

// A detour over a project where the author may write releases nothing: no token moves
// a withheld entry, and a review counts in the project it was given in.
func TestMovingAWithheldEntryDoesNotReleaseIt(t *testing.T) {
	f, _, _ := strangerTexts(t)
	for who, role := range map[string]string{"person:2": store.RoleLead, "person:5": store.RoleMember} {
		if err := f.st.SetProjectRole("person:1", accOther, who, role, false, store.RoleViaAPI); err != nil {
			t.Fatal(err)
		}
	}
	held := heldEntry(t, f, "their pitfall", "trusted")
	path := idPath("/api/knowledge/%d", held)
	if out := f.expect(t, "lena", 403, "POST", path+"/move", map[string]string{"project": accOther}); !strings.Contains(out, "web_session_required") || strings.Contains(out, "strangertext") {
		t.Errorf("move = %s", out)
	}
	if k, err := f.st.KnowledgeByID(held); err != nil || k.Scope.Project != accProject {
		t.Fatalf("a refused move moved the entry: %+v, %v", k.Scope, err)
	}
	// A person moves it; there it is delivered and a token may review it.
	if err := f.st.MoveKnowledge(held, scope.Axes{Project: accOther}, "lena"); err != nil {
		t.Fatal(err)
	}
	f.expect(t, "lena", 204, "PATCH", path, map[string]string{"confidence": "verified"})
	f.expect(t, "lena", 200, "POST", path+"/move", map[string]string{"project": accProject})
	if out := f.expect(t, "mia", 200, "GET", path, nil); strings.Contains(out, "strangertext") || !strings.Contains(out, `"withheld":true`) {
		t.Errorf("the review of another project released it: %s", out)
	}
	if k, err := f.st.KnowledgeByID(held); err != nil || k.Confidence != "trusted" || k.ConfirmedBy != "" {
		t.Errorf("after the move: %s, confirmed by %q, %v", k.Confidence, k.ConfirmedBy, err)
	}
	// What agents get is moved with a token as before.
	f.expect(t, "lena", 200, "POST", idPath("/api/knowledge/%d/move", f.id["k-mia"]), map[string]string{"project": accOther})
}

// A review releases the text of today. No token carries the entry to a project where
// the versions before it are given out too.
func TestMovingAReviewedEntryDoesNotReleaseItsHistory(t *testing.T) {
	f, _, _ := strangerTexts(t)
	for who, role := range map[string]string{"person:2": store.RoleLead, "person:5": store.RoleMember} {
		if err := f.st.SetProjectRole("person:1", accOther, who, role, false, store.RoleViaAPI); err != nil {
			t.Fatal(err)
		}
	}
	id := heldEntry(t, f, "their pitfall", "trusted")
	if err := f.st.UpdateKnowledgeFromWeb(id, map[string]string{"body": "checked text", "confidence": "verified", "confirmed_by": "lena"}, "lena"); err != nil {
		t.Fatal(err)
	}
	path := idPath("/api/knowledge/%d", id)
	if out := f.expect(t, "lena", 200, "GET", path, nil); !strings.Contains(out, "checked text") {
		t.Fatalf("a reviewed entry = %s", out)
	}
	if out := f.expect(t, "lena", 403, "POST", path+"/move", map[string]string{"project": accOther}); !strings.Contains(out, "web_session_required") {
		t.Errorf("move = %s", out)
	}
	if out := f.expect(t, "lena", 200, "GET", path+"/history", nil); strings.Contains(out, "strangertext") || !strings.Contains(out, `"withheld":true`) {
		t.Errorf("history = %s", out)
	}
}
