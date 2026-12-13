package workflow

import (
	"path"
	"strings"
	"unicode/utf8"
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
	langNone      lang = iota // not code
	langSlash                 // // and /* */; " and ' make strings
	langSlashChar             // the same, but ' is only a character literal (Go, Rust, Swift, C, Java ...)
	langHash                  // #
	langPython                // # and """ """ / ''' '''
	langPHP                   // //, # and /* */; strings with " and '
	langRuby                  // # and =begin / =end
	langSQL                   // -- and /* */
	langMarkup                // <!-- --> and {{/* */}}
)

var sourceExt = map[string]lang{
	".js": langSlash, ".mjs": langSlash, ".cjs": langSlash, ".ts": langSlash, ".tsx": langSlash, ".jsx": langSlash, ".css": langSlash, ".scss": langSlash,
	".php": langPHP,
	".go":  langSlashChar, ".java": langSlashChar, ".kt": langSlashChar, ".kts": langSlashChar, ".swift": langSlashChar, ".c": langSlashChar, ".h": langSlashChar,
	".cc": langSlashChar, ".cpp": langSlashChar, ".hpp": langSlashChar, ".cs": langSlashChar, ".rs": langSlashChar,
	".py": langPython, ".rb": langRuby, ".sh": langHash, ".bash": langHash,
	".sql": langSQL,
	// Markup (.html, .tmpl, .gohtml) is not here on purpose: the visible text
	// between its tags is prose, and a page can say anything in it.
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

// rubyEnd marks the state of a Ruby block comment, which ends only with a line
// that starts with =end.
const rubyEnd = "\x00=end"

// rubyKeyword says whether the line starts with the keyword and then ends or has
// a blank.
func rubyKeyword(line, kw string) bool {
	return strings.HasPrefix(line, kw) && (len(line) == len(kw) || line[len(kw)] == ' ' || line[len(kw)] == '\t' || line[len(kw)] == '\r')
}

// commentState follows a block comment from line to line.
type commentState struct{ closer string }

// stripComments returns the code of one line: what is outside comments, with the
// text of strings kept. It updates the state of a block comment.
func stripComments(line string, l lang, st *commentState) string {
	var out strings.Builder
	var quote byte
	quoteAt := 0
	if st.closer == rubyEnd {
		// Only a line that starts with =end (and then ends or has blanks) closes
		// it; anywhere else in a line the text is still comment.
		if rubyKeyword(line, "=end") {
			st.closer = ""
		}
		return ""
	}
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
		case (l == langSlash || l == langSlashChar || l == langPHP) && strings.HasPrefix(rest, "//"),
			(l == langHash || l == langRuby || l == langPython || l == langPHP) && c == '#',
			l == langSQL && strings.HasPrefix(rest, "--"):
			return out.String()
		case l == langRuby && i == 0 && rubyKeyword(rest, "=begin"):
			// A block comment of Ruby: from =begin at the start of a line to the
			// line that starts with =end. The whole of both lines is comment.
			st.closer = rubyEnd
			return ""
		case (l == langSlash || l == langSlashChar || l == langPHP || l == langSQL) && strings.HasPrefix(rest, "/*"):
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
		case l == langSlashChar && c == '\'':
			// A character literal ('x', '\n') is code and stays; any other ' (a
			// Rust lifetime, a Swift label) is just a character and opens no string.
			if n := charLiteralLen(rest); n > 0 {
				out.WriteString(rest[:n])
				i += n
				continue
			}
		case l != langMarkup && (c == '"' || c == '\'' || c == '`'):
			quote = c
			quoteAt = out.Len()
		}
		out.WriteByte(c)
		i++
	}
	if quote != 0 {
		// A quote that the line does not close is not read as a string that goes
		// on: what follows it (a comment after a lifetime, say) is not known to be
		// code, so it is dropped, fail-closed.
		return out.String()[:quoteAt]
	}
	return out.String()
}

// charLiteralLen is the length of the character literal that rest starts with
// ('x' or an escape such as '\n' or '\u{1F600}'), 0 when it starts none.
func charLiteralLen(rest string) int {
	if len(rest) < 3 || rest[0] != '\'' {
		return 0
	}
	if rest[1] == '\\' {
		if j := strings.IndexByte(rest[2:], '\''); j >= 0 && j < 12 {
			return 2 + j + 1
		}
		return 0
	}
	if rest[1] == '\'' {
		return 0
	}
	_, w := utf8.DecodeRuneInString(rest[1:])
	if 1+w < len(rest) && rest[1+w] == '\'' {
		return 2 + w
	}
	return 0
}
