package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The page of a person (REQ-839): the one place "Profile" and "Your repositories"
// lead to. It is the namespace page /ui/{slug} with the tabs Overview,
// Repositories and Agents; the account settings (name, mail, language,
// notifications) are on /ui/settings.

// settingsHref is the account settings page (REQ-844): a navigation at the left
// (profile, language, notifications, sessions, devices and tokens, connections)
// and one section at a time. The address /ui/profile and its parameter
// ?view=settings of before lead here; the old anchors #sprache and
// #benachrichtigungen are answered by the data-alias of the navigation.
const settingsHref = "/ui/settings"

// personRecentRepos is how many repositories the overview of a person lists.
const personRecentRepos = 6

// orgDefaultTab is the tab of /ui/{slug}: the overview of a person, the
// repositories of an organization.
func orgDefaultTab(o store.Org) string {
	if o.IsUser() {
		return "overview"
	}
	return "repos"
}

// ownName is the account name of the viewer, the name an agent carries as its owner.
func (a *app) ownName(r *http.Request) string {
	if acct, err := a.store.AccountByPrincipalID(browserPrincipal(r).ID); err == nil {
		return acct.Name
	}
	return browserPrincipal(r).Label
}

// personHref is the address of the viewer's own page, "" for a guest or when the
// namespace is not there yet.
func (a *app) personHref(r *http.Request) string {
	if a.shellBaseFor(r).who.kind == viewerGuest {
		return ""
	}
	if ns, ok := a.store.UserNamespace(browserPrincipal(r).ID); ok {
		return "/ui/" + url.PathEscape(ns.Slug)
	}
	return ""
}

// personOverview fills the overview of a person: the repositories they worked
// in last, and the agents running for them.
func (a *app) personOverview(r *http.Request, org store.Org, v *orgPageView) {
	pa := a.access(r)
	projects := a.orgProjects(r, org)
	v.AllRepos = len(projects)
	remotes := make([]string, len(projects))
	for i, p := range projects {
		remotes[i] = p.Remote
	}
	activity, _ := a.store.ProjectActivity(remotes)
	slices.SortStableFunc(projects, func(x, y store.Project) int {
		if c := strings.Compare(activity[y.Remote], activity[x.Remote]); c != 0 {
			return c
		}
		return strings.Compare(x.Remote, y.Remote)
	})
	if len(projects) > personRecentRepos {
		projects = projects[:personRecentRepos]
	}
	names := orgProjectNames(projects)
	for _, p := range projects {
		v.Recent = append(v.Recent, orgRepoRow{Name: names[p.Remote], Href: repoHref(p.Remote), Shared: p.Shared, Remote: p.Remote, User: true,
			Collaborators: a.store.ProjectCollaborators(p.Remote), Issues: orZero(a.openIssues(pa, p.Remote)), Knowledge: a.knowledgeCount(pa, p.Remote)})
	}
	cards, _ := a.orgAgentCards(r, org)
	v.Sections = sectionAgents(cards, csrfOf(r), r.URL.RequestURI())
	// Only the agents that run are on the overview; the rest is on the tab.
	v.Sections.Inactive = nil
}

// personRunning is the number of agents running for the person, the number
// beside the tab "Agents"; it counts what the list of agents counts as running.
func (a *app) personRunning(r *http.Request) int {
	rows, err := a.listAgents(r, a.access(r), "", overviewNow().UTC(), agentsMax)
	if err != nil {
		return 0
	}
	me, n := a.ownName(r), 0
	for _, row := range rows {
		if strings.EqualFold(row.Owner, me) && row.Presence != "idle" && row.Presence != "off" && row.Presence != "ended" {
			n++
		}
	}
	return n
}
