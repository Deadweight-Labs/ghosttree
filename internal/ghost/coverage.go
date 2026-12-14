package ghost

import (
	"sort"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// States of a path in the coverage (REQ-433).
const (
	StateDescribed = "described"
	StateStale     = "stale"
	StateExempt    = "exempt"
	StateMissing   = "missing"
)

// PathCoverage is the derived state of one file.
type PathCoverage struct {
	Path  string `json:"path"`
	State string `json:"state"`
	// ExemptKind is permanent or temporary, for an exempt path, and for a missing
	// one whose temporary exemption has ended.
	ExemptKind string `json:"exempt_kind,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Person     string `json:"person,omitempty"`
	// Expired is set when a temporary exemption has ended and the path is open
	// again; Why says how.
	Expired bool   `json:"expired,omitempty"`
	Why     string `json:"why,omitempty"`
}

// CoverageInput is what the state is derived from.
type CoverageInput struct {
	Inventory  []store.GhostInventoryEntry
	Ghosts     []store.GhostFile
	Exemptions []store.GhostExemption // in force only
	Reviews    []store.GhostReview
	// Requests holds the state of every request an exemption names.
	Requests map[int64]string
}

// DeriveCoverage gives every file of the inventory its state. A described file
// is described; a stale one is a described file that has changed markedly
// since; otherwise an exemption in force makes it exempt; the rest is missing.
// A temporary exemption that has ended shows as missing, with the old reason.
func DeriveCoverage(in CoverageInput, now time.Time) []PathCoverage {
	ghosts := make(map[string]store.GhostFile, len(in.Ghosts))
	for _, g := range in.Ghosts {
		// An empty description says nothing: the path is still missing.
		if g.Kind != "dir" && strings.TrimSpace(g.Description) != "" {
			ghosts[g.Path] = g
		}
	}
	reviews := make(map[string]store.GhostReview, len(in.Reviews))
	for _, r := range in.Reviews {
		reviews[r.Path] = r
	}
	// Each pattern is compiled once, not once per path.
	var permanent, temporary []compiledExemption
	for _, e := range in.Exemptions {
		if e.RevokedAt != "" {
			continue
		}
		c := compiledExemption{e: e, m: CompilePattern(e.Pattern)}
		if e.Kind == store.ExemptPermanent {
			permanent = append(permanent, c)
		} else {
			temporary = append(temporary, c)
		}
	}

	out := make([]PathCoverage, 0, len(in.Inventory))
	for _, f := range in.Inventory {
		pc := PathCoverage{Path: f.Path, State: StateMissing}
		if g, ok := ghosts[f.Path]; ok {
			pc.State = StateDescribed
			if g.GitBlob != "" && g.GitBlob != f.GitBlob && changedMuch(f.Drift) {
				pc.State = StateStale
			}
			out = append(out, pc)
			continue
		}
		if e, ok := firstMatch(permanent, f.Path); ok {
			pc.State, pc.ExemptKind, pc.Reason, pc.Person = StateExempt, store.ExemptPermanent, e.Reason, e.Person
			out = append(out, pc)
			continue
		}
		if e, ok := firstMatch(temporary, f.Path); ok {
			if why := temporaryEnded(e, f, in.Requests, now); why != "" {
				pc.ExemptKind, pc.Reason, pc.Person, pc.Expired, pc.Why = store.ExemptTemporary, e.Reason, e.Person, true, why
			} else {
				pc.State, pc.ExemptKind, pc.Reason, pc.Person = StateExempt, store.ExemptTemporary, e.Reason, e.Person
			}
			out = append(out, pc)
			continue
		}
		// A path looked at and left undescribed ("nothing to say") is a temporary
		// exemption bound to the file's version, without a reason of its own.
		if r, ok := reviews[f.Path]; ok {
			if r.GitBlob == f.GitBlob || !changedMuch(f.Drift) {
				pc.State, pc.ExemptKind, pc.Reason, pc.Person = StateExempt, store.ExemptTemporary, "nothing to say beyond the code", r.Person
			} else {
				pc.ExemptKind, pc.Reason, pc.Person, pc.Expired, pc.Why = store.ExemptTemporary, "nothing to say beyond the code", r.Person, true, "changed"
			}
		}
		out = append(out, pc)
	}
	return out
}

// changedMuch: the file differs from the version a decision was made on by more
// than the drift threshold, or by an amount that could not be measured.
func changedMuch(drift int) bool { return drift < 0 || drift > driftThreshold }

type compiledExemption struct {
	e store.GhostExemption
	m *Matcher
}

// firstMatch returns the newest exemption (the list is newest first) whose
// pattern covers the path.
func firstMatch(list []compiledExemption, p string) (store.GhostExemption, bool) {
	for _, c := range list {
		if c.m.Match(p) {
			return c.e, true
		}
	}
	return store.GhostExemption{}, false
}

// temporaryEnded names why a temporary exemption no longer holds: a clearly
// changed file, a passed expiry date or a finished request; empty while it holds.
func temporaryEnded(e store.GhostExemption, f store.GhostInventoryEntry, requests map[int64]string, now time.Time) string {
	if e.ExpiresAt != "" {
		if t, err := time.Parse(time.RFC3339, e.ExpiresAt); err == nil && !now.Before(t) {
			return "expired"
		}
	}
	if e.RequestID > 0 && requests[e.RequestID] != "" && requests[e.RequestID] != "open" {
		return "request"
	}
	if e.GitBlob != "" && e.GitBlob != f.GitBlob && changedMuch(f.Drift) {
		return "changed"
	}
	return ""
}

// Totals counts paths by state.
type Totals struct {
	Total           int `json:"total"`
	Described       int `json:"described"`
	Stale           int `json:"stale"`
	ExemptPermanent int `json:"exempt_permanent"`
	ExemptTemporary int `json:"exempt_temporary"`
	Missing         int `json:"missing"`
	// Expired counts missing paths whose temporary exemption has ended; they are
	// part of Missing, not in addition to it.
	Expired int `json:"expired"`
}

// Add counts one path.
func (t *Totals) Add(p PathCoverage) {
	t.Total++
	switch p.State {
	case StateDescribed:
		t.Described++
	case StateStale:
		t.Stale++
	case StateExempt:
		if p.ExemptKind == store.ExemptPermanent {
			t.ExemptPermanent++
		} else {
			t.ExemptTemporary++
		}
	default:
		t.Missing++
		if p.Expired {
			t.Expired++
		}
	}
}

// Child is one entry directly below a prefix: a directory with the numbers of
// everything below it, or a file with its own state.
type Child struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"` // dir|file
	Totals Totals `json:"totals"`
	State  string `json:"state,omitempty"`
}

// Summarize sums the paths under a prefix and splits them by the entry directly
// below the prefix, directories first.
func Summarize(paths []PathCoverage, prefix string) (Totals, []Child) {
	prefix = strings.Trim(prefix, "/")
	var all Totals
	kids := map[string]*Child{}
	for _, p := range paths {
		rest := p.Path
		if prefix != "" {
			if !strings.HasPrefix(p.Path, prefix+"/") {
				continue
			}
			rest = p.Path[len(prefix)+1:]
		}
		all.Add(p)
		name, _, nested := strings.Cut(rest, "/")
		full := name
		if prefix != "" {
			full = prefix + "/" + name
		}
		c := kids[full]
		if c == nil {
			c = &Child{Path: full, Kind: "file", State: p.State}
			if nested {
				c.Kind, c.State = "dir", ""
			}
			kids[full] = c
		}
		c.Totals.Add(p)
	}
	out := make([]Child, 0, len(kids))
	for _, c := range kids {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind == "dir"
		}
		return out[i].Path < out[j].Path
	})
	return all, out
}

// Share is the part of the files that is described or exempt, in whole percent:
// what the coverage counts as dealt with. Stale files do not count; they are
// described but wrong, and that is the point of telling them apart.
func (t Totals) Share() int {
	if t.Total == 0 {
		return 0
	}
	return (t.Described + t.ExemptPermanent + t.ExemptTemporary) * 100 / t.Total
}

// CoverageAnswer is what the server answers to the question for the coverage of
// a project below a prefix.
type CoverageAnswer struct {
	Project string `json:"project"`
	Prefix  string `json:"prefix"`
	// Inventory is false until a checkout has reported the files of the project;
	// the numbers are zero then, which is not the same as "nothing to describe".
	Inventory bool    `json:"inventory"`
	Branch    string  `json:"branch,omitempty"`
	AsOf      string  `json:"as_of,omitempty"`
	Share     int     `json:"share"`
	Totals    Totals  `json:"totals"`
	Children  []Child `json:"children"`
	// Paths is the list of one state, when asked for with state=.
	Paths []PathCoverage `json:"paths,omitempty"`
	// Paused is the number of members' exemptions on hold, for a lead to look at.
	Paused int `json:"paused,omitempty"`
	// Truncated says the list of paths was cut at the limit of the answer.
	Truncated bool `json:"truncated,omitempty"`
	// Expired are the paths whose temporary exemption has ended: they are open
	// again, with the old reason.
	Expired []PathCoverage `json:"expired,omitempty"`
}

// ExemptionRequest is the body of a new exemption.
type ExemptionRequest struct {
	Project   string `json:"project"`
	Pattern   string `json:"pattern"`
	Kind      string `json:"kind"`
	Reason    string `json:"reason"`
	GitBlob   string `json:"git_blob,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
	RequestID int64  `json:"request_id,omitempty"`
}
