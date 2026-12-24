package main

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func TestKnowledgeAddSupersedesAndRetireCLI(t *testing.T) {
	st := moveCLIFixture(t)
	ctx := func(args ...string) (int, string) {
		var out bytes.Buffer
		code := run(append([]string{"knowledge"}, args...), &out)
		return code, out.String()
	}
	oldA, _ := st.InsertKnowledge(store.Knowledge{Type: "note", Title: "share created", Body: "b", Scope: scope.Axes{Project: cliHere}, Person: "alice"})
	oldB, _ := st.InsertKnowledge(store.Knowledge{Type: "note", Title: "share location set", Body: "b", Scope: scope.Axes{Project: cliHere}, Person: "alice"})
	ida, idb := strconv.FormatInt(oldA, 10), strconv.FormatInt(oldB, 10)

	// The reason is required, and a refused call writes nothing.
	if code, out := ctx("add", "--type", "note", "--title", "share removed", "--scope", "project", "--project", cliHere, "--supersedes", ida); code != 2 || !strings.Contains(out, "--reason") {
		t.Errorf("without reason: %d %s", code, out)
	}
	if rows, _ := st.SearchKnowledge("removed", scope.Axes{}, 10); len(rows) != 0 {
		t.Errorf("refused call stored %+v", rows)
	}

	code, out := ctx("add", "--type", "note", "--title", "share removed", "--body", "gone", "--scope", "project", "--project", cliHere,
		"--supersedes", "KN-"+ida+",#"+idb, "--reason", "the share was removed")
	if code != 0 || !strings.Contains(out, "superseded KN-"+ida+", KN-"+idb) {
		t.Fatalf("add: %d %s", code, out)
	}
	for _, id := range []int64{oldA, oldB} {
		if k, _ := st.KnowledgeByID(id); k.Status != "superseded" {
			t.Errorf("#%d = %+v", id, k)
		}
	}
	hits, _ := st.SearchKnowledgeForContext("share", scope.Axes{Project: cliHere}, 10)
	if len(hits) != 1 || hits[0].Title != "share removed" {
		t.Errorf("search = %v", titles(hits))
	}

	// The marks go over on both ways, and the answer says so.
	covered, _ := st.InsertKnowledge(store.Knowledge{Type: "pitfall", Title: "port taken", Body: "b", Scope: scope.Axes{Project: cliHere}, Person: "alice"})
	later, _ := st.InsertKnowledge(store.Knowledge{Type: "pitfall", Title: "port free", Body: "b", Scope: scope.Axes{Project: cliHere}, Person: "alice"})
	if err := st.SetRegressionCover(covered, "covered", "TestPort"); err != nil {
		t.Fatal(err)
	}
	kept := "kept: regression state covered (TestPort) from KN-"
	if code, out := ctx("supersede", strconv.FormatInt(later, 10), "--old", strconv.FormatInt(covered, 10), "--reason", "r"); code != 0 || !strings.Contains(out, kept+strconv.FormatInt(covered, 10)) {
		t.Errorf("supersede: %d %s", code, out)
	}
	if code, out := ctx("add", "--type", "pitfall", "--title", "port moved", "--body", "b", "--scope", "project", "--project", cliHere, "--supersedes", strconv.FormatInt(later, 10), "--reason", "r"); code != 0 || !strings.Contains(out, kept+strconv.FormatInt(later, 10)) {
		t.Errorf("add: %d %s", code, out)
	}

	// retire
	gone, _ := st.InsertKnowledge(store.Knowledge{Type: "note", Title: "temporary tunnel", Body: "b", Scope: scope.Axes{Project: cliHere}, Person: "alice"})
	id := strconv.FormatInt(gone, 10)
	if code, out := ctx("retire", id); code != 2 || !strings.Contains(out, "--reason") {
		t.Errorf("retire without reason: %d %s", code, out)
	}
	if code, out := ctx("retire", id, "--reason", "tunnel closed"); code != 0 || !strings.Contains(out, "retired KN-"+id) {
		t.Errorf("retire: %d %s", code, out)
	}
	if k, _ := st.KnowledgeByID(gone); k.Status != "deprecated" {
		t.Errorf("entry = %+v", k)
	}
	if code, _ := ctx("retire", id, "--reason", "again"); code != 1 {
		t.Errorf("second retire: %d", code)
	}
}

func titles(ks []store.Knowledge) []string {
	var out []string
	for _, k := range ks {
		out = append(out, k.Title)
	}
	return out
}

func TestKnowledgeUnmergeCLI(t *testing.T) {
	st := moveCLIFixture(t)
	unmerge := func(args ...string) (int, string) {
		var out bytes.Buffer
		code := run(append([]string{"knowledge", "unmerge"}, args...), &out)
		return code, out.String()
	}
	var ids []int64
	for _, title := range []string{"older", "newer", "[Gärtner] Duplikat?"} {
		id, err := st.InsertKnowledge(store.Knowledge{Type: "note", Title: title, Body: "b", Scope: scope.Axes{Project: cliHere}, Person: "alice", Confidence: "trusted"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	older, newer := "KN-"+strconv.FormatInt(ids[0], 10), "KN-"+strconv.FormatInt(ids[1], 10)
	if code, out := unmerge(older); code != 1 || !strings.Contains(out, "no rule of the gardener replaced "+older) {
		t.Errorf("not merged: %d %s", code, out)
	}
	if _, err := st.SupersedeKnowledge(ids[1], ids[:1], "automatisch", store.RelationActor{Name: "alice", AccountID: 1, Via: "web"}); err != nil {
		t.Fatal(err)
	}
	org, err := st.OrgByRef("acme")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordGardenAuto(store.GardenAuto{OrgID: org.ID, Rule: store.GardenRuleAll, NoteID: ids[2], Project: cliHere, TargetKind: "merge", TargetID: newer, Before: older, After: newer,
		EnabledBy: 1, Undo: `{"links":[{"id":` + strconv.FormatInt(ids[0], 10) + `,"status":"active"}]}`}); err != nil {
		t.Fatal(err)
	}
	if code, out := unmerge(older); code != 0 || !strings.Contains(out, "restored "+older+"; "+newer+" stays as it is") {
		t.Fatalf("unmerge: %d %s", code, out)
	}
	if k, _ := st.KnowledgeByID(ids[0]); k.Status != "active" {
		t.Errorf("entry = %+v", k)
	}
	if code, _ := unmerge(); code != 2 {
		t.Errorf("without an id: %d", code)
	}
}
