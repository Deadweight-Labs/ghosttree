package workflow

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The diff within the budget of the model (REQ-838). A diff that is larger than
// the budget used to be cut after its first characters, so that the model saw the
// first files of a large pull request and nothing of the rest. Now the budget is
// spread over the files: every file keeps its header (its name and counts), the
// rest is shared between the files in proportion to how much their text has to do
// with the criteria under review (and equally where nothing is known), and inside
// a file the hunks that fit the criteria best come first. What does not fit stays
// out, and the diff ends with the truncation marker as before, so it still counts
// as incomplete and a review on it never passes.

// diffChunk is one file of a diff: its header and its hunks, as raw text.
type diffChunk struct {
	head  string
	hunks []string
}

// splitDiffChunks cuts a diff of either shape into files and hunks without losing
// a character: the pieces joined give the diff back. Hunks are followed by their
// line counts, as in parseDiff, so a line of content can never start a file.
func splitDiffChunks(d string) []diffChunk {
	var chunks []diffChunk
	lines := strings.SplitAfter(d, "\n")
	oldRem, newRem := 0, 0
	for _, line := range lines {
		if line == "" {
			continue
		}
		bare := strings.TrimRight(line, "\r\n")
		if oldRem > 0 || newRem > 0 {
			hunkLine := true
			switch {
			case strings.HasPrefix(bare, "+"):
				newRem--
			case strings.HasPrefix(bare, "-"):
				oldRem--
			case strings.HasPrefix(bare, `\`):
			case strings.HasPrefix(bare, " ") || bare == "":
				oldRem--
				newRem--
			default:
				// The counts were wrong (a cut patch): leave the hunk.
				hunkLine = false
				oldRem, newRem = 0, 0
			}
			if hunkLine && len(chunks) > 0 && len(chunks[len(chunks)-1].hunks) > 0 {
				c := &chunks[len(chunks)-1]
				c.hunks[len(c.hunks)-1] += line
				continue
			}
		}
		switch {
		case strings.HasPrefix(bare, "diff --git ") || forgeHeader.MatchString(bare):
			chunks = append(chunks, diffChunk{head: line})
		case hunkHeader.MatchString(bare):
			m := hunkHeader.FindStringSubmatch(bare)
			oldRem, newRem = atoiOr(m[1], 1), atoiOr(m[2], 1)
			if len(chunks) == 0 {
				chunks = append(chunks, diffChunk{})
			}
			c := &chunks[len(chunks)-1]
			c.hunks = append(c.hunks, line)
		default:
			if len(chunks) == 0 {
				chunks = append(chunks, diffChunk{})
			}
			c := &chunks[len(chunks)-1]
			if len(c.hunks) > 0 {
				// A line after a hunk (the marker of a cut) goes with that hunk.
				c.hunks[len(c.hunks)-1] += line
			} else {
				c.head += line
			}
		}
	}
	return chunks
}

func (c diffChunk) path() string {
	first, _, _ := strings.Cut(c.head, "\n")
	if m := forgeHeader.FindStringSubmatch(strings.TrimRight(first, "\r")); m != nil {
		return m[1]
	}
	if i := strings.LastIndex(first, " b/"); i >= 0 && strings.HasPrefix(first, "diff --git ") {
		return first[i+3:]
	}
	return ""
}

var diffStopwords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`should would where their about every those these never other which there when with that from this have into only must
		nicht werden wurde wenn eine einer einen oder auch sind kann dass jede jeder jedes muss gilt nach ohne über unter damit nur steht stehen
		einem eines einen sowie dabei dazu diese dieser dieses keine keinen keiner`) {
		diffStopwords[w] = true
	}
}

// diffTermsOf are the words of criteria worth looking for in a diff: lower case,
// at least five characters, no filler, each once, at most eighty.
func diffTermsOf(texts []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range texts {
		for _, w := range strings.FieldsFunc(strings.ToLower(t), func(r rune) bool {
			return !(r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r > 127)
		}) {
			if len([]rune(w)) < 5 || diffStopwords[w] || seen[w] {
				continue
			}
			seen[w] = true
			out = append(out, w)
			if len(out) >= 80 {
				return out
			}
		}
	}
	return out
}

// relevance counts how many of the terms stand in the text.
func relevance(text string, terms []string) int {
	if len(terms) == 0 {
		return 0
	}
	low := strings.ToLower(text)
	n := 0
	for _, t := range terms {
		if strings.Contains(low, t) {
			n++
		}
	}
	return n
}

// diffTerms are the words of the criteria a review judges: what the diff of its
// budget should show first. Empty for any other event.
func (a *assembler) diffTerms() []string {
	if a.ev.Kind != store.EventPROpened && a.ev.Kind != store.EventPRPushed {
		return nil
	}
	var texts []string
	for _, i := range a.reviewScope() {
		if i.State != "met" && i.State != "waived" {
			texts = append(texts, i.Text)
		}
	}
	for _, t := range a.scopeTitles() {
		texts = append(texts, t)
	}
	return diffTermsOf(texts)
}

// omissionNote says how many hunks of a file are left out; noteReserve is what
// each one may take.
const noteReserve = 48

func omissionNote(n int) string {
	if n == 1 {
		return "(1 hunk of this file left out)\n"
	}
	return "(" + strconv.Itoa(n) + " hunks of this file left out)\n"
}

// budgetDiff keeps a diff within max bytes by sharing the budget over its files
// (see the top of this file). A diff that fits is returned as it is.
func budgetDiff(d string, max int, terms []string) string {
	if len(d) <= max {
		return d
	}
	marker := forge.DiffTruncatedMarker
	room := max - len(marker) - 2
	chunks := splitDiffChunks(d)
	if len(chunks) == 0 || room <= 0 {
		return cutDiff(d, max)
	}
	headsTotal := 0
	for _, c := range chunks {
		headsTotal += len(c.head)
	}
	type fileSel struct {
		keep []bool
		used int
		w    int
		need int
	}
	sel := make([]fileSel, len(chunks))
	hunkScore := make([][]int, len(chunks))
	for i, c := range chunks {
		sel[i].keep = make([]bool, len(c.hunks))
		fileScore := relevance(c.path(), terms)
		for _, h := range c.hunks {
			sel[i].need += len(h)
			s := relevance(h, terms)
			hunkScore[i] = append(hunkScore[i], s)
			fileScore += s
		}
		sel[i].w = 1 + min(fileScore, 5)
	}
	used := 0
	var out strings.Builder
	omitted := make([]int, len(chunks))
	headsKept := len(chunks)
	if headsTotal > room {
		// Not even every header fits: the files in order, as many as there are
		// room for.
		headsKept = 0
		for _, c := range chunks {
			if used+len(c.head) > room {
				break
			}
			used += len(c.head)
			headsKept++
		}
		for i := range chunks {
			if i >= headsKept {
				sel[i].need = 0
			}
		}
	} else {
		used = headsTotal
		// What is left is shared out in proportion to the weight of the files; a
		// file that needs less than its share leaves the rest to the others.
		rem := room - headsTotal
		order := make([]int, len(chunks))
		wLeft := 0
		for i := range order {
			order[i] = i
			wLeft += sel[i].w
		}
		sort.SliceStable(order, func(x, y int) bool {
			a, b := order[x], order[y]
			return sel[a].need*sel[b].w < sel[b].need*sel[a].w
		})
		alloc := make([]int, len(chunks))
		for _, i := range order {
			share := rem * sel[i].w / max1(wLeft)
			alloc[i] = min(sel[i].need, share)
			rem -= alloc[i]
			wLeft -= sel[i].w
		}
		for i, c := range chunks {
			left := alloc[i]
			if sel[i].need > alloc[i] {
				left -= noteReserve
			}
			idx := make([]int, len(c.hunks))
			for k := range idx {
				idx[k] = k
			}
			sort.SliceStable(idx, func(x, y int) bool { return hunkScore[i][idx[x]] > hunkScore[i][idx[y]] })
			for _, k := range idx {
				if len(c.hunks[k]) <= left {
					sel[i].keep[k] = true
					left -= len(c.hunks[k])
					sel[i].used += len(c.hunks[k])
				}
			}
			used += sel[i].used
		}
		// Hunks that did not fit their file's share may still fit the room that
		// whole files did not use: the most relevant first.
		reserve := 0
		for i := range chunks {
			if sel[i].used < sel[i].need {
				reserve += noteReserve
			}
		}
		type cand struct{ f, h, score int }
		var cands []cand
		for i, c := range chunks {
			for k := range c.hunks {
				if !sel[i].keep[k] {
					cands = append(cands, cand{i, k, hunkScore[i][k]})
				}
			}
		}
		sort.SliceStable(cands, func(x, y int) bool { return cands[x].score > cands[y].score })
		spare := room - used - reserve
		for _, c := range cands {
			if n := len(chunks[c.f].hunks[c.h]); n <= spare {
				sel[c.f].keep[c.h] = true
				sel[c.f].used += n
				spare -= n
				used += n
			}
		}
		// A file of which nothing fit (one big hunk) still shows where it begins.
		for i, c := range chunks {
			if len(c.hunks) == 0 || slices.Contains(sel[i].keep, true) || spare < 400 {
				continue
			}
			best := 0
			for k := range c.hunks {
				if hunkScore[i][k] > hunkScore[i][best] {
					best = k
				}
			}
			part := min(spare/2, len(c.hunks[best]))
			chunks[i].hunks[best] = cutLines(c.hunks[best], part)
			sel[i].keep[best] = true
			spare -= len(chunks[i].hunks[best])
			used += len(chunks[i].hunks[best])
		}
	}
	for i, c := range chunks {
		if i >= headsKept {
			break
		}
		out.WriteString(c.head)
		for k, h := range c.hunks {
			if sel[i].keep[k] {
				out.WriteString(h)
			} else {
				omitted[i]++
			}
		}
		if omitted[i] > 0 {
			out.WriteString(omissionNote(omitted[i]))
		}
	}
	res := strings.TrimRight(out.String(), "\n") + "\n" + marker
	if len(res) > max {
		return cutDiff(d, max)
	}
	return res
}

func max1(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

// cutLines cuts text to at most n bytes at the end of a line.
func cutLines(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		return s[:i+1]
	}
	return ""
}
