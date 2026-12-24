package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"sync"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Die Routentabelle klassifiziert jede registrierte Route. Eine Route, die hier
// fehlt, kann nicht registriert werden (route() bricht beim Start ab), und ein
// Test hält die Tabelle und die Registrierung deckungsgleich. So umgeht keine
// neue Route die Zugriffsprüfung unbemerkt.

// routeClass sagt, WER über den Zugriff auf die Route entscheidet.
type routeClass string

const (
	// classPublic: ohne Token erreichbar (Health, Metriken, Geräte-Login).
	classPublic routeClass = "public"
	// classAccount: verlangt ein Konto und liefert nur Kontodaten (eigene Tokens,
	// Organisationen, eigene Maschinen); die Regeln stehen im Store.
	classAccount routeClass = "account"
	// classProject: Daten eines Projekts. Der Handler muss über ProjectAccess
	// entscheiden (a.access(r)); der Routentest prüft, dass er es tut.
	classProject routeClass = "project"
	// classCoord: Koordination. CoordAccess entscheidet (Mitgliedschaft im Raum,
	// beim Projektraum zusätzlich die Projektrolle).
	classCoord routeClass = "coord"
	// classACL: eigene ACL je Person und Projekt. Die Kontext-Snapshots prüfen
	// zuerst ProjectAccess (classProject) und danach diese ACL.
	classACL routeClass = "acl"
	// classAdmin: Verwaltung, nur aus einer interaktiven Web-Sitzung (#2411);
	// die API antwortet web_session_required.
	classAdmin routeClass = "admin"
)

var accessRoutes = map[string]routeClass{
	"GET /api/health":                             classPublic,
	"GET /api/version":                            classPublic,
	"GET /metrics":                                classPublic,
	"GET /api/whoami":                             classAccount,
	"DELETE /api/tokens/self":                     classAccount,
	"POST /api/auth/web-login":                    classAccount,
	"POST /api/auth/device":                       classPublic,
	"POST /api/auth/device/token":                 classPublic,
	"POST /api/join/claim":                        classPublic,
	"POST /api/join/token":                        classPublic,
	"POST /api/join/status":                       classPublic,
	"GET /api/orgs":                               classAccount,
	"POST /api/orgs":                              classAccount,
	"PATCH /api/orgs/{org}":                       classAccount,
	"GET /api/orgs/{org}/members":                 classAccount,
	"PUT /api/orgs/{org}/members/{account}":       classAccount,
	"DELETE /api/orgs/{org}/members/{account}":    classAccount,
	"GET /api/orgs/{org}/invitations":             classAccount,
	"POST /api/orgs/{org}/invitations":            classAccount,
	"DELETE /api/orgs/{org}/invitations/{id}":     classAccount,
	"POST /api/invitations/accept":                classAccount,
	"PUT /api/account/default-org":                classAccount,
	"GET /api/garden/due":                         classAccount,
	"GET /api/garden/enabled":                     classAccount,
	"POST /api/garden/session-token":              classAccount,
	"POST /api/garden/runs":                       classAccount,
	"POST /api/garden/runs/{id}/finish":           classAccount,
	"GET /api/projects":                           classProject,
	"GET /api/projects/writable":                  classProject,
	"GET /api/projects/{id}/members":              classProject,
	"PUT /api/projects/{id}/members/{account}":    classAdmin,
	"DELETE /api/projects/{id}/members/{account}": classAdmin,
	"POST /api/projects/claim":                    classAccount,
	"POST /api/projects/reassign":                 classAdmin,
	"GET /api/projects/held":                      classProject,
	"POST /api/projects/held":                     classProject,
	"POST /api/projects":                          classAccount,
	"POST /api/projects/move":                     classAccount,
	"POST /api/context-snapshots":                 classProject,
	"GET /api/context-snapshots":                  classProject,
	"GET /api/context-snapshots/{name}":           classProject,
	"GET /api/context-snapshots/{name}/entries":   classProject,
	"POST /api/sessions":                          classProject,
	"POST /api/tool-uses":                         classProject,
	"GET /api/sessions":                           classProject,
	"GET /api/machines":                           classAccount,
	"GET /api/machines/{name}":                    classAccount,
	"PUT /api/machines/{name}/shares/{org}":       classAdmin,
	"DELETE /api/machines/{name}/shares/{org}":    classAdmin,
	"PUT /api/machines/{name}/owner":              classAdmin,
	"PUT /api/knowledge/{id}/shares/{org}":        classProject,
	"DELETE /api/knowledge/{id}/shares/{org}":     classProject,
	"PUT /api/runbooks/{id}/shares/{org}":         classProject,
	"DELETE /api/runbooks/{id}/shares/{org}":      classProject,
	"POST /api/sessions/{id}/chunks":              classProject,
	"GET /api/sessions/{id}/raw":                  classProject,
	"GET /api/sessions/{id}":                      classProject,
	"POST /api/requests":                          classProject,
	"GET /api/requests":                           classProject,
	"GET /api/requests/search":                    classProject,
	"GET /api/requests/{id}":                      classProject,
	"POST /api/requests/{id}/work":                classProject,
	"PATCH /api/request-work/{id}":                classProject,
	"POST /api/requests/{id}/criteria":            classProject,
	"PATCH /api/criteria/{id}":                    classProject,
	"POST /api/requests/{id}/complete":            classProject,
	"POST /api/requests/{id}/drop":                classProject,
	"POST /api/requests/{id}/relations":           classProject,
	"PATCH /api/requests/{id}":                    classProject,
	"POST /api/requests/{id}/move":                classProject,
	"DELETE /api/request-relations/{id}":          classProject,
	"POST /api/knowledge":                         classProject,
	"GET /api/knowledge":                          classProject,
	"GET /api/knowledge/pending":                  classProject,
	"GET /api/knowledge/{id}":                     classProject,
	"GET /api/knowledge/{id}/history":             classProject,
	"PATCH /api/knowledge/{id}":                   classProject,
	"POST /api/knowledge/{id}/move":               classProject,
	"POST /api/knowledge/{id}/retire":             classProject,
	"POST /api/knowledge/{id}/supersede":          classProject,
	"POST /api/knowledge/{id}/unmerge":            classProject,
	"PUT /api/knowledge/{id}/regression":          classProject,
	"GET /api/knowledge/regression-gaps":          classProject,
	"PUT /api/knowledge/{id}/everywhere":          classProject,
	"GET /api/knowledge-triage":                   classProject,
	"POST /api/migrated-knowledge":                classProject,
	"GET /api/migrations":                         classProject,
	"GET /api/migrations/documents":               classProject,
	"POST /api/migrations":                        classProject,
	"PUT /api/migrations/{id}/complete":           classProject,
	"POST /api/migrations/{id}/documents":         classProject,
	"POST /api/migrations/{id}/documents/import":  classProject,
	"GET /api/search":                             classProject,
	"GET /api/context/bootstrap":                  classProject,
	"GET /api/context/interrupted":                classProject,
	"GET /api/context/relevant":                   classProject,
	"POST /api/context/relevant":                  classProject,
	"POST /api/ghosts":                            classProject,
	"GET /api/ghosts":                             classProject,
	"GET /api/ghosts/tree":                        classProject,
	"GET /api/ghosts/history":                     classProject,
	"POST /api/ghosts/move":                       classProject,
	"POST /api/ghosts/archive":                    classProject,
	"GET /api/ghosts/archive-candidate":           classProject,
	"GET /api/ghosts/search":                      classProject,
	"POST /api/ghosts/reviews":                    classProject,
	"GET /api/ghosts/reviews":                     classProject,
	"POST /api/ghosts/inventory":                  classProject,
	"GET /api/ghosts/coverage":                    classProject,
	"POST /api/ghosts/exemptions":                 classProject,
	"GET /api/ghosts/exemptions":                  classProject,
	"POST /api/ghosts/exemptions/revoke":          classProject,
	"POST /api/coord/agents":                      classCoord,
	"GET /api/coord/agents":                       classCoord,
	"POST /api/coord/status":                      classCoord,
	"POST /api/coord/messages":                    classCoord,
	"GET /api/coord/messages":                     classCoord,
	"GET /api/coord/messages/{id}/mentions":       classCoord,
	"GET /api/coord/attention":                    classCoord,
	"POST /api/coord/attention/action":            classCoord,
	"GET /api/activity/path":                      classProject,
	"GET /api/activity/session":                   classAccount,
	"POST /api/activity":                          classAccount,
	"POST /api/coord/deliveries":                  classCoord,
	"POST /api/coord/heartbeat":                   classCoord,
	"POST /api/coord/deliveries/claim":            classCoord,
	"GET /api/coord/deliveries/injected":          classCoord,
	"POST /api/coord/rooms":                       classCoord,
	"GET /api/coord/rooms":                        classCoord,
	"POST /api/coord/groups":                      classCoord,
	"POST /api/coord/cursor":                      classCoord,
	"GET /api/coord/cursor":                       classCoord,
	"POST /api/threads":                           classCoord,
	"POST /api/threads/from-message":              classCoord,
	"GET /api/threads/home":                       classCoord,
	"GET /api/threads":                            classCoord,
	"GET /api/threads/for":                        classCoord,
	"GET /api/threads/{id}":                       classCoord,
	"GET /api/threads/{id}/home":                  classCoord,
	"POST /api/threads/{id}/state":                classCoord,
	"POST /api/threads/{id}/touch":                classCoord,
	"POST /api/threads/{id}/links":                classCoord,
	"GET /api/threads/{id}/links":                 classCoord,
	"POST /api/threads/{id}/summary":              classCoord,
	"GET /api/threads/{id}/summary":               classCoord,
	"POST /api/threads/{id}/outcomes":             classCoord,
	"GET /api/threads/{id}/outcomes":              classCoord,
	"POST /api/documents":                         classProject,
	"GET /api/documents":                          classProject,
	"GET /api/documents/{id}":                     classProject,
	"PATCH /api/documents/{id}":                   classProject,
	"PUT /api/documents/{id}/revisions":           classProject,
	"GET /api/documents/{id}/revisions":           classProject,
	"GET /api/documents/{id}/revisions/{rev}":     classProject,
	"GET /api/agent-control":                      classAccount,
	"POST /api/agent-control":                     classAdmin,
	"POST /api/agent-control/resume":              classAdmin,
	"POST /api/agent-control/{id}/events":         classAccount,
	// Neu in Paket 7: Freigabe einer Session durch ihren Besitzer.
	"PUT /api/sessions/{id}/share": classProject,
	// REQ-833: Sessions je Konto und Projekt teilen. Kontodaten, bewusst nicht
	// unter /api/sessions (dort erreicht ein Lese-Token des Projekts GETs).
	"GET /api/account/session-sharing":           classAccount,
	"PUT /api/account/session-sharing":           classAccount,
	"POST /api/account/session-sharing/backfill": classAccount,
	// REQ-833: dieselbe Einstellung für eine ganze Organisation, nur ihr Owner.
	"GET /api/account/org-session-sharing": classAccount,
	"PUT /api/account/org-session-sharing": classAccount,
}

// AccessRouteClasses gibt die Tabelle zur Ansicht her (Tests, Doku).
func AccessRouteClasses() map[string]string {
	out := make(map[string]string, len(accessRoutes))
	for pattern, class := range accessRoutes {
		out[pattern] = string(class)
	}
	return out
}

// route registriert eine Route und bricht ab, wenn sie nicht klassifiziert ist.
func (a *api) route(mux *http.ServeMux, pattern string, h http.Handler) {
	class, ok := accessRoutes[pattern]
	if !ok {
		panic("server: route " + pattern + " is not classified in accessRoutes")
	}
	a.registered = append(a.registered, pattern)
	h = a.withBodyLimit(pattern, h)
	if class != classProject {
		mux.Handle(pattern, h)
		return
	}
	mux.Handle(pattern, a.guardChecked(pattern, h))
}

func (a *api) routeFunc(mux *http.ServeMux, pattern string, h http.HandlerFunc) {
	a.route(mux, pattern, h)
}

// accessHolder trägt die Zugriffsprüfung einer Anfrage, damit jede Stelle
// dieselben Rollen benutzt (einmal geladen) und der Wächter zählen kann.
type accessHolder struct {
	once sync.Once
	pa   *store.ProjectAccess
	p    store.Principal
	st   *store.Store
}

type accessKey struct{}

func withAccessHolder(ctx context.Context, st *store.Store, p store.Principal) context.Context {
	return context.WithValue(ctx, accessKey{}, &accessHolder{st: st, p: p})
}

func (h *accessHolder) get() *store.ProjectAccess {
	h.once.Do(func() { h.pa = h.st.Access(h.p) })
	return h.pa
}

// access liefert die ProjectAccess dieser Anfrage.
func (a *api) access(r *http.Request) *store.ProjectAccess {
	if h, ok := r.Context().Value(accessKey{}).(*accessHolder); ok {
		return h.get()
	}
	return a.st.Access(principalOf(r))
}

// statusWriter merkt sich den Status für den Wächter und reicht alles andere
// durch (auch das Fehlerprotokoll der Telemetrie).
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) recordError(class, message string) {
	recordResponseError(w.ResponseWriter, class, message)
}

// guardChecked sorgt dafür, dass eine Projekt-Route nie erfolgreich antwortet,
// ohne dass ProjectAccess gefragt wurde. In der Produktion protokolliert der
// Wächter den Verstoß; die Tests lassen ihn fehlschlagen (uncheckedHook).
func (a *api) guardChecked(pattern string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		h, ok := r.Context().Value(accessKey{}).(*accessHolder)
		if !ok || sw.status >= 400 || sw.status == 0 {
			return
		}
		if h.pa == nil || h.pa.Checks() == 0 {
			a.logger.Error("access: project route answered without an access check", "route", pattern)
			if a.uncheckedHook != nil {
				a.uncheckedHook(pattern)
			}
		}
	})
}

// writeNotFound ist die eine Antwort auf "gibt es nicht" und "darfst du nicht
// sehen": Byte für Byte dieselbe wie die von denyAccess für ein verborgenes
// Objekt, damit eine Nummer nichts darüber verrät, ob es sie gibt.
func writeNotFound(w http.ResponseWriter) {
	writeCoded(w, http.StatusNotFound, "not_found", "not found")
}

// denyAccess übersetzt einen Zugriffsfehler in 404 oder 403. Gibt true zurück,
// wenn geantwortet wurde.
func denyAccess(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrAccessNotFound):
		writeCoded(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, store.ErrAccessForbidden):
		var need *store.RoleNeeded
		if errors.As(err, &need) {
			writeRoleNeeded(w, need)
			return true
		}
		writeCoded(w, http.StatusForbidden, "forbidden", "your role in this project does not allow that")
	default:
		return false
	}
	return true
}

// overfetch holt bei Durchsetzung mehr Zeilen, als die Seite braucht, weil der
// Filter danach Zeilen entfernt. Im Log-Modus bleibt die Abfrage wie bisher.
func (a *api) overfetch(limit int) int {
	if limit <= 0 {
		limit = 20
	}
	return limit * 4
}

// filterTo behält die Einträge, die keep zulässt, höchstens limit viele.
func filterTo[T any](in []T, limit int, keep func(T) bool) []T {
	out := make([]T, 0, len(in))
	for _, item := range in {
		if keep(item) {
			out = append(out, item)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out
}

// listGate verlangt für eine Liste mit ausdrücklichem Projekt, dass der Aufrufer
// das Projekt lesen darf; sonst 404. Ohne Projekt gilt der Filter auf den
// Einträgen. Der Aufruf zählt auch ohne Projekt als Prüfung.
func (a *api) listGate(w http.ResponseWriter, r *http.Request, project string, res store.Resource) bool {
	if strings.TrimSpace(project) == "" && (res == store.ResKnowledge || res == store.ResRequest) {
		// Ohne Projekt begrenzt sich die Liste selbst auf die eigenen Einträge.
		a.access(r).Filtered()
		return true
	}
	return !denyAccess(w, a.access(r).Check(project, res, store.ActRead, store.Object{Confidence: "verified"}))
}

// checkTranscript lädt die Session und prüft Lesen. Eine unbekannte Id verhält
// sich wie ohne Durchsetzung (leere Antwort), mit Durchsetzung wie 404.
func (a *api) checkTranscript(w http.ResponseWriter, r *http.Request, id int64) bool {
	sess, err := a.st.SessionByID(id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return !denyAccess(w, a.access(r).Check("", store.ResTranscript, store.ActRead, store.Object{}))
	case err != nil:
		writeStoreError(w, http.StatusInternalServerError, err)
		return false
	}
	return !denyAccess(w, a.access(r).CheckTranscript(sess, store.ActRead))
}

// shareSession gibt ein Transkript für die Mitglieder des Projekts frei oder
// nimmt die Freigabe zurück. Nur der Besitzer.
func (a *api) shareSession(w http.ResponseWriter, r *http.Request) {
	id, ok := a.sessionPathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad session id")
		return
	}
	var body struct {
		Shared bool `json:"shared"`
	}
	if err := readJSON(r, &body); err != nil {
		writeStoreError(w, http.StatusBadRequest, err)
		return
	}
	sess, err := a.st.SessionByID(id)
	if errors.Is(err, sql.ErrNoRows) {
		denyAccess(w, store.ErrAccessNotFound)
		a.access(r).Filtered()
		return
	}
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	// Wer das Transkript nicht lesen darf, bekommt dieselbe 404 wie bei einer
	// unbekannten Nummer: ein 403 verriete, dass es die Session gibt.
	if err := a.access(r).CheckTranscript(sess, store.ActRead); errors.Is(err, store.ErrAccessNotFound) {
		denyAccess(w, err)
		return
	}
	// Teilen ist Sache des Besitzers, auch im Log-Modus: die Freigabe ändert,
	// was andere lesen dürfen.
	if denyAccess(w, a.access(r).CheckTranscript(sess, store.ActShare)) {
		return
	}
	// Dieselbe Regel wie im Browser: Besitzer der Session und Owner des
	// Projekts; die Stufe "mit Gästen" bleibt erhalten, solange geteilt ist.
	level := store.VisPrivate
	if body.Shared {
		level = store.VisProject
		if sess.Visibility == store.VisGuests {
			level = store.VisGuests
		}
	}
	if err := a.st.SetSessionVisibility(id, a.access(r), level); err != nil {
		if errors.Is(err, store.ErrShareNeedsProject) {
			writeCoded(w, http.StatusConflict, "share_needs_project", err.Error())
			return
		}
		if denyAccess(w, err) {
			return
		}
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	out := map[string]any{"shared": body.Shared}
	if a.access(r).SeesSessionNumbers(sess.Scope.Project) {
		out["id"] = id
	} else {
		out["public_id"] = sess.PublicID
	}
	writeJSON(w, http.StatusOK, out)
}

// checkKnowledgeRef prüft eine Aktion auf einen Eintrag, ohne den Text zu laden.
// Ein unbekannter Eintrag liefert 404.
func (a *api) checkKnowledgeRef(w http.ResponseWriter, r *http.Request, id int64, act store.Action) bool {
	k, err := a.st.KnowledgeRef(id)
	if errors.Is(err, sql.ErrNoRows) {
		a.access(r).Filtered()
		writeNotFound(w)
		return false
	}
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return false
	}
	return !denyAccess(w, a.access(r).CheckKnowledge(k, act))
}

// checkMigration prüft, dass der Aufrufer im Projekt eines Migrationslaufs
// schreiben darf.
func (a *api) checkMigration(w http.ResponseWriter, r *http.Request, id int64) bool {
	project, err := a.st.MigrationProject(id)
	if errors.Is(err, sql.ErrNoRows) {
		a.access(r).Filtered()
		writeNotFound(w)
		return false
	}
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return false
	}
	return !denyAccess(w, a.access(r).Check(project, store.ResKnowledge, store.ActCreate, store.Object{Own: true}))
}

func (a *api) requestFilter(r *http.Request, f requestdomain.SearchFilter) requestdomain.SearchFilter {
	return a.access(r).RequestFilter(f)
}

// checkRequest prüft eine Aktion auf einen Auftrag oder ein Teilobjekt (Kriterium,
// Arbeit, Relation) anhand seines Projekts und Autors. Eine unbekannte Id
// antwortet wie bisher über den Store (404 aus writeRequestError).
func (a *api) checkRequest(w http.ResponseWriter, r *http.Request, kind store.RequestRefKind, id int64, act store.Action) bool {
	pa := a.access(r)
	ref, err := a.st.RequestRef(kind, id)
	if errors.Is(err, sql.ErrNoRows) {
		pa.Filtered()
		writeRequestError(w, err)
		return false
	}
	if err != nil {
		writeRequestError(w, err)
		return false
	}
	obj, visible := pa.RequestObject(ref)
	if !visible {
		// Aus der privaten Session eines anderen Kontos: wie eine unbekannte Id.
		writeRequestError(w, sql.ErrNoRows)
		return false
	}
	err = pa.Check(ref.Project, store.ResRequest, act, obj)
	if errors.Is(err, store.ErrAccessNotFound) {
		// Verborgenes Projekt: Body wie bei einer unbekannten Id.
		writeRequestError(w, sql.ErrNoRows)
		return false
	}
	if denyAccess(w, err) {
		return false
	}
	if act != store.ActRead && pa.RequestHeldOwner(ref) {
		// Der Besitzer der Herkunfts-Session übernimmt den Auftrag.
		_ = a.st.ClaimDistilledRequest(id, kind, personOf(r))
	}
	return true
}

func (a *api) noteRequestHits(r *http.Request, hits []requestdomain.SearchHit) {
	a.access(r).NoteRequestHits(hits)
}

// checkDocument prüft eine Aktion auf ein vorhandenes Dokument anhand seines
// Projekts und Autors. Ein unbekanntes Dokument antwortet wie bisher.
func (a *api) checkDocument(w http.ResponseWriter, r *http.Request, id int64, act store.Action) bool {
	pa := a.access(r)
	d, err := a.st.DocumentByID(id)
	if errors.Is(err, sql.ErrNoRows) {
		pa.Filtered()
		writeNotFound(w)
		return false
	}
	if err != nil {
		pa.Filtered()
		writeStoreError(w, http.StatusInternalServerError, err)
		return false
	}
	return !denyAccess(w, pa.CheckDocument(d, act))
}

// listGateEntries ist listGate für Handler, die jeden Eintrag danach mit Own
// filtern: eine unbeanspruchte Remote geht dann durch, und der Filter zeigt dem
// Autor das Seine, allen anderen nichts.
func (a *api) listGateEntries(w http.ResponseWriter, r *http.Request, project string, res store.Resource) bool {
	return !denyAccess(w, a.access(r).GateList(project, res, true))
}

// requestVisibleTo: der Betrachter darf den Auftrag lesen.
func requestVisibleTo(pa *store.ProjectAccess, ref store.ObjectRef) bool {
	obj, visible := pa.RequestObject(ref)
	return visible && pa.Check(ref.Project, store.ResRequest, store.ActRead, obj) == nil
}
