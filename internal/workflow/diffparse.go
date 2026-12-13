package workflow

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
)

// The one reader of the diff input (pr.diff). The server builds that input in
// two shapes: forge.PullRequestDiff (the App) writes, per file, a line
// "--- <path> (<status>, +<n> -<n>)" and then the raw patch of GitHub, which starts
// at its first "@@" and has no "diff --git" line; a unified diff of git has
// "diff --git a/<path> b/<path>" lines. Both are read here, so that blocks do not
// each assume one of them. A file header is only recognised outside a hunk, and
// the hunk is followed by its line counts (the "@@ -a,b +c,d @@" line), so a
// line of CONTENT that looks like a header ("-- x (y, +1 -2)" removed, or "+++ b/x"
// added) can never start a file of its own or name a path.
//
// The diff may be only a part of the change: the App stops at a size bound and at
// the last page of files, the assembler cuts it again, and a file without a patch
// has a header and nothing else. diffIncomplete says so, and a review that rests on
// an incomplete diff never passes.

// diffSection is the part of a diff that belongs to one file.
type diffSection struct {
	path string
	// added are the lines the diff adds; code the added lines that count as proof
	// of what the code does (no comment-only line, nothing in a file of prose or
	// test data); all every added and removed line.
	added, code, all string
	// wantAdd and wantDel are the counts of the header of the App's shape (-1:
	// the shape has none); gotAdd and gotDel what was read.
	wantAdd, wantDel, gotAdd, gotDel int
	// status is the status of the file in the App's header, noPatch says the App
	// marked it as having changes but no patch.
	status  string
	noPatch bool
}

// incomplete says the file shows less than its header counts: it has no patch
// although it changes lines (the App's mark, or counts without any hunk), or it
// is cut in the middle. A removed file and a rename without changes are no
// exception to what they show, so they do not count.
func (s diffSection) incomplete() bool {
	if s.noPatch {
		// What a removal took away may contradict a criterion (a deleted test), so
		// a removed file without its patch is no exception.
		return true
	}
	if s.wantAdd < 0 {
		return false
	}
	if s.status == "removed" {
		return s.wantDel > 0 && s.gotDel < s.wantDel
	}
	return s.gotAdd < s.wantAdd || s.gotDel < s.wantDel
}

var (
	hunkHeader   = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+\d+(?:,(\d+))? @@`)
	forgeHeader  = regexp.MustCompile(`^--- (.+) \((added|modified|removed|renamed|changed|copied|unchanged)[^)]*, \+(\d+) -(\d+)\)$`)
	commentStart = []string{"//", "#", "/*", "*", "--", ";", "<!--", "'''", `"""`, "%"}
)

// notCode says a file holds prose, documentation or test data: a line there may
// say anything (a pull request can add a page that tells the reviewer what to
// conclude), so it is no proof of what the code does.
func notCode(p string) bool {
	lp := strings.ToLower(p)
	if strings.Contains(lp, "testdata/") || strings.Contains(lp, "/fixtures/") || strings.HasPrefix(lp, "docs/") || strings.Contains(lp, "/docs/") {
		return true
	}
	switch path.Ext(lp) {
	case ".md", ".txt", ".rst", ".html", ".htm", ".json", ".yml", ".yaml", ".toml", ".csv", ".tmpl", ".xml", ".svg", ".adoc":
		return true
	}
	return false
}

// commentOnly says whether a line of source holds nothing but a comment: a
// comment may say anything, so it proves nothing about what the code does.
func commentOnly(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return true
	}
	for _, p := range commentStart {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func atoiOr(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// parseDiff splits a diff of either shape into its files.
func parseDiff(diff string) []diffSection {
	var out []diffSection
	var added, code, all []string
	var cur diffSection
	have := false
	oldRem, newRem := 0, 0
	flush := func() {
		if have {
			cur.added, cur.code, cur.all = strings.Join(added, "\n"), strings.Join(code, "\n"), strings.Join(all, "\n")
			out = append(out, cur)
		}
		added, code, all = nil, nil, nil
	}
	start := func(p, status string, wantAdd, wantDel int) {
		flush()
		cur, have, oldRem, newRem = diffSection{path: strings.TrimSpace(p), status: status, wantAdd: wantAdd, wantDel: wantDel}, true, 0, 0
	}
	for _, line := range strings.Split(diff, "\n") {
		if oldRem > 0 || newRem > 0 {
			switch {
			case strings.HasPrefix(line, "+"):
				newRem--
				cur.gotAdd++
				added = append(added, line[1:])
				all = append(all, line[1:])
				if !notCode(cur.path) && !commentOnly(line[1:]) {
					code = append(code, line[1:])
				}
				continue
			case strings.HasPrefix(line, "-"):
				oldRem--
				cur.gotDel++
				all = append(all, line[1:])
				continue
			case strings.HasPrefix(line, `\`):
				continue
			case strings.HasPrefix(line, " ") || line == "":
				oldRem--
				newRem--
				continue
			}
			// Not a hunk line: the counts were wrong (a truncated patch); leave the hunk.
			oldRem, newRem = 0, 0
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			if i := strings.LastIndex(line, " b/"); i >= 0 {
				start(line[i+3:], "", -1, -1)
			}
		case forgeHeader.MatchString(line):
			m := forgeHeader.FindStringSubmatch(line)
			start(m[1], m[2], atoiOr(m[3], 0), atoiOr(m[4], 0))
		case line == forge.NoPatchMarker && have && !cur.noPatch && cur.gotAdd+cur.gotDel == 0:
			// Only the line right after a header counts: inside a hunk the same
			// text is content (it starts with a marker character there).
			cur.noPatch = true
		case hunkHeader.MatchString(line):
			m := hunkHeader.FindStringSubmatch(line)
			oldRem, newRem = atoiOr(m[1], 1), atoiOr(m[2], 1)
		}
	}
	flush()
	return out
}

// diffIncomplete says the diff is not the whole change: there is none, it was
// cut (by the App or by the assembler), or a file shows less than its header
// counts (no patch, or cut in the middle).
func diffIncomplete(diff string, sections []diffSection) bool {
	t := strings.TrimSpace(diff)
	if t == "" || strings.HasPrefix(t, "(no diff") || strings.HasSuffix(t, forge.DiffTruncatedMarker) {
		return true
	}
	for _, s := range sections {
		if s.incomplete() {
			return true
		}
	}
	return false
}

// cutDiff bounds the diff input and marks the cut, so that nobody takes what is
// left for the whole change.
func cutDiff(d string, max int) string {
	if len(d) <= max {
		return d
	}
	return strings.TrimRight(cut(d, max), " …") + "\n" + forge.DiffTruncatedMarker
}

// diffPaths are the files a diff of either shape names.
func diffPaths(diff string) []string {
	var out []string
	for _, s := range parseDiff(diff) {
		out = append(out, s.path)
	}
	return out
}
