package workflow

import (
	"path"
	"strings"
)

// What counts as code in a diff. A review proves a criterion with a line the diff
// adds, and a pull request can add any text it likes: a page that tells the
// reviewer what to conclude, a comment, a docstring, a data file. So only the
// code of a file of a known source language counts (an allowlist: every other
// file is not code), with its comments taken out: a line comment, a trailing
// comment, and the lines inside a block comment, which is followed from line to
// line of the hunk (context lines included, since a block may open on one).
//
// What stays a residual risk: a string literal is code, so a pull request can
// still carry a sentence in a string. A hunk that starts inside a block comment
// is not known to do so, and its first lines count until the comment ends.

// lang is the family of comment syntax of a source file.
type lang int

const (
	langNone   lang = iota // not code
	langSlash              // // and /* */
	langHash               // #
	langPython             // # and """ """ / ''' '''
	langSQL                // -- and /* */
	langMarkup             // <!-- --> and {{/* */}}
)

var sourceExt = map[string]lang{
	".go": langSlash, ".js": langSlash, ".mjs": langSlash, ".cjs": langSlash, ".ts": langSlash, ".tsx": langSlash, ".jsx": langSlash,
	".java": langSlash, ".kt": langSlash, ".kts": langSlash, ".swift": langSlash, ".c": langSlash, ".h": langSlash, ".cc": langSlash,
	".cpp": langSlash, ".hpp": langSlash, ".cs": langSlash, ".rs": langSlash, ".css": langSlash, ".scss": langSlash, ".php": langSlash,
	".py": langPython, ".rb": langHash, ".sh": langHash, ".bash": langHash,
	".sql":  langSQL,
	".html": langMarkup, ".tmpl": langMarkup, ".gohtml": langMarkup,
}

// proseDirs hold text and examples, not what the program does: a file there
// is no proof, whatever its extension.
var proseDirs = map[string]bool{"docs": true, "doc": true, "documentation": true, "examples": true, "example": true, "testdata": true, "fixtures": true, "samples": true, "vendor": true, "node_modules": true}

// langOf says which comment syntax a file has, langNone when it is not code.
func langOf(p string) lang {
	lp := strings.ToLower(p)
	for _, seg := range strings.Split(path.Dir(lp), "/") {
		if proseDirs[seg] {
			return langNone
		}
	}
	// Configuration of the pipelines is code; other YAML is data.
	if ext := path.Ext(lp); (ext == ".yml" || ext == ".yaml") && strings.HasPrefix(lp, ".github/workflows/") {
		return langHash
	}
	return sourceExt[path.Ext(lp)]
}

// commentState follows a block comment from line to line.
type commentState struct{ closer string }

// stripComments returns the code of one line: what is outside comments, with the
// text of strings kept. It updates the state of a block comment.
func stripComments(line string, l lang, st *commentState) string {
	var out strings.Builder
	var quote byte
	for i := 0; i < len(line); {
		if st.closer != "" {
			j := strings.Index(line[i:], st.closer)
			if j < 0 {
				return out.String()
			}
			i += j + len(st.closer)
			st.closer = ""
			continue
		}
		rest := line[i:]
		c := line[i]
		if quote != 0 {
			out.WriteByte(c)
			switch {
			case c == '\\' && i+1 < len(line):
				out.WriteByte(line[i+1])
				i += 2
				continue
			case c == quote:
				quote = 0
			}
			i++
			continue
		}
		switch {
		case l == langSlash && strings.HasPrefix(rest, "//"),
			(l == langHash || l == langPython) && c == '#',
			l == langSQL && strings.HasPrefix(rest, "--"):
			return out.String()
		case (l == langSlash || l == langSQL) && strings.HasPrefix(rest, "/*"):
			st.closer = "*/"
			i += 2
			continue
		case l == langMarkup && strings.HasPrefix(rest, "<!--"):
			st.closer = "-->"
			i += 4
			continue
		case l == langMarkup && strings.HasPrefix(rest, "{{/*"):
			st.closer = "*/}}"
			i += 4
			continue
		case l == langPython && (strings.HasPrefix(rest, `"""`) || strings.HasPrefix(rest, `'''`)):
			st.closer = rest[:3]
			i += 3
			continue
		case l != langMarkup && (c == '"' || c == '\'' || c == '`'):
			quote = c
		}
		out.WriteByte(c)
		i++
	}
	return out.String()
}
