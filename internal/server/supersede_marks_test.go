package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// AC-935.1 over the API: writing with supersedes and superseding with an existing
// entry carry the marks for whoever may set them, and only for them; the answer says
// what stayed behind.
func TestSupersedingCarriesTheMarksOnlyWithTheRightToSetThem(t *testing.T) {
	for _, enforce := range []bool{true, false} {
		f := accessAPI(t, enforce)
		covered := func(person string) int64 {
			t.Helper()
			id, err := f.st.InsertKnowledge(store.Knowledge{Type: "pitfall", Title: "old", Body: "b", Scope: scope.Axes{Project: accProject}, Person: person})
			if err != nil {
				t.Fatal(err)
			}
			if err := f.st.SetRegressionCover(id, "covered", "TestOld"); err != nil {
				t.Fatal(err)
			}
			return id
		}
		pitfall := func(extra map[string]any) map[string]any {
			body := newEntry(extra)
			body["type"] = "pitfall"
			return body
		}
		read := func(out string) store.Knowledge {
			t.Helper()
			var k store.Knowledge
			if err := json.Unmarshal([]byte(out), &k); err != nil {
				t.Fatal(err)
			}
			return k
		}
		// robin owns the project, lena leads it, rex may review, mia is a plain member.
		for who, may := range map[string]bool{"robin": true, "lena": true, "rex": true, "mia": false} {
			written := read(f.expect(t, who, 200, "POST", "/api/knowledge", pitfall(map[string]any{"supersedes": []int64{covered(who)}, "supersede_reason": "r"})))
			plain := read(f.expect(t, who, 200, "POST", "/api/knowledge", pitfall(nil)))
			if plain.Carried != nil {
				t.Errorf("%s: an entry that supersedes nothing carries %+v", who, plain.Carried)
			}
			existing := read(f.expect(t, who, 200, "POST", idPath("/api/knowledge/%d/supersede", plain.ID), supersedeExistingBody("r", covered(who))))
			for way, k := range map[string]store.Knowledge{"written": written, "existing": existing} {
				stored, err := f.st.KnowledgeByID(k.ID)
				if err != nil {
					t.Fatal(err)
				}
				if (stored.RegressionState == "covered" && stored.RegressionTest == "TestOld") != may || (stored.RegressionState == "") == may {
					t.Errorf("enforce %v, %s, %s: state %q (%q)", enforce, who, way, stored.RegressionState, stored.RegressionTest)
				}
				if k.Carried == nil || (k.Carried.Regression == "covered") != may || (len(k.Carried.Left) == 0) != may {
					t.Errorf("enforce %v, %s, %s: answer %+v", enforce, who, way, k.Carried)
				}
			}
			// The right is that of the setter.
			want := 403
			if may {
				want = 204
			}
			f.expect(t, who, want, "PUT", idPath("/api/knowledge/%d/regression", written.ID), map[string]string{"state": "uncovered"})
		}

		// A machine entry of one's own: its owner sets the flag, so it goes over.
		old := f.id["k-machine"]
		f.expect(t, "mia", 204, "PUT", idPath("/api/knowledge/%d/everywhere", old), map[string]bool{"everywhere": true})
		next := read(f.expect(t, "mia", 200, "POST", "/api/knowledge", pitfall(map[string]any{"supersedes": []int64{old}, "supersede_reason": "r", "scope": map[string]string{"machine": "mia-box"}})))
		if tied, err := f.st.TiedBroadKnowledge("any/project"); err != nil || !tied[next.ID] || next.Carried == nil || !next.Carried.Everywhere {
			t.Errorf("enforce %v: the flag did not go over: %+v, %v", enforce, next.Carried, err)
		}

		// The same for an entry without project and machine: it is its author's alone,
		// whether or not the account owns the instance.
		global := map[string]any{"scope": map[string]string{}}
		first := read(f.expect(t, "mia", 200, "POST", "/api/knowledge", pitfall(global)))
		f.expect(t, "mia", 204, "PUT", idPath("/api/knowledge/%d/everywhere", first.ID), map[string]bool{"everywhere": true})
		f.expect(t, "mia", 204, "PUT", idPath("/api/knowledge/%d/regression", first.ID), map[string]string{"state": "covered", "test": "TestG"})
		global["supersedes"], global["supersede_reason"] = []int64{first.ID}, "r"
		second := read(f.expect(t, "mia", 200, "POST", "/api/knowledge", pitfall(global)))
		if second.Carried == nil || !second.Carried.Everywhere || second.Carried.Test != "TestG" || len(second.Carried.Left) != 0 {
			t.Errorf("enforce %v: own global entry: %+v", enforce, second.Carried)
		}
	}
}

// What the answer says about marks is the server's, not the request's.
func TestCarriedIsNotReadFromARequest(t *testing.T) {
	f := accessAPI(t, true)
	out := f.expect(t, "mia", 200, "POST", "/api/knowledge", newEntry(map[string]any{"carried": map[string]any{"regression": "covered", "test": "TestFake"}}))
	if strings.Contains(out, "carried") || strings.Contains(out, "TestFake") {
		t.Errorf("answer: %s", out)
	}
}
