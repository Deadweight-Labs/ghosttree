package web

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The dashboard is the start page (REQ-839), after the login and behind the
// logo: the repositories the viewer worked in last on the left, what waits for
// them in the middle (at most five cards, the rest is the bell), then the open
// packages with their progress and the pull requests merged last. It lists
// nothing the lists behind it would not show the same viewer: repositories come
// from the roles, cards from the inbox, packages and pull requests through the
// access of each repository.

const (
	// dashRepoRows is how many repositories stand open in the list; the others
	// are found by the search field.
	dashRepoRows = 10
	// dashRepoMax caps the repositories the page carries at all.
	dashRepoMax = 100
	// dashCards is how many cards of "Waiting for you" the page shows.
	dashCards = 5
	// dashScan is how many of the most recently active repositories are read for
	// packages and merges.
	dashScan = 12
	// dashPackages and dashMerges cap those two lists.
	dashPackages = 5
	dashMerges   = 5
)

type dashRepo struct {
	Name, Href, Ago string
	// More: not among the first rows; the list shows it only to a search.
	More bool
}

type dashPackage struct {
	Name, Href, Repo     string
	Done, Total, Percent int
	updated              string
}

type dashMerge struct {
	Title, Num, Href, Repo, Ago string
	at                          string
}

type dashboardView struct {
	Repos []dashRepo
	// ReposAll is the page of the person's own repositories and ReposOwn how many
	// stand there ("" and 0 when there is none): the link says the number it leads to.
	ReposAll string
	ReposOwn int
	// Cards are the rows of "Waiting for you", Total the number the bell shows
	// and the inbox lists, InboxHref the inbox.
	Cards     []inboxRow
	Total     int
	InboxHref string
	Packages  []dashPackage
	Merges    []dashMerge
	LiveIDs   string
}

func init() {
	pageAssets["dashboard"] = struct{ CSS, JS []string }{CSS: []string{"ui-inbox.css", "ui-welcome.css", "ui-dashboard.css"}, JS: []string{"ui-inbox.js", "ui-dashboard.js"}}
}

// repoFullName is "owner/name" of a project, without the host.
func repoFullName(remote string) string {
	remote = scope.NormalizeRemote(remote)
	if rest, ok := strings.CutPrefix(remote, repoHost+"/"); ok {
		return rest
	}
	return remote
}

// dashboardPage is /ui/.
func (a *app) dashboardPage(w http.ResponseWriter, r *http.Request) {
	l := a.langFor(r)
	w.Header().Set("Cache-Control", "no-store")
	now := overviewNow().UTC()
	pa := a.access(r)
	base := a.shellBaseFor(r)
	v := &dashboardView{InboxHref: "/ui/inbox"}

	// Repositories, the most recently active first.
	projects := slices.Clone(base.projects)
	remotes := make([]string, len(projects))
	for i, p := range projects {
		remotes[i] = p.Remote
	}
	activity, _ := a.store.ProjectActivity(remotes)
	slices.SortStableFunc(projects, func(x, y projectOption) int {
		if c := strings.Compare(activity[y.Remote], activity[x.Remote]); c != 0 {
			return c
		}
		return strings.Compare(x.Remote, y.Remote)
	})
	for i, p := range projects {
		if i >= dashRepoMax {
			break
		}
		row := dashRepo{Name: repoFullName(p.Remote), Href: repoHref(p.Remote), More: i >= dashRepoRows}
		if at := activity[p.Remote]; at != "" {
			row.Ago = shortAgo(l, now, parseTime(at))
		}
		v.Repos = append(v.Repos, row)
	}
	if ns, ok := a.store.UserNamespace(browserPrincipal(r).ID); ok && a.shellBaseFor(r).who.kind != viewerGuest {
		if n := len(a.orgProjects(r, ns)); n > 0 {
			v.ReposAll, v.ReposOwn = "/ui/"+url.PathEscape(ns.Slug)+"/repositories", n
		}
	}

	// What waits: the newest of the rows that need the viewer, filled up with
	// what was said to them. The number is the one of the bell.
	data := a.inboxFor(r, "")
	// The number of the heading is the one of the inbox box of the same name: the
	// rows that wait. What was only said to the person is at the bell, not here.
	v.Total = len(data.Waiting)
	waiting := slices.Clone(data.Waiting)
	slices.SortStableFunc(waiting, func(x, y forYouRow) int {
		if x.rank != y.rank {
			return x.rank - y.rank
		}
		return y.at.Compare(x.at)
	})
	if len(waiting) > dashCards {
		waiting = waiting[:dashCards]
	}
	token, forms := csrfOf(r), browserPrincipal(r).May(store.RightDecideHuman)
	cards := a.inboxRows(r, waiting)
	if forms {
		a.inboxProposals(r, pa, "", cards)
		a.inboxDecisionRows(l, token, cards)
	}
	for i := range cards {
		// The ticks belong to the inbox, which has the form that finishes them.
		cards[i].Pick = ""
		for j := range cards[i].Actions {
			cards[i].Actions[j].Token = token
		}
	}
	v.Cards = cards

	// Open packages and merged pull requests of the repositories worked in last.
	scan := projects
	if len(scan) > dashScan {
		scan = scan[:dashScan]
	}
	for _, p := range scan {
		v.Packages = append(v.Packages, a.dashPackagesOf(r, pa, p.Remote)...)
		v.Merges = append(v.Merges, a.dashMergesOf(r, pa, p.Remote, now)...)
	}
	slices.SortStableFunc(v.Packages, func(x, y dashPackage) int { return strings.Compare(y.updated, x.updated) })
	slices.SortStableFunc(v.Merges, func(x, y dashMerge) int { return strings.Compare(y.at, x.at) })
	if len(v.Packages) > dashPackages {
		v.Packages = v.Packages[:dashPackages]
	}
	if len(v.Merges) > dashMerges {
		v.Merges = v.Merges[:dashMerges]
	}
	a.renderBrowser(w, r, "dashboard", pageData{Title: l.msg("home.dash.title"), DashV: v, Welcome: a.welcomeCards(r, l)})
}

// dashPackagesOf are the open packages of a repository with how far their
// requirements are met, as far as the viewer may read the requests.
func (a *app) dashPackagesOf(r *http.Request, pa *store.ProjectAccess, remote string) []dashPackage {
	l := a.langFor(r)
	list, err := pa.PackageChoices(remote, requestdomain.PackageOpen)
	if err != nil {
		return nil
	}
	if len(list) > 3 {
		list = list[:3]
	}
	var out []dashPackage
	for _, p := range list {
		d, err := a.store.PackageByID(p.ID)
		if err != nil {
			continue
		}
		full := pa.PackageView(d, false)
		row := dashPackage{Name: packageName(l, p), Href: repoHref(remote) + "/packages/" + strconv.FormatInt(p.ID, 10), Repo: repoFullName(remote), updated: p.UpdatedAt}
		for _, m := range full.Members {
			row.Done += m.Met + m.Waived
			row.Total += m.Met + m.Waived + m.Open
		}
		if row.Total > 0 {
			row.Percent = row.Done * 100 / row.Total
		}
		out = append(out, row)
	}
	return out
}

// dashMergesOf are the pull requests of a repository merged last.
func (a *app) dashMergesOf(r *http.Request, pa *store.ProjectAccess, remote string, now time.Time) []dashMerge {
	l := a.langFor(r)
	list, err := pa.PullRequests(remote, store.PullListFilter{State: store.PullMerged, Limit: 3})
	if err != nil {
		return nil
	}
	var out []dashMerge
	for _, p := range list.Items {
		at := firstNonEmpty(p.MergedAt, p.UpdatedAt)
		out = append(out, dashMerge{Title: p.Title, Num: "#" + strconv.FormatInt(p.Number, 10), Href: repoHref(remote) + "/pulls/" + strconv.FormatInt(p.Number, 10), Repo: repoFullName(remote), Ago: shortAgo(l, now, parseTime(at)), at: at})
	}
	return out
}
