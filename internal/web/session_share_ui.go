package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Sessions im Profil (REQ-833): je Repo ein Schalter "meine Sessions mit dem
// Projekt teilen" und der Knopf "vorhandene teilen". Die Regeln stehen im Store
// (SetSessionShareDefault, ShareOwnSessions); hier ist nur die Oberfläche. Der
// Knopf zeigt die Zahl, die er teilt, schon in der Rückfrage: das ist die Vorschau.

// profileSessionShare is one repo row of the block "Sessions".
type profileSessionShare struct {
	Project, Label, Href string
	On                   bool
	// Next is the state a click posts: "1" turns sharing on, "0" off.
	Next string
	// Private is how many of the account's sessions in the repo are not shared yet.
	Private int
	Aria    string
}

func (a *app) profileSessionShareRows(r *http.Request, l lang) []profileSessionShare {
	rows, err := a.store.SessionShareSettings(browserPrincipal(r).ID)
	if err != nil {
		return nil
	}
	out := make([]profileSessionShare, 0, len(rows))
	for _, s := range rows {
		label := strings.TrimPrefix(s.Project, "github.com/")
		next := "1"
		if s.Default {
			next = "0"
		}
		out = append(out, profileSessionShare{Project: s.Project, Label: label, Href: repoHref(s.Project), On: s.Default,
			Next: next, Private: s.Private, Aria: l.msg("profile.sessions.aria", label)})
	}
	return out
}

// profileSessionShareSave switches the setting for one repo and returns to the block.
func (a *app) profileSessionShareSave(w http.ResponseWriter, r *http.Request) {
	err := a.store.SetSessionShareDefault(browserPrincipal(r).ID, r.FormValue("project"), r.FormValue("on") == "1")
	if a.sessionShareFailed(w, r, err) {
		return
	}
	http.Redirect(w, r, settingsHref+"#sessions", http.StatusSeeOther)
}

// profileSessionShareBackfill shares the account's existing private sessions of
// one repo; the notice names how many.
func (a *app) profileSessionShareBackfill(w http.ResponseWriter, r *http.Request) {
	n, err := a.store.ShareOwnSessions(browserPrincipal(r).ID, r.FormValue("project"))
	if a.sessionShareFailed(w, r, err) {
		return
	}
	http.Redirect(w, r, settingsHref+"?notice=sessions_shared&n="+strconv.Itoa(n)+"#sessions", http.StatusSeeOther)
}

func (a *app) sessionShareFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrProjectNotFound):
		http.NotFound(w, r)
	case errors.Is(err, store.ErrInvalidInput), errors.Is(err, store.ErrNotSessionOwner):
		http.Error(w, a.langFor(r).msg("adm.err.generic"), http.StatusBadRequest)
	default:
		http.Error(w, a.langFor(r).msg("adm.err.generic"), http.StatusInternalServerError)
	}
	return true
}
