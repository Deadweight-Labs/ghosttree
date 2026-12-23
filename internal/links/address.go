package links

import (
	"net/url"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// The address of a project below /ui/, written and read in one place so that the
// links tools hand out and the pages that answer them cannot drift apart:
//
//	{owner}/{repo}           a repository on github.com
//	{host}/{owner}/{repo}    a repository on another host
//	-/{org}/{name}           a named project without a host
//	~/{id}                   any other id (a path behind ssh, a subgroup), as one
//	                         segment: "~" is written ~0 and "/" is written ~1
//
// The id of the last form is not percent-encoded slash by slash because proxies and
// routers disagree about %2F, and an empty segment ("ai//opt/x") does not survive
// their path cleaning at all. GitHub has no owner called "-" or "~"; a project somebody
// named that way keeps its host in the address.
const (
	hostGitHub   = "github.com"
	markHostless = "-"
	markOther    = "~"
)

var (
	idEscaper   = strings.NewReplacer("~", "~0", "/", "~1")
	idUnescaper = strings.NewReplacer("~1", "/", "~0", "~")
)

// ProjectPath is the address of a project below /ui/, escaped and without a leading
// slash. It is empty for a value that names no project: a bare word or a local path.
func ProjectPath(remote string) string {
	id := scope.NormalizeRemote(remote)
	if !strings.Contains(id, "/") || strings.HasPrefix(id, "/") {
		return ""
	}
	if scope.IsNamedProject(id) {
		return markHostless + "/" + id
	}
	parts := strings.Split(id, "/")
	if len(parts) != 3 || !strings.Contains(parts[0], ".") || !plainSegments(parts) {
		return markOther + "/" + esc(idEscaper.Replace(id))
	}
	// An owner that reads as one of the marks keeps its host: the short form would be
	// the address of another project.
	if parts[0] == hostGitHub && !strings.Contains(parts[1], ".") && parts[1] != markHostless && parts[1] != markOther {
		parts = parts[1:]
	}
	for i, p := range parts {
		parts[i] = esc(p)
	}
	return strings.Join(parts, "/")
}

// plainSegments says whether each segment survives as a segment of a path.
func plainSegments(parts []string) bool {
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return false
		}
	}
	return true
}

// ParseProjectPath reads the unescaped segments after /ui/: the id of the project and
// what follows it. ok is false when there are too few segments.
func ParseProjectPath(segs []string) (remote string, rest []string, ok bool) {
	switch {
	case len(segs) >= 2 && segs[0] == markOther:
		return scope.NormalizeRemote(idUnescaper.Replace(segs[1])), segs[2:], true
	case len(segs) >= 3 && segs[0] == markHostless:
		return scope.NormalizeRemote(segs[1] + "/" + segs[2]), segs[3:], true
	case len(segs) >= 3 && strings.Contains(segs[0], "."):
		return scope.NormalizeRemote(strings.Join(segs[:3], "/")), segs[3:], true
	case len(segs) >= 2:
		return scope.NormalizeRemote(hostGitHub + "/" + segs[0] + "/" + segs[1]), segs[2:], true
	}
	return "", nil, false
}

// ProjectOfPath is the project of an address as ProjectPath writes it, "" when it
// names none.
func ProjectOfPath(path string) string {
	segs := strings.Split(path, "/")
	for i, s := range segs {
		u, err := url.PathUnescape(s)
		if err != nil || u == "" {
			return ""
		}
		segs[i] = u
	}
	remote, rest, ok := ParseProjectPath(segs)
	if !ok || len(rest) > 0 {
		return ""
	}
	return remote
}
