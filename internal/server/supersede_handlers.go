package server

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/knref"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// supersedeActor ist, wer ein Ablösen auslöst: der Name kommt aus dem Token,
// der Weg (mcp, cli) aus dem, was der Client beim Schreiben angibt.
func supersedeActor(r *http.Request, via string) store.RelationActor {
	if via == "" {
		via = "api"
	}
	return store.RelationActor{Name: personOf(r), AccountID: authorIDOf(r), Via: via}
}

// carriedAnswer ist, was mit den Merkmalen der abgelösten Einträge geschah, für
// die Antwort; nil, wenn sie keine trugen.
func carriedAnswer(m store.CarriedMarks) *store.CarriedMarks {
	if m.Empty() {
		return nil
	}
	return &m
}

// checkSupersedable prüft vor dem Schreiben, dass der neue Eintrag die alten
// ablösen darf. Verlangt wird dasselbe Recht wie für Ändern und Zurückziehen im
// Web (ActEdit am alten Eintrag). Ein Eintrag, den der Aufrufer nicht sehen
// darf, antwortet wie ein unbekannter und verrät nichts über sich. Geprüft wird
// alles, bevor der neue Eintrag angelegt wird, damit ein abgelehntes Ablösen
// keinen Nachtrag hinterlässt.
func (a *api) checkSupersedable(w http.ResponseWriter, r *http.Request, k store.Knowledge, ids []int64, reason string) bool {
	if strings.TrimSpace(reason) == "" {
		writeCoded(w, http.StatusBadRequest, "reason_required", "say why the older entries are superseded (supersede_reason)")
		return false
	}
	for _, id := range ids {
		if !a.checkEditable(w, r, id) {
			return false
		}
		old, err := a.st.KnowledgeByID(id)
		if err != nil {
			writeStoreError(w, http.StatusInternalServerError, err)
			return false
		}
		if old.Status != "active" && old.Status != "stale" {
			writeCoded(w, http.StatusConflict, "not_current", fmt.Sprintf("%s is %s: nothing to supersede", knref.Format(id), old.Status))
			return false
		}
		if !old.Scope.Same(k.Scope) {
			writeCoded(w, http.StatusBadRequest, "scope_mismatch", fmt.Sprintf("%s is %s, the new entry is %s: the replacement needs exactly the scope of the old entry (move one of them first)", knref.Format(id), old.Scope.Label(), k.Scope.Label()))
			return false
		}
	}
	return true
}

// checkEditable verlangt ActEdit auf einen Eintrag. Wer ihn nicht lesen darf,
// bekommt dieselbe Antwort wie auf eine unbekannte Id; erst wer ihn sieht,
// erfährt mit 403, dass ihm das Recht zum Ändern fehlt.
func (a *api) checkEditable(w http.ResponseWriter, r *http.Request, id int64) bool {
	k, err := a.st.KnowledgeRef(id)
	if err == nil && a.access(r).CheckKnowledge(k, store.ActRead) != nil {
		err = sql.ErrNoRows
	}
	if errors.Is(err, sql.ErrNoRows) {
		a.access(r).Filtered()
		writeNotFound(w)
		return false
	}
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return false
	}
	return !denyAccess(w, a.access(r).CheckKnowledge(k, store.ActEdit))
}

// writeSupersedeError übersetzt die Regelfehler des Ablösens in Antworten und
// meldet, ob es geantwortet hat. Der Store rollt dabei alles zurück: es bleibt
// kein neuer Eintrag stehen.
func writeSupersedeError(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrNotCurrent):
		writeCoded(w, http.StatusConflict, "not_current", err.Error())
	case errors.Is(err, store.ErrNotDeliverable):
		writeCoded(w, http.StatusBadRequest, "not_deliverable", err.Error())
	case errors.Is(err, store.ErrScopeMismatch):
		writeCoded(w, http.StatusBadRequest, "scope_mismatch", err.Error())
	case errors.Is(err, store.ErrReasonRequired):
		writeCoded(w, http.StatusBadRequest, "reason_required", err.Error())
	case errors.Is(err, store.ErrRelationInvalid), errors.Is(err, store.ErrRelationProject), errors.Is(err, store.ErrRelationExists), errors.Is(err, store.ErrRelationCycle), errors.Is(err, store.ErrRelationConflict):
		writeCoded(w, http.StatusBadRequest, "supersede_invalid", err.Error())
	default:
		return false
	}
	return true
}

// changedKnowledge ist ein Eintrag als Antwort auf eine Änderung: ohne den Text,
// wenn Agenten ihn nicht bekommen (wie writeChangedFeature).
func (a *api) changedKnowledge(r *http.Request, k store.Knowledge) store.Knowledge {
	pa := a.access(r)
	return pa.WithholdKnowledge(pa.KnowledgeView(k))
}

// retireKnowledge zieht einen Eintrag zurück, dessen beschriebener Zustand
// nicht mehr existiert. Recht und Wirkung wie Zurückziehen im Web (ActEdit,
// Status deprecated), dazu die Begründung als Pflicht.
func (a *api) retireKnowledge(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad knowledge id")
		return
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if err := readJSON(r, &in); err != nil {
		writeStoreError(w, http.StatusBadRequest, err)
		return
	}
	if !a.checkEditable(w, r, id) {
		return
	}
	if strings.TrimSpace(in.Reason) == "" {
		writeCoded(w, http.StatusBadRequest, "reason_required", "say why the entry is retired (reason)")
		return
	}
	if err := a.st.RetireKnowledge(id, in.Reason, personOf(r)); err != nil {
		if writeSupersedeError(w, err) {
			return
		}
		writeStoreError(w, http.StatusBadRequest, err)
		return
	}
	saved, err := a.st.KnowledgeByID(id)
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, a.changedKnowledge(r, saved))
}

// supersedeKnowledge macht einen bestehenden Eintrag zum Ablöser älterer
// Einträge. Verlangt wird das Recht zum Ändern am neuen wie an jedem alten
// Eintrag; geprüft wird alles, bevor etwas geschrieben wird.
func (a *api) supersedeKnowledge(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad knowledge id")
		return
	}
	var in struct {
		Supersedes []int64 `json:"supersedes"`
		Reason     string  `json:"reason"`
		Via        string  `json:"via"`
	}
	if err := readJSON(r, &in); err != nil {
		writeStoreError(w, http.StatusBadRequest, err)
		return
	}
	if !a.checkEditable(w, r, id) {
		return
	}
	newer, err := a.st.KnowledgeByID(id)
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	if !a.checkSupersedable(w, r, newer, in.Supersedes, in.Reason) {
		return
	}
	actor := supersedeActor(r, in.Via)
	actor.MayJudge = a.access(r).MayJudgeKnowledge(newer)
	marks, err := a.st.SupersedeKnowledge(id, in.Supersedes, in.Reason, actor)
	if err != nil {
		if writeSupersedeError(w, err) {
			return
		}
		writeStoreError(w, http.StatusBadRequest, err)
		return
	}
	saved, err := a.st.KnowledgeByID(id)
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	saved.Carried = carriedAnswer(marks)
	writeJSON(w, http.StatusOK, a.changedKnowledge(r, saved))
}

// unmergeKnowledge takes back the merge by which the gardener's rule "Everything"
// replaced an entry (POST /api/knowledge/{id}/unmerge): the way of the gardener's
// tab for the command line, with the same right (verifying knowledge in the
// project, in a namespace the caller belongs to). The entry that stayed is not
// touched; a replacement a person made is not taken back here.
func (a *api) unmergeKnowledge(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad knowledge id")
		return
	}
	if !a.checkKnowledgeRef(w, r, id, store.ActVerify) {
		return
	}
	account, ok := accountOf(principalOf(r))
	if !ok || account <= 0 {
		denyAccess(w, store.ErrAccessForbidden)
		return
	}
	e, err := a.st.GardenMergeOf(id)
	if err == nil {
		orgs, oerr := a.st.ListOrgs(principalOf(r).ID)
		if oerr != nil {
			writeStoreError(w, http.StatusInternalServerError, oerr)
			return
		}
		if !slices.ContainsFunc(orgs, func(o store.Org) bool { return o.ID == e.OrgID && !o.Guest }) {
			err = store.ErrGardenAutoGone
		}
	}
	var restored []int64
	if err == nil {
		restored, err = a.st.RevertGardenMerge(e, supersedeActor(r, "cli"))
	}
	if err == nil {
		err = a.st.FinishGardenUndo(e, account, personOf(r))
	}
	switch {
	case errors.Is(err, store.ErrGardenAutoGone):
		writeCoded(w, http.StatusNotFound, "not_merged", fmt.Sprintf("no rule of the gardener replaced %s, or that was taken back already", knref.Format(id)))
	case errors.Is(err, store.ErrApplyUndo):
		writeCoded(w, http.StatusConflict, "changed_since", fmt.Sprintf("%s or an entry merged with it changed since; nothing was taken back", knref.Format(id)))
	case err != nil:
		writeStoreError(w, http.StatusInternalServerError, err)
	default:
		kept, _ := knref.Parse(e.TargetID)
		writeJSON(w, http.StatusOK, map[string]any{"restored": restored, "kept": kept})
	}
}
