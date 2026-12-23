// Package server exposes the ghosttree store over a small REST API.
// Deployments provide the network perimeter; bearer tokens carry provenance.
package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/proxytrust"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/snapshot"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

type SnapshotMirror interface {
	Rebuild(context.Context, string) error
}

type Option func(*api)

type OperationIDGenerator func() (string, error)

type snapshotErrorLogger func(operationID string, err, generatorErr error)

func WithContextSnapshotLimits(limits snapshot.Limits) Option {
	return func(a *api) { a.snapshotLimits = limits }
}

func WithSnapshotMirror(mirror SnapshotMirror) Option {
	return func(a *api) { a.snapshotMirror = mirror }
}

func WithOperationIDGenerator(generator OperationIDGenerator) Option {
	return func(a *api) { a.operationIDGenerator = generator }
}

func WithLogger(logger *slog.Logger) Option {
	return func(a *api) { a.logger = logger }
}

// WithTrustedProxies names the networks whose forwarding headers are believed
// (loopback is always included).
func WithTrustedProxies(s proxytrust.Set) Option { return func(a *api) { a.proxies = s } }

// WithAIProxy names the address of the model proxy on this machine
// (REQ-694); the gardener's runs get it with their token. Empty: the proxy is
// off and the gardener keeps its llm.json.
func WithAIProxy(baseURL string) Option { return func(a *api) { a.aiProxyURL = baseURL } }

// WithPublicURL fixes the externally visible base URL (scheme://host, no path).
func WithPublicURL(raw string) Option {
	return func(a *api) { a.publicURL = strings.TrimRight(raw, "/") }
}

// WithMetricsToken lets a scraper read /metrics from outside the machine with
// this bearer token. Without it only the machine itself reads them.
func WithMetricsToken(token string) Option {
	return func(a *api) { a.metricsToken = strings.TrimSpace(token) }
}

func WithBuildVersion(version string) Option {
	return func(a *api) { a.buildVersion = version }
}

// WithCapabilities adds capabilities to what /api/version reports on top of
// the ones every build has (for example github_app, which depends on the
// server's configuration).
func WithCapabilities(caps ...string) Option {
	return func(a *api) { a.extraCaps = append(a.extraCaps, caps...) }
}

func withRequestIDGenerator(generator requestIDGenerator) Option {
	return func(a *api) { a.requestIDGenerator = generator }
}

func withSnapshotErrorLogger(logger snapshotErrorLogger) Option {
	return func(a *api) { a.snapshotErrorLogger = logger }
}

type api struct {
	proxies              proxytrust.Set
	publicURL            string
	aiProxyURL           string
	st                   *store.Store
	machineSeen          sync.Map
	snapshotLimits       snapshot.Limits
	snapshotMirror       SnapshotMirror
	operationIDGenerator OperationIDGenerator
	snapshotErrorLogger  snapshotErrorLogger
	logger               *slog.Logger
	buildVersion         string
	extraCaps            []string
	requestIDGenerator   requestIDGenerator
	metrics              *metricsRegistry
	registered           []string
	uncheckedHook        func(route string)
	writeLimit           *writeLimiter
	metricsToken         string
	repoHref             func(remote string) string
}

type personKey struct{}

func New(st *store.Store, options ...Option) http.Handler {
	a := newAPI(st, options...)
	mux := http.NewServeMux()
	a.registerRoutes(mux)
	return a.telemetry(a.auth(a.captureRoute(mux)))
}

func (a *api) registerRoutes(mux *http.ServeMux) {
	a.routeFunc(mux, "GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	a.routeFunc(mux, "GET /api/version", a.versionInfo)
	a.route(mux, "GET /metrics", a.metricsGate(a.metrics))
	a.routeFunc(mux, "GET /api/whoami", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, a.whoAmI(r))
	})
	a.routeFunc(mux, "POST /api/auth/device", a.startDeviceLogin)
	a.routeFunc(mux, "POST /api/auth/device/token", a.pollDeviceLogin)
	a.routeFunc(mux, "POST /api/join/claim", a.claimJoin)
	a.routeFunc(mux, "POST /api/join/token", a.exchangeJoin)
	a.routeFunc(mux, "POST /api/join/status", a.statusJoin)
	a.routeFunc(mux, "DELETE /api/tokens/self", a.revokeOwnToken)
	a.routeFunc(mux, "POST /api/auth/web-login", a.webLoginLink)
	a.routeFunc(mux, "GET /api/orgs", a.listOrgs)
	a.routeFunc(mux, "POST /api/orgs", a.createOrg)
	a.routeFunc(mux, "PATCH /api/orgs/{org}", a.renameOrg)
	a.routeFunc(mux, "GET /api/orgs/{org}/members", a.listOrgMembers)
	a.routeFunc(mux, "PUT /api/orgs/{org}/members/{account}", a.setOrgMemberRole)
	a.routeFunc(mux, "DELETE /api/orgs/{org}/members/{account}", a.removeOrgMember)
	a.routeFunc(mux, "GET /api/orgs/{org}/invitations", a.listOrgInvitations)
	a.routeFunc(mux, "POST /api/orgs/{org}/invitations", a.createOrgInvitation)
	a.routeFunc(mux, "DELETE /api/orgs/{org}/invitations/{id}", a.revokeOrgInvitation)
	a.routeFunc(mux, "POST /api/invitations/accept", a.acceptInvitation)
	a.routeFunc(mux, "PUT /api/account/default-org", a.setDefaultOrg)
	a.routeFunc(mux, "GET /api/garden/due", a.gardenDue)
	a.routeFunc(mux, "GET /api/garden/enabled", a.gardenEnabled)
	a.routeFunc(mux, "POST /api/garden/session-token", a.gardenSessionToken)
	a.routeFunc(mux, "POST /api/garden/runs", a.gardenRunStart)
	a.routeFunc(mux, "POST /api/garden/runs/{id}/finish", a.gardenRunFinish)
	a.routeFunc(mux, "GET /api/projects", a.listProjects)
	a.routeFunc(mux, "GET /api/projects/writable", a.writableProjects)
	a.routeFunc(mux, "GET /api/projects/{id}/members", a.listProjectMembers)
	a.routeFunc(mux, "PUT /api/projects/{id}/members/{account}", a.setProjectMemberRole)
	a.routeFunc(mux, "DELETE /api/projects/{id}/members/{account}", a.removeProjectMemberRole)
	a.routeFunc(mux, "POST /api/projects/claim", a.claimProject)
	a.routeFunc(mux, "POST /api/projects/reassign", a.reassignProject)
	a.routeFunc(mux, "GET /api/projects/held", a.listHeldEntries)
	a.routeFunc(mux, "POST /api/projects/held", a.decideHeldEntry)
	a.routeFunc(mux, "POST /api/projects", a.createProject)
	a.routeFunc(mux, "POST /api/projects/move", a.moveProject)
	a.routeFunc(mux, "POST /api/context-snapshots", a.createContextSnapshot)
	a.routeFunc(mux, "GET /api/context-snapshots", a.listContextSnapshots)
	a.routeFunc(mux, "GET /api/context-snapshots/{name}", a.getContextSnapshot)
	a.routeFunc(mux, "GET /api/context-snapshots/{name}/entries", a.contextSnapshotEntries)
	a.routeFunc(mux, "POST /api/sessions", a.createSession)
	a.routeFunc(mux, "POST /api/tool-uses", a.recordToolUses)
	a.routeFunc(mux, "GET /api/sessions", a.listSessions)
	a.routeFunc(mux, "GET /api/machines", a.listMachines)
	a.registerMachineRoutes(mux)
	a.routeFunc(mux, "POST /api/sessions/{id}/chunks", a.appendChunks)
	a.routeFunc(mux, "GET /api/sessions/{id}/raw", a.rawSession)
	a.routeFunc(mux, "PUT /api/sessions/{id}/share", a.shareSession)
	a.routeFunc(mux, "GET /api/account/session-sharing", a.sessionShareList)
	a.routeFunc(mux, "PUT /api/account/session-sharing", a.sessionShareSet)
	a.routeFunc(mux, "POST /api/account/session-sharing/backfill", a.sessionShareBackfill)
	a.routeFunc(mux, "GET /api/account/org-session-sharing", a.orgSessionShare)
	a.routeFunc(mux, "PUT /api/account/org-session-sharing", a.orgSessionShareSet)
	a.routeFunc(mux, "GET /api/sessions/{id}", a.readSession)
	a.routeFunc(mux, "POST /api/requests", a.createRequest)
	a.routeFunc(mux, "GET /api/requests", a.searchRequests)
	a.routeFunc(mux, "GET /api/requests/search", a.searchRequests)
	a.routeFunc(mux, "GET /api/requests/{id}", a.getRequest)
	a.routeFunc(mux, "POST /api/requests/{id}/work", a.startRequestWork)
	a.routeFunc(mux, "PATCH /api/request-work/{id}", a.finishRequestWork)
	a.routeFunc(mux, "POST /api/requests/{id}/criteria", a.addRequestCriterion)
	a.routeFunc(mux, "PATCH /api/criteria/{id}", a.setRequestCriterion)
	a.routeFunc(mux, "POST /api/requests/{id}/complete", a.completeRequest)
	a.routeFunc(mux, "POST /api/requests/{id}/drop", a.dropRequest)
	a.routeFunc(mux, "POST /api/requests/{id}/relations", a.addRequestRelation)
	a.routeFunc(mux, "PATCH /api/requests/{id}", a.correctRequest)
	a.routeFunc(mux, "POST /api/requests/{id}/move", a.moveRequest)
	a.routeFunc(mux, "DELETE /api/request-relations/{id}", a.removeRequestRelation)
	a.registerPainTaskRoutes(mux)
	a.registerPackageRoutes(mux)
	a.registerPullRoutes(mux)
	a.registerCommitRoutes(mux)
	a.registerSessionGitRoutes(mux)
	a.registerSessionBalanceRoutes(mux)
	a.registerRefRoutes(mux)
	a.registerCommentRoutes(mux)
	a.registerReactionRoutes(mux)
	a.registerActorRoutes(mux)
	a.registerInboxRoutes(mux)
	a.registerRequestCountRoutes(mux)
	a.registerInsightsRoutes(mux)
	a.registerChronicleRoutes(mux)
	a.registerLabelRoutes(mux)
	a.registerIdeaWorkshopRoutes(mux)
	a.registerFeatureRoutes(mux)
	a.registerRunbookRoutes(mux)
	a.registerWorkflowRoutes(mux)
	a.registerDeliveryLogRoutes(mux)
	a.routeFunc(mux, "POST /api/knowledge", a.createKnowledge)
	a.routeFunc(mux, "GET /api/knowledge", a.listKnowledge)
	a.routeFunc(mux, "GET /api/knowledge/pending", a.pendingKnowledge)
	a.routeFunc(mux, "GET /api/knowledge/{id}", a.getKnowledge)
	a.routeFunc(mux, "GET /api/knowledge/{id}/history", a.knowledgeHistory)
	a.routeFunc(mux, "PATCH /api/knowledge/{id}", a.patchKnowledge)
	a.routeFunc(mux, "POST /api/knowledge/{id}/move", a.moveKnowledge)
	a.routeFunc(mux, "POST /api/knowledge/{id}/retire", a.retireKnowledge)
	a.routeFunc(mux, "POST /api/knowledge/{id}/supersede", a.supersedeKnowledge)
	a.routeFunc(mux, "POST /api/knowledge/{id}/unmerge", a.unmergeKnowledge)
	a.routeFunc(mux, "PUT /api/knowledge/{id}/regression", a.setRegressionCover)
	a.routeFunc(mux, "GET /api/knowledge/regression-gaps", a.regressionGaps)
	a.routeFunc(mux, "PUT /api/knowledge/{id}/everywhere", a.setKnowledgeEverywhere)
	// Not under /api/knowledge/: an older server reads the word there as an id
	// and answers 400 instead of 404.
	a.routeFunc(mux, "GET /api/knowledge-triage", a.knowledgeTriage)
	a.routeFunc(mux, "POST /api/migrated-knowledge", a.insertMigratedKnowledge)
	a.routeFunc(mux, "GET /api/migrations", a.completedMigrationArtifacts)
	a.routeFunc(mux, "GET /api/migrations/documents", a.completedDocumentArtifacts)
	a.routeFunc(mux, "POST /api/migrations", a.beginMigration)
	a.routeFunc(mux, "PUT /api/migrations/{id}/complete", a.completeMigration)
	a.routeFunc(mux, "POST /api/migrations/{id}/documents", a.insertDocumentMigration)
	a.routeFunc(mux, "POST /api/migrations/{id}/documents/import", a.importDocumentMigration)
	a.routeFunc(mux, "GET /api/search", a.search)
	a.routeFunc(mux, "GET /api/context/bootstrap", a.bootstrap)
	a.routeFunc(mux, "GET /api/context/interrupted", a.interrupted)
	a.routeFunc(mux, "GET /api/context/relevant", a.relevant)
	a.routeFunc(mux, "POST /api/context/relevant", a.relevant)
	a.routeFunc(mux, "POST /api/ghosts", a.putGhost)
	a.routeFunc(mux, "GET /api/ghosts", a.ghostsForPath)
	a.routeFunc(mux, "GET /api/ghosts/tree", a.ghostTree)
	a.routeFunc(mux, "GET /api/ghosts/history", a.ghostHistory)
	a.routeFunc(mux, "POST /api/ghosts/move", a.ghostsMove)
	a.routeFunc(mux, "POST /api/ghosts/archive", a.archiveGhosts)
	a.routeFunc(mux, "GET /api/ghosts/archive-candidate", a.ghostArchiveCandidate)
	a.routeFunc(mux, "GET /api/ghosts/search", a.searchGhosts)
	a.routeFunc(mux, "POST /api/ghosts/reviews", a.putGhostReview)
	a.routeFunc(mux, "GET /api/ghosts/reviews", a.ghostReviews)
	a.routeFunc(mux, "POST /api/ghosts/inventory", a.putGhostInventory)
	a.routeFunc(mux, "GET /api/ghosts/coverage", a.ghostCoverage)
	a.routeFunc(mux, "POST /api/ghosts/exemptions", a.putGhostExemption)
	a.routeFunc(mux, "GET /api/ghosts/exemptions", a.ghostExemptions)
	a.routeFunc(mux, "POST /api/ghosts/exemptions/revoke", a.revokeGhostExemption)
	a.routeFunc(mux, "POST /api/coord/agents", a.registerCoordAgent)
	a.routeFunc(mux, "GET /api/coord/agents", a.coordPeers)
	a.routeFunc(mux, "POST /api/coord/status", a.setCoordStatus)
	a.routeFunc(mux, "POST /api/coord/messages", a.sendCoordMessage)
	a.routeFunc(mux, "GET /api/coord/messages", a.coordInbox)
	a.routeFunc(mux, "GET /api/coord/messages/{id}/mentions", a.coordMessageMentions)
	a.routeFunc(mux, "GET /api/coord/attention", a.coordAttention)
	a.routeFunc(mux, "POST /api/coord/attention/action", a.coordAttentionAction)
	a.routeFunc(mux, "GET /api/activity/path", a.pathActivity)
	a.routeFunc(mux, "GET /api/activity/session", a.sessionActivity)
	a.routeFunc(mux, "POST /api/activity", a.recordPathActivity)
	a.routeFunc(mux, "GET /api/agent-control", a.getAgentControl)
	a.routeFunc(mux, "POST /api/agent-control", a.agentControlWebOnly)
	a.routeFunc(mux, "POST /api/agent-control/resume", a.agentControlWebOnly)
	a.routeFunc(mux, "POST /api/agent-control/{id}/events", a.recordAgentControlEvent)
	a.routeFunc(mux, "POST /api/coord/deliveries", a.markCoordDelivery)
	a.routeFunc(mux, "POST /api/coord/heartbeat", a.coordHeartbeat)
	a.routeFunc(mux, "POST /api/coord/deliveries/claim", a.claimCoordDelivery)
	a.routeFunc(mux, "GET /api/coord/deliveries/injected", a.coordInjectedMessages)
	a.routeFunc(mux, "POST /api/coord/rooms", a.ensureCoordRoom)
	a.routeFunc(mux, "GET /api/coord/rooms", a.coordRooms)
	a.routeFunc(mux, "POST /api/coord/groups", a.createCoordGroup)
	a.routeFunc(mux, "POST /api/coord/cursor", a.coordCursorSet)
	a.routeFunc(mux, "GET /api/coord/cursor", a.coordCursorGet)
	a.routeFunc(mux, "POST /api/threads", a.createThread)
	a.routeFunc(mux, "POST /api/threads/from-message", a.createTaskThreadFromMessage)
	a.routeFunc(mux, "GET /api/threads/home", a.listRoomThreads)
	a.routeFunc(mux, "GET /api/threads", a.listThreads)
	a.routeFunc(mux, "GET /api/threads/for", a.threadsForObject)
	a.routeFunc(mux, "GET /api/threads/{id}", a.getThread)
	a.routeFunc(mux, "GET /api/threads/{id}/home", a.getThreadHome)
	a.routeFunc(mux, "POST /api/threads/{id}/state", a.setThreadState)
	a.routeFunc(mux, "POST /api/threads/{id}/touch", a.touchThread)
	a.routeFunc(mux, "POST /api/threads/{id}/links", a.linkThread)
	a.routeFunc(mux, "GET /api/threads/{id}/links", a.threadLinks)
	a.routeFunc(mux, "POST /api/threads/{id}/summary", a.putThreadSummary)
	a.routeFunc(mux, "GET /api/threads/{id}/summary", a.getThreadSummary)
	a.routeFunc(mux, "POST /api/threads/{id}/outcomes", a.putThreadOutcome)
	a.routeFunc(mux, "GET /api/threads/{id}/outcomes", a.threadOutcomes)
	a.routeFunc(mux, "POST /api/documents", a.createDocument)
	a.routeFunc(mux, "GET /api/documents", a.listDocuments)
	a.routeFunc(mux, "GET /api/documents/{id}", a.getDocument)
	a.routeFunc(mux, "PATCH /api/documents/{id}", a.patchDocument)
	a.routeFunc(mux, "PUT /api/documents/{id}/revisions", a.pushDocumentRevision)
	a.routeFunc(mux, "GET /api/documents/{id}/revisions", a.documentRevisions)
	a.routeFunc(mux, "GET /api/documents/{id}/revisions/{rev}", a.documentRevision)
}

func newAPI(st *store.Store, options ...Option) *api {
	a := &api{
		st: st, snapshotLimits: snapshot.DefaultLimits(),
		operationIDGenerator: randomOperationID,
		snapshotErrorLogger: func(operationID string, err, generatorErr error) {
			if generatorErr != nil {
				log.Printf("snapshot_internal_error operation_id=%q error=%q operation_id_error=%q", operationID, err, generatorErr)
				return
			}
			log.Printf("snapshot_internal_error operation_id=%q error=%q", operationID, err)
		},
	}
	a.writeLimit = newWriteLimiter()
	for _, option := range options {
		if option != nil {
			option(a)
		}
	}
	if a.operationIDGenerator == nil {
		a.operationIDGenerator = randomOperationID
	}
	if a.snapshotErrorLogger == nil {
		a.snapshotErrorLogger = func(operationID string, err, generatorErr error) {
			log.Printf("snapshot_internal_error operation_id=%q error=%q operation_id_error=%q", operationID, err, generatorErr)
		}
	}
	if a.logger == nil {
		a.logger = discardLogger()
	}
	if a.buildVersion == "" {
		a.buildVersion = "unknown"
	}
	if a.requestIDGenerator == nil {
		a.requestIDGenerator = randomOperationID
	}
	a.metrics = newMetricsRegistry(st, a.buildVersion)
	return a
}

func randomOperationID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

var fallbackOperationIDCounter atomic.Uint64

func fallbackOperationID() string {
	return fmt.Sprintf("fallback-%x-%x", time.Now().UnixNano(), fallbackOperationIDCounter.Add(1))
}

// machineSeenEvery is how often the traffic of one device writes its machine's
// last_seen.
const machineSeenEvery = 30 * time.Second

type machineSeenKey struct{ machine, principal string }

// machineSeenDue says whether the device of principal is due to record a sign
// of life of its machine, and counts it as done.
func (a *api) machineSeenDue(p store.Principal) bool {
	key := machineSeenKey{strings.ToLower(p.Machine), p.ID}
	if last, ok := a.machineSeen.Load(key); ok && time.Since(last.(time.Time)) < machineSeenEvery {
		return false
	}
	a.machineSeen.Store(key, time.Now())
	return true
}

func (a *api) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" || r.URL.Path == "/api/version" || r.URL.Path == "/metrics" || (r.Method == http.MethodPost && isDevicePath(r.URL.Path)) {
			next.ServeHTTP(w, r)
			return
		}
		token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		var principal store.Principal
		var ok bool
		if strings.HasPrefix(token, store.AIRunTokenPrefix) {
			// The token of a running workflow run (REQ-695): it names the
			// account the run acts for and the run, and reaches nothing else
			// through the API. What a run creates goes through the engine's
			// check of its results; what it may read comes as its declared
			// inputs and, for an own prompt, through read tools that run in
			// the engine, never through this API.
			if principal, ok = a.st.PrincipalOfRunToken(token); ok && !(r.Method == http.MethodGet && r.URL.Path == "/api/whoami") {
				writeCoded(w, http.StatusForbidden, "forbidden", "a workflow run reaches the API only to say who it is")
				return
			}
		} else {
			principal, ok = a.st.AuthenticateScopedPrincipal(token)
		}
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if principal.ReadOnly && !scopedTokenMayRead(r) {
			writeCoded(w, http.StatusForbidden, "forbidden", "this token is bound to one project and to reading")
			return
		}
		release, allowed := a.limitWrites(w, r, principal.ID)
		if !allowed {
			return
		}
		defer release()
		a.st.TouchToken(principal.TokenID)
		if principal.Machine != "" && a.machineSeenDue(principal) {
			// A device that talks is a machine that was just seen: without it the
			// machine page reads "last seen 20 min ago" next to an agent at work.
			_ = a.st.NoteMachineSeen(principal.Machine, principal.ID)
		}
		if record := requestRecordFromContext(r.Context()); record != nil {
			record.actor = principal.Label
		}
		ctx := context.WithValue(r.Context(), personKey{}, principal)
		r = r.WithContext(withAccessHolder(ctx, a.st, principal))
		movedProjects(r)
		next.ServeHTTP(w, r)
	})
}

// scopedPrefixes are the routes a read-only project token reaches: the reads of
// what belongs to a project. Organization, account, machine and coordination
// routes are not among them, whatever the account behind the token may do.
var scopedPrefixes = []string{
	"/api/search", "/api/knowledge", "/api/ghosts", "/api/requests", "/api/pains", "/api/ideas", "/api/documents",
	"/api/features", "/api/decisions", "/api/pulls", "/api/packages", "/api/commits", "/api/comments", "/api/labels",
	"/api/topics", "/api/sessions", "/api/criteria", "/api/whoami", "/api/version", "/api/health",
}

// scopedTokenMayRead says whether a request is a read on one of scopedPrefixes.
func scopedTokenMayRead(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	for _, p := range scopedPrefixes {
		if r.URL.Path == p || strings.HasPrefix(r.URL.Path, p+"/") {
			return true
		}
	}
	return false
}

// whoAmIResponse ist der Principal plus die Kontodaten. Die Principal-Felder
// bleiben flach, damit Clients, die nur store.Principal lesen, weiterlaufen.
type whoAmIResponse struct {
	store.Principal
	Email string `json:"email,omitempty"`
	Admin bool   `json:"admin"`
	State string `json:"state,omitempty"`
	// TokenCreatedAt und TokenExpiresAt sagen, seit wann die Anmeldung dieses
	// Tokens besteht und bis wann sie gilt (RFC 3339; leer = läuft nicht ab).
	// Sie fehlen bei einer Websitzung, die kein Token hat. Nie das Token selbst.
	TokenCreatedAt string `json:"token_created_at,omitempty"`
	TokenExpiresAt string `json:"token_expires_at,omitempty"`
}

func (a *api) whoAmI(r *http.Request) whoAmIResponse {
	p := principalOf(r)
	out := whoAmIResponse{Principal: p}
	if acct, err := a.st.AccountByPrincipalID(p.ID); err == nil {
		out.Email, out.Admin, out.State = acct.Email, acct.Admin, acct.State
	}
	if p.TokenID != 0 {
		if tok, err := a.st.TokenByID(p.TokenID); err == nil {
			out.TokenCreatedAt, out.TokenExpiresAt = tok.CreatedAt, tok.ExpiresAt
		}
	}
	return out
}

func personOf(r *http.Request) string {
	return principalOf(r).Label
}

func principalOf(r *http.Request) store.Principal {
	p, _ := r.Context().Value(personKey{}).(store.Principal)
	return p
}

func axesFromQuery(r *http.Request) scope.Axes {
	q := r.URL.Query()
	return scope.CanonicalAxes(scope.Axes{
		Project:   q.Get("project"),
		Branch:    q.Get("branch"),
		Machine:   q.Get("machine"),
		Lineage:   q["lineage"],
		AnyBranch: q.Get("any_branch") == "1",
	})
}

// guestAxes is axesFromQuery for lists a guest may read: a guest gets no
// machine filter, it would tell a machine with entries from one without.
func (a *api) guestAxes(r *http.Request) scope.Axes {
	ax := axesFromQuery(r)
	if a.access(r).IsProjectGuest(ax.Project) {
		ax.Machine = ""
	}
	return ax
}

// maxListLimit ist die größte Seite, die eine Liste auf Anfrage liefert. Ohne
// sie holt limit=100000000 den ganzen Bestand in den Speicher.
const maxListLimit = 1000

func intParam(r *http.Request, name string, def int) int {
	if v := r.URL.Query().Get(name); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			if name == "limit" && n > maxListLimit {
				return maxListLimit
			}
			return n
		}
	}
	return def
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil
}

// sessionPathID liest die Session aus dem Pfad: die laufende Nummer (nur
// Mitglieder und ältere Collector von Mitgliedern) oder die zufällige Adresse (Gäste kennen nur diese). Eine
// unbekannte Adresse liefert eine Nummer, die es nicht gibt, und verhält sich
// damit wie jede andere unbekannte Session.
func (a *api) sessionPathID(r *http.Request) (int64, bool) {
	raw := r.PathValue("id")
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil && len(raw) < 12 {
		// Die Nummer gilt nur für den, der sie kennen darf. Für einen Gast ist
		// jede Nummer unbekannt, auch die einer Session, die er lesen darf:
		// sonst zählte er sie durch (#2447).
		// Ausnahme: die eigene Session, deren Nummer der Server beim Anlegen
		// genannt hat (GetsOwnSessionNumber). Sie gilt für Upload, Lesen und
		// Teilen der eigenen Session per Nummer; sonst liefe ein älterer
		// Collector von Mitgliedern in Projekten ohne Rolle in 403 session_owned.
		if sess, err := a.st.SessionByID(n); err == nil {
			pa := a.access(r)
			if !pa.SeesSessionNumbers(sess.Scope.Project) && !(pa.OwnsSession(sess) && pa.GetsOwnSessionNumber(sess.Scope.Project)) {
				return -1, true
			}
		}
		return n, true
	}
	if raw == "" || len(raw) > 64 {
		return 0, false
	}
	sess, err := a.st.SessionByPublicID(raw)
	if err != nil {
		return -1, true
	}
	return sess.ID, true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write response: %v", err)
	}
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	recordResponseError(w, classifyRequestError(code, "", msg), msg)
	writeJSON(w, code, map[string]string{"error": msg})
}

func readJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return err
	}
	movedProjectFields(r, v)
	return nil
}
