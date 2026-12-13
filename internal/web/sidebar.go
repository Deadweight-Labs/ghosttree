package web

import (
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// One column of facts for every detail page (REQ-843): an issue, an idea, a pain,
// a work package and a pull request show the same groups in the same order, and
// every group that has nothing says so in one short word. The pages add their own
// blocks (state, source, sessions) before and after; the groups here are the part
// that stays alike.

// The groups of the column, in the order they are shown.
const (
	sideAssignees = "assignees"
	sideLabels    = "labels"
	sidePackage   = "package"
	sideFeatures  = "features"
	sideDev       = "development"
	sideWatch     = "watch"
)

// sideMax is how many entries a group shows before it says "+n more".
const sideMax = 6

// sideDevPill is a pull request or a branch under "Development": its icon and
// colour say the state, and the word says it too.
type sideDevPill struct {
	Icon, Tone, Num, State, Title, Href string
}

// sideItem is one entry of a group; the first field that is set decides how it shows.
type sideItem struct {
	// Person is shown as an avatar with the name; Pill is a ready pill of pill.go.
	Person string
	Pill   template.HTML
	Dev    *sideDevPill
	Text   string
	Href   string
	Sub    string
}

type sideGroup struct {
	Key, Title string
	Items      []sideItem
	More       int
	// Box is the editable label block of the objects that carry labels.
	Box *labelBoxView
}

// sideBar is the column. Groups holds the groups in the fixed order; the group
// "watch" only exists once something is subscribed (REQ-836 fills it).
type sideBar struct {
	Groups []sideGroup
}

func newSideBar(l lang) *sideBar {
	return &sideBar{Groups: []sideGroup{
		{Key: sideAssignees, Title: l.msg("issue.side.assignees")},
		{Key: sideLabels, Title: l.msg("issue.side.labels")},
		{Key: sidePackage, Title: l.msg("issue.side.package")},
		{Key: sideFeatures, Title: l.msg("issue.side.features")},
		{Key: sideDev, Title: l.msg("issue.side.development")},
	}}
}

func (s *sideBar) group(key string) *sideGroup {
	for i := range s.Groups {
		if s.Groups[i].Key == key {
			return &s.Groups[i]
		}
	}
	return nil
}

// set fills a group; more beyond sideMax shows as a count.
func (s *sideBar) set(key string, items []sideItem) {
	g := s.group(key)
	if g == nil {
		return
	}
	if len(items) > sideMax {
		g.More = len(items) - sideMax
		items = items[:sideMax]
	}
	g.Items = items
}

func (s *sideBar) labels(box *labelBoxView) {
	if g := s.group(sideLabels); g != nil {
		g.Box = box
	}
}

// watch adds the group "Subscription" after the others. Nothing calls it with
// entries yet: the group stays away until there is something to show.
func (s *sideBar) watch(l lang, items []sideItem) {
	if len(items) == 0 || s.group(sideWatch) != nil {
		return
	}
	s.Groups = append(s.Groups, sideGroup{Key: sideWatch, Title: l.msg("issue.side.watch"), Items: items})
}

func sidePeople(names []string) []sideItem {
	var out []sideItem
	seen := map[string]bool{}
	for _, n := range names {
		if n != "" && !seen[n] {
			seen[n] = true
			out = append(out, sideItem{Person: n})
		}
	}
	return out
}

// dedupeSide drops the entries that lead to the same address twice.
func dedupeSide(items []sideItem) []sideItem {
	seen := map[string]bool{}
	return slices.DeleteFunc(items, func(it sideItem) bool {
		key := it.Href
		if it.Dev != nil {
			key = it.Dev.Href
		}
		if key == "" {
			return false
		}
		dup := seen[key]
		seen[key] = true
		return dup
	})
}

// pullDev is a pull request as an entry of "Development".
func pullDev(l lang, base string, n int64, title, state string) sideItem {
	icon, _, _ := pullStateLook(state)
	tone := map[string]string{store.PullOpen: "open", store.PullMerged: "merged", store.PullClosed: "closed"}[state]
	return sideItem{Dev: &sideDevPill{Icon: icon, Tone: tone, Num: "#" + strconv.FormatInt(n, 10), State: label(l, pullStateKeys, state),
		Title: title, Href: base + "/pulls/" + strconv.FormatInt(n, 10)}}
}

// branchDev is a branch as an entry of "Development"; a branch the viewer may not
// see by name is the lock pill.
func branchDev(l lang, list, name string, visible branchVisible) sideItem {
	if visible != nil && !visible(name) {
		return sideItem{Pill: hiddenBranchChip(l)}
	}
	return sideItem{Pill: branchPill(l, name, list+"?q="+url.QueryEscape("is:any branch:"+name))}
}

// requestsSide gathers what the groups "Package", "Features" and "Development"
// show for a set of requests: the packages they are members of, the features they
// touch, and the pull requests and branches tied to them through those packages
// and through mentions. repo is the address of the repository ("" when the page
// has none: then nothing is linked).
func (a *app) requestsSide(r *http.Request, l lang, pa *store.ProjectAccess, remote, repo string, ids []int64, branches []string) (pkgs, feats, dev []sideItem) {
	if repo == "" || remote == "" {
		return nil, nil, nil
	}
	seenPkg := map[int64]bool{}
	for _, id := range ids {
		list, err := pa.PackagesOfRequest(id)
		if err != nil {
			continue
		}
		for _, p := range list {
			if seenPkg[p.ID] || p.Project != remote {
				continue
			}
			seenPkg[p.ID] = true
			pkgs = append(pkgs, sideItem{Text: packageName(l, p.Package), Href: repo + "/packages/" + strconv.FormatInt(p.ID, 10), Sub: label(l, packageStateKeys, p.State)})
			if p.Branch != "" && !slices.Contains(branches, p.Branch) && !p.NameHidden {
				branches = append(branches, p.Branch)
			}
		}
	}
	if facts, err := a.store.ObjectFacts("request", ids); err == nil {
		seen := map[int64]bool{}
		for _, id := range ids {
			for _, fid := range facts[id].Features {
				if seen[fid] {
					continue
				}
				seen[fid] = true
				if f, err := pa.FeatureView(fid); err == nil && f.Project == remote {
					feats = append(feats, sideItem{Text: f.Name, Href: repo + "/features/" + strconv.FormatInt(fid, 10)})
				}
			}
		}
	}
	visible := a.branchRule(r, pa, remote)
	if pulls, err := pa.PullsLinkedTo(remote, ids); err == nil {
		for _, p := range pulls {
			dev = append(dev, pullDev(l, repo, p.Number, p.Title, p.State))
			branches = slices.DeleteFunc(branches, func(b string) bool { return b == p.Head })
		}
	}
	for _, b := range branches {
		if b != "" {
			dev = append(dev, branchDev(l, repo+"/issues", b, visible))
		}
	}
	return pkgs, feats, dev
}
