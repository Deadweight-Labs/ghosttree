package server

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	"github.com/Deadweight-Labs/ghosttree/internal/ghost"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// strangerTexts: descriptions and features by gus while he was a member, next to
// mia's. Gus is a guest again: he may no longer write.
func strangerTexts(t *testing.T) (f *accessAPIFixture, theirs, ours int64) {
	t.Helper()
	f = accessAPI(t, true)
	role := func(r string) {
		if err := f.st.SetProjectRole("person:1", accProject, "person:5", r, false, store.RoleViaAPI); err != nil {
			t.Fatal(err)
		}
	}
	role(store.RoleMember)
	put := func(path, text, person string) {
		if _, err := f.st.PutGhostFile(store.GhostFile{Project: accProject, Path: path, Kind: "file", Description: text, Person: person}); err != nil {
			t.Fatal(err)
		}
	}
	put("alone.go", "strangertext alone", "gus")
	put("replaced.go", "strangertext replaced", "gus")
	put("replaced.go", "membertext one", "mia")
	put("replaced.go", "membertext two", "mia")
	put("current.go", "membertext old", "mia")
	put("current.go", "strangertext now", "gus")
	make := func(id, who, name string) int64 {
		x, err := f.st.Access(store.Principal{ID: id, Label: who}).CreateFeature(store.CreateFeatureInput{Project: accProject,
			Content: feature.Patch{Name: &name, Summary: &name}, Actor: feature.Actor{AccountID: map[string]int64{"gus": 5, "mia": 3}[who], Person: who}})
		if err != nil {
			t.Fatal(err)
		}
		return x.ID
	}
	theirs, ours = make("person:5", "gus", "strangertext feature"), make("person:3", "mia", "membertext feature")
	role(store.RoleGuest)
	return f, theirs, ours
}

func TestReadPathsOfAgentsKeepTheDeliveryRule(t *testing.T) {
	f, theirs, ours := strangerTexts(t)
	project := "project=" + url.QueryEscape(accProject)
	for _, path := range []string{
		"/api/ghosts/tree?" + project,
		"/api/ghosts/history?path=replaced.go&" + project,
		"/api/ghosts/history?path=replaced.go&chain=1&" + project,
		"/api/ghosts/history?path=current.go&chain=1&" + project,
		"/api/features?state=all&" + project,
		"/api/features/export?" + project,
		"/api/search?q=" + url.QueryEscape("is:feature") + "&" + project,
	} {
		out := f.expect(t, "lena", 200, "GET", path, nil)
		if strings.Contains(out, "strangertext") || !strings.Contains(out, "membertext") {
			t.Errorf("%s = %s", path, out)
		}
	}
	if out := f.expect(t, "lena", 200, "GET", "/api/ghosts/history?path=replaced.go&count=1&"+project, nil); !strings.Contains(out, `"count":1`) {
		t.Errorf("the count names versions an agent does not get: %s", out)
	}
	// limit counts what is left, the current version on top of it.
	if out := f.expect(t, "lena", 200, "GET", "/api/ghosts/history?path=replaced.go&chain=1&limit=1&"+project, nil); strings.Count(out, "membertext") != 2 {
		t.Errorf("chain with limit 1 = %s", out)
	}
	for _, sub := range []string{"", "/versions?full=1", "/version"} {
		if out := f.expect(t, "lena", 403, "GET", idPath("/api/features/%d", theirs)+sub, nil); !strings.Contains(out, "not_delivered") || strings.Contains(out, "strangertext") {
			t.Errorf("feature%s = %s", sub, out)
		}
		f.expect(t, "lena", 200, "GET", idPath("/api/features/%d", ours)+sub, nil)
	}
	if out := f.expect(t, "lena", 200, "POST", idPath("/api/features/%d/state", theirs), map[string]string{"state": "retired", "reason": "gone"}); strings.Contains(out, "strangertext") {
		t.Errorf("the answer to a change carries the text: %s", out)
	}
	if out := f.expect(t, "lena", 200, "GET", "/api/ghosts/archive-candidate?path=alone.go&"+project, nil); strings.Contains(out, "strangertext") {
		t.Errorf("archive candidate = %s", out)
	}
	// Whoever may read still reads: the store the web interface asks keeps everything.
	pa := f.st.Access(store.Principal{ID: "person:2", Label: "lena"})
	if list, err := pa.SearchFeatures(feature.Filter{Project: accProject, State: "all"}); err != nil || len(list) != 2 {
		t.Errorf("features for a person = %d, %v", len(list), err)
	}
}

// Answers that carry the text of a feature or an entry along with something else
// leave it out too; number and title stay.
func TestAnswersThatEmbedATextKeepTheDeliveryRule(t *testing.T) {
	f, theirs, ours := strangerTexts(t)
	project := "project=" + url.QueryEscape(accProject)
	lena := f.st.Access(store.Principal{ID: "person:2", Label: "lena"})
	secret := "strangertext behavior"
	if _, _, err := lena.UpdateFeature(theirs, store.UpdateFeatureInput{Patch: feature.Patch{Behavior: &secret, Summary: &secret}, Message: "strangertext message", Actor: feature.Actor{AccountID: 5, Person: "gus"}}); err != nil {
		t.Fatal(err)
	}
	i, err := lena.CreateIdea(store.CreateIdeaInput{Project: accProject, Title: "an idea", Actor: store.IdeaActorFor(store.Principal{ID: "person:2", Label: "lena"}, "")})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{theirs, ours} {
		if _, err := lena.LinkIdeaFeature(i.ID, id, "lena"); err != nil {
			t.Fatal(err)
		}
	}
	out := f.expect(t, "lena", 200, "GET", idPath("/api/ideas/%d/workshop", i.ID), nil)
	if strings.Contains(out, secret) || !strings.Contains(out, `"withheld":true`) || strings.Count(out, `"withheld"`) != 1 || !strings.Contains(out, "strangertext feature") {
		t.Errorf("workshop = %s", out)
	}
	if list, err := lena.IdeaAffects(i.ID); err != nil || len(list) != 2 || list[0].Current.Behavior+list[1].Current.Behavior != secret {
		t.Errorf("the web interface lost the text: %+v, %v", list, err)
	}
	if out := f.expect(t, "lena", 200, "GET", idPath("/api/refs?ref=FEAT-%d", theirs)+"&"+project, nil); strings.Contains(out, secret) || !strings.Contains(out, "strangertext feature") {
		t.Errorf("refs = %s", out)
	}
	// Nothing changed: the answer is about the stranger's own version.
	out = f.expect(t, "lena", 200, "POST", idPath("/api/features/%d/versions", theirs), map[string]any{"behavior": secret})
	if strings.Contains(out, "strangertext") || !strings.Contains(out, `"unchanged":true`) || !strings.Contains(out, `"revision":2`) {
		t.Errorf("the answer to an unchanged version = %s", out)
	}
	out = f.expect(t, "lena", 200, "POST", idPath("/api/features/%d/versions", theirs), map[string]any{"limits": "lena's limits"})
	if strings.Contains(out, "strangertext") || !strings.Contains(out, `"revision":3`) {
		t.Errorf("the answer to a new version = %s", out)
	}
	if _, err := lena.SetFeatureState(theirs, "retired", "strangertext reason"); err != nil {
		t.Fatal(err)
	}
	if out := f.expect(t, "lena", 200, "POST", idPath("/api/features/%d/links", theirs), map[string]any{"kind": "idea", "ref": i.ID, "rel": "origin"}); strings.Contains(out, "strangertext") {
		t.Errorf("the answer to a link = %s", out)
	}

	id, err := f.st.InsertKnowledge(store.Knowledge{Type: "pitfall", Title: "their pitfall", Body: "strangertext body", Scope: scope.Axes{Project: accProject}, Person: "gus", Confidence: "trusted"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRegressionCover(id, "uncovered", ""); err != nil {
		t.Fatal(err)
	}
	if out := f.expect(t, "lena", 200, "GET", "/api/knowledge/regression-gaps?"+project, nil); strings.Contains(out, "strangertext") || !strings.Contains(out, "their pitfall") {
		t.Errorf("regression gaps = %s", out)
	}
	if out := f.expect(t, "lena", 200, "GET", idPath("/api/refs?ref=KN-%d", id)+"&"+project, nil); strings.Contains(out, "strangertext") || !strings.Contains(out, "their pitfall") {
		t.Errorf("refs = %s", out)
	}
	if out := f.expect(t, "lena", 200, "POST", idPath("/api/knowledge/%d/retire", id), map[string]string{"reason": "gone"}); strings.Contains(out, "strangertext") || !strings.Contains(out, "their pitfall") {
		t.Errorf("the answer to retiring = %s", out)
	}
}

// A description on a branch that agents do not get hides neither the project's nor
// that of a branch it was cut from.
func TestAWithheldBranchDescriptionDoesNotHideTheProjects(t *testing.T) {
	f, _, _ := strangerTexts(t)
	project := "project=" + url.QueryEscape(accProject)
	put := func(branch, text, person string) {
		if _, err := f.st.PutGhostFile(store.GhostFile{Project: accProject, Path: "layers.go", Kind: "file", Branch: branch, Description: text, Person: person}); err != nil {
			t.Fatal(err)
		}
	}
	put("", "membertext project", "mia")
	put("feat/x", "strangertext branch", "gus")
	for _, path := range []string{"/api/ghosts/tree?branch=feat/x&", "/api/ghosts?path=layers.go&session=s1&branch=feat/x&"} {
		if out := f.expect(t, "lena", 200, "GET", path+project, nil); strings.Contains(out, "strangertext") || !strings.Contains(out, "membertext project") {
			t.Errorf("%s = %s", path, out)
		}
	}
	put("feat/base", "membertext base", "mia")
	if out := f.expect(t, "lena", 200, "GET", "/api/ghosts?path=layers.go&session=s2&branch=feat/x&lineage=feat/base&"+project, nil); !strings.Contains(out, "membertext base") {
		t.Errorf("the branch it was cut from = %s", out)
	}
	// Asked for it, the tree names what it withholds, without the text.
	out := f.expect(t, "lena", 200, "GET", "/api/ghosts/tree?withheld=1&"+project, nil)
	if strings.Contains(out, "strangertext") || strings.Count(out, `"withheld":true`) != 2 || !strings.Contains(out, "alone.go") {
		t.Errorf("withheld = %s", out)
	}
}

// What a person wrote is never lost to the gardener without a word, whether the
// account may still write or not.
func TestTheGardenerNeverReplacesWhatAPersonWroteUnseen(t *testing.T) {
	f := gardenerAPI(t)
	merge, later := strings.Repeat("a", 40), strings.Repeat("e", 40)
	write := func(who, path, text, commit string) (int, string) {
		g := map[string]any{"project": accProject, "path": path, "kind": "file", "description": text, "harness": "mcp",
			"content_sha": strings.Repeat("c", 64), "git_blob": strings.Repeat("d", 40), "line_count": 3}
		if who == "gardener" {
			g["harness"], g["session_ref"] = "gardener", "gardener:merge:"+commit
		}
		return f.putGhostAt(t, who, g, commit)
	}
	role := func(r string) {
		if err := f.st.SetProjectRole("person:1", accProject, "person:5", r, false, store.RoleViaAPI); err != nil {
			t.Fatal(err)
		}
	}
	must := func(code int, out string) {
		t.Helper()
		if code != 200 {
			t.Fatalf("%d %s", code, out)
		}
	}
	own, human := "Hält den Zähler des Dienstes. Invariante: genau ein Schreiber.", "Hier lief der Export einmal doppelt; das Flag verhindert es."
	next := "Zählt jetzt zwei Dinge. Invariante: genau ein Schreiber je Ding."
	role(store.RoleMember)
	must(write("gus", "internal/human.go", human, merge))
	must(write("gardener", "internal/adopted.go", own, merge))
	must(write("gus", "internal/adopted.go", own+"\n\n"+human, merge))
	must(write("gardener", "internal/adopted.go", next+"\n\n"+human, later))
	role(store.RoleGuest)

	// a) His description stands: the gardener is not given it and does not replace it.
	if code, out := write("gardener", "internal/human.go", next, later); code != 409 || !strings.Contains(out, "description_withheld") {
		t.Errorf("over a person's description = %d %s", code, out)
	}
	if g, _ := f.st.GhostFileByPath(accProject, "internal/human.go"); g.Description != human {
		t.Errorf("the person's description is gone: %q", g.Description)
	}
	// b) His paragraph in the gardener's text stays his, and the gardener is told.
	if code, out := write("gardener", "internal/adopted.go", own, later); code != 409 || !strings.Contains(out, "kept_paragraphs") {
		t.Errorf("without the adopted paragraph = %d %s", code, out)
	}
	var chain []store.GhostVersion
	out := f.expect(t, "gardener", 200, "GET", "/api/ghosts/history?chain=1&path=internal/adopted.go&project="+url.QueryEscape(accProject), nil)
	if err := json.Unmarshal([]byte(out), &chain); err != nil || len(chain) != 2 {
		t.Fatalf("chain = %s, %v", out, err)
	}
	merged := ghost.MergeKept(ghost.Attribute(chain[0].Description, chain), own)
	if merged != own+"\n\n"+human {
		t.Fatalf("the gardener's text = %q", merged)
	}
	must(write("gardener", "internal/adopted.go", merged, later))
}

// AC-934.1: a held-back entry read by its number comes without its text and says so.
func TestAWithheldEntryByNumberCarriesNoText(t *testing.T) {
	f, _, _ := strangerTexts(t)
	add := func(who, confidence string) int64 {
		id, err := f.st.InsertKnowledge(store.Knowledge{Type: "pitfall", Title: "their pitfall", Body: "strangertext body", Scope: scope.Axes{Project: accProject}, Person: who, Confidence: confidence})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	held := add("gus", "trusted")
	path := idPath("/api/knowledge/%d", held)
	for _, who := range []string{"lena", "mia"} {
		out := f.expect(t, who, 200, "GET", path, nil)
		if strings.Contains(out, "strangertext") || !strings.Contains(out, `"withheld":true`) || !strings.Contains(out, "their pitfall") {
			t.Errorf("%s: %s", who, out)
		}
	}
	if out := f.expect(t, "lena", 403, "GET", path+"/history", nil); !strings.Contains(out, "not_delivered") || strings.Contains(out, "strangertext") {
		t.Errorf("history = %s", out)
	}
	if out := f.expect(t, "lena", 200, "POST", path+"/retire", map[string]string{"reason": "strangertext reason"}); !strings.Contains(out, `"withheld":true`) {
		t.Errorf("retire = %s", out)
	}
	if out := f.expect(t, "lena", 200, "GET", path, nil); strings.Contains(out, "strangertext") || !strings.Contains(out, `"kind":"retired"`) {
		t.Errorf("a retired one = %s", out)
	}
	// Whoever is signed in to the web interface reads it as before.
	if k, err := f.st.Access(store.Principal{ID: "person:2", Label: "lena"}).KnowledgeRead(held); err != nil || k.Body == "" {
		t.Errorf("a person lost the text: %+v, %v", k, err)
	}
	// Verifying vouches for the text of today, not for what stood there before.
	vouchedID := add("gus", "trusted")
	vouched := idPath("/api/knowledge/%d", vouchedID)
	f.expect(t, "lena", 204, "PATCH", vouched, map[string]any{"title": "checked title", "body": "checked text"})
	if err := f.st.UpdateKnowledgeFromWeb(vouchedID, map[string]string{"confidence": "verified", "confirmed_by": "rex"}, "rex"); err != nil {
		t.Fatal(err)
	}
	if out := f.expect(t, "lena", 200, "GET", vouched, nil); !strings.Contains(out, "checked text") {
		t.Errorf("a verified entry = %s", out)
	}
	if out := f.expect(t, "lena", 200, "GET", vouched+"/history", nil); strings.Contains(out, "strangertext") || strings.Contains(out, "their pitfall") || !strings.Contains(out, `"person":"gus"`) || !strings.Contains(out, `"withheld":true`) {
		t.Errorf("history of a verified entry = %s", out)
	}
	ours := add("mia", "trusted")
	if out := f.expect(t, "lena", 200, "GET", idPath("/api/knowledge/%d", ours), nil); !strings.Contains(out, "strangertext body") || strings.Contains(out, "withheld") {
		t.Errorf("a member's entry = %s", out)
	}
	f.expect(t, "lena", 200, "GET", idPath("/api/knowledge/%d/history", ours), nil)
}

// AC-934.2: the tree names what the gardener has to leave to a person, by the rule
// it is refused by.
func TestTheTreeNamesWhatTheGardenerLeavesToAPerson(t *testing.T) {
	f := gardenerAPI(t)
	if err := f.st.SetProjectRole("person:1", accProject, "person:5", store.RoleMember, false, store.RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	put := func(path, person, harness, text string) {
		if _, err := f.st.PutGhostFile(store.GhostFile{Project: accProject, Path: path, Kind: "file", Description: text, Person: person, Harness: harness}); err != nil {
			t.Fatal(err)
		}
	}
	put("person.go", "gus", "mcp", "a person's text")
	put("own.go", "gus", store.GardenerHarness, "the gardener's text")
	put("mixed.go", "gus", "mcp", "a person's paragraph")
	put("mixed.go", "gus", store.GardenerHarness, "the gardener's text\n\na person's paragraph")
	put("ours.go", "mia", "mcp", "a member's text")
	if err := f.st.SetProjectRole("person:1", accProject, "person:5", store.RoleGuest, false, store.RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	var tree []store.GhostFile
	if err := json.Unmarshal([]byte(f.expect(t, "gardener", 200, "GET", "/api/ghosts/tree?withheld=1&project="+url.QueryEscape(accProject), nil)), &tree); err != nil {
		t.Fatal(err)
	}
	got := map[string][2]bool{}
	for _, g := range tree {
		got[g.Path] = [2]bool{g.Withheld, g.LeftToPerson}
	}
	for path, want := range map[string][2]bool{"person.go": {true, true}, "mixed.go": {true, true}, "own.go": {true, false}, "ours.go": {}} {
		if got[path] != want {
			t.Errorf("%s: withheld, left to a person = %v, want %v", path, got[path], want)
		}
	}
}

// AC-934.3, AC-934.4: no token takes a feature over; the list names it on request;
// after a person did, agents get this text but not the versions before it.
func TestAgentsGetAFeatureAgainOnceAPersonTookItOver(t *testing.T) {
	f, theirs, _ := strangerTexts(t)
	path := idPath("/api/features/%d", theirs)
	project := "project=" + url.QueryEscape(accProject)
	lena := store.Principal{ID: "person:2", Label: "lena"}
	behavior := "rewritten by lena"
	name := "Fresh name"
	if _, _, err := f.st.Access(lena).UpdateFeature(theirs, store.UpdateFeatureInput{Patch: feature.Patch{Name: &name, Summary: &behavior, Behavior: &behavior}, Actor: feature.Actor{AccountID: 2, Person: "lena"}}); err != nil {
		t.Fatal(err)
	}
	f.expect(t, "lena", 403, "GET", path, nil)
	for _, sub := range []string{"/adopt", "/adoptions"} {
		if code, _ := f.call(t, "lena", "POST", path+sub, map[string]int{"base": 2}); code != 404 && code != 405 {
			t.Errorf("a token reaches %s: %d", sub, code)
		}
	}
	if out := f.expect(t, "lena", 200, "GET", "/api/features?state=all&withheld=1&"+project, nil); strings.Count(out, `"withheld":true`) != 1 || !strings.Contains(out, name) || strings.Contains(out, behavior) {
		t.Errorf("list with withheld = %s", out)
	}
	if out := f.expect(t, "lena", 200, "GET", "/api/features?state=all&withheld=1&q=rewritten&"+project, nil); strings.Contains(out, name) {
		t.Errorf("a search tells what a withheld text contains: %s", out)
	}
	for _, change := range []struct {
		sub  string
		body map[string]any
	}{{"/state", map[string]any{"state": "retired", "reason": "r"}}, {"/state", map[string]any{"state": "active"}}} {
		if out := f.expect(t, "lena", 200, "POST", path+change.sub, change.body); !strings.Contains(out, `"withheld":true`) {
			t.Errorf("%s = %s", change.sub, out)
		}
	}
	lena.TokenKind = store.WebSessionKind
	if err := f.st.Access(lena).AdoptFeature(theirs, 2); err != nil {
		t.Fatal(err)
	}
	if out := f.expect(t, "mia", 200, "GET", path, nil); !strings.Contains(out, behavior) || strings.Contains(out, "withheld") {
		t.Errorf("after the take-over = %s", out)
	}
	for _, sub := range []string{"/versions?full=1", "/version?revision=1"} {
		if out := f.expect(t, "mia", 200, "GET", path+sub, nil); strings.Contains(out, "strangertext") || !strings.Contains(out, `"person":"gus"`) || strings.Count(out, `"withheld":true`) != 1 {
			t.Errorf("%s = %s", sub, out)
		}
	}
}
