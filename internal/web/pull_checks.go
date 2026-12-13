package web

import (
	"html/template"
	"strconv"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The line above the conversation of a pull request and its tab "Checks" (REQ-843).
// Both only read: the checks are the state GitHub reported for the latest commit
// (stored with the commit), the criteria are those of the work package. The merge
// itself stays on GitHub; the page links there and writes nothing to it (KN-4509).

const pullTabChecks = "checks"

// statusPart is one cell of the line: a tone (ok, bad, wait, mute), an optional icon and words.
type statusPart struct {
	Tone, Icon, Text string
}

// pullStatus is the line above the conversation: how the checks stand, how many
// required criteria of the package are still open, and the way to the merge.
type pullStatus struct {
	Checks, Criteria statusPart
	// Gate is the verdict of the review of ghosttree on the merge (REQ-838); nil while there is none.
	Gate *pullGate
	// MergeHref leads to the pull request on GitHub, only while it is open.
	MergeHref, MergeText string
	// Done says the pull request is merged or closed; its word replaces the link.
	Done statusPart
}

// pullChecksTab is the tab "Checks": the state of the latest commit as GitHub
// reported it, and what ghosttree knows from the package.
type pullChecksTab struct {
	// Commit is the latest commit as a pill ("" when none is known).
	Commit template.HTML
	CI     statusPart
	// Known says GitHub reported a state for the commit.
	Known bool
}

// pullSide is the column of facts of a pull request: its author, the work package,
// the features its paths touch, and under "Development" its branch and the issues
// the package carries.
func (a *app) pullSide(l lang, view *repoView, visible branchVisible, d store.PullDetail, v *pullView) *sideBar {
	s := newSideBar(l)
	if d.Package != nil {
		s.set(sidePackage, []factItem{{Text: v.Side.Package, Href: view.Href + "/packages/" + strconv.FormatInt(d.Package.ID, 10), Sub: v.Side.PackageNote}})
	}
	var feats []factItem
	for _, f := range v.Side.Features {
		feats = append(feats, factItem{Text: f.Title, Href: f.Href})
	}
	s.set(sideFeatures, feats)
	var dev []factItem
	if d.Head != "" {
		dev = append(dev, branchDev(l, v.Base, d.Head, visible))
	}
	for _, m := range v.Members {
		dev = append(dev, factItem{Pill: numberedPill(l, "request", m.N, m.Href, ""), Sub: m.Title})
	}
	s.set(sideDev, dev)
	s.moreAt(sideDev, v.ChecklistHref)
	return s
}

// ciPart turns the state of the checks of a commit into the cell of the line.
func ciPart(l lang, state string) statusPart {
	class, icon, _ := commitCI(l, state)
	switch state {
	case store.CommitCISuccess:
		return statusPart{Tone: class, Icon: icon, Text: l.msg("pulls.stat.checks_ok")}
	case store.CommitCIFailure:
		return statusPart{Tone: class, Icon: icon, Text: l.msg("pulls.stat.checks_bad")}
	case store.CommitCIPending:
		return statusPart{Tone: class, Icon: icon, Text: l.msg("pulls.stat.checks_wait")}
	}
	return statusPart{Tone: "mute", Text: l.msg("pulls.stat.checks_none")}
}

// pullStatusOf builds the line and the tab from the commits of the pull request
// (the last one is the head) and its package.
func pullStatusOf(l lang, view *repoView, d store.PullDetail, commits []store.CommitInfo, v *pullView) {
	ci := ""
	st := &pullStatus{}
	tab := &pullChecksTab{}
	if n := len(commits); n > 0 {
		head := commits[n-1]
		ci = head.CI
		tab.Commit = shaPill(l, head.Short, view.Href+"/commits/"+head.SHA)
	}
	st.Checks = ciPart(l, ci)
	tab.CI, tab.Known = st.Checks, ci != ""
	if d.Package != nil {
		open := 0
		for _, m := range d.Package.Members {
			if m.Role == requestdomain.RolePflicht {
				open += m.Open
			}
		}
		switch {
		case open == 1:
			st.Criteria = statusPart{Tone: "warn", Icon: "tri", Text: l.msg("pulls.stat.open_req_one")}
		case open > 1:
			st.Criteria = statusPart{Tone: "warn", Icon: "tri", Text: l.msg("pulls.stat.open_req", open)}
		default:
			st.Criteria = statusPart{Tone: "ok", Icon: "check", Text: l.msg("pulls.stat.req_done")}
		}
	}
	switch d.State {
	case store.PullOpen:
		if v.GitHub != "" {
			st.MergeHref, st.MergeText = v.GitHub, l.msg("pulls.stat.merge")
		}
	case store.PullMerged:
		st.Done = statusPart{Tone: "done", Icon: "merge", Text: l.msg("pulls.stat.merged")}
	default:
		st.Done = statusPart{Tone: "bad", Icon: "drop", Text: l.msg("pulls.stat.closed")}
	}
	v.Status, v.ChecksTab = st, tab
}
