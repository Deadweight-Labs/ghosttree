package server

import (
	"errors"
	"net/http"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Sessions mit dem Projekt teilen als Einstellung je Konto und Projekt
// (REQ-833). Die Routen liegen unter /api/account, nicht unter /api/sessions:
// ein Token, das an ein Projekt und ans Lesen gebunden ist (Lese-Token des
// Gärtners), erreicht sie dadurch nicht, und der Handler fragt sicherheitshalber
// noch einmal. Wen die Einstellung betrifft, entscheidet allein das Konto des
// Tokens; das Projekt muss eines sein, in dem es Mitglied ist.

// sessionShareAllowed lässt nur ein volles Konto durch, nie ein gebundenes Token.
func sessionShareAllowed(w http.ResponseWriter, r *http.Request) bool {
	p := principalOf(r)
	if p.ScopeProject != "" || p.ReadOnly {
		writeCoded(w, http.StatusForbidden, "forbidden", "this token is bound to one project and to reading")
		return false
	}
	return true
}

// sessionShareWebOnly refuses a token for what makes private transcripts
// readable for a project: switching the setting on and sharing existing
// sessions. A token is what an agent holds; only a person in a web session
// decides this. Switching off and reading stay open to tokens.
func sessionShareWebOnly(w http.ResponseWriter, r *http.Request) bool {
	if principalOf(r).TokenKind == store.WebSessionKind {
		return true
	}
	writeCoded(w, http.StatusForbidden, "web_session_required",
		"sharing sessions with a project is done by you in the web page (profile, Sessions), not with a token")
	return false
}

func writeSessionShareError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrProjectNotFound):
		writeNotFound(w)
	case errors.Is(err, store.ErrInvalidInput):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrNotSessionOwner):
		writeCoded(w, http.StatusForbidden, "forbidden", err.Error())
	default:
		writeStoreError(w, http.StatusInternalServerError, err)
	}
}

// sessionShareList answers GET /api/account/session-sharing.
func (a *api) sessionShareList(w http.ResponseWriter, r *http.Request) {
	if !sessionShareAllowed(w, r) {
		return
	}
	rows, err := a.st.SessionShareSettings(principalOf(r).ID)
	if err != nil {
		writeSessionShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// sessionShareSet answers PUT /api/account/session-sharing {project, default}.
func (a *api) sessionShareSet(w http.ResponseWriter, r *http.Request) {
	if !sessionShareAllowed(w, r) {
		return
	}
	var body struct {
		Project string `json:"project"`
		Default bool   `json:"default"`
	}
	if err := readJSON(r, &body); err != nil {
		writeStoreError(w, http.StatusBadRequest, err)
		return
	}
	if body.Default && !sessionShareWebOnly(w, r) {
		return
	}
	if err := a.st.SetSessionShareDefault(principalOf(r).ID, body.Project, body.Default); err != nil {
		writeSessionShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": body.Project, "default": body.Default})
}

// sessionShareBackfill answers POST /api/account/session-sharing/backfill
// {project, confirm}. Without confirm it only counts what would be shared;
// with confirm it needs a web session.
func (a *api) sessionShareBackfill(w http.ResponseWriter, r *http.Request) {
	if !sessionShareAllowed(w, r) {
		return
	}
	var body struct {
		Project string `json:"project"`
		Confirm bool   `json:"confirm"`
	}
	if err := readJSON(r, &body); err != nil {
		writeStoreError(w, http.StatusBadRequest, err)
		return
	}
	me := principalOf(r).ID
	if !body.Confirm {
		n, err := a.st.CountOwnPrivateSessions(me, body.Project)
		if err != nil {
			writeSessionShareError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"project": body.Project, "count": n, "shared": false})
		return
	}
	if !sessionShareWebOnly(w, r) {
		return
	}
	n, err := a.st.ShareOwnSessions(me, body.Project)
	if err != nil {
		writeSessionShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": body.Project, "count": n, "shared": true})
}
