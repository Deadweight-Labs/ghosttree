package web

import (
	"errors"
	"net/http"
	"net/url"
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
	// GitHub is the GitHub link block; nil when there is nothing to show.
	GitHub *profileGitHub
	// Notify are the switches of the block "Notifications".
	Notify []profileNotify
	// Sessions are the repos with the switch "share my sessions with the project".
	Sessions []profileSessionShare
}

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

// profileLegacy answers the address /ui/profile of before the settings had a page of
// their own, with or without ?view=settings. The query goes on (?notice=, ?n=) and
// the address is built from its parts, not from text of the request; the anchor
// (#sprache) is not sent to a server and stays in the browser across the redirect.
func (a *app) profileLegacy(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	q.Del("view")
	to := url.URL{Path: settingsHref, RawQuery: q.Encode()}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, to.String(), http.StatusFound)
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
		http.Redirect(w, r, settingsHref+"?notice="+notice, http.StatusSeeOther)
	// A refused name goes back to the form over the field, with what was typed in it;
	// the page keeps showing the name the account has.
	case errors.Is(err, store.ErrAccountNameTaken):
		a.failFormTo(w, r, settingsHref, http.StatusConflict, l.msg("profile.err.taken"), "name")
	case errors.Is(err, store.ErrNameRateLimited):
		a.failFormTo(w, r, settingsHref, http.StatusTooManyRequests, l.msg("profile.err.rate"), "name")
	case errors.Is(err, store.ErrNameNotAllowed):
		a.failFormTo(w, r, settingsHref, http.StatusForbidden, l.msg("profile.err.locked"), "name")
	case errors.Is(err, store.ErrInvalidInput):
		a.failFormTo(w, r, settingsHref, http.StatusBadRequest, l.msg("profile.err.invalid"), "name")
	default:
		http.Error(w, l.msg("adm.err.generic"), http.StatusInternalServerError)
	}
}
