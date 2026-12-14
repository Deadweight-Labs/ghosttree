package ghost

import (
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// CoverageOf is the coverage of a project as the server derives it: its
// inventory, the descriptions of the project level and the exemptions in force.
type CoverageOf struct {
	Inventory store.GhostInventory
	Paths     []PathCoverage
	// Exemptions are those in force, newest first.
	Exemptions []store.GhostExemption
	// Paused counts the members' exemptions that a new file list has put on hold.
	Paused int
}

// LoadCoverage reads what the state is derived from and derives it. The
// starting list of permanent exemptions is copied into the project on first use.
func LoadCoverage(st *store.Store, project string, now time.Time) (CoverageOf, error) {
	var out CoverageOf
	inv, err := st.GhostInventoryOf(project)
	if err != nil {
		return out, err
	}
	ghosts, err := st.GhostFilesUnder(project, "")
	if err != nil {
		return out, err
	}
	exempt, err := st.GhostExemptionsOf(project, false)
	if err != nil {
		return out, err
	}
	// A read never writes: until the first write has copied the starting list
	// into the project, it counts as if it were there.
	if seeded, err := st.GhostExemptionsSeeded(project); err != nil {
		return out, err
	} else if !seeded {
		exempt = append(exempt, startingExemptions(project)...)
	}
	reviews, err := st.GhostReviewsUnder(project, "")
	if err != nil {
		return out, err
	}
	var ids []int64
	inForce := exempt[:0:0]
	for _, e := range exempt {
		if e.Paused {
			out.Paused++
			continue
		}
		inForce = append(inForce, e)
	}
	exempt = inForce
	for _, e := range exempt {
		if e.RequestID > 0 {
			ids = append(ids, e.RequestID)
		}
	}
	states, err := st.RequestStatesOf(project, ids)
	if err != nil {
		return out, err
	}
	out.Inventory, out.Exemptions = inv, exempt
	out.Paths = DeriveCoverage(CoverageInput{Inventory: inv.Entries, Ghosts: ghosts, Exemptions: exempt, Reviews: reviews, Requests: states}, now)
	return out, nil
}

// SeedStartingExemptions copies the starting list into the project, once. The
// first write of a project (a file list, an exemption) calls it, so that what a
// person takes back stays taken back.
func SeedStartingExemptions(st *store.Store, project string) error {
	return st.SeedGhostExemptions(project, startingExemptions(project))
}

func startingExemptions(project string) []store.GhostExemption {
	var out []store.GhostExemption
	for _, d := range DefaultExemptions() {
		out = append(out, store.GhostExemption{Project: project, Pattern: d.Pattern, Kind: store.ExemptPermanent, Reason: d.Reason, Default: true})
	}
	return out
}
