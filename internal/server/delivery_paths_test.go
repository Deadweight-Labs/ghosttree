package server

import (
	"net/url"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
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

// The gardener does not see a stranger's description, so the server must not ask it
// to keep its paragraphs; that would stop its run at this file every night.
func TestTheGardenerMayReplaceADescriptionItIsNotGiven(t *testing.T) {
	f := gardenerAPI(t)
	if _, err := f.st.PutGhostFile(store.GhostFile{Project: accProject, Path: "internal/a.go", Kind: "file", Description: "strangertext", Person: "nora"}); err != nil {
		t.Fatal(err)
	}
	merge := strings.Repeat("a", 40)
	code, out := f.putGhostAt(t, "gardener", map[string]any{"project": accProject, "path": "internal/a.go", "kind": "file", "harness": "gardener", "session_ref": "gardener:merge:" + merge,
		"description": "Hält den Zähler des Dienstes. Invariante: genau ein Schreiber.", "content_sha": strings.Repeat("c", 64), "git_blob": strings.Repeat("d", 40), "line_count": 3}, merge)
	if code != 200 {
		t.Fatalf("the gardener's description = %d %s", code, out)
	}
}
