package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/knref"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-926: the merge a rule of the gardener made is taken back over the API with the
// right the gardener's tab asks for. The older entry is in force again, the one that
// stayed is untouched to the byte, and the log and the note say it was undone.
func TestUnmergeRestoresTheEntryAndLeavesTheSuccessorAlone(t *testing.T) {
	f := accessAPI(t, true)
	write := func(title, confidence string) int64 {
		t.Helper()
		id, err := f.st.InsertKnowledge(store.Knowledge{Type: "note", Title: title, Body: "body of " + title, Scope: scope.Axes{Project: accProject}, Person: "robin", Confidence: confidence})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	org, err := f.st.OrgByRef("alpha")
	if err != nil {
		t.Fatal(err)
	}
	merge := func(older, newer int64) (note int64) {
		t.Helper()
		note = write("[Gärtner] Duplikat?", "trusted")
		links, err := f.st.SupersededLinks([]int64{older})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.SupersedeKnowledge(newer, []int64{older}, "automatisch", store.RelationActor{Name: "robin", AccountID: 1, Via: "web"}); err != nil {
			t.Fatal(err)
		}
		undo, _ := json.Marshal(map[string]any{"links": links})
		if _, err := f.st.RecordGardenAuto(store.GardenAuto{OrgID: org.ID, Rule: store.GardenRuleAll, NoteID: note, Project: accProject, TargetKind: "merge",
			TargetID: knref.Format(newer), Before: knref.Format(older), After: knref.Format(newer), EnabledBy: 1, Undo: string(undo)}); err != nil {
			t.Fatal(err)
		}
		return note
	}
	entry := func(id int64) store.Knowledge {
		t.Helper()
		k, err := f.st.KnowledgeByID(id)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	older, newer := write("older", "trusted"), write("newer", "trusted")
	path := idPath("/api/knowledge/%d/unmerge", older)
	f.expect(t, "robin", 404, "POST", path, nil) // nothing merged yet
	before := fmt.Sprintf("%+v", entry(newer))
	note := merge(older, newer)

	f.expect(t, "mia", 403, "POST", path, nil)  // a member without the right to verify
	f.expect(t, "nora", 404, "POST", path, nil) // no role: the entry is unknown
	if k := entry(older); k.Status != "superseded" {
		t.Fatalf("a refused call changed the entry: %+v", k)
	}
	out := f.expect(t, "lena", 200, "POST", path, nil) // the lead
	if !strings.Contains(out, fmt.Sprintf(`"restored":[%d]`, older)) || !strings.Contains(out, fmt.Sprintf(`"kept":%d`, newer)) {
		t.Errorf("answer: %s", out)
	}
	if k := entry(older); k.Status != "active" || k.SupersededBy != 0 || k.Body != "body of older" || k.Confidence != "trusted" {
		t.Errorf("restored: %+v", k)
	}
	if after := fmt.Sprintf("%+v", entry(newer)); after != before {
		t.Errorf("the entry that stayed changed:\n%s\n%s", before, after)
	}
	if k := entry(note); k.Status != "deprecated" {
		t.Errorf("note: %+v", k)
	}
	if log, _ := f.st.GardenAutoLog(org.ID, 10); len(log) != 1 || log[0].UndoneAt == "" || log[0].UndoneBy != 2 {
		t.Errorf("log: %+v", log)
	}
	f.expect(t, "lena", 404, "POST", path, nil) // once

	// An entry a person superseded is not this command's.
	byHand, by := write("by hand", "trusted"), write("by", "trusted")
	if _, err := f.st.SupersedeKnowledge(by, []int64{byHand}, "neu", store.RelationActor{Name: "robin", AccountID: 1, Via: "cli"}); err != nil {
		t.Fatal(err)
	}
	f.expect(t, "robin", 404, "POST", idPath("/api/knowledge/%d/unmerge", byHand), nil)

	// The entry that stayed was retired since (REQ-935): the replaced one comes back,
	// the retired one does not.
	under, head := write("under", "trusted"), write("head", "trusted")
	merge(under, head)
	f.expect(t, "robin", 200, "POST", idPath("/api/knowledge/%d/retire", head), map[string]string{"reason": "gone"})
	if k := entry(under); k.Status != "superseded" {
		t.Errorf("retiring the head changed what it replaced: %+v", k)
	}
	f.expect(t, "robin", 200, "POST", idPath("/api/knowledge/%d/unmerge", under), nil)
	if k := entry(under); k.Status != "active" || k.SupersededBy != 0 {
		t.Errorf("restored under a retired head: %+v", k)
	}
	if k := entry(head); k.Status != "deprecated" {
		t.Errorf("the undo revived the retired entry: %+v", k)
	}

	// Changed since: refused, and the merge stays logged.
	moved := write("moved", "trusted")
	merge(moved, newer)
	if err := f.st.UpdateKnowledgeBy(moved, map[string]string{"status": "active"}, "robin"); err != nil {
		t.Fatal(err)
	}
	f.expect(t, "robin", 409, "POST", idPath("/api/knowledge/%d/unmerge", moved), nil)

	// Moved to another project since: the right in the project of the merge does not
	// reach there, whichever project the caller asks from.
	away := write("away", "trusted")
	merge(away, newer)
	if _, err := f.st.DB().Exec(`UPDATE knowledge SET project=? WHERE id=?`, accOther, away); err != nil {
		t.Fatal(err)
	}
	f.expect(t, "robin", 409, "POST", idPath("/api/knowledge/%d/unmerge", away), nil)
	f.expect(t, "lena", 404, "POST", idPath("/api/knowledge/%d/unmerge", away), nil)
	if k := entry(away); k.Status != "superseded" {
		t.Errorf("an entry of another project was changed: %+v", k)
	}
}
