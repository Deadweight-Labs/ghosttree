package store

import (
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

// Sichtbarkeit nach Rolle (Spec Kapitel 8). ProjectAccess ist die eine Stelle,
// die für (Konto, Projekt, Ressource, Aktion) entscheidet. Rollen kommen
// ausschließlich aus projectRoleTx (Store.ProjectRole); hier wird nichts
// nachgerechnet, nur die Matrix ausgewertet.

// Resource ist die Art des Objekts, auf das zugegriffen wird.
type Resource string

const (
	ResKnowledge   Resource = "knowledge"
	ResRequest     Resource = "request"
	ResSessionMeta Resource = "session"
	ResTranscript  Resource = "transcript"
	// ResRoom ist der Projektraum der Koordination. DMs und Gruppen sind keine
	// Projektressource: dort entscheidet allein die Mitgliedschaft im Raum.
	ResRoom     Resource = "room"
	ResAgents   Resource = "agents"
	ResMembers  Resource = "members"
	ResDocument Resource = "document"
	ResGhost    Resource = "ghost"
	// ResProject ist der Projekteintrag selbst (Name in Listen): sichtbar mit
	// irgendeiner Rolle, nicht schon durch die bloße Mitgliedschaft in der Org.
	ResProject Resource = "project"
	// ResSnapshot ist ein Kontext-Snapshot: eine Kopie des gesamten
	// Projektwissens (Wissen samt Entwürfen, Aufträge, Ghost-Dateien,
	// Dokumente). Anlegen und Lesen ab member, nie für Gäste oder Fremde; die
	// Ablehnung ist immer "nicht gefunden".
	ResSnapshot Resource = "snapshot"
	// ResPain ist ein Schmerz (Problem ohne Lösung), ResTask eine Aufgabe für
	// Menschen. Beide haben immer ein Projekt.
	ResPain Resource = "pain"
	ResTask Resource = "task"
	// ResIdea ist ein Wunsch (REQ-606), ResLabel ein Label, ein Thema oder eine
	// gespeicherte Suche eines Projekts (REQ-600). Beide haben immer ein Projekt.
	ResIdea  Resource = "idea"
	ResLabel Resource = "label"
	// ResRunbook ist ein Ablauf (REQ-604): benannte Anleitung mit Schritten und
	// optional ausführbaren Zielen. Wie Wissen gilt er für ein Projekt, eine
	// Maschine oder beides; ohne beides gehört er seinem Autor.
	ResRunbook Resource = "runbook"
	// ResFeature ist ein Feature (REQ-612): die lebende Beschreibung dessen, was
	// das Produkt tut. Es hat immer ein Projekt.
	ResFeature Resource = "feature"
	// ResComment ist ein Kommentar an einem Issue, einer Idee oder einem Pain. Wer
	// das Objekt lesen darf, liest ihn; geprüft wird zusätzlich das Objekt.
	ResComment Resource = "comment"
	// ResWorkflow are the workflows of a project and their runs (REQ-693):
	// what ran, on which event, at what cost, with which full text. Members and
	// up read them; guests never (costs and texts stay inside the team).
	ResWorkflow Resource = "workflow"
	// ResPackage is a work package (REQ-601): reading follows the issues of the
	// project, creating and changing it is package.manage in every channel.
	ResPackage Resource = "package"
)

// Action ist, was getan werden soll.
type Action string

const (
	ActRead   Action = "read"
	ActCreate Action = "create"
	// ActEdit: ändern, abschließen, verwerfen, korrigieren.
	ActEdit Action = "edit"
	// ActVerify: confidence=verified setzen.
	ActVerify Action = "verify"
	// ActRelease: der Besitzer der privaten Herkunfts-Session hebt die Haltung
	// eines distillierten Fundes auf (confidence staged); verifizieren darf er
	// ihn damit nicht, das bleibt den Prüfern.
	ActRelease Action = "release"
	// ActWork: an einem Auftrag arbeiten (jedes Mitglied, auch an fremden).
	ActWork  Action = "work"
	ActShare Action = "share"
	// ActPost: in den Projektraum schreiben (Nachricht, Antwort, Thread).
	ActPost Action = "post"
	// ActApprove: eine Fassung eines Ablaufs für die Ausführung freigeben, oder
	// einen Vorschlag zu einem Ablauf annehmen. Nur Owner und Lead.
	ActApprove Action = "approve"
	// ActDelete: einen Kommentar weich löschen.
	ActDelete Action = "delete"
)

var (
	// ErrAccessNotFound: für diesen Aufrufer gibt es das Objekt nicht (404).
	ErrAccessNotFound = errors.New("not found")
	// ErrAccessForbidden: der Aufrufer sieht das Objekt, darf die Aktion aber nicht (403).
	ErrAccessForbidden = errors.New("forbidden for your role")
)

// Object beschreibt das einzelne Objekt, soweit die Matrix es braucht.
type Object struct {
	// Own: das Objekt gehört dem Aufrufer (Autor, Besitzer der Session).
	Own bool
	// New: der Aufrufer legt das Objekt gerade an, es hat noch keine Nummer, über
	// die sich der Autor nachschlagen ließe.
	New bool
	// Shared: der Besitzer hat die Session ausdrücklich freigegeben (Stufe
	// project oder guests).
	Shared bool
	// Guests: die Freigabe schließt Gäste ein (Stufe guests).
	Guests bool
	// Confidence eines Wissenseintrags (für den Gast).
	Confidence string
	// Machine: Maschinen-Achse eines Wissenseintrags OHNE Projekt; nicht leer
	// heißt, dass nur der Besitzer der Maschine (und freigegebene Orgs) Zugriff
	// hat. Bei Einträgen mit Projekt bleibt das Feld leer, dort zählt allein die
	// Projektrolle.
	Machine string
	// SharedOrgs: die Orgs, an die dieser Eintrag mit Maschinen-Scope wirksam
	// freigegeben ist (Freigabe der Maschine besteht, Eintrag liegt noch auf
	// ihr). Leer heißt privat: nur der Besitzer der Maschine.
	SharedOrgs []int64
	// Unentitled: Orgs aus SharedOrgs, über die der Autor die Maschine nicht
	// verantworten darf (keine Schreib-Freigabe für genau diese Org). Sie geben
	// dem Betrachter keinen Zugang.
	Unentitled []int64
	// HeldAuthor: the entry is held since its project came into existence and
	// the viewer wrote it; the author keeps reading it without a role there.
	HeldAuthor bool
	// OriginOwner: der Betrachter besitzt die private Session, aus der ein noch
	// nicht freigegebener, distillierter Eintrag stammt; er darf ihn freigeben
	// oder verwerfen, nie verifizieren.
	OriginOwner bool
	// EntryID (Wissen) und RequestID (Auftrag) bestimmen bei Objekten ohne Projekt
	// den Autor: die Konto-Id aus knowledge_authors und request_authors, nie ein
	// Name. Beides 0 heißt ohne Besitzer.
	EntryID   int64
	RequestID int64
	// Assigned: der Betrachter ist der Zugewiesene einer Aufgabe. Unassigned:
	// niemand ist zugewiesen.
	Assigned   bool
	Unassigned bool
}

// Decision ist das Ergebnis der Matrix.
type Decision struct {
	Allowed bool
	// Hidden: bei Ablehnung 404 statt 403 (Lesen und Nicht-Mitglieder).
	Hidden bool
	Reason string
	// Strict: die Ablehnung gilt auch im Log-Modus (strictDenial).
	Strict bool
}

// matrixAllows ist die Matrix aus Spec 8.1 je Ressource und Aktion für ein
// Projekt, ausgedrückt in benannten Rechten (rights.go). Welche Rolle welches
// Recht hat, steht allein im Katalog; hier steht nur, welches Recht eine Aktion
// verlangt und welche Objektmerkmale ein eingeschränktes Recht (_own,
// read_trusted, read_assigned) erfüllen. Eine reine Funktion, damit sie
// tabellarisch gegen die alte Matrix getestet wird.
func matrixAllows(role RoleInfo, res Resource, act Action, obj Object) bool {
	has := role.Has
	switch res {
	case ResKnowledge:
		switch act {
		case ActRead:
			return has(RightKnowledgeRead) || (has(RightKnowledgeReadTrusted) && (obj.Confidence == "trusted" || obj.Confidence == "verified"))
		case ActCreate:
			return has(RightKnowledgeCreate)
		case ActEdit:
			return has(RightKnowledgeEdit) || (has(RightKnowledgeEditOwn) && (obj.Own || obj.OriginOwner))
		case ActVerify:
			return has(RightKnowledgeVerify)
		case ActRelease:
			return has(RightKnowledgeReleaseOwn) && obj.OriginOwner
		}
	case ResRequest:
		switch act {
		case ActRead:
			return has(RightRequestRead)
		case ActCreate, ActWork:
			return has(RightRequestCreate)
		case ActEdit:
			return has(RightRequestEdit) || (has(RightRequestEditOwn) && (obj.Own || obj.OriginOwner))
		}
	case ResPain:
		switch act {
		case ActRead:
			return has(RightPainRead)
		case ActCreate, ActWork:
			return has(RightPainCreate)
		case ActEdit:
			return has(RightPainEdit) || (has(RightPainEditOwn) && obj.Own)
		}
	case ResIdea:
		switch act {
		case ActRead:
			return has(RightIdeaRead)
		case ActCreate, ActWork:
			return has(RightIdeaCreate)
		case ActEdit:
			return has(RightIdeaEdit) || (has(RightIdeaEditOwn) && obj.Own)
		}
	case ResFeature:
		// Anlegen und eine neue Fassung schreiben (ActWork) ist feature.write;
		// umbenennen, einstellen und wieder aufnehmen (ActEdit) feature.manage.
		switch act {
		case ActRead:
			return has(RightFeatureRead)
		case ActCreate, ActWork:
			return has(RightFeatureWrite)
		case ActEdit:
			return has(RightFeatureManage)
		}
	case ResComment:
		// Ändern darf nur der Autor, löschen der Autor und wer moderiert.
		switch act {
		case ActRead:
			return has(RightCommentRead)
		case ActCreate:
			return has(RightCommentCreate)
		case ActEdit:
			return has(RightCommentCreate) && obj.Own
		case ActDelete:
			return has(RightCommentModerate) || (has(RightCommentCreate) && obj.Own)
		}
	case ResLabel:
		// Ein Label zu setzen prüft das Objekt selbst (ActWork auf dem Objekt).
		switch act {
		case ActRead:
			return has(RightLabelRead)
		case ActCreate:
			return has(RightLabelCreate)
		case ActEdit:
			return has(RightLabelManage)
		}
	case ResTask:
		switch act {
		case ActRead:
			return has(RightTaskRead) || (has(RightTaskReadAssigned) && obj.Assigned)
		case ActCreate:
			return has(RightTaskCreate)
		case ActWork:
			// Ein Gast liest nur, auch eine ihm zugewiesene Aufgabe meldet er
			// nicht als erledigt (Robin, 2026-11-09).
			return has(RightTaskWork) || (has(RightTaskWorkOpen) && (obj.Assigned || obj.Unassigned))
		case ActEdit:
			return has(RightTaskEdit) || (has(RightTaskEditOwn) && obj.Own)
		}
	case ResSessionMeta:
		// Die eigene Session anlegen und fortschreiben darf jedes Konto; wem sie
		// gehört, regelt der Upload (gateMachine, mayWriteSession).
		return act == ActCreate || (act == ActRead && (has(RightSessionRead) || (has(RightSessionReadGuests) && obj.Guests)))
	case ResTranscript:
		switch act {
		case ActRead:
			// Privat heißt privat: eine nicht freigegebene Session liest nur ihr
			// Besitzer, auch kein Lead, kein Projekt-Owner (REQ-438 D).
			return obj.Own || (has(RightTranscriptReadShared) && obj.Shared) || (has(RightTranscriptReadGuests) && obj.Guests)
		case ActShare:
			// Der Besitzer der Session; wer transcript.unshare hat, darf eine
			// freigegebene Session zurücknehmen, eine private nie erreichen.
			return obj.Own || (has(RightTranscriptUnshare) && obj.Shared)
		}
	case ResRunbook:
		switch act {
		case ActRead:
			return has(RightRunbookRead)
		case ActCreate, ActWork, ActEdit:
			// ActWork: einen Lauf melden. ActEdit: wie bei Wissen (#1444) schreibt,
			// wer es besser weiß, eine neue Fassung; ausführbar wird sie erst mit
			// der Freigabe.
			return has(RightRunbookWrite)
		case ActApprove:
			return has(RightRunbookApprove)
		}
	case ResWorkflow:
		switch act {
		case ActRead:
			return has(RightWorkflowRead)
		case ActEdit:
			return has(RightWorkflowEdit)
		}
	case ResPackage:
		switch act {
		case ActRead:
			return has(RightRequestRead)
		case ActCreate, ActWork, ActEdit:
			return has(RightPackageManage)
		}
	case ResSnapshot:
		return (act == ActRead || act == ActCreate) && has(RightSnapshotUse)
	case ResRoom:
		return ((act == ActRead || act == ActCreate) && has(RightRoomRead)) || (act == ActPost && has(RightRoomPost))
	case ResProject:
		return act == ActRead && has(RightProjectRead)
	case ResAgents:
		return act == ActRead && has(RightAgentsRead)
	case ResMembers:
		// Der Gast sieht nur den eigenen Eintrag; das filtert der Aufrufer.
		return act == ActRead && has(RightMembersRead)
	case ResDocument:
		switch act {
		case ActRead:
			return has(RightDocumentRead)
		case ActCreate:
			return has(RightDocumentCreate)
		case ActEdit:
			return has(RightDocumentEdit) || (has(RightDocumentEditOwn) && obj.Own)
		}
	case ResGhost:
		switch act {
		case ActRead:
			return has(RightGhostRead)
		case ActCreate, ActEdit:
			return has(RightGhostWrite)
		}
	}
	return false
}

// MatrixAllows macht die Matrix für Tests und Dokumentation sichtbar.
func MatrixAllows(role RoleInfo, res Resource, act Action, obj Object) bool {
	return matrixAllows(role, res, act, obj)
}

// ---------------------------------------------------------------- Modus

// AccessMode schaltet die Durchsetzung. Ohne Enforce wird nur protokolliert,
// was verweigert würde ("would deny"); der Betrieb bleibt unverändert.
type AccessMode struct {
	Enforce bool
	Logger  *slog.Logger
	// LogEvery begrenzt die Zeilen je (Konto, Projekt, Ressource, Aktion);
	// 0 heißt eine Minute.
	LogEvery time.Duration
}

type accessConfig struct {
	enforce atomic.Bool
	logger  atomic.Pointer[slog.Logger]
	every   atomic.Int64

	mu         sync.Mutex
	seen       map[string]accessSeen
	wouldDeny  atomic.Int64
	denied     atomic.Int64
	checkCount atomic.Int64
}

type accessSeen struct {
	at         time.Time
	suppressed int
}

func newAccessConfig() *accessConfig {
	return &accessConfig{seen: map[string]accessSeen{}}
}

// SetAccessMode stellt Durchsetzung und Protokoll ein; für den Store und seine
// Reader gemeinsam.
func (s *Store) SetAccessMode(m AccessMode) {
	c := s.accessCfg()
	c.enforce.Store(m.Enforce)
	if m.Logger != nil {
		c.logger.Store(m.Logger)
	}
	c.every.Store(int64(m.LogEvery))
}

// AccessEnforced sagt, ob verweigert wird.
func (s *Store) AccessEnforced() bool { return s.accessCfg().enforce.Load() }

// AccessCounters liefert (would deny, denied) seit dem Start, für Tests und
// Metriken.
func (s *Store) AccessCounters() (wouldDeny, denied int64) {
	c := s.accessCfg()
	return c.wouldDeny.Load(), c.denied.Load()
}

func (s *Store) accessCfg() *accessConfig {
	s.accessOnce.Do(func() {
		if s.acfg == nil {
			s.acfg = newAccessConfig()
		}
	})
	return s.acfg
}

// apply wendet den Modus auf eine Entscheidung an und liefert, ob der Zugriff
// durchgeht. Im Log-Modus geht alles durch; eine Ablehnung wird dann
// rate-limitiert protokolliert, ohne Inhalte.
func (c *accessConfig) apply(account, project string, res Resource, act Action, d Decision) bool {
	c.checkCount.Add(1)
	if d.Allowed {
		return true
	}
	if c.enforce.Load() || d.Strict {
		c.denied.Add(1)
		return false
	}
	c.wouldDeny.Add(1)
	c.logWouldDeny(account, project, res, act, d)
	return true
}

func (c *accessConfig) logWouldDeny(account, project string, res Resource, act Action, d Decision) {
	every := time.Duration(c.every.Load())
	if every <= 0 {
		every = time.Minute
	}
	key := account + "|" + project + "|" + string(res) + "|" + string(act)
	now := time.Now()
	c.mu.Lock()
	seen, ok := c.seen[key]
	if ok && now.Sub(seen.at) < every {
		seen.suppressed++
		c.seen[key] = seen
		c.mu.Unlock()
		return
	}
	if len(c.seen) >= 4096 {
		c.seen = map[string]accessSeen{}
	}
	c.seen[key] = accessSeen{at: now}
	c.mu.Unlock()
	logger := c.logger.Load()
	if logger == nil {
		logger = slog.Default()
	}
	logger.Warn("access: would deny", "account", account, "project", project,
		"resource", string(res), "action", string(act), "reason", d.Reason, "suppressed", seen.suppressed)
}

// ---------------------------------------------------------------- ProjectAccess

// ProjectAccess entscheidet für ein Konto. Es gilt für genau eine Anfrage: die
// Rollen des Kontos werden beim ersten Gebrauch mit einer einzigen Abfrage
// geladen und danach aus der Map gelesen, die Maschinenbesitzer ebenso. Damit
// kostet jede weitere Prüfung auf dem heißen Pfad (Suche, Bootstrap, Chunks)
// einen Map-Zugriff statt drei Abfragen.
type ProjectAccess struct {
	st        *Store
	principal Principal
	account   int64
	valid     bool

	rolesOnce sync.Once
	roles     map[string]RoleInfo
	admin     bool

	machOnce sync.Once
	machines map[string]int64
	owner    int64
	mi       *machineIndex
	miOnce   sync.Once
	orgRoles map[string]string

	unclaimed map[string]bool
	writers   map[string]map[int64]bool

	bearersOnce sync.Once
	nameBearers nameBearers
	// ruleGhosts: wer für automatisch übernommene Beschreibungen einsteht.
	ruleGhostsOnce sync.Once
	ruleGhosts     map[int64]ruleGhost

	heldOnce sync.Once
	held     map[string]map[int64]int64

	ownersOnce     sync.Once
	ownerIDs       map[string]int64
	ownerDefault   int64
	entryAuthors   map[int64]int64
	requestAuthors map[int64]int64

	defBranches sync.Map // Projekt -> Standard-Branch, je Betrachter gemerkt

	// actorSess merkt, welche Sessions hinter Akteur-Stempeln sichtbar sind.
	actorSess actorSessions

	checks atomic.Int32
	loads  atomic.Int32
}

func (a *ProjectAccess) rolesLoadCount() int { return int(a.loads.Load()) }

// Checks zählt die Entscheidungen dieser Anfrage; der Routen-Wächter prüft damit,
// dass ein Handler überhaupt gefragt hat.
func (a *ProjectAccess) Checks() int { return int(a.checks.Load()) }

// Access liefert die Zugriffsprüfung für einen authentifizierten Principal.
func (s *Store) Access(p Principal) *ProjectAccess {
	id, ok := accountNumericID(p.ID)
	return &ProjectAccess{st: s, principal: p, account: id, valid: ok}
}

// Principal ist der Aufrufer, für den entschieden wird.
func (a *ProjectAccess) Principal() Principal { return a.principal }

func (a *ProjectAccess) loadRoles() {
	a.rolesOnce.Do(func() {
		a.loads.Add(1)
		a.roles, a.admin = a.st.AccountRoles(a.principal.ID)
		a.roles, a.admin = a.principal.limitRoles(a.roles, a.admin)
	})
}

// Role ist die Rolle des Kontos im Projekt, dieselbe wie Store.ProjectRole.
func (a *ProjectAccess) Role(project string) RoleInfo {
	if !a.valid {
		return RoleInfo{}
	}
	a.loadRoles()
	return a.roles[strings.TrimSpace(project)]
}

// Projects nennt die Projekte, in denen das Konto irgendeine Rolle hat
// (AccessibleProjects der Spec).
func (a *ProjectAccess) Projects() []string {
	a.loadRoles()
	out := make([]string, 0, len(a.roles))
	for remote, r := range a.roles {
		if r.Any() {
			out = append(out, remote)
		}
	}
	return out
}

// VisibleProjects behält aus einer Projektliste, was das Konto sehen darf: der
// Org-Owner alles in seiner Org (implizite Owner-Rolle), ein Mitglied nur
// Projekte mit eigener Rolle, der Instanz-Admin wie bisher alles, was die Liste
// ihm gibt. Im Log-Modus bleibt die Liste, und "would deny" wird protokolliert.
func (a *ProjectAccess) VisibleProjects(in []Project) []Project {
	a.Filtered()
	out := make([]Project, 0, len(in))
	for _, p := range in {
		if a.IsAdmin() || a.Allow(p.Remote, ResProject, ActRead, Object{}) {
			out = append(out, p)
		}
	}
	return out
}

// Filtered vermerkt, dass ein Handler sein Ergebnis über Allow/CanSee* filtert;
// auch eine leere Liste hat dann geprüft.
func (a *ProjectAccess) Filtered() { a.checks.Add(1) }

// Unclaimed: zu der Remote gibt es keine Projektzeile (einmal je Anfrage geprüft).
func (a *ProjectAccess) Unclaimed(project string) bool {
	if a.unclaimed == nil {
		a.unclaimed = map[string]bool{}
	}
	if v, ok := a.unclaimed[project]; ok {
		return v
	}
	_, claimed := a.st.ProjectByRemote(project)
	a.unclaimed[project] = !claimed
	return !claimed
}

// IsAdmin: Instanz-Admin (persons.is_admin).
func (a *ProjectAccess) IsAdmin() bool {
	a.loadRoles()
	return a.admin
}

// OwnsMachine: das Konto verwaltet die Maschine (Besitzer, bei Org-Maschinen
// ein Maintainer). Altbestand und unbekannte Maschinen gehören dem Instanz-Owner.
func (a *ProjectAccess) OwnsMachine(machine string) bool {
	return a.machineLevel(machine, nil) == levelManage
}

// OwnsSession: die Session gehört dem Konto (Altbestand dem Instanz-Owner).
func (a *ProjectAccess) OwnsSession(sess Session) bool {
	if !a.valid {
		return false
	}
	a.loadMachines()
	return effectiveOwner(sess.AccountID, a.owner) == a.account
}

// IsAuthor: der Name am Objekt gehört diesem Konto, heute oder früher, und
// keinem anderen (authoridentity.go).
func (a *ProjectAccess) IsAuthor(person string) bool {
	return a.valid && a.account != 0 && person != "" && a.bearers().sole(person) == a.account
}

// Decide wertet die Matrix aus, ohne den Modus anzuwenden. Die Grenzen, die
// nicht an der Rollenmatrix hängen (Org-Rand, private Transkripte, Snapshots),
// gelten in jedem Modus: ihre Ablehnung ist immer strikt.
func (a *ProjectAccess) Decide(project string, res Resource, act Action, obj Object) Decision {
	d := a.decide(project, res, act, obj)
	if !d.Allowed && !d.Strict && (res == ResTranscript || res == ResSnapshot || a.foreignOrg(strings.TrimSpace(project))) {
		d.Strict = true
	}
	return d
}

// foreignOrg: das Projekt ist beansprucht und gehört einer Organisation, in der
// das Konto kein Mitglied ist. AccountRoles führt jedes Projekt der eigenen
// Orgs, auch ohne Rolle; was dort fehlt, liegt hinter dem Org-Rand.
func (a *ProjectAccess) foreignOrg(project string) bool {
	if !a.valid || project == "" {
		return false
	}
	a.loadRoles()
	if _, inOrg := a.roles[project]; inOrg {
		return false
	}
	return !a.Unclaimed(project)
}

func (a *ProjectAccess) decide(project string, res Resource, act Action, obj Object) Decision {
	a.checks.Add(1)
	if !a.valid {
		return Decision{Hidden: true, Reason: "no account"}
	}
	project = strings.TrimSpace(project)
	if a.principal.ScopeProject != "" && project != a.principal.ScopeProject {
		// A token bound to one project sees nothing else, entries without a
		// project (machine, global) included, in every access mode.
		return Decision{Hidden: true, Strict: true, Reason: "token is bound to another project"}
	}
	// Maschinen-Achse: der Besitzer der Maschine (bei Org-Maschinen ein
	// Maintainer) und Mitglieder einer Org, an die der Eintrag ausdrücklich
	// freigegeben ist, soweit die Freigabe es erlaubt. Sie gilt nur für Einträge
	// OHNE Projekt. Steht ein Projekt am Eintrag (Wissen zum Betrieb eines Repos
	// auf einer Maschine), entscheidet allein die Projektrolle über Sehen,
	// Ändern und Ausliefern; die Maschine ist dann Zuordnung, keine zweite Hürde
	// und keine zweite Tür (Entscheidung #4349).
	if (res == ResKnowledge || res == ResRunbook) && obj.Machine != "" && project == "" {
		level := a.machineLevel(obj.Machine, withoutOrgs(obj.SharedOrgs, obj.Unentitled))
		note := false
		switch {
		case level == levelManage:
		case level > levelNone:
			if !shareAllows(level, res, act, obj) {
				if act == ActRead {
					return Decision{Hidden: true, Strict: true, Reason: "machine-axis knowledge is not shared with you in this state"}
				}
				return Decision{Strict: true, Reason: "machine share does not allow " + string(act)}
			}
		default:
			// Der Autor liest und pflegt seine eigene Notiz auch ohne Zugang. Ist
			// sie an eine Org freigegeben, ändert er sie nicht mehr: ein
			// ehemaliges Mitglied bearbeitet nichts, was andere noch lesen.
			note = a.ownNoteOnUnclaimedMachine(obj, act) && !(act == ActEdit && len(obj.SharedOrgs) > 0)
			if !note {
				return Decision{Hidden: true, Strict: true, Reason: "machine-axis knowledge of another account"}
			}
		}
		switch {
		case level == levelManage:
			return Decision{Allowed: true}
		case level > levelNone:
			return Decision{Allowed: true, Reason: "machine knowledge shared with your organization"}
		}
		return Decision{Allowed: true, Reason: "own note on a machine nobody has claimed"}
	}
	if project == "" {
		return a.decideGlobal(res, act, obj)
	}
	role := a.Role(project)
	if matrixAllows(role, res, act, obj) {
		return Decision{Allowed: true}
	}
	if res == ResSnapshot {
		// Eine Kopie des ganzen Projekts: nur der Instanz-Admin ohne Rolle, und
		// jede Ablehnung ist 404, damit sie nichts über Projekt oder Snapshot
		// verrät. Auch ein unbeanspruchtes Projekt öffnet sich nicht.
		if a.IsAdmin() {
			return Decision{Allowed: true, Reason: "instance admin"}
		}
		return Decision{Hidden: true, Reason: "snapshot needs member role"}
	}
	// Eine Remote ohne Projektzeile ist unbeansprucht. Anlegen bleibt wie bisher
	// möglich (gateProject); der Autor sieht und ändert seine eigenen Einträge
	// dort immer, der Instanz-Admin sieht alles, andere nichts.
	if !role.Any() && a.Unclaimed(project) {
		// Verified setzt nie der Autor selbst: das Recht gibt es nur in einem
		// beanspruchten Projekt (can_review, lead, owner) oder dem Admin.
		hiddenSession := res == ResTranscript && !obj.Own && !obj.Shared && !obj.Guests
		if act == ActCreate || (obj.Own && act != ActVerify && act != ActApprove) || (a.IsAdmin() && !hiddenSession) {
			return Decision{Allowed: true, Reason: "unclaimed project"}
		}
	}
	// Die eigene Session bleibt dem Besitzer lesbar, auch ohne Rolle.
	if (res == ResTranscript || res == ResSessionMeta) && act == ActRead && obj.Own {
		return Decision{Allowed: true}
	}
	if obj.HeldAuthor && act == ActRead {
		return Decision{Allowed: true, Reason: "own entry, held in the project"}
	}
	d := Decision{Hidden: !role.Any() || act == ActRead, Strict: strictDenial(role, res, act)}
	if !role.Any() {
		d.Reason = "not a member"
	} else {
		d.Reason = "role " + role.Role + " may not " + string(act) + " " + string(res)
	}
	return d
}

// strictDenial sagt, welche Ablehnungen auch im Log-Modus gelten (Robin,
// 2026-11-09, nach der UI-Durchsicht auf einer Instanz ohne Durchsetzung):
//
//   - Ein Gast schreibt nichts, was die Matrix ihm nicht gibt. Gäste sind
//     Außenstehende; der Log-Modus ist für die Umstellung der Mitglieder da,
//     nicht dafür, dass ein Gast Aufgaben erledigt, Abläufe anlegt oder Wissen
//     ändert.
//   - Wissen freigeben (verified) ohne Prüfrecht. Die Freigabe ist wie die eines
//     Ablaufs ein Sicherheitsmerkmal: freigegebenes Wissen bekommen Agenten als
//     geprüft geliefert.
//   - Workflows ändern, anlegen und schalten (REQ-704): das Speichern selbst
//     verlangt im Store immer Lead (SaveWorkflowDef). Ohne diese Zeile zeigte
//     die Seite einem Mitglied im Log-Modus die Knöpfe, und erst das Speichern
//     lehnte ab.
//
// Lesen bleibt im Log-Modus offen, wie bisher.
func strictDenial(role RoleInfo, res Resource, act Action) bool {
	if act == ActVerify || (res == ResWorkflow && act != ActRead) {
		return true
	}
	return role.GuestOnly() && act != ActRead
}

// decideGlobal: "global" heißt "überall für mich". Wissen, Aufträge und
// Dokumente ohne Projekt (und ohne Maschine) gehören allein ihrem Autorenkonto,
// auch der Instanz-Admin hat keinen Sonderblick. Anlegen darf jedes Konto.
// Sessions ohne Projekt gehören ihrem Besitzer.
func (a *ProjectAccess) decideGlobal(res Resource, act Action, obj Object) Decision {
	switch res {
	case ResRunbook:
		// Ein Ablauf ohne Projekt und Maschine gehört allein seinem Autor, auch
		// für die Freigabe: es gibt niemanden sonst, der ihn lesen dürfte.
		if act == ActCreate || obj.Own {
			return Decision{Allowed: true}
		}
		return Decision{Hidden: true, Strict: true, Reason: "global runbook of another author"}
	case ResKnowledge, ResRequest, ResDocument:
		if act == ActCreate {
			return Decision{Allowed: true}
		}
		if a.ownsGlobal(obj) {
			return Decision{Allowed: true}
		}
		return Decision{Hidden: true, Strict: true, Reason: "global entry of another author"}
	case ResSessionMeta, ResTranscript:
		if res == ResSessionMeta && act == ActCreate {
			return Decision{Allowed: true}
		}
		if (act == ActRead || act == ActShare) && obj.Own {
			return Decision{Allowed: true}
		}
		return Decision{Hidden: true, Strict: true, Reason: "session without project of another account"}
	}
	return Decision{Hidden: true, Reason: "no project"}
}

// Allow entscheidet und wendet den Modus an: im Log-Modus true.
func (a *ProjectAccess) Allow(project string, res Resource, act Action, obj Object) bool {
	d := a.Decide(project, res, act, obj)
	return a.st.accessCfg().apply(a.principal.ID, project, res, act, d)
}

// Check ist Allow mit Fehler: ErrAccessNotFound (404) oder ErrAccessForbidden (403).
func (a *ProjectAccess) Check(project string, res Resource, act Action, obj Object) error {
	d := a.Decide(project, res, act, obj)
	if a.st.accessCfg().apply(a.principal.ID, project, res, act, d) {
		return nil
	}
	if d.Hidden {
		return ErrAccessNotFound
	}
	return a.roleNeeded(project, res, act, obj)
}

// -------- Hilfen je Ressource

func knowledgeObject(a *ProjectAccess, k Knowledge) Object {
	obj := Object{Own: a.ownsKnowledge(k), Confidence: k.Confidence, EntryID: k.ID, HeldAuthor: a.heldAuthor(HeldKnowledge, k.ID)}
	// Die Maschinen-Achse gibt es nur ohne Projekt; mit Projekt ist die Maschine
	// Zuordnung und lässt Besitz und Freigaben der Maschine außen vor.
	if k.Scope.Machine != "" && k.Scope.Project == "" {
		obj.Machine = k.Scope.Machine
		obj.SharedOrgs = a.sharedOrgsOf(EntryKnowledge, k.ID, k.Scope.Machine)
		// Eine Org zählt nur, wenn der Autor über genau sie schreiben darf.
		if len(obj.SharedOrgs) > 0 {
			ok := a.entitledSharedOrgs(k.Scope.Machine, a.st.knowledgeAuthorID(k.ID), obj.SharedOrgs)
			obj.Unentitled = withoutOrgs(obj.SharedOrgs, ok)
		}
		if k.ID == 0 {
			// Anlegen: gilt die Freigabe, die der Schreiber mitschickt, soweit er
			// über diese Org freigeben darf (mayShareOnCreate).
			for _, org := range k.ShareOrgIDs {
				if a.mayShareOnCreate(k.Scope.Machine, org) {
					obj.SharedOrgs = append(obj.SharedOrgs, org)
				}
			}
		}
	}
	if ref := knowledgeHeldRef(k); ref != "" {
		_, obj.OriginOwner = a.heldOrigin(ref)
	}
	if a.ownsWorkflowNote(k) {
		obj.OriginOwner = true
	}
	return obj
}

// knowledgeHeld: gestagtes Wissen aus der privaten Session eines anderen Kontos.
func (a *ProjectAccess) knowledgeHeld(k Knowledge) bool {
	// The proposal of a workflow that was taken from a private session is read
	// by that session's owner alone, until somebody accepts it (REQ-833).
	if a.st.workflowNoteHeldFrom(k, a.ViewerAccount()) {
		return true
	}
	ref := knowledgeHeldRef(k)
	if ref == "" {
		return false
	}
	held, _ := a.heldOrigin(ref)
	return held
}

// heldAuthor: the entry is held back and the viewer is its author.
func (a *ProjectAccess) heldAuthor(kind string, id int64) bool {
	a.heldOnce.Do(func() { a.held = a.st.heldIndex() })
	author, ok := a.held[kind][id]
	return ok && a.valid && a.account != 0 && author == a.account
}

// heldBack: the entry is held back since its project came into existence
// (held_entries) and the viewer is not its author. Like every read rule it
// refuses only with enforcement; without, it logs what it would refuse.
func (a *ProjectAccess) heldBack(kind string, id int64, project string, res Resource) bool {
	a.heldOnce.Do(func() { a.held = a.st.heldIndex() })
	author, ok := a.held[kind][id]
	if !ok || (a.valid && a.account != 0 && author == a.account) {
		return false
	}
	d := Decision{Hidden: true, Reason: "held until a reviewer of the project releases it"}
	return !a.st.accessCfg().apply(a.principal.ID, project, res, ActRead, d)
}

// CanSeeKnowledge: Lesefilter für Listen, Suche und Bootstrap.
func (a *ProjectAccess) CanSeeKnowledge(k Knowledge) bool {
	if a.knowledgeHeld(k) || a.heldBack(HeldKnowledge, k.ID, k.Scope.Project, ResKnowledge) {
		return false
	}
	return a.Allow(k.Scope.Project, ResKnowledge, ActRead, knowledgeObject(a, k))
}

// CanSeeKnowledgeHistory: der Verlauf hält frühere Fassungen ohne ihre
// Vertrauensstufe, darunter vielleicht nie freigegebene. Er gilt deshalb wie ein
// Eintrag der untersten Stufe: ab member, nicht für Gäste.
func (a *ProjectAccess) CanSeeKnowledgeHistory(k Knowledge) bool {
	if a.knowledgeHeld(k) || a.heldBack(HeldKnowledge, k.ID, k.Scope.Project, ResKnowledge) {
		return false
	}
	obj := knowledgeObject(a, k)
	obj.Confidence = "staged"
	return a.Allow(k.Scope.Project, ResKnowledge, ActRead, obj)
}

// CheckKnowledge prüft eine Aktion auf einen vorhandenen Eintrag.
func (a *ProjectAccess) CheckKnowledge(k Knowledge, act Action) error {
	if a.knowledgeHeld(k) || a.heldBack(HeldKnowledge, k.ID, k.Scope.Project, ResKnowledge) {
		return ErrAccessNotFound
	}
	return a.Check(k.Scope.Project, ResKnowledge, act, knowledgeObject(a, k))
}

// CheckKnowledgeCreate prüft das Anlegen; ein Eintrag mit confidence=verified
// braucht zusätzlich das Verified-Recht.
func (a *ProjectAccess) CheckKnowledgeCreate(k Knowledge) error {
	if k.Scope.Machine != "" && k.Scope.Project == "" {
		// Ohne Verwaltungsrecht über die Maschine bleibt jede Org, über die der
		// Schreiber nicht schreiben darf, eine Verweigerung, kein stilles Weglassen.
		a.loadMachines()
		if a.machineLevel(k.Scope.Machine, nil) != levelManage {
			for _, org := range k.ShareOrgIDs {
				if !a.mayShareOnCreate(k.Scope.Machine, org) {
					return ErrAccessForbidden
				}
			}
		}
	}
	obj := knowledgeObject(a, k)
	obj.Own = true
	if err := a.Check(k.Scope.Project, ResKnowledge, ActCreate, obj); err != nil {
		return err
	}
	if k.Confidence == "verified" {
		return a.Check(k.Scope.Project, ResKnowledge, ActVerify, obj)
	}
	return nil
}

// MayJudgeKnowledge: darf der Aufrufer Regressionsstand und „gilt überall“ an
// diesem Eintrag setzen? Beides verlangt das Verified-Recht. Einen Eintrag ohne
// Nummer legt er gerade selbst an.
func (a *ProjectAccess) MayJudgeKnowledge(k Knowledge) bool {
	if k.ID != 0 {
		return a.CheckKnowledge(k, ActVerify) == nil
	}
	obj := knowledgeObject(a, k)
	obj.Own, obj.New = true, true
	return a.Check(k.Scope.Project, ResKnowledge, ActVerify, obj) == nil
}

// CanSeeSessionMeta: Metadaten (wer arbeitet wo).
func (a *ProjectAccess) CanSeeSessionMeta(s Session) bool {
	// Eine private Session erscheint nur ihrem Besitzer, auch nicht als Zeile.
	if !s.Shared && s.Visibility != VisGuests && !a.OwnsSession(s) {
		return false
	}
	return a.Allow(s.Scope.Project, ResSessionMeta, ActRead, Object{Own: a.OwnsSession(s), Guests: s.Visibility == VisGuests})
}

// transcriptObject braucht das Freigabe-Flag der Session.
func (a *ProjectAccess) transcriptObject(s Session) Object {
	return Object{Own: a.OwnsSession(s), Shared: s.Shared, Guests: s.Visibility == VisGuests}
}

// CanSeeTranscript: Transkript und Rohdaten.
func (a *ProjectAccess) CanSeeTranscript(s Session) bool {
	return a.Allow(s.Scope.Project, ResTranscript, ActRead, a.transcriptObject(s))
}

// CheckTranscript prüft Lesen (und Teilen) einer Session.
func (a *ProjectAccess) CheckTranscript(s Session, act Action) error {
	return a.Check(s.Scope.Project, ResTranscript, act, a.transcriptObject(s))
}

// CanSeeProject: Lesefilter für Ressourcen ohne Objektmerkmale.
func (a *ProjectAccess) CanSeeProject(project string, res Resource) bool {
	return a.Allow(project, res, ActRead, Object{})
}

// CanReadProjectRoom: darf der Aufrufer lesen, was im Raum des Projekts gesagt wird?
// Dieselbe Regel wie die Raum-Seite (Rang Mitglied aufwärts, nicht der Gast-Lesezugriff
// ResRoom); sie gilt unabhängig vom Zugriffsmodus, wie der Raum selbst.
func (a *ProjectAccess) CanReadProjectRoom(project string) bool {
	return a.st.CanReadProjectRoom(project, a.principal.ID)
}

// RequestFilter begrenzt eine Auftragssuche auf die Projekte, die der Aufrufer
// lesen darf. Die Begrenzung steckt in der Abfrage (Seitengröße und Cursor
// bleiben richtig) und gilt nur bei Durchsetzung; im Log-Modus bleibt die Suche
// wie sie ist, und NoteRequestHits protokolliert, was verweigert würde.
func (a *ProjectAccess) RequestFilter(f requestdomain.SearchFilter) requestdomain.SearchFilter {
	a.Filtered()
	f.Restrict, f.Projects = true, a.prefilterProjects()
	f.GlobalAccount, f.GlobalOwner = a.account, a.IsInstanceOwner()
	f.UnclaimedAccount, f.UnclaimedAll = a.account, a.IsAdmin() || !a.st.AccessEnforced()
	// Distillierte, nicht übernommene Requests aus fremden privaten Sessions
	// bleiben dem Besitzer dieser Session vorbehalten.
	a.loadMachines()
	f.HideHeld, f.HeldViewer, f.HeldInstanceOwner = true, a.account, a.owner
	if a.st.AccessEnforced() {
		// Entries held since the project came into existence: only their author.
		f.HideHeldEntries = true
	}
	return f
}

// prefilterProjects: die Projekte, aus denen eine Abfrage lesen darf. Unter
// Durchsetzung die mit eigener Rolle; im Log-Modus alle Projekte der eigenen
// Organisationen, denn die Rollenmatrix innerhalb der Org wird dort nur
// protokolliert. Fremde Orgs sind in beiden Modi draußen.
func (a *ProjectAccess) prefilterProjects() []string {
	if a.st.AccessEnforced() {
		return a.Projects()
	}
	a.loadRoles()
	out := make([]string, 0, len(a.roles))
	for remote := range a.roles {
		out = append(out, remote)
	}
	return out
}

// NoteRequestHits läuft im Log-Modus über die Treffer einer Auftragssuche, damit
// protokolliert wird, was die Durchsetzung ausblenden würde.
func (a *ProjectAccess) NoteRequestHits(hits []requestdomain.SearchHit) {
	if a.st.AccessEnforced() {
		return
	}
	for _, h := range hits {
		a.Allow(h.Request.Scope.Project, ResRequest, ActRead, Object{})
		// Held requests: logged like heldBack, as the filter would leave them out.
		a.heldBack(HeldRequest, h.Request.ID, h.Request.Scope.Project, ResRequest)
	}
}

// ResDelivery ist das Ausliefern von Inhalt an Agenten (Bootstrap, relevantes
// Wissen, Ghost-Hook, Suche). Es ist strenger als Lesen: ausgeliefert wird nur,
// was jemand abgelegt hat, der im Projekt jetzt mindestens member ist.
const ResDelivery Resource = "delivery"

func (a *ProjectAccess) writersOf(project string) map[int64]bool {
	if a.writers == nil {
		a.writers = map[string]map[int64]bool{}
	}
	w, ok := a.writers[project]
	if !ok {
		w = a.st.ProjectWriters(project)
		a.writers[project] = w
	}
	return w
}

// textAuthor ist der Schreiber eines Textes, soweit er festgehalten ist: account
// 0, wo nur der Name steht, at der Zeitpunkt des Schreibens zu account.
type textAuthor struct {
	account  int64
	name, at string
}

// deliverable: der Autor ist im Projekt aktuell mindestens member, als Konto und
// nicht nach seinem Namen (authorTrusted). Ein leerer
// Autor (Betreiberpfade wie der Distiller) zählt als vertrauenswürdig. Im
// unbeanspruchten Projekt liefert der Aufrufer seine eigenen Einträge aus; auch
// der Instanz-Admin darf dort fremde Einträge nur lesen, in den Kontext seiner
// Agenten gelangen sie nicht.
func (a *ProjectAccess) deliverable(project string, author textAuthor, confirmedBy string, verified bool) bool {
	if project == "" || author.name == "" {
		return true
	}
	writes := a.writerRule(project)
	if a.authorTrusted(author.account, author.name, author.at, writes) {
		return true
	}
	// Übernahme: ein Prüfer, Lead oder Owner, der den Eintrag auf verified setzt,
	// übernimmt ihn; das Setzen verlangt das Verified-Recht.
	return !a.Unclaimed(project) && verified && confirmedBy != "" && a.bearers().all(confirmedBy, writes)
}

// writerRule sagt, wessen Texte im Projekt ausgeliefert werden: die der Konten,
// die jetzt mindestens member sind, im unbeanspruchten Projekt nur die eigenen.
func (a *ProjectAccess) writerRule(project string) func(int64) bool {
	if a.Unclaimed(project) {
		return func(id int64) bool { return a.valid && id == a.account }
	}
	w := a.writersOf(project)
	return func(id int64) bool { return w[id] }
}

func (a *ProjectAccess) applyDelivery(project string, ok bool) bool {
	d := Decision{Allowed: ok, Hidden: true, Reason: "author is not a member of the project"}
	return a.st.accessCfg().apply(a.principal.ID, project, ResDelivery, ActRead, d)
}

// CanDeliverKnowledge: Eintrag darf an einen Agenten ausgeliefert werden. Gilt
// zusätzlich zu CanSeeKnowledge. Inhalt, den Fremde vor dem Claim eines Projekts
// abgelegt haben, bleibt gespeichert und sichtbar, wird aber nicht ausgeliefert,
// bis ein Prüfer, Lead oder Owner ihn auf verified setzt.
func (a *ProjectAccess) CanDeliverKnowledge(k Knowledge) bool {
	if k.Scope.Project == "" {
		if k.Scope.Machine != "" {
			return a.applyDelivery("", a.machineAuthorDelivers(k))
		}
		return true
	}
	if a.heldBack(HeldKnowledge, k.ID, k.Scope.Project, ResDelivery) {
		return false
	}
	// Mit Projekt gilt allein die Auslieferungssperre des Projekts (der Autor ist
	// dort jetzt Schreiber, #2581), auch wenn eine Maschine am Eintrag steht: sie
	// ist Zuordnung, nicht Berechtigung.
	return a.applyDelivery(k.Scope.Project, a.deliverable(k.Scope.Project, textAuthor{a.entryAuthor(k.ID), k.Person, k.CreatedAt}, k.ConfirmedBy, k.Confidence == "verified"))
}

// KnowledgeWithheldNote steht, wo ein Agent den Text eines Eintrags erwartet, den er
// nicht bekommt; der Link zur Weboberfläche folgt in der Karte.
const KnowledgeWithheldNote = "The text is not shown: agents do not get what this account wrote, because it may not write here (any more). A person can read it in the web interface."

// maxLineTitle ist die Länge eines Titels in einer Liste, wie im Briefing.
const maxLineTitle = 200

// WithholdKnowledge leert den Text eines Eintrags, den Agenten nicht bekommen. Für
// Antworten der API, die ihn mitliefern; die Nummer bleibt, vom Titel eine kurze
// Zeile, damit er nicht selbst zum Text wird.
func (a *ProjectAccess) WithholdKnowledge(k Knowledge) Knowledge {
	if !a.CanDeliverKnowledge(k) {
		k.Title, k.Body, k.Explanation, k.Withheld = oneLine(k.Title, maxLineTitle), "", "", true
		if k.Closure != nil {
			c := *k.Closure
			c.Reason = ""
			k.Closure = &c
		}
	}
	return k
}

// WithholdKnowledgeList ist WithholdKnowledge für eine Liste.
func (a *ProjectAccess) WithholdKnowledgeList(ks []Knowledge) []Knowledge {
	a.WarmKnowledgeAuthors(ks)
	for i := range ks {
		ks[i] = a.WithholdKnowledge(ks[i])
	}
	return ks
}

// CheckKnowledgeJudgement: über einen Eintrag, den Agenten nicht bekommen, urteilt
// nur ein angemeldeter Mensch in der Weboberfläche. Das Urteil gäbe ihn frei, und ein
// Token gehört meist einem Agenten (wie MayAdoptFeature). Alle anderen Einträge
// prüft ein Token wie bisher.
func (a *ProjectAccess) CheckKnowledgeJudgement(k Knowledge) error {
	if a.principal.SignedIn() || a.CanDeliverKnowledge(k) {
		return nil
	}
	return ErrJudgeInWeb
}

// ErrJudgeInWeb: der Eintrag wird Agenten vorenthalten, ein Token prüft ihn nicht.
var ErrJudgeInWeb = errors.New("agents do not get the text of this entry or of earlier versions, so no token reviews, moves or releases it")

// WithholdKnowledgeHistory leert Titel und Text der früheren Fassungen, wenn der
// Eintrag nur wegen seiner Prüfung ausgeliefert wird: sie gilt dem heutigen Text.
func (a *ProjectAccess) WithholdKnowledgeHistory(k Knowledge, list []KnowledgeVersion) []KnowledgeVersion {
	k.ConfirmedBy = ""
	if !a.CanDeliverKnowledge(k) {
		for i := range list {
			list[i].Title, list[i].Body, list[i].Withheld = "", "", true
		}
	}
	return list
}

// CanDeliverGhost: bei Ghost-Beschreibungen muss der Autor Schreibrecht haben. Für
// eine automatisch übernommene steht das Konto ein, das ruleGhostAuthor nennt.
func (a *ProjectAccess) CanDeliverGhost(g GhostFile) bool {
	if id := a.ruleGhostAuthor(g); id != 0 {
		return a.applyDelivery(g.Project, a.writerRule(g.Project)(id))
	}
	return a.applyDelivery(g.Project, a.deliverable(g.Project, textAuthor{name: g.Person}, "", false))
}

// DeliverableGhostVersions lässt von der Historie eines Pfades die Fassungen
// übrig, die ein Agent bekommen darf: jede hat ihren eigenen Schreiber.
func (a *ProjectAccess) DeliverableGhostVersions(chain []GhostVersion) []GhostVersion {
	out := make([]GhostVersion, 0, len(chain))
	for _, v := range chain {
		if a.CanDeliverGhost(GhostFile{Project: v.Project, Path: v.Path, Person: v.Person, Harness: v.Harness, SessionRef: v.SessionRef}) {
			out = append(out, v)
		}
	}
	return out
}

// DeliverableGhosts teilt die auf dem Branch gültigen Beschreibungen unter prefix:
// was ein Agent bekommt und, ohne Text, was zurückgehalten wird. Eine nicht
// auslieferbare Ebene verdeckt dabei keine auslieferbare darunter.
func (a *ProjectAccess) DeliverableGhosts(project, prefix, branch string, lineage []string) (out, withheld []GhostFile, err error) {
	layers, err := a.st.ghostLayersUnder(project, prefix, branch, lineage)
	if err != nil {
		return nil, nil, err
	}
	out, withheld = a.pickDeliverable(layers, branch)
	return out, withheld, a.st.attachBranchGhostAnchors(out)
}

// DeliverableGhostsForPath ist GhostFilesForDeliveryAt mit derselben Regel.
func (a *ProjectAccess) DeliverableGhostsForPath(project, path, sessionKey, branch string, lineage []string) ([]GhostFile, error) {
	layers, err := a.st.ghostLayersForDelivery(project, path, sessionKey, branch, lineage)
	if err != nil {
		return nil, err
	}
	out, _ := a.pickDeliverable(layers, branch)
	return out, nil
}

func (a *ProjectAccess) pickDeliverable(layers []ghostLayers, branch string) (out, withheld []GhostFile) {
	out = []GhostFile{}
	for _, l := range layers {
		if g, ok := l.pick(branch, func(g GhostFile) bool { return a.CanSeeGhost(g) && a.CanDeliverGhost(g) }); ok {
			out = append(out, g)
		} else if g, ok := l.pick(branch, a.CanSeeGhost); ok {
			g.Description, g.Withheld = "", true
			withheld = append(withheld, g)
		}
	}
	return out, withheld
}

// CanDeliverFeature: ein Feature darf in den Hook-Kontext und die PR-Checkliste,
// wenn die Schreiber aller seiner Fassungen im Projekt Schreibrecht haben (eine
// spätere Fassung eines Mitglieds kann den Text einer früheren übernehmen). Ein
// Fremder kann in einem unbeanspruchten Projekt Features anlegen; der Text
// erreicht die Agenten des späteren Besitzers nicht. Hat ein Mensch mit Schreibrecht
// den Text übernommen (AdoptFeature), zählen nur noch die Fassungen danach.
func (a *ProjectAccess) CanDeliverFeature(f feature.Feature) bool {
	return a.applyDelivery(f.Project, a.featureDeliveredFrom(f) > 0)
}

// featureDeliveredFrom ist die älteste Fassung, deren Text Agenten bekommen: 1,
// wenn allen Schreibern zu trauen ist, sonst die übernommene; 0 heißt keine.
func (a *ProjectAccess) featureDeliveredFrom(f feature.Feature) int {
	ok := a.deliverable(f.Project, textAuthor{name: f.VersionPerson}, "", false) &&
		a.deliverable(f.Project, textAuthor{f.AuthorID, f.Person, f.CreatedAt}, "", false)
	for _, p := range f.VersionPersons {
		ok = ok && a.deliverable(f.Project, textAuthor{name: p}, "", false)
	}
	if ok {
		return 1
	}
	adoptions, last, err := a.st.featureAdoptions(f.ID)
	if err != nil {
		return 0
	}
	writes := a.writerRule(f.Project)
	for _, ad := range adoptions {
		if !writes(ad.AccountID) {
			continue
		}
		for person, revision := range last {
			if revision > ad.Revision && !a.deliverable(f.Project, textAuthor{name: person}, "", false) {
				return 0
			}
		}
		return ad.Revision
	}
	return 0
}

// WithholdFeature leert den Text eines Features, den Agenten nicht bekommen;
// Nummer und Name bleiben. Das Gegenstück zu WithholdKnowledge.
func (a *ProjectAccess) WithholdFeature(f feature.Feature) feature.Feature {
	if !a.CanDeliverFeature(f) {
		f.Content, f.Reason, f.Withheld = feature.Content{Name: f.Name}, "", true
	}
	return f
}

// WithholdFeatureVersions leert die Fassungen vor der übernommenen: die Übernahme
// gilt dem Text, den der Mensch gesehen hat, nicht dem davor.
func (a *ProjectAccess) WithholdFeatureVersions(f feature.Feature, list []feature.Version) []feature.Version {
	from := a.featureDeliveredFrom(f)
	for i, v := range list {
		if v.Revision < from && !a.applyDelivery(f.Project, false) {
			list[i].Content, list[i].Message, list[i].Withheld = feature.Content{}, "", true
		}
	}
	return list
}

// CanSeeGhost: Lesefilter für Ghost-Listen (der Autor sieht seine eigenen).
func (a *ProjectAccess) CanSeeGhost(g GhostFile) bool {
	return a.Allow(g.Project, ResGhost, ActRead, Object{Own: a.IsAuthor(g.Person)})
}

// CanSeeDocument: Lesefilter für Dokumentlisten.
func (a *ProjectAccess) CanSeeDocument(d Document) bool {
	if a.heldBack(HeldDocument, d.ID, d.Project, ResDocument) {
		return false
	}
	return a.Allow(d.Project, ResDocument, ActRead, Object{Own: a.IsAuthor(d.Person), HeldAuthor: a.heldAuthor(HeldDocument, d.ID)})
}

// CheckDocument prüft eine Aktion auf ein vorhandenes Dokument.
func (a *ProjectAccess) CheckDocument(d Document, act Action) error {
	if a.heldBack(HeldDocument, d.ID, d.Project, ResDocument) {
		return ErrAccessNotFound
	}
	return a.Check(d.Project, ResDocument, act, Object{Own: a.IsAuthor(d.Person), HeldAuthor: a.heldAuthor(HeldDocument, d.ID)})
}

// globalListResource: nur Wissen und Aufträge haben globale Einträge, die sich
// die Liste selbst auf die eigenen begrenzt; jede andere Ressource ohne Projekt
// geht wie vorher durch die Matrix.
func globalListResource(res Resource) bool { return res == ResKnowledge || res == ResRequest }

// GateList entscheidet, ob eine Liste mit ausdrücklichem Projekt überhaupt
// angefragt werden darf. perEntry sagt, dass der Aufrufer jeden Eintrag danach
// filtert (mit Own); dann darf auch eine unbeanspruchte Remote durch, weil der
// Filter dem Autor das Seine zeigt und allen anderen nichts.
func (a *ProjectAccess) GateList(project string, res Resource, perEntry bool) error {
	project = strings.TrimSpace(project)
	if project == "" && globalListResource(res) {
		// Ohne Projekt liest jeder, was ihm gehört: die Liste begrenzt sich selbst
		// auf die eigenen globalen Einträge (decideGlobal) und die Projekte des Kontos.
		a.Filtered()
		return nil
	}
	if perEntry && project != "" && a.Unclaimed(project) && a.Role(project).Role == "" {
		a.Filtered()
		return nil
	}
	return a.Check(project, res, ActRead, Object{Confidence: "verified"})
}

// Viewer beschreibt den Betrachter für Abfragen, die private Sessions anderer
// Konten selbst ausschließen.
func (a *ProjectAccess) Viewer() SessionViewer {
	a.loadMachines()
	// Private Sessions und was aus ihnen abgeleitet ist, bleiben in jedem Modus bei
	// ihrem Besitzer, globale Einträge ebenso.
	return SessionViewer{Enforced: true, Account: a.account, Owner: a.owner}
}
