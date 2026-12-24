package garden

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// A note of its own that comes without its text cannot say what it was about: the
// gardener does not file it again every night.
func TestAProposalWithoutItsTextStillCounts(t *testing.T) {
	var p Proof
	p.Request.ID, p.Criterion.ID = 3, 4
	for _, c := range []struct {
		withheld bool
		want     bool
	}{{true, true}, {false, false}} {
		notes := []store.Knowledge{
			{Harness: Harness, SessionRef: GhostRef("a.go"), Status: "deprecated", Withheld: c.withheld},
			{Harness: Harness, SessionRef: CriterionRef(3, 4), Status: "deprecated", Body: "another proof", Withheld: c.withheld},
		}
		p.Items = []ProofItem{{Kind: "commit", Ref: "abc"}}
		if GhostProposed(notes, "a.go", "blob") != c.want || CriterionProposed(notes, p) != c.want {
			t.Errorf("withheld %v: ghost %v, criterion %v", c.withheld, GhostProposed(notes, "a.go", "blob"), CriterionProposed(notes, p))
		}
	}
}
