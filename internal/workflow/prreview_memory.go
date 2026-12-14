package workflow

import (
	"regexp"
	"sort"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The memory of the project in the review of a pull request (REQ-849), without a
// model: two kinds of note.
//
//   - A regression: the change removes, renames or skips a test that an entry of
//     the knowledge names as the cover of its fix (regression_cover "covered").
//     The finding stands on lines of the diff and on the test name the entry
//     holds; nothing is guessed.
//   - An anchor: pitfalls and decisions that were written while someone worked
//     on a file the change touches, at most memoryAnchors of them, the most
//     trusted first.
//
// Both go into the check run as numbers (KN-n); only in a private repository do
// titles follow, and never the title of an entry that comes from a private
// session (KN-4509, KN-5676). A regression note does not hold the merge: the
// review is informational first (KN-5670), a person decides.

// memoryAnchors is the most anchored entries a review shows.
const memoryAnchors = 5

// maxRegressionNotes bounds the regression findings of one review.
const maxRegressionNotes = 10

// coverEntry is an entry that names a test as its cover.
type coverEntry struct {
	note  store.ReviewNote
	test  string
	names map[string]bool
	paths []string
}

var (
	goTestDecl   = regexp.MustCompile(`^func\s+((?:Test|Benchmark|Fuzz|Example)[A-Za-z0-9_]*)\s*\(`)
	pyTestDecl   = regexp.MustCompile(`^(?:async\s+)?def\s+(test[A-Za-z0-9_]*)\s*\(`)
	pyTestClass  = regexp.MustCompile(`^class\s+(Test[A-Za-z0-9_]*)\b`)
	jsTestDecl   = regexp.MustCompile("^(x?)(?:it|test|describe)(\\.(?:only|skip|todo))?\\s*\\(\\s*[\"'`]([^\"'`]+)[\"'`]")
	goSkipCall   = regexp.MustCompile(`\.Skip(?:f|Now)?\s*\(`)
	pySkipMarker = regexp.MustCompile(`^@(?:pytest\.mark\.skip|unittest\.skip)|^(?:pytest\.skip|self\.skipTest)\s*\(`)

	nameInText  = regexp.MustCompile(`\b(?:(?:Test|Benchmark|Fuzz|Example)[A-Za-z0-9_]*|test_[A-Za-z0-9_]+)\b`)
	quotedInTxt = regexp.MustCompile("[\"'`]([^\"'`]{8,120})[\"'`]")
	pathInText  = regexp.MustCompile(`[A-Za-z0-9_./-]+\.(?:go|py|js|jsx|ts|tsx|rs|rb|java|kt|php|cs)\b`)
)

// testDecl reads a line as the declaration of a test: its name, and whether the
// line itself skips it (a JS skip form).
func testDecl(line string) (name string, skipped, ok bool) {
	t := strings.TrimSpace(line)
	if m := goTestDecl.FindStringSubmatch(t); m != nil {
		return m[1], false, true
	}
	if m := pyTestDecl.FindStringSubmatch(t); m != nil {
		return m[1], false, true
	}
	if m := pyTestClass.FindStringSubmatch(t); m != nil {
		return m[1], false, true
	}
	if m := jsTestDecl.FindStringSubmatch(t); m != nil {
		return m[3], m[1] == "x" || m[2] == ".skip", true
	}
	return "", false, false
}

// skipsHere says whether a line skips the test it stands in (Go, Python).
func skipsHere(line string) bool {
	t := strings.TrimSpace(line)
	return goSkipCall.MatchString(t) || pySkipMarker.MatchString(t)
}

// coverNames reads what an entry's regression_test names: test identifiers, the
// quoted title of a test of a JS framework, and the files it points to.
func coverNames(text string) (names map[string]bool, paths []string) {
	names = map[string]bool{}
	for _, n := range nameInText.FindAllString(text, -1) {
		names[n] = true
	}
	for _, m := range quotedInTxt.FindAllStringSubmatch(text, -1) {
		names[strings.TrimSpace(m[1])] = true
	}
	for _, p := range pathInText.FindAllString(text, -1) {
		paths = append(paths, strings.TrimPrefix(p, "./"))
	}
	return names, paths
}

func pathMatches(file string, want []string) bool {
	for _, p := range want {
		if file == p || strings.HasSuffix(file, "/"+p) || strings.HasSuffix(p, "/"+file) {
			return true
		}
	}
	return false
}

// testChange is what a diff does to one test.
type testChange struct {
	name, file, change string
	// free: the name is the text of the entry, not read from the diff.
	free bool
}

// testChanges finds the tests a diff removes, renames or skips, from its lines.
// A test that the change declares again anywhere is not removed; a removed test
// next to a test the same file newly declares counts as renamed.
func testChanges(sections []diffSection) []testChange {
	added := map[string]bool{}
	type decl struct{ name, file string }
	var removed []decl
	addedIn := map[string]map[string]bool{}
	removedIn := map[string]map[string]bool{}
	var skips []testChange
	for _, s := range sections {
		cur, ctx := "", "\x00"
		pending := false
		for _, l := range s.lines {
			if l.ctx != ctx {
				ctx, cur, pending = l.ctx, "", false
				if n, _, ok := testDecl(l.ctx); ok {
					cur = n
				}
			}
			name, skipDecl, isDecl := testDecl(l.text)
			switch l.op {
			case '-':
				if isDecl {
					removed = append(removed, decl{name, s.path})
					if removedIn[s.path] == nil {
						removedIn[s.path] = map[string]bool{}
					}
					removedIn[s.path][name] = true
				}
			case '+', ' ':
				if isDecl {
					cur = name
					if l.op == '+' {
						added[name] = true
						if addedIn[s.path] == nil {
							addedIn[s.path] = map[string]bool{}
						}
						addedIn[s.path][name] = true
						if skipDecl || pending {
							skips = append(skips, testChange{name, s.path, store.NoteSkipped, false})
						}
					}
					pending = false
					continue
				}
				if l.op == '+' && skipsHere(l.text) {
					if strings.HasPrefix(strings.TrimSpace(l.text), "@") {
						pending = true
					} else if cur != "" {
						skips = append(skips, testChange{cur, s.path, store.NoteSkipped, false})
					}
				}
			}
		}
	}
	var out []testChange
	for _, r := range removed {
		if added[r.name] {
			continue
		}
		change := store.NoteRemoved
		for n := range addedIn[r.file] {
			if !removedIn[r.file][n] {
				change = store.NoteRenamed
				break
			}
		}
		out = append(out, testChange{r.name, r.file, change, false})
	}
	return append(out, skips...)
}

// regressionNotes puts the changes of a diff next to the entries that name a
// test as their cover. An entry comes once, with the strongest change.
func regressionNotes(sections []diffSection, covered []coverEntry) []store.ReviewNote {
	changes := testChanges(sections)
	rank := map[string]int{store.NoteRemoved: 0, store.NoteRenamed: 1, store.NoteSkipped: 2}
	var out []store.ReviewNote
	for _, c := range covered {
		var best *testChange
		consider := func(tc testChange) {
			if best == nil || rank[tc.change] < rank[best.change] {
				b := tc
				best = &b
			}
		}
		for _, ch := range changes {
			if c.names[ch.name] && (len(c.paths) == 0 || pathMatches(ch.file, c.paths)) {
				consider(ch)
			}
		}
		// A removed file with no patch to read is known by its path alone.
		for _, s := range sections {
			if s.status == "removed" && len(s.lines) == 0 && pathMatches(s.path, c.paths) {
				consider(testChange{c.test, s.path, store.NoteRemoved, true})
			}
		}
		if best == nil {
			continue
		}
		n := c.note
		n.Kind, n.Change, n.File = store.NoteRegression, best.change, best.file
		n.Test = best.name
		if best.free && !n.TitleOK {
			// The name is the free text of the entry, not a line of the diff: it
			// goes out only where the title may (fail-closed).
			n.Test, n.File = "", ""
		}
		out = append(out, n)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if ri, rj := rank[out[i].Change], rank[out[j].Change]; ri != rj {
			return ri < rj
		}
		return out[i].KnowledgeID < out[j].KnowledgeID
	})
	if len(out) > maxRegressionNotes {
		out = out[:maxRegressionNotes]
	}
	return out
}

// reviewNotes is the memory of the review: regressions first, then at most five
// anchored entries that no regression note already names. Only entries the run's
// account may read count.
func (a *assembler) reviewNotes() []store.ReviewNote {
	pr := a.pr()
	if pr == nil || a.pa == nil {
		return nil
	}
	titleOK := func(k store.Knowledge) bool {
		return k.SessionRef == "" || a.st.SessionIsShared(k.SessionRef)
	}
	note := func(k store.Knowledge) store.ReviewNote {
		return store.ReviewNote{KnowledgeID: k.ID, Type: k.Type, Confidence: k.Confidence, Title: cut(oneLine(k.Title), 160), TitleOK: titleOK(k)}
	}
	diff := a.data.Diff
	var sections []diffSection
	if strings.TrimSpace(diff) != "" && !strings.HasPrefix(strings.TrimSpace(diff), "(no diff") {
		sections = parseDiff(diff)
	}
	var out []store.ReviewNote
	if len(sections) > 0 {
		if list, err := a.st.CoveredKnowledge(a.run.Project, 0); err == nil {
			var covered []coverEntry
			for _, k := range list {
				if !a.membersReadKnowledge(k) {
					continue
				}
				names, paths := coverNames(k.RegressionTest)
				if len(names) == 0 && len(paths) == 0 {
					continue
				}
				covered = append(covered, coverEntry{note: note(k), test: strings.TrimSpace(k.RegressionTest), names: names, paths: paths})
			}
			out = regressionNotes(sections, covered)
		}
	}
	named := map[int64]bool{}
	for _, n := range out {
		named[n.KnowledgeID] = true
	}
	files := diffPaths(diff)
	files = append(files, prFiles(pr)...)
	seen := map[string]bool{}
	var paths []string
	for _, f := range files {
		if f != "" && !seen[f] {
			seen[f] = true
			paths = append(paths, f)
		}
	}
	if list, err := a.st.KnowledgeAnchoredTo(a.run.Project, paths, 60); err == nil {
		anchors := 0
		for _, k := range list {
			if anchors >= memoryAnchors {
				break
			}
			if named[k.ID] || !a.membersReadKnowledge(k) {
				continue
			}
			n := note(k)
			n.Kind = store.NoteAnchor
			out = append(out, n)
			anchors++
		}
	}
	return out
}
