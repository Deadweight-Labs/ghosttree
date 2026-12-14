package garden

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/knowdup"
	"github.com/Deadweight-Labs/ghosttree/internal/knref"
)

// Suspects are the pairs of entries a word filter found alike (REQ-88, idea 11
// of the review of 2026-12-13). The partition of the gardener groups entries by
// the code they name, which seldom brings two wordings of one finding into the
// same session; this is the other path. It narrows what the model has to
// compare to a few candidate pairs, and the model's answer is still a
// "duplicate" relation that needs a verbatim quote from each entry and ends as
// a staged note. Nothing is merged, archived or rewritten here or by the note.
const (
	// maxSuspectsPerPackage keeps the added prompt small: the cost of the job
	// is a few pairs per session, not a pass over the stock.
	maxSuspectsPerPackage = 5
	// suspectExcerpt is how much of the partner's text the model sees, enough
	// to quote a sentence and short enough to stay a hint.
	suspectExcerpt = 700
)

// Suspect is one candidate pair, seen from an entry of the package.
type Suspect struct {
	Entry   int64
	Partner Entry
}

// FindSuspects returns, for each package, the candidate pairs in which at
// least one entry belongs to it, strongest first and at most
// maxSuspectsPerPackage. known is every active entry of the project; a pair
// whose partner is not in it is not offered, since a relation may only name
// entries the validation knows. A pair is offered to the first package that
// holds one of its entries, so two packages do not pay for the same pair.
func FindSuspects(pkgs []Package, known map[int64]Entry) [][]Suspect {
	items := make([]knowdup.Item, 0, len(known))
	for _, e := range known {
		items = append(items, knowdup.Item{ID: e.ID, Title: e.Title, Body: e.Body})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	pairs := knowdup.Pairs(items)
	out := make([][]Suspect, len(pkgs))
	taken := map[[2]int64]bool{}
	for i, p := range pkgs {
		in := map[int64]bool{}
		for _, e := range p.Entries {
			in[e.ID] = true
		}
		for _, pr := range pairs {
			if len(out[i]) >= maxSuspectsPerPackage {
				break
			}
			key := [2]int64{pr.A, pr.B}
			if taken[key] || (!in[pr.A] && !in[pr.B]) {
				continue
			}
			own, other := pr.A, pr.B
			if !in[own] {
				own, other = other, own
			}
			partner, ok := known[other]
			if !ok {
				continue
			}
			taken[key] = true
			out[i] = append(out[i], Suspect{Entry: own, Partner: partner})
		}
	}
	return out
}

// suspectsText is the part of a package prompt that names the candidate pairs.
func suspectsText(entries []Entry, suspects []Suspect) string {
	if len(suspects) == 0 {
		return ""
	}
	byID := map[int64]Entry{}
	for _, e := range entries {
		byID[e.ID] = e
	}
	var b strings.Builder
	b.WriteString("Duplikatverdacht: Ein Wortfilter hält diese Paare für ähnlich. Er urteilt nicht; vergleiche den Wortlaut beider Einträge. Melde nur dann eine Relation \"duplicate\", wenn beide dieselbe Aussage über denselben Gegenstand machen (zwei Seiten eines Themas sind keine Dublette), und zitiere aus jedem Eintrag wörtlich. Für diese Paare darfst du die Relation auch melden, wenn der Partner nicht in deinem Paket liegt; sein Text steht dann unten.\n")
	seen := map[int64]bool{}
	for _, s := range suspects {
		own := byID[s.Entry]
		fmt.Fprintf(&b, "- %s ~ %s\n", knref.Format(own.ID), knref.Format(s.Partner.ID))
	}
	for _, s := range suspects {
		if _, inPackage := byID[s.Partner.ID]; inPackage || seen[s.Partner.ID] {
			continue
		}
		seen[s.Partner.ID] = true
		body := strings.TrimSpace(s.Partner.Body)
		if r := []rune(body); len(r) > suspectExcerpt {
			body = string(r[:suspectExcerpt]) + "\n[gekürzt]"
		}
		fmt.Fprintf(&b, "\n=== PARTNER #%d (%s) ===\nTitel: %s\n\n%s\n", s.Partner.ID, s.Partner.Type, s.Partner.Title, body)
	}
	b.WriteString("\n")
	return b.String()
}
