package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// profileView is what the profile page shows: the name as the store has it.
type profileView struct {
	Name string
	// Notice and Err are what became of the last action, and NoticeAt and ErrAt
	// the part of the page it belongs to (profileName, profileMailSection,
	// profilePasswordSection, profileGitHubSection): the answer stands at its form.
	Notice, NoticeAt string
	Err, ErrAt       string
	Locked           bool // guests cannot rename themselves
	// Agents are the agents of this account, by machine.
	Agents     []agentGroup
	AgentCount int
	// Devices are the device tokens of the account, newest contact first.
	Devices []profileDevice
	// GitHub is the GitHub link block; nil when there is nothing to show.
	GitHub *profileGitHub
	// Notify are the switches of the block "Notifications".
	Notify []profileNotify
	// Sessions are the repos with the switch "share my sessions with the project".
	Sessions []profileSessionShare
}

// profileDevice is a machine the account signed in on: the name of ctx login
// --machine, the same one the agents, the sessions and the machine page carry.
type profileDevice struct{ Name, Href, Seen string }

// The parts of the profile page an answer can belong to.
const (
	profileName            = "name"
	profileMailSection     = "mail"
	profilePasswordSection = "password"
	profileGitHubSection   = "github"
	profileSessionsSection = "sessions"
)

// profileNote is an answer shown at its form; Bad is a refusal.
type profileNote struct {
	Text string
	Bad  bool
}

// At is the answer that belongs to a part of the page, a refusal before a
// confirmation, or nil when the part has none.
func (v profileView) At(section string) *profileNote {
	switch {
	case v.Err != "" && v.ErrAt == section:
		return &profileNote{Text: v.Err, Bad: true}
	case v.Notice != "" && v.NoticeAt == section:
		return &profileNote{Text: v.Notice}
	}
	return nil
}

// profilePage shows the account's display name and, in an interactive session,
// the form to change it.
func (a *app) profilePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a.renderProfile(w, r, http.StatusOK, "", "", "")
}

// renderProfile draws the profile. errMsg is a refusal and errAt the part of the
// page it belongs to; what an earlier action confirmed comes with ?notice=.
func (a *app) renderProfile(w http.ResponseWriter, r *http.Request, status int, typed, errAt, errMsg string) {
	l := a.langFor(r)
	me := browserPrincipal(r)
	acct, err := a.store.AccountByPrincipalID(me.ID)
	if err != nil {
		http.Error(w, l.msg("adm.load_failed"), http.StatusInternalServerError)
		return
	}
	v := profileView{Name: acct.Name, Locked: a.store.NameLocked(me.ID)}
	if typed != "" {
		v.Name = typed
	}
	if who := a.shellBaseFor(r).who; who.kind != viewerGuest {
		v.Agents = a.ownAgentGroups(r, acct.Name)
		for _, g := range v.Agents {
			v.AgentCount += len(g.Cards)
		}
		if tokens, err := a.deviceTokens(r); err == nil {
			now := overviewNow().UTC()
			for _, t := range tokens {
				// The machine, as ctx login --machine named it, the same name the
				// agents, sessions and the machine page carry; the label of the
				// token ("ctx login on <machine>") only for a device without one.
				name, href := strings.TrimSpace(t.Machine), ""
				if name != "" {
					href = machineHrefOf(name)
				} else {
					name = t.Label
				}
				at := parseTime(t.LastUsedAt)
				if at.IsZero() {
					at = parseTime(t.CreatedAt)
				}
				v.Devices = append(v.Devices, profileDevice{Name: name, Href: href, Seen: shortAgo(l, now, at)})
			}
		}
	}
	v.Notify = a.profileNotifyRows(r, l)
	v.Sessions = a.profileSessionShareRows(r, l)
	if gh, ok := a.githubBlock(r); ok {
		v.GitHub = &gh
	}
	switch r.URL.Query().Get("notice") {
	case "saved":
		v.Notice, v.NoticeAt = l.msg("profile.saved"), profileName
	case "renamed":
		v.Notice, v.NoticeAt = l.msg("profile.saved_as", v.Name), profileName
	case "sessions_shared":
		v.Notice, v.NoticeAt = l.msg("profile.sessions.done", r.URL.Query().Get("n")), profileSessionsSection
	case "github_linked":
		v.Notice, v.NoticeAt = l.msg("profile.gh.linked"), profileGitHubSection
	case "github_unlinked":
		v.Notice, v.NoticeAt = l.msg("profile.gh.unlinked"), profileGitHubSection
	case "email_confirmed":
		v.Notice, v.NoticeAt = l.msg("mail.profile.confirmed"), profileMailSection
	case "password_saved":
		v.Notice, v.NoticeAt = l.msg("mail.profile.password_saved"), profilePasswordSection
	case "password_reset":
		v.Notice, v.NoticeAt = l.msg("mail.profile.password_reset"), profilePasswordSection
	case "github_failed":
		if errMsg == "" {
			errMsg, errAt = l.msg("profile.gh.failed"), profileGitHubSection
		}
	}
	if errMsg != "" {
		if errAt == "" {
			errAt = profileName
		}
		v.Err, v.ErrAt = errMsg, errAt
	}
	if status != http.StatusOK {
		w.WriteHeader(status)
	}
	a.renderBrowser(w, r, "profile", pageData{Title: l.msg("profile.title"), Profile: v, ProfileMail: a.profileMail(r, acct)})
}

// profileSave changes the display name. The store cleans and checks it; a
// rejected name is shown again with the reason, never echoed unescaped.
func (a *app) profileSave(w http.ResponseWriter, r *http.Request) {
	l := a.langFor(r)
	me := browserPrincipal(r)
	acct, err := a.store.SetOwnName(me.ID, r.FormValue("name"))
	switch {
	case err == nil:
		a.sessions.relabel(acct.ID, acct.Name)
		// The store may have cleaned the name; then the page says what it became.
		notice := "saved"
		if strings.Join(strings.Fields(r.FormValue("name")), " ") != acct.Name {
			notice = "renamed"
		}
		http.Redirect(w, r, "/ui/profile?notice="+notice, http.StatusSeeOther)
	// A refused name goes back to the form over the field, with what was typed in it;
	// the page keeps showing the name the account has.
	case errors.Is(err, store.ErrAccountNameTaken):
		a.failFormTo(w, r, "/ui/profile", http.StatusConflict, l.msg("profile.err.taken"), "name")
	case errors.Is(err, store.ErrNameRateLimited):
		a.failFormTo(w, r, "/ui/profile", http.StatusTooManyRequests, l.msg("profile.err.rate"), "name")
	case errors.Is(err, store.ErrNameNotAllowed):
		a.failFormTo(w, r, "/ui/profile", http.StatusForbidden, l.msg("profile.err.locked"), "name")
	case errors.Is(err, store.ErrInvalidInput):
		a.failFormTo(w, r, "/ui/profile", http.StatusBadRequest, l.msg("profile.err.invalid"), "name")
	default:
		http.Error(w, l.msg("adm.err.generic"), http.StatusInternalServerError)
	}
}

// ownAgentGroups are the agents that run for this account, whatever project they
// work at, by machine.
func (a *app) ownAgentGroups(r *http.Request, name string) []agentGroup {
	pa := a.access(r)
	now := overviewNow().UTC()
	rows, err := a.listAgents(r, pa, "", now, agentsMax*4)
	if err != nil {
		return nil
	}
	var own []agentRow
	for _, row := range rows {
		if strings.EqualFold(row.Owner, name) {
			own = append(own, row)
		}
	}
	cards, err := a.agentCards(r, pa, own, now)
	if err != nil {
		return nil
	}
	var machines []machineRow
	if tokens, err := a.deviceTokens(r); err == nil {
		machines = ownMachines(a.langFor(r), tokens, now)
	}
	return groupAgents(cards, machines)
}
