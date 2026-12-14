package ghost

import (
	"errors"
	"regexp"
	"strings"
	"unicode"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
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
// better than it is; the counter-check is in coverage_test.go.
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

// Limits of what a client may send.
const (
	MaxPatternLen = 256
	MaxPathLen    = 1024
	// MaxExemptionsPerProject bounds the exemptions in force: each is matched
	// against every file.
	MaxExemptionsPerProject = 500
)

// ErrBadPattern is the answer to a path or pattern that cannot be one.
var ErrBadPattern = errors.New("not a repository-relative path or pattern")

// CleanPath checks a repository-relative path or pattern the same way for the
// REST API and the MCP tool: slash-separated, no ".." segment, no control
// characters, not the ghost tree itself, not longer than max.
func CleanPath(p string, max int) (string, error) {
	p = strings.Trim(strings.TrimSpace(p), "/")
	if p == "" || len(p) > max || strings.Contains(p, `\`) {
		return "", ErrBadPattern
	}
	for _, r := range p {
		if unicode.IsControl(r) {
			return "", ErrBadPattern
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." || seg == "." || seg == "" {
			return "", ErrBadPattern
		}
	}
	if p == ".ghosttree" || strings.HasPrefix(p, ".ghosttree/") {
		return "", ErrBadPattern
	}
	return p, nil
}

// HasGlob says whether a pattern holds a wildcard.
func HasGlob(p string) bool { return strings.ContainsAny(p, "*?") }

// IsBroadPattern says whether a pattern names everything: only stars, slashes
// and dots. Such an exemption would make the whole repository "exempt".
func IsBroadPattern(pattern string) bool {
	return strings.Trim(strings.TrimSpace(pattern), "*/?.") == ""
}

// Matcher is a pattern compiled once, so that matching every file of a
// repository costs one compile per pattern and not one per path.
type Matcher struct {
	pattern string
	re      *regexp.Regexp
}

// CompilePattern compiles a path, a directory or a glob: "*" stands for
// anything within one segment, "**" for any number of segments. A pattern
// without a slash is meant for the name, anywhere in the tree, as in a
// .gitignore ("*.lock"); with a slash it is anchored at the root, and a leading
// "**/" lifts that again. A path that is a directory takes everything below it.
func CompilePattern(pattern string) *Matcher {
	pattern = strings.Trim(strings.TrimSpace(pattern), "/")
	m := &Matcher{pattern: pattern}
	if pattern == "" {
		return m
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
	b.WriteString("(?:/.*)?$")
	if re, err := regexp.Compile(b.String()); err == nil {
		m.re = re
	}
	return m
}

// Match says whether a repository-relative path falls under the pattern.
func (m *Matcher) Match(p string) bool {
	p = strings.Trim(p, "/")
	if m == nil || m.pattern == "" || p == "" {
		return false
	}
	if m.pattern == p || strings.HasPrefix(p, m.pattern+"/") {
		return true
	}
	return m.re != nil && m.re.MatchString(p)
}

// MatchPattern is CompilePattern(pattern).Match(p), for one path.
func MatchPattern(pattern, p string) bool { return CompilePattern(pattern).Match(p) }

// What a member may exempt (REQ-433). A lead's exemptions are not limited; a
// member's are, because the coverage is what the lead reads, and a member could
// otherwise report a tiny file list and exempt "*.go", or split a wide pattern
// into many small ones.
const (
	// MinListForMembers: below this many files the list says too little to judge
	// how much a pattern covers, and a member may only name single files.
	MinListForMembers = 50
	// MemberSharePercent caps the files all exemptions of members together cover.
	MemberSharePercent = 20
	wideMin            = 10
	wideShare          = 5 // a fifth
)

// WideForMember says whether a pattern is for a lead only: with a list too small
// to judge, every glob and every name that is no file with an extension; with a
// usable list, a glob that covers a fifth of it (and at least ten files) or a
// directory (a name that covers more than one file).
func WideForMember(pattern string, paths []string) bool {
	if len(paths) < MinListForMembers {
		if HasGlob(pattern) {
			return true
		}
		base := pattern[strings.LastIndex(pattern, "/")+1:]
		if !strings.Contains(strings.TrimPrefix(base, "."), ".") {
			return true
		}
		for _, p := range paths {
			if strings.HasPrefix(p, pattern+"/") {
				return true
			}
		}
		return false
	}
	n := CountMatches(CompilePattern(pattern), paths)
	if HasGlob(pattern) {
		return n >= wideMin && n*wideShare >= len(paths)
	}
	return n > 1
}

// CountMatches counts the paths a pattern covers.
func CountMatches(m *Matcher, paths []string) int {
	n := 0
	for _, p := range paths {
		if m.Match(p) {
			n++
		}
	}
	return n
}

// MembersCoverTooMuch says whether the patterns together cover more than
// MemberSharePercent of the list. A list too small to judge never lets them cover
// a share: WideForMember already limits a member to single files there.
func MembersCoverTooMuch(patterns []string, paths []string) bool {
	if len(paths) < MinListForMembers {
		return false
	}
	ms := make([]*Matcher, len(patterns))
	for i, p := range patterns {
		ms[i] = CompilePattern(p)
	}
	covered := 0
	for _, p := range paths {
		for _, m := range ms {
			if m.Match(p) {
				covered++
				break
			}
		}
	}
	return covered*100 > len(paths)*MemberSharePercent
}

// PauseMembersExemptions decides, for a new file list, which exemptions of
// members stay in force: oldest first, each must not be wide for a member and
// must keep the members' total under the cap. The rest is paused, not deleted.
// exemptions are those in force, newest first; the answer maps the numbers of
// the members' ones to paused or not.
func PauseMembersExemptions(exemptions []store.GhostExemption, paths []string) map[int64]bool {
	out := map[int64]bool{}
	var kept []string
	for i := len(exemptions) - 1; i >= 0; i-- {
		e := exemptions[i]
		if e.ByLead || e.Default || e.RevokedAt != "" {
			continue
		}
		if WideForMember(e.Pattern, paths) || MembersCoverTooMuch(append(append([]string{}, kept...), e.Pattern), paths) {
			out[e.ID] = true
			continue
		}
		kept = append(kept, e.Pattern)
		out[e.ID] = false
	}
	return out
}
