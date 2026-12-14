package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/ghost"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Coverage of the descriptions on the Code tab and in Insights (REQ-433): how
// many files of the folder are described, out of date, exempt or missing. The
// numbers are the ones of the API (ghost.Summarize); each leads to the list of
// paths behind it.

// codeCoverMax bounds the list of paths under the chips.
const codeCoverMax = 200

type codeChip struct {
	Class, Label, N, Href string
	On                    bool
}

type codeCoverPath struct {
	Path, Reason, Tag string
}

type codeCover struct {
	Chips []codeChip
	Paths []codeCoverPath
	// More is the number of paths the list leaves out.
	More int
}

// coverStates are the chips in the order they are shown: the state, the key of its name.
var coverStates = []struct{ state, key, class string }{
	{ghost.StateDescribed, "insights.cover.described", "ok"},
	{ghost.StateStale, "insights.cover.stale", "warn"},
	{"exempt", "insights.cover.exempt", "mute"},
	{ghost.StateMissing, "insights.cover.missing", "bad"},
}

func coverCount(t ghost.Totals, state string) int {
	switch state {
	case ghost.StateDescribed:
		return t.Described
	case ghost.StateStale:
		return t.Stale
	case "exempt":
		return t.ExemptPermanent + t.ExemptTemporary
	}
	return t.Missing
}

func (a *app) coverageOf(remote string) (ghost.CoverageOf, bool) {
	cov, err := ghost.LoadCoverage(a.store, remote, time.Now().UTC())
	return cov, err == nil && len(cov.Inventory.Entries) > 0
}

// codeCoverage sets the chips of a folder of the default branch and, when a
// state is asked for, the paths of that state below the folder. Without a
// reported file list there is nothing honest to say, so the page shows nothing.
func (a *app) codeCoverage(r *http.Request, pa *store.ProjectAccess, view *repoView, v *repoCodeView, folder string) {
	if pa.GateList(view.Project, store.ResGhost, true) != nil {
		return
	}
	cov, ok := a.coverageOf(view.Project)
	if !ok {
		return
	}
	l := a.langFor(r)
	totals, _ := ghost.Summarize(cov.Paths, folder)
	if totals.Total == 0 {
		return
	}
	want := r.URL.Query().Get("state")
	base := view.Href
	if folder != "" {
		base = view.Href + "/tree/" + pathEscapeAll(v.Branch.Name) + "/" + pathEscapeAll(folder)
	}
	c := &codeCover{}
	for _, s := range coverStates {
		n := coverCount(totals, s.state)
		if n == 0 && s.state != want {
			continue
		}
		href := base + "?state=" + url.QueryEscape(s.state)
		on := want == s.state
		if on {
			href = base
		}
		c.Chips = append(c.Chips, codeChip{Class: s.class, Label: l.msg(s.key), N: strconv.Itoa(n), Href: href, On: on})
	}
	// The paths name files; a guest sees the numbers and no list.
	if want != "" && !guestOf(pa, view.Project) {
		for _, p := range cov.Paths {
			if folder != "" && !strings.HasPrefix(p.Path, folder+"/") {
				continue
			}
			if !(p.State == want || (want == "exempt" && p.State == ghost.StateExempt)) {
				continue
			}
			if len(c.Paths) == codeCoverMax {
				c.More++
				continue
			}
			row := codeCoverPath{Path: p.Path, Reason: p.Reason}
			if p.Expired {
				row.Tag = l.msg("insights.cover.ended")
			} else if p.ExemptKind == store.ExemptTemporary {
				row.Tag = l.msg("insights.cover.temporary")
			}
			c.Paths = append(c.Paths, row)
		}
	}
	v.Cover = c
}

// insightsCoverage is the box of the descriptions among the figures of the
// project: the four states with the list behind each.
func (a *app) insightsCoverage(l lang, view *repoView) (insightsPulse, bool) {
	cov, ok := a.coverageOf(view.Project)
	if !ok {
		return insightsPulse{}, false
	}
	totals, _ := ghost.Summarize(cov.Paths, "")
	p := insightsPulse{Title: l.msg("insights.ghosts")}
	for _, s := range coverStates {
		p.Stats = append(p.Stats, insightsStat{Label: l.msg(s.key), N: strconv.Itoa(coverCount(totals, s.state)), Href: view.Href + "?state=" + url.QueryEscape(s.state)})
	}
	return p, true
}
