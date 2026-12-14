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
// readable for a project or an organization: switching the setting on, sharing
// existing sessions and the organization's setting. A token is what an agent holds; only a person in a web session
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
	case errors.Is(err, store.ErrNotSessionOwner), errors.Is(err, store.ErrNotOrgOwner):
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

// orgSessionShare answers GET /api/account/org-session-sharing?org=<slug>:
// whether the organization shares the sessions of its projects with its
// members by default, and how many private ones switching it on would share.
// Only an owner of the organization reads it.
func (a *api) orgSessionShare(w http.ResponseWriter, r *http.Request) {
	if !sessionShareAllowed(w, r) {
		return
	}
	o, err := a.st.OrgByRef(r.URL.Query().Get("org"))
	if err != nil {
		writeNotFound(w)
		return
	}
	st, err := a.st.OrgSessionShareOf(principalOf(r).ID, o.ID)
	if err != nil {
		writeSessionShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// orgSessionShareSet answers PUT /api/account/org-session-sharing
// {org, default, confirm}. Switching on makes the private sessions of every
// member in the organization's projects readable for the members, so it is the
// owner's decision in a web session, never a token's, and it names the number it
// shares (confirm). Switching off takes nothing back.
func (a *api) orgSessionShareSet(w http.ResponseWriter, r *http.Request) {
	if !sessionShareAllowed(w, r) {
		return
	}
	var body struct {
		Org     string `json:"org"`
		Default bool   `json:"default"`
		Confirm int    `json:"confirm"`
	}
	if err := readJSON(r, &body); err != nil {
		writeStoreError(w, http.StatusBadRequest, err)
		return
	}
	if !sessionShareWebOnly(w, r) {
		return
	}
	o, err := a.st.OrgByRef(body.Org)
	if err != nil {
		writeNotFound(w)
		return
	}
	me := principalOf(r).ID
	if body.Default {
		cur, err := a.st.OrgSessionShareOf(me, o.ID)
		if err != nil {
			writeSessionShareError(w, err)
			return
		}
		if cur.Private != body.Confirm {
			writeCoded(w, http.StatusConflict, "confirm_count", "the number of private sessions changed; read it again and confirm the new number")
			return
		}
	}
	n, err := a.st.SetOrgSessionShare(me, o.ID, body.Default)
	if err != nil {
		writeSessionShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"org": o.Slug, "default": body.Default, "count": n})
}
