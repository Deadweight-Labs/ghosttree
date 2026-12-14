// Package knowdup finds entries that probably say the same thing (REQ-88).
//
// It is a filter, not a judge: it reads titles and bodies, scores overlap of
// content words, and returns pairs worth a second look. Nothing here merges,
// archives or rewrites anything. What a pair means is decided by a person (or
// by the gardener, which can only propose, with a quote from each side), so a
// wrong pair costs a glance and never an entry.
//
// The same code serves two jobs: the gardener narrows the pairs a model has to
// compare, and the measuring command (ctx db dupes) says how large the share of
// repeated findings is on a copy of real data, before anybody builds more.
package knowdup

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// Item is one entry as the filter sees it.
type Item struct {
	ID    int64
	Title string
	Body  string
}

// Pair is two items that look alike. Score is the overlap of content words over
// title and body (0 to 1); TitleScore the overlap of the titles alone, measured
// against the shorter title, since a short title that sits inside a long one is
// the usual shape of a second wording.
type Pair struct {
	A, B       int64
	Score      float64
	TitleScore float64
}

const (
	// MinScore is the overlap of whole texts from which a pair is reported.
	MinScore = 0.30
	// MinTitleScore is the overlap of titles from which a pair is reported even
	// when the bodies differ, and MinTitleShared the number of title words they
	// must share for that (one common word is a topic, not a finding).
	MinTitleScore  = 0.50
	MinTitleShared = 2
	// minShared is the fewest content words two texts must share to be compared
	// at all.
	minShared = 3
	// minRankShared is the fewest words an entry must share with a session to be
	// ranked at all (see Rank).
	minRankShared = 2
	// stemLen shortens words so that "redirect", "redirected" and "redirects"
	// are one word. Six letters keep "valida" apart from "redire".
	stemLen = 6
)

var stop = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`with that this from have were been there their which would should could about after before because when then than into over also only just not but and the for are was can will does did its it's
		eine einer einem einen eines dass diese dieser dieses wird werden wurde wurden nicht auch oder aber wenn dann sind sein ihre ihrem noch nach vor bei mit von und der die das den dem des ein`) {
		stop[w] = true
	}
}

// stems are the content words of a text, shortened. Words of fewer than four
// letters carry nothing ("is", "of") apart from a few that matter in this
// domain ("ssrf", "sql", "xss"); those are four letters or fewer and stay when
// they are not common words, so the length floor is three.
func stems(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		rs := []rune(w)
		if len(rs) < 4 && !(len(rs) == 3 && isAcronym(w)) || stop[w] {
			continue
		}
		if len(rs) > stemLen {
			rs = rs[:stemLen]
		}
		out[string(rs)] = true
	}
	return out
}

// isAcronym keeps the short terms of security and web work. A fixed list: a
// rule such as "all three-letter words" would let "the" and "and" back in.
func isAcronym(w string) bool {
	switch w {
	case "sql", "xss", "csp", "tls", "jwt", "url", "uri", "dns", "api", "cgi", "csv", "cli", "ssh", "pii", "rce", "dom", "css":
		return true
	}
	return false
}

func shared(a, b map[string]bool) int {
	if len(a) > len(b) {
		a, b = b, a
	}
	n := 0
	for w := range a {
		if b[w] {
			n++
		}
	}
	return n
}

type prepared struct {
	id          int64
	title, full map[string]bool
}

func prepare(items []Item) []prepared {
	out := make([]prepared, len(items))
	for i, it := range items {
		t := stems(it.Title)
		f := stems(it.Title + " " + it.Body)
		out[i] = prepared{id: it.ID, title: t, full: f}
	}
	return out
}

// Pairs returns the pairs that look alike, strongest first. An inverted index
// keeps it from comparing every item with every other: only items that share a
// word are scored, and a word that half the entries use is no evidence.
func Pairs(items []Item) []Pair {
	ps := prepare(items)
	postings := map[string][]int{}
	for i, p := range ps {
		for w := range p.full {
			postings[w] = append(postings[w], i)
		}
	}
	common := len(ps) / 2
	if common < 25 {
		common = 25
	}
	counts := map[[2]int]int{}
	for _, list := range postings {
		if len(list) > common {
			continue
		}
		for x := 0; x < len(list); x++ {
			for y := x + 1; y < len(list); y++ {
				counts[[2]int{list[x], list[y]}]++
			}
		}
	}
	var out []Pair
	for k, c := range counts {
		if c < minShared && c < MinTitleShared {
			continue
		}
		a, b := ps[k[0]], ps[k[1]]
		inter := shared(a.full, b.full)
		union := len(a.full) + len(b.full) - inter
		var score float64
		if union > 0 {
			score = float64(inter) / float64(union)
		}
		var ts float64
		ti := shared(a.title, b.title)
		if m := min(len(a.title), len(b.title)); m > 0 {
			ts = float64(ti) / float64(m)
		}
		bySize := inter >= minShared && score >= MinScore
		byTitle := ti >= MinTitleShared && ts >= MinTitleScore
		if !bySize && !byTitle {
			continue
		}
		lo, hi := a.id, b.id
		if lo > hi {
			lo, hi = hi, lo
		}
		out = append(out, Pair{A: lo, B: hi, Score: score, TitleScore: ts})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].A != out[j].A {
			return out[i].A < out[j].A
		}
		return out[i].B < out[j].B
	})
	return out
}

// Clusters groups the pairs into sets of entries that are alike by chaining:
// if A looks like B and B like C, the three are one cluster. Each cluster is
// sorted by id, the clusters by their first id.
func Clusters(pairs []Pair) [][]int64 {
	parent := map[int64]int64{}
	var find func(int64) int64
	find = func(x int64) int64 {
		p, ok := parent[x]
		if !ok || p == x {
			parent[x] = x
			return x
		}
		r := find(p)
		parent[x] = r
		return r
	}
	for _, p := range pairs {
		ra, rb := find(p.A), find(p.B)
		if ra != rb {
			parent[rb] = ra
		}
	}
	groups := map[int64][]int64{}
	for x := range parent {
		r := find(x)
		groups[r] = append(groups[r], x)
	}
	var out [][]int64
	for _, g := range groups {
		sort.Slice(g, func(i, j int) bool { return g[i] < g[j] })
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

// Report is what the measuring command prints for one set of entries.
type Report struct {
	Items int `json:"items"`
	Pairs int `json:"pairs"`
	// Clusters is the number of groups of entries that look alike, Involved the
	// entries inside them, and Redundant what would be left over if each group
	// were one entry: Involved minus Clusters.
	Clusters  int `json:"clusters"`
	Involved  int `json:"involved"`
	Redundant int `json:"redundant"`
	// Share is Redundant over Items. It is an upper bound on what a person would
	// confirm as duplicates, because the filter errs towards a second look.
	Share float64 `json:"share"`
	// Largest is the size of the largest group.
	Largest int `json:"largest"`
}

// Measure runs the filter over the items and counts.
func Measure(items []Item) Report {
	pairs := Pairs(items)
	cl := Clusters(pairs)
	r := Report{Items: len(items), Pairs: len(pairs), Clusters: len(cl)}
	for _, g := range cl {
		r.Involved += len(g)
		r.Redundant += len(g) - 1
		r.Largest = max(r.Largest, len(g))
	}
	if r.Items > 0 {
		r.Share = float64(r.Redundant) / float64(r.Items)
	}
	return r
}

// Partners lists, for each entry, the entries it looks like (from the pairs of
// Pairs), so that a caller can say "these two belong together" next to the
// entries in a package.
func Partners(pairs []Pair) map[int64][]int64 {
	out := map[int64][]int64{}
	for _, p := range pairs {
		out[p.A] = append(out[p.A], p.B)
		out[p.B] = append(out[p.B], p.A)
	}
	return out
}

// Shared is the number of content words two texts have in common. It is the
// cheap test whether a quote speaks about what an entry claims: a verbatim
// quote that shares no word with the claim was found in the right transcript
// and says nothing about it.
func Shared(a, b string) int { return shared(stems(a), stems(b)) }

// Match is an item the text of a session resembles, with the score that ranked it.
type Match struct {
	ID    int64
	Score float64
}

// Rank orders the items by how much of their wording a text (a session, not an
// entry) shares, best first, and returns at most k of those that share at least
// minShared content words. It is the stand-in for the embedding ranking when no
// embedding server answers (REQ-88): words, not meaning, so a paraphrase without
// common words is missed, which is why it is only the fallback.
//
// A long text shares some words with nearly everything, so each shared word
// counts by how rare it is among the items (inverse document frequency), and the
// sum is divided by the root of the item's own word count so that a long entry
// does not win by size alone. Ties go to the lower id.
func Rank(text string, items []Item, k int) []Match {
	if k <= 0 || len(items) == 0 {
		return nil
	}
	query := stems(text)
	if len(query) == 0 {
		return nil
	}
	ps := prepare(items)
	df := map[string]int{}
	for _, p := range ps {
		for w := range p.full {
			df[w]++
		}
	}
	var out []Match
	for _, p := range ps {
		n, sum := 0, 0.0
		for w := range p.full {
			if !query[w] {
				continue
			}
			n++
			sum += math.Log(1 + float64(len(ps))/float64(df[w]))
		}
		if n < minRankShared {
			continue
		}
		out = append(out, Match{ID: p.id, Score: sum / math.Sqrt(float64(len(p.full)))})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > k {
		out = out[:k]
	}
	return out
}
