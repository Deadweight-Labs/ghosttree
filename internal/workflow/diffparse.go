package workflow

import (
	"path"
	"regexp"
	"strings"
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

// diffSection is the part of a diff that belongs to one file.
type diffSection struct {
	path string
	// added are the lines the diff adds; code the added lines that are code (no
	// comment-only line in a source file); all every added and removed line.
	added, code, all string
}

var (
	hunkHeader   = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+\d+(?:,(\d+))? @@`)
	forgeHeader  = regexp.MustCompile(`^--- (.+) \((?:added|modified|removed|renamed|changed|copied|unchanged)[^)]*, \+\d+ -\d+\)$`)
	commentStart = []string{"//", "#", "/*", "*", "--", ";", "<!--", "'''", `"""`, "%"}
)

// prose files hold text, not code: every added line counts there.
func proseFile(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".md", ".txt", ".rst", ".html", ".htm", ".json", ".yml", ".yaml", ".toml", ".csv", ".tmpl":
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
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

// parseDiff splits a diff of either shape into its files.
func parseDiff(diff string) []diffSection {
	var out []diffSection
	var added, code, all []string
	cur, have := "", false
	oldRem, newRem := 0, 0
	flush := func() {
		if have {
			out = append(out, diffSection{path: cur, added: strings.Join(added, "\n"), code: strings.Join(code, "\n"), all: strings.Join(all, "\n")})
		}
		added, code, all = nil, nil, nil
	}
	start := func(p string) {
		flush()
		cur, have, oldRem, newRem = strings.TrimSpace(p), true, 0, 0
	}
	for _, line := range strings.Split(diff, "\n") {
		if oldRem > 0 || newRem > 0 {
			switch {
			case strings.HasPrefix(line, "+"):
				newRem--
				added = append(added, line[1:])
				all = append(all, line[1:])
				if proseFile(cur) || !commentOnly(line[1:]) {
					code = append(code, line[1:])
				}
				continue
			case strings.HasPrefix(line, "-"):
				oldRem--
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
				start(line[i+3:])
			}
		case forgeHeader.MatchString(line):
			start(forgeHeader.FindStringSubmatch(line)[1])
		case hunkHeader.MatchString(line):
			m := hunkHeader.FindStringSubmatch(line)
			oldRem, newRem = atoiOr(m[1], 1), atoiOr(m[2], 1)
		}
	}
	flush()
	return out
}

// diffPaths are the files a diff of either shape names.
func diffPaths(diff string) []string {
	var out []string
	for _, s := range parseDiff(diff) {
		out = append(out, s.path)
	}
	return out
}
