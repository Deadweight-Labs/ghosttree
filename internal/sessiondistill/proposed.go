package sessiondistill

import "github.com/Deadweight-Labs/ghosttree/internal/store"

// DropProposed leaves out the findings an open proposal already makes. The
// merge distiller ("knowledge after a merge", REQ-101) and the gardener file
// their proposals on the review page first; a finding of the session
// distiller that says the same adds a second line to read and nothing to know.
// A finding that points at an existing entry (same_as) is corroboration, not a
// proposal, and stays. The second result counts what was left out.
func DropProposed(st *store.Store, project string, items []store.SessionDistilledItem) ([]store.SessionDistilledItem, int) {
	kept := make([]store.SessionDistilledItem, 0, len(items))
	skipped := 0
	for _, it := range items {
		if it.SameAs == 0 && st.DuplicateOfOpenProposal(project, it.Title) {
			skipped++
			continue
		}
		kept = append(kept, it)
	}
	return kept, skipped
}
