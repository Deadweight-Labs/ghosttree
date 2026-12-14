package ghost

import (
	"regexp"
	"strings"
	"sync"
)

// DefaultExemption is one permanent pattern a project starts with: files nobody
// describes because the code, or nothing at all, says everything there is.
type DefaultExemption struct {
	Pattern string
	Reason  string
}

// DefaultExemptions is the starting list of permanent exemptions of a project
// (REQ-433). It is copied into the project once and from then on belongs to the
// project: a pattern can be taken back there without touching this list.
//
// Like the incidental list it is picked by eye and not measured. A pattern that
// is too wide hides real source files from the coverage, which then reads as
// better than it is; the counter-check is in exempt_test.go.
func DefaultExemptions() []DefaultExemption {
	var out []DefaultExemption
	add := func(reason string, patterns ...string) {
		for _, p := range patterns {
			out = append(out, DefaultExemption{Pattern: p, Reason: reason})
		}
	}
	add("lockfile", "go.sum", "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "Cargo.lock", "*.lock")
	add("generated file", "*_gen.go", "*.pb.go", "*.min.js", "*.min.css")
	add("test data", "**/testdata/**")
	add("vendored code", "vendor/**", "node_modules/**")
	add("binary file", "*.png", "*.jpg", "*.jpeg", "*.gif", "*.webp", "*.ico", "*.pdf",
		"*.woff", "*.woff2", "*.ttf", "*.otf", "*.zip", "*.gz", "*.tar", "*.db", "*.wasm")
	return out
}

var (
	patternMu    sync.Mutex
	patternCache = map[string]*regexp.Regexp{}
)

// MatchPattern says whether a repository-relative path falls under a pattern.
// A pattern is a path, a directory (it takes everything below) or a glob:
// "*" stands for anything within one segment, "**" for any number of segments.
// A pattern without a slash is meant for the name, anywhere in the tree, as in
// a .gitignore ("*.lock"); with a slash it is anchored at the root, and a
// leading "**/" lifts that again.
func MatchPattern(pattern, p string) bool {
	pattern = strings.Trim(strings.TrimSpace(pattern), "/")
	p = strings.Trim(p, "/")
	if pattern == "" || p == "" {
		return false
	}
	if pattern == p || strings.HasPrefix(p, pattern+"/") {
		return true
	}
	re := compilePattern(pattern)
	return re != nil && re.MatchString(p)
}

func compilePattern(pattern string) *regexp.Regexp {
	patternMu.Lock()
	defer patternMu.Unlock()
	if re, ok := patternCache[pattern]; ok {
		return re
	}
	if len(patternCache) > 4096 {
		patternCache = map[string]*regexp.Regexp{}
	}
	var b strings.Builder
	b.WriteString("^")
	if !strings.Contains(pattern, "/") {
		b.WriteString("(?:.*/)?")
	}
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				i++
				if i+1 < len(pattern) && pattern[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	// What a pattern names as a directory takes everything below it.
	b.WriteString("(?:/.*)?$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		re = nil
	}
	patternCache[pattern] = re
	return re
}

// IsBroadPattern says whether a pattern names everything: only stars and
// slashes. Such an exemption would make the whole repository "exempt".
func IsBroadPattern(pattern string) bool {
	return strings.Trim(strings.TrimSpace(pattern), "*/?.") == ""
}
