package store

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/originctx"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// REQ-849: the entries anchored to the files of a change, the most trusted first,
// and the entries that name a test as their cover.
func TestAnchoredAndCoveredKnowledge(t *testing.T) {
	st := openTest(t)
	ax := scope.Axes{Project: "github.com/dw/p"}
	mk := func(typ, conf, title, path, kind string) int64 {
		id, err := st.InsertKnowledge(Knowledge{Type: typ, Title: title, Body: "b", Scope: ax, Confidence: conf, Status: "active", Origin: "human", Person: "r",
			OriginContext: &originctx.Context{Paths: []originctx.Path{{Path: path, Kind: kind, Weight: 3}}}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	trusted := mk("pitfall", "trusted", "trusted", "a/x.go", "write")
	verified := mk("decision", "verified", "verified", "a/x.go", "named")
	mk("pitfall", "trusted", "read only", "a/x.go", "read")
	mk("note", "trusted", "a note", "a/x.go", "write")
	mk("pitfall", "trusted", "other file", "a/y.go", "write")
	got, err := st.KnowledgeAnchoredTo("github.com/dw/p", []string{"a/x.go"}, 10)
	if err != nil || len(got) != 2 || got[0].ID != verified || got[1].ID != trusted {
		t.Fatalf("%v %+v", err, got)
	}
	if err := st.SetRegressionCover(trusted, "covered", "TestX"); err != nil {
		t.Fatal(err)
	}
	cov, err := st.CoveredKnowledge("github.com/dw/p", 0)
	if err != nil || len(cov) != 1 || cov[0].ID != trusted {
		t.Fatalf("%v %+v", err, cov)
	}
}
