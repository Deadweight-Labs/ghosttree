// Package web serves Ghosttree's operator-facing HTML interface.
package web

import (
	"bytes"
	"embed"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"

	"github.com/Deadweight-Labs/ghosttree/internal/explain"
	"github.com/Deadweight-Labs/ghosttree/internal/llmusage"
	"github.com/Deadweight-Labs/ghosttree/internal/mail"
	"github.com/Deadweight-Labs/ghosttree/internal/passhash"
	"github.com/Deadweight-Labs/ghosttree/internal/proxytrust"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/secretbox"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/version"
)

//go:embed templates static
var files embed.FS

type app struct {
	// autoApply lets one pass of the automatic approvals run at a time, and none
	// while a person acts on a proposal of the gardener.
	autoApply      sync.Mutex
	store          *store.Store
	sessions       *sessions
	oidc           *oidcClient
	bootstrapFile  string
	registered     []string
	cursorOnce     sync.Once
	flashOnce      sync.Once
	flashStore     *flashes // rejected form input, shown again once (formfail.go)
	cursorSeal     *flowSealer
	proxies        proxytrust.Set
	publicOrigin   string // scheme://host of GHOSTTREE_PUBLIC_URL, or empty
	publicHTTPS    bool
	joinLimits     *joinLimiter
	paletteRate    paletteLimiter
	inviteNames    *inviteNameGuard
	inviteLinks    *inviteLinks
	distSums       distCache
	distDir        string           // ctx archives + checksums.txt served at /dist/; empty = off
	oidcName       string           // display name of the identity provider; empty = unnamed
	language       lang             // server language (GHOSTTREE_LANGUAGE); empty = not set
	explain        *explain.Service // "Kurz erklärt"; nil = off
	aiBox          *secretbox.Box   // seals the keys of AI connections; nil without a server key
	aiTester       AITester         // tests a connection with one minimal call; nil: the button is not offered
	aiTests        aiTestLog        // the last outcome of a test per connection
	gardenLimits   llmusage.Limits  // caps of the gardener, shown to administrators
	prover         forge.Prover     // proof behind "connect GitHub"; nil = off
	sourceFlows    *sourceFlows
	githubLogin    bool // sign-in with GitHub is switched on (github_login.go)
	githubWithOIDC bool // ... also where OIDC is configured
	githubFlows    *githubLoginFlows
	// Profile pictures of people with a linked GitHub account (avatars.go).
	avatars      *avatarCache
	avatarDir    string
	avatarClient *http.Client
	buildVersion string // ctx version of this server, for ServerVersion in pages
	// The kinds searched at once on the server, and the running search stream of
	// each account (search_stream.go).
	searchSlots   searchLimiter
	searchStreams searchStreams
	logger        *slog.Logger // http_request lines and search failures; nil = slog.Default
	// What the stored transcript lines take, for administrators.
	transcripts transcriptStatsCache
	// Mail and passwords (emailauth.go): the way out of the mail sending, the
	// switch for e-mail + password sign-in, and the rate limits of both.
	mailer        mail.Sender
	mailWG        sync.WaitGroup
	passwordLogin bool
	guards        *emailGuards
}
type pageData struct {
	// Flash is the note over the form a rejected form came back to; FormFailed is
	// the page that shows it when the address of the form is not known.
	Flash                                                      *flashNote
	FormFailed                                                 *formFailedView
	Title, NavSection, Person, CSRFToken, Error, Code, BackURL string
	OIDC, Paste, NeedsName                                     bool
	Admin, Approved, Interactive                               bool
	// Notice is a note over the card of a page without a shell (the sign-in page).
	Notice string
	// DeviceSession: the session belongs to a device (ctx web or a pasted token),
	// not to a person who signed in; DeviceName is its machine, when it has one.
	DeviceSession bool
	DeviceName    string
	// LinkSession: the session came from a one-time link and ends at LinkUntil;
	// ReloginHref leads to the sign-in a refused action needs.
	LinkSession                                bool
	LinkUntil, ReloginHref                     string
	DeviceMachine, DeviceRemote, DeviceStarted string
	Tokens                                     []tokenRow
	UnusedTokens                               int
	UnusedForeign                              bool
	TokenResult                                string
	PullsV                                     *pullsView
	PullV                                      *pullView
	CommitsV                                   *commitsView
	BranchesV                                  *branchesView
	CommitV                                    *commitView
	IssuesV                                    *issuesView
	IssueV                                     *requestView
	SearchV                                    *searchView
	PainV                                      *painView
	KnowledgeV                                 *knowledgeView
	KnowledgeItemV                             *knowledgeItemView
	AgentModels                                *agentModelsView
	ReviewV                                    *reviewView
	HeldV                                      *heldRow
	ContextV                                   *contextView
	Sessions                                   []store.Session
	Chunks                                     []store.Chunk
	SessionID                                  int64
	SessionsV                                  *sessionsView
	SessionV                                   *sessionView
	Project, Preview                           string
	// MentionRepo is the project an @name in a text of this page is read in (ui-mentions.js).
	MentionRepo string
	// HashStrict: a #n in a text of this page is the issue or pull request of its repository, never a
	// knowledge entry (the rooms, where nobody wrote the old #1970 for knowledge).
	HashStrict           bool
	Coord                coordPageView
	Orgs                 orgsView
	Invite               bool
	InviteV              *joinView
	ProviderName         string
	GitHubLogin          bool
	Auth                 authView
	Bootstrap, TokenOpen bool
	Shell                shellView
	Overview             overviewView
	Agents               agentsView
	Profile              profileView
	InboxV               *inboxView
	DashV                *dashboardView
	NewPickV             *newPickView
	InboxConfirm         *inboxConfirmView
	NewIssueV            *newIssueView
	IdeaV                *ideaPageView
	DecisionV            *decisionPageView
	CodeV                *repoCodeView
	AgentV               *agentPageView
	OrgName              string
	OrgBand              *bandView
	OrgV                 *orgPageView
	ErrV                 *errorView
	RunbooksV            *runbooksView
	RunbookV             *runbookPageView
	WorkflowsV           *workflowsView
	WorkflowRunV         *workflowRunView
	WorkflowDefV         *workflowDefView
	WorkflowFormV        *workflowFormView
	DocsV                *docsView
	DocV                 *docPageView
	RunbookFormV         *runbookFormView
	SettingsV            *repoSettingsView
	FeaturesV            *featuresView
	FeatureV             *featureView
	MachineV             *machinePageView
	OrgMachinesV         *orgMachinesView
	GardenTabV           *gardenTabView
	TasksV               *tasksView
	TaskV                *taskPageView
	PackagesV            *packagesView
	InsightsV            *insightsView
	ChronicleV           *chronicleView
	PackageV             *packageView
	// Styles and Scripts are the files of pageAssets for this page.
	Styles, Scripts []string
	// Repo is set on the pages of a repository (/ui/{org}/{repo}/…): the
	// breadcrumb and the tab row above the page.
	Repo *repoView
	// Sign-in by mail (emailauth.go): Mail says the instance sends mail,
	// PasswordLogin that e-mail + password is on, NoMailHint that the page names
	// the ways back without mail. EmailV is the page "mail is on its way", EmailValue
	// the address typed before a refusal.
	Mail, PasswordLogin, NoMailHint bool
	EmailV                          *emailAuthView
	EmailValue                      string
	ProfileMail                     *profileMailView
	Welcome                         []welcomeView
	// ServerVersion: Version dieses Servers (vX.Y.Z bzw. 0.1.0-dev+sha), leer = unbekannt.
	ServerVersion string
	// Refresh: Sekunden bis zum automatischen Neuladen (0 = nie).
	Refresh int
}

func New(st *store.Store, opts ...Option) http.Handler {
	return newApp(st, opts...)
}

// appHandler gibt Tests Zugriff auf den app-Zustand hinter dem Handler.
type appHandler struct {
	http.Handler
	app *app
}

// ServeHTTP setzt die Schutzköpfe jeder Antwort und die Richtlinie der /ui/-Seiten,
// bevor ein Handler antwortet; Handler dürfen sie überschreiben (join.go setzt eigene).
func (h *appHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.app.baseHeaders(w.Header(), r)
	if r.URL.Path == "/ui" || strings.HasPrefix(r.URL.Path, "/ui/") {
		h.app.uiHeaders(w.Header())
	}
	h.Handler.ServeHTTP(w, r)
}

// baseHeaders gilt für jede Antwort der Oberfläche, auch Skripte, Installer und
// Fehlerseiten: kein Erraten des Typs, keine Rechte des Browsers, die eine Seite hier
// nicht braucht, kein Zugriff fremder Fenster auf dieses (Fenster, die diese Seite
// selbst öffnet, bleiben erreichbar: der Loopback des Installers), und HSTS dort, wo
// die Verbindung https ist (eine https-Adresse der Instanz, TLS, oder ein
// vertrauter Proxy, der https meldet). Ohne includeSubDomains: andere Hosts der
// Domain gehen diese Instanz nichts an.
func (a *app) baseHeaders(h http.Header, r *http.Request) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "strict-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), interest-cohort=()")
	h.Set("Cross-Origin-Opener-Policy", "same-origin-allow-popups")
	if a.secureCookies(r) {
		h.Set("Strict-Transport-Security", "max-age=31536000")
	}
}

// formAction ist die Direktive form-action: Formulare der Oberfläche gehen an diese
// Herkunft, und die Anmeldung per OIDC darf zum Identitätsanbieter weiterleiten
// (Browser wenden form-action auch auf Weiterleitungen an). loopback fügt den
// Loopback des Installers hinzu, auf den die Freigabe des Beitritts ohne Skript
// weiterleitet (http://127.0.0.1:<port>/callback).
func (a *app) formAction(loopback bool) string {
	sources := []string{"'self'"}
	if a.oidc != nil {
		sources = append(sources, a.oidc.formOrigins()...)
	}
	if loopback {
		sources = append(sources, "http://127.0.0.1:*")
	}
	return "form-action " + strings.Join(sources, " ")
}

// uiHeaders: Skripte, Stile, Schriften und Bilder nur von dieser Herkunft,
// keine fremden Ressourcen, nicht einbettbar, Formulare nur an diese Herkunft
// (und den Identitätsanbieter). frame-src 'self' erlaubt den einen unsichtbaren
// Rahmen, in dem Mermaid zeichnet (mermaid_frame.go); sonst bliebe die Richtlinie
// ohne 'unsafe-inline' und ohne fremden Host.
func (a *app) uiHeaders(h http.Header) {
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-src 'self'; base-uri 'none'; "+a.formAction(false)+"; frame-ancestors 'none'")
	h.Set("Cache-Control", "no-store")
}

func newApp(st *store.Store, opts ...Option) http.Handler {
	parsePages()
	// Before the first request, so that no sign-in is slower than the next.
	passhash.Warm()
	a := &app{store: st, sessions: newSessions(st), joinLimits: newJoinLimiter(), inviteNames: newInviteNameGuard(), inviteLinks: newInviteLinks(), sourceFlows: newSourceFlows()}
	for _, opt := range opts {
		opt(a)
	}
	a.guards = newEmailGuards()
	a.githubFlows = newGitHubLoginFlows()
	a.avatars = newAvatarCache(st, a.avatarClient, a.avatarDir)
	serverVersionText.Store(version.Label(a.buildVersion))
	mux := http.NewServeMux()
	a.handle(mux, "GET /static/", a.staticFiles())
	a.handle(mux, "GET /ui/mermaid-frame", a.mermaidFrame)
	a.handle(mux, "GET /{$}", a.rootRedirect)
	a.handle(mux, "GET /", a.unknownAddress)
	a.handle(mux, "GET /favicon.ico", a.favicon)
	a.handle(mux, "GET /ui/login", a.loginPage)
	a.handle(mux, "POST /ui/language", http.HandlerFunc(a.languageSwitch))
	a.handle(mux, "POST /ui/login", a.requireSameOrigin(http.HandlerFunc(a.loginSubmit)))
	a.handle(mux, "POST /ui/login/oidc", a.requireSameOrigin(http.HandlerFunc(a.oidcStart)))
	a.handle(mux, "GET /ui/login/oidc/callback", a.oidcCallback)
	a.handle(mux, "POST /ui/login/github", a.requireSameOrigin(http.HandlerFunc(a.githubLoginStart)))
	a.handle(mux, "GET /ui/login/github/callback", a.githubLoginCallback)
	a.handle(mux, "GET /ui/register", a.registerPage)
	a.handle(mux, "POST /ui/register", a.requireSameOrigin(http.HandlerFunc(a.registerSubmit)))
	a.handle(mux, "POST /ui/login/password", a.requireSameOrigin(http.HandlerFunc(a.passwordLoginSubmit)))
	a.handle(mux, "GET /ui/password/forgot", a.forgotPage)
	a.handle(mux, "POST /ui/mail/{purpose}/request", a.requireSameOrigin(http.HandlerFunc(a.mailRequest)))
	a.handle(mux, "POST /ui/mail/{purpose}/code", a.requireSameOrigin(http.HandlerFunc(a.mailCode)))
	a.handle(mux, "GET /ui/mail/{purpose}/link", a.mailLinkPage)
	a.handle(mux, "POST /ui/mail/{purpose}/link", a.requireSameOrigin(http.HandlerFunc(a.mailLinkSubmit)))
	a.handle(mux, "GET /ui/email/confirm", a.requirePerson(http.HandlerFunc(a.confirmPending)))
	a.handle(mux, "POST /ui/email/confirm", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, limitBody(a.requireCSRF(http.HandlerFunc(a.confirmResend))))))
	a.handle(mux, "POST /ui/profile/email", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, limitBody(a.requireCSRF(http.HandlerFunc(a.profileEmail))))))
	a.handle(mux, "POST /ui/profile/password", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, limitBody(a.requireCSRF(http.HandlerFunc(a.profilePassword))))))
	a.handle(mux, "POST /ui/welcome/dismiss", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.welcomeDismiss)))))
	a.handle(mux, "GET /ui/login/code", a.codePage)
	a.handle(mux, "POST /ui/login/code", a.requireSameOrigin(http.HandlerFunc(a.codeSubmit)))
	a.handle(mux, "GET /install.sh", a.installSh)
	a.handle(mux, "GET /dist/{name}", a.distFile)
	a.handle(mux, "GET /join/{code}", a.joinPage)
	a.handle(mux, "GET /join/{code}/login", a.joinLogin)
	a.handle(mux, "GET /join/", func(w http.ResponseWriter, r *http.Request) {
		if a.joinGate(w, r) {
			a.joinNotFound(a.langFor(r), w)
		}
	})
	a.handle(mux, "GET /join/pair", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, http.HandlerFunc(a.joinPairPage))))
	a.handle(mux, "GET /join/pair/state", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, http.HandlerFunc(a.joinPairState))))
	a.handle(mux, "POST /join/pair", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, a.requireCredentialSession(limitBody(a.requireCSRF(http.HandlerFunc(a.joinPairCreate)))))))
	a.handle(mux, "POST /join/pair/decide", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, a.requireCredentialSession(limitBody(a.requireCSRF(http.HandlerFunc(a.joinPairDecide)))))))
	a.handle(mux, "POST /join/{code}/accept", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, limitBody(a.requireCSRF(http.HandlerFunc(a.joinAccept))))))
	a.handle(mux, "POST /join/{code}/signout", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.joinSignOut)))))
	a.handle(mux, "POST /ui/logout", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.logout)))))
	a.handle(mux, "GET /ui/inbox", a.requirePerson(http.HandlerFunc(a.inboxPage)))
	a.handle(mux, "POST /ui/issues/create", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.issueCreate)))))
	a.handle(mux, "POST /ui/ideas/{id}/state", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.ideaState)))))
	a.handle(mux, "POST /ui/ideas/{id}/correct", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.ideaCorrect)))))
	a.handle(mux, "POST /ui/comments/{id}/edit", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.commentEdit)))))
	a.handle(mux, "POST /ui/reactions", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.reactionToggle)))))
	a.handle(mux, "POST /ui/comments/{id}/delete", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.commentDelete)))))
	a.handle(mux, "GET /ui/refs", a.requirePerson(http.HandlerFunc(a.refsLookup)))
	a.handle(mux, "GET /ui/mentions", a.requirePerson(http.HandlerFunc(a.mentionsLookup)))
	a.handle(mux, "POST /ui/inbox/mention-read", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.inboxMentionRead)))))
	a.handle(mux, "POST /ui/searches", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.searchSave)))))
	a.handle(mux, "POST /ui/inbox/mention-reply", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.inboxMentionReply)))))
	a.handle(mux, "POST /ui/inbox/reply", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.inboxReply)))))
	a.handle(mux, "POST /ui/inbox/done", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.inboxDone)))))
	a.handle(mux, "POST /ui/inbox/proposals", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.inboxProposalsDecide)))))
	a.handle(mux, "POST /ui/inbox/hint-read", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.inboxHintRead)))))
	a.handle(mux, "GET /ui/overview", a.requirePerson(http.HandlerFunc(a.overviewPage)))
	a.handle(mux, "GET /ui/agents", a.requirePerson(http.HandlerFunc(a.agentsPage)))
	a.handle(mux, "GET /ui/agents/{id}", a.requirePerson(http.HandlerFunc(a.agentPage)))
	a.handle(mux, "GET /ui/agents/models", a.requirePerson(http.HandlerFunc(a.agentModelsPage)))
	a.handle(mux, "POST /ui/agents/{id}/seen", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.agentSeen)))))
	a.handle(mux, "POST /ui/agents/{id}/signal", a.requirePerson(a.requireSignIn(store.RightAgentControl, limitBody(a.requireCSRF(http.HandlerFunc(a.agentSignal))))))
	a.handle(mux, "GET /ui/rooms", a.requirePerson(http.HandlerFunc(a.roomsAlias)))
	a.handle(mux, "GET /ui/requests", a.requirePerson(http.HandlerFunc(a.requestsPage)))
	a.handle(mux, "GET /ui/requests/{id}", a.requirePerson(http.HandlerFunc(a.requestPage)))
	for suffix, h := range map[string]http.HandlerFunc{
		"criteria": a.requestAddCriterion, "criteria/{cid}": a.requestResolve,
		"complete": a.requestComplete, "drop": a.requestDrop,
	} {
		a.handle(mux, "POST /ui/requests/{id}/"+suffix, a.requirePerson(limitBody(a.requireCSRF(h))))
	}
	a.handle(mux, "POST /ui/requests/{id}/close", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.requestClose)))))
	a.handle(mux, "POST /ui/requests/{id}/move", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.requestMove)))))
	a.handle(mux, "POST /ui/requests/{id}/correct", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.requestCorrect)))))
	for suffix, h := range map[string]http.HandlerFunc{"create": a.labelCreate, "{id}/update": a.labelUpdate, "{id}/delete": a.labelDelete} {
		a.handle(mux, "POST /ui/labels/"+suffix, a.requirePerson(limitBody(a.requireCSRF(h))))
	}
	for suffix, h := range map[string]http.HandlerFunc{
		"create": a.packageCreate, "{id}/update": a.packageUpdate, "{id}/state": a.packageState, "{id}/add": a.packageAdd, "{id}/remove": a.packageRemove,
	} {
		a.handle(mux, "POST /ui/packages/"+suffix, a.requirePerson(limitBody(a.requireCSRF(h))))
	}
	for suffix, h := range map[string]http.HandlerFunc{
		"create": a.featureCreate, "{id}/edit": a.featureEdit, "{id}/link": a.featureLinkAdd, "{id}/unlink": a.featureLinkRemove,
	} {
		a.handle(mux, "POST /ui/features/"+suffix, a.requirePerson(limitBody(a.requireCSRF(h))))
	}
	a.handle(mux, "POST /ui/features/{id}/adopt", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.featureAdopt)))))
	a.handle(mux, "POST /ui/labels/make", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.labelMake)))))
	a.handle(mux, "POST /ui/runbooks/write", a.requirePerson(limitBodyN(maxRunbookForm, a.requireCSRF(http.HandlerFunc(a.runbookWrite)))))
	a.handle(mux, "POST /ui/workflows/visual", a.requirePerson(limitBodyN(maxWorkflowForm, a.requireCSRF(http.HandlerFunc(a.workflowVisual)))))
	a.handle(mux, "POST /ui/workflows/check", a.requirePerson(limitBodyN(maxWorkflowForm, a.requireCSRF(http.HandlerFunc(a.workflowCheck)))))
	a.handle(mux, "POST /ui/workflows/save", a.requirePerson(limitBodyN(maxWorkflowForm, a.requireCSRF(http.HandlerFunc(a.workflowSave)))))
	a.handle(mux, "POST /ui/workflows/template", a.requirePerson(limitBodyN(maxWorkflowForm, a.requireCSRF(http.HandlerFunc(a.workflowFromTemplate)))))
	a.handle(mux, "POST /ui/workflows/enabled", a.requirePerson(limitBodyN(maxWorkflowForm, a.requireCSRF(http.HandlerFunc(a.workflowEnable)))))
	a.handle(mux, "POST /ui/workflows/undo", a.requirePerson(limitBodyN(maxWorkflowForm, a.requireCSRF(http.HandlerFunc(a.workflowUndo)))))
	a.handle(mux, "POST /ui/workflows/run", a.requirePerson(limitBodyN(maxWorkflowForm, a.requireCSRF(http.HandlerFunc(a.workflowStart)))))
	a.handle(mux, "POST /ui/workflows/rerun", a.requirePerson(limitBodyN(maxWorkflowForm, a.requireCSRF(http.HandlerFunc(a.workflowRerun)))))
	a.handle(mux, "POST /ui/pulls/override", a.requirePerson(limitBodyN(maxWorkflowForm, a.requireCSRF(http.HandlerFunc(a.pullGateOverride)))))
	a.handle(mux, "POST /ui/labels/assign", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.labelAssign)))))
	a.registerPainTaskPages(mux)
	a.registerChroniclePages(mux)
	a.handle(mux, "GET /ui/presets/{scope}/{name}", a.requirePerson(http.HandlerFunc(a.presetAddress)))
	a.handle(mux, "GET /ui/search", a.requirePerson(http.HandlerFunc(a.searchPage)))
	a.handle(mux, "GET /ui/palette", a.requirePerson(http.HandlerFunc(a.palette)))
	a.handle(mux, "GET /ui/new", a.requirePerson(http.HandlerFunc(a.newPickPage)))
	a.handle(mux, "GET /ui/search/stream", a.requirePerson(http.HandlerFunc(a.searchStream)))
	a.handle(mux, "GET /ui/search/suggest", a.requirePerson(http.HandlerFunc(a.searchSuggest)))
	a.handle(mux, "GET /ui/knowledge", a.requirePerson(http.HandlerFunc(a.knowledgePage)))
	a.handle(mux, "GET /ui/knowledge/{id}", a.requirePerson(http.HandlerFunc(a.knowledgeItemPage)))
	a.handle(mux, "POST /ui/knowledge/{id}/move", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.knowledgeMove)))))
	a.handle(mux, "POST /ui/knowledge/{id}/comment", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.knowledgeComment)))))
	a.handle(mux, "POST /ui/knowledge/{id}/edit", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.knowledgeEdit)))))
	a.handle(mux, "GET /ui/review", a.requirePerson(http.HandlerFunc(a.reviewPage)))
	a.handle(mux, "POST /ui/review/bulk", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.reviewBulk)))))
	a.handle(mux, "GET /ui/review/held/{kind}/{id}", a.requirePerson(a.requireSignedIn(http.HandlerFunc(a.reviewHeldPreview))))
	a.handle(mux, "POST /ui/review/held", a.requirePerson(a.requireSignedIn(limitBody(a.requireCSRF(http.HandlerFunc(a.reviewHeld))))))
	a.handle(mux, "POST /ui/review/{id}/{verdict}", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.reviewDecide)))))
	a.handle(mux, "POST /ui/review/{id}/merge", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.reviewMerge)))))
	a.handle(mux, "POST /ui/review/{id}/criterion", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.reviewCriterion)))))
	a.handle(mux, "POST /ui/review/{id}/describe", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.reviewDescribe)))))
	a.handle(mux, "POST /ui/review/{id}/cover", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.reviewCover)))))
	a.handle(mux, "GET /ui/sessions", a.requirePerson(http.HandlerFunc(a.sessionsPage)))
	a.handle(mux, "GET /ui/sessions/{id}", a.requirePerson(http.HandlerFunc(a.sessionPage)))
	a.handle(mux, "POST /ui/sessions/{id}/share", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.sessionShare)))))
	a.handle(mux, "GET /ui/context", a.requirePerson(http.HandlerFunc(a.contextPage)))
	a.handle(mux, "GET /ui/coord", a.requirePerson(http.HandlerFunc(a.coordRoomPage)))
	a.handle(mux, "GET /ui/coord/events", a.requirePerson(http.HandlerFunc(a.coordEvents)))
	a.handle(mux, "GET /ui/live", a.requirePerson(http.HandlerFunc(a.liveEvents)))
	a.handle(mux, "GET /ui/avatar/{id}", a.requirePerson(http.HandlerFunc(a.avatarImage)))
	a.handle(mux, "GET /ui/avatar/org/{id}", a.requirePerson(http.HandlerFunc(a.orgAvatarImage)))
	a.handle(mux, "GET /ui/coord/thread/{id}", a.requirePerson(http.HandlerFunc(a.coordThreadPage)))
	a.handle(mux, "POST /ui/coord/send", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.coordSend)))))
	a.handle(mux, "POST /ui/coord/thread/create", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.coordCreateThread)))))
	a.handle(mux, "POST /ui/coord/thread/post", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.coordPostThread)))))
	a.handle(mux, "POST /ui/coord/thread/state", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.coordSetThreadState)))))
	a.handle(mux, "POST /ui/coord/read", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.coordMarkRead)))))
	a.handle(mux, "POST /ui/coord/unread", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.coordMarkUnread)))))
	a.handle(mux, "POST /ui/coord/attention/action", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.coordAttentionAction)))))
	a.handle(mux, "POST /ui/coord/standing/end", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.coordEndStanding)))))
	a.handle(mux, "POST /ui/coord/standing/create", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.coordCreateStanding)))))
	a.handle(mux, "POST /ui/coord/direct/start", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.coordStartDirect)))))
	a.handle(mux, "POST /ui/coord/group/create", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.coordCreateGroup)))))
	a.handle(mux, "POST /ui/coord/group/update", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.coordUpdateGroup)))))
	a.handle(mux, "POST /ui/coord/group/leave", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.coordLeaveGroup)))))
	a.handle(mux, "POST /ui/coord/agent/control", a.requirePerson(a.requireSignIn(store.RightAgentControl, limitBody(a.requireCSRF(http.HandlerFunc(a.coordAgentControl))))))
	a.handle(mux, "GET /ui/device", a.requirePerson(http.HandlerFunc(a.devicePage)))
	a.handle(mux, "POST /ui/device", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, a.requireCredentialSession(limitBody(a.requireCSRF(http.HandlerFunc(a.deviceLookup)))))))
	a.handle(mux, "POST /ui/device/decide", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, a.requireCredentialSession(limitBody(a.requireCSRF(http.HandlerFunc(a.deviceDecide)))))))
	a.handle(mux, "GET /ui/account/tokens", a.requirePerson(http.HandlerFunc(a.tokensPage)))
	a.handle(mux, "POST /ui/account/tokens/revoke", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.tokenRevoke)))))
	a.handle(mux, "POST /ui/account/tokens/revoke-unused", a.requirePerson(limitBody(a.requireCSRF(http.HandlerFunc(a.tokensRevokeUnused)))))
	a.handle(mux, "GET /ui/settings", a.requirePerson(http.HandlerFunc(a.profilePage)))
	a.handle(mux, "GET /ui/profile", a.requirePerson(http.HandlerFunc(a.profileLegacy)))
	a.handle(mux, "POST /ui/profile", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, limitBody(a.requireCSRF(http.HandlerFunc(a.profileSave))))))
	a.handle(mux, "POST /ui/profile/notifications", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, limitBody(a.requireCSRF(http.HandlerFunc(a.profileNotifySave))))))
	a.handle(mux, "POST /ui/profile/session-sharing", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, limitBody(a.requireCSRF(http.HandlerFunc(a.profileSessionShareSave))))))
	a.handle(mux, "POST /ui/profile/session-sharing/backfill", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, limitBody(a.requireCSRF(http.HandlerFunc(a.profileSessionShareBackfill))))))
	a.handle(mux, "POST /ui/profile/github/link", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, limitBody(a.requireCSRF(http.HandlerFunc(a.profileGitHubLink))))))
	a.handle(mux, "POST /ui/profile/github/unlink", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, limitBody(a.requireCSRF(http.HandlerFunc(a.profileGitHubUnlink))))))
	a.handle(mux, "GET /ui/orgs", a.requirePerson(http.HandlerFunc(a.orgsPage)))
	a.handle(mux, "GET /ui/orgs/new", a.requirePerson(a.requireSignIn(store.RightAccountSecurity, http.HandlerFunc(a.orgNewPage))))
	a.handle(mux, "GET /ui/orgs/source/callback", a.requirePerson(a.requireSignIn(store.RightOrgProjects, http.HandlerFunc(a.orgSourceCallback))))
	// Each form names its right in orgFormRights; human rights need a sign-in.
	for path, h := range map[string]http.HandlerFunc{
		"/ui/orgs/invite": a.orgInvite, "/ui/orgs/invite/revoke": a.orgInviteRevoke,
		"/ui/orgs/member/role": a.orgMemberRole, "/ui/orgs/member/remove": a.orgMemberRemove,
		"/ui/orgs/project/move": a.orgProjectMove, "/ui/orgs/project/role": a.orgProjectRole,
		"/ui/orgs/create": a.orgCreate, "/ui/orgs/rename": a.orgRename,
		"/ui/orgs/project/create": a.orgProjectCreate, "/ui/orgs/project/visibility": a.orgProjectVisibility,
		"/ui/orgs/source/connect": a.orgSourceConnect, "/ui/orgs/source/add": a.orgSourceAdd,
		"/ui/orgs/source/remove": a.orgSourceRemove, "/ui/orgs/source/import": a.orgSourceImport,
		"/ui/orgs/prefix/visibility": a.orgPrefixVisibility, "/ui/orgs/follow": a.orgFollowGitHub,
		"/ui/orgs/members/compare": a.orgMembersCompare, "/ui/orgs/members/refresh": a.orgMembersRefresh,
		"/ui/orgs/garden": a.orgGardenSave, "/ui/orgs/workflows": a.orgWorkflowsSave, "/ui/orgs/workflow-policy": a.orgWorkflowPolicySave, "/ui/orgs/apply-open": a.orgApplyOpen, "/ui/orgs/session-sharing": a.orgSessionShareSave, "/ui/orgs/models": a.orgModelsSave, "/ui/gardener/undo": a.gardenAutoUndo,
		"/ui/handover": a.handoverConsent, "/ui/orgs/takeover": a.handoverTakeOver,
		"/ui/orgs/assign": a.orgAssign, "/ui/orgs/member/login-link": a.orgMemberLoginLink,
	} {
		right, ok := orgFormRights[path]
		if !ok {
			panic("web: no right for " + path)
		}
		a.handle(mux, "POST "+path, a.requirePerson(a.requireSignIn(right, limitBody(a.requireCSRF(h)))))
	}
	// AI connections (REQ-694): AI keys and budget are a human right.
	for path, h := range a.aiPOST() {
		a.handle(mux, "POST "+path, a.requirePerson(a.requireSignIn(store.RightOrgAI, limitBody(a.requireCSRF(h)))))
		// A refused form is drawn at the address it was sent to; reloading that
		// page (or opening the address) leads back to the section, not to an error.
		a.handle(mux, "GET "+path, a.requirePerson(http.HandlerFunc(aiSectionRedirect)))
	}
	for path, h := range map[string]http.HandlerFunc{
		"/ui/orgs/accept": a.orgAccept,
	} {
		// An invitation is taken by a person who signed in, like the one of a project
		// on the invitation page: not by a pasted or device token.
		a.handle(mux, "POST "+path, a.requirePerson(a.requireSignIn(store.RightAccountSecurity, limitBody(a.requireCSRF(h)))))
	}
	a.handle(mux, "GET /ui/{$}", a.requirePerson(http.HandlerFunc(a.dashboardPage)))
	a.handle(mux, "POST /ui/inbox/bulk", a.requirePerson(a.requireSignIn(store.RightDecideHuman, limitBody(a.requireCSRF(http.HandlerFunc(a.inboxBulk))))))
	a.registerRepoPages(mux)
	a.registerNewPages(mux)
	return &appHandler{Handler: mux, app: a}
}

func (a *app) render(l lang, w http.ResponseWriter, name string, data pageData) {
	a.renderPost(l, w, name, data, nil)
}

// renderPost is render with a step between the finished page and the avatars:
// post may append to the page (the hover cards of the references, refcards.go).
func (a *app) renderPost(l lang, w http.ResponseWriter, name string, data pageData, post func([]byte) []byte) {
	if data.ServerVersion == "" {
		data.ServerVersion = version.Label(a.buildVersion)
	}
	var output bytes.Buffer
	if err := l.page().ExecuteTemplate(&output, name, data); err != nil {
		// The text of a template error names internals; it goes to the log, not to the page.
		slog.Error("template_failed", "template", name, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page := output.Bytes()
	if post != nil {
		page = post(page)
	}
	if a.avatars != nil {
		page = a.avatars.withPhotos(page)
	}
	_, _ = w.Write(page)
}
func (a *app) renderBrowser(w http.ResponseWriter, r *http.Request, name string, data pageData) {
	l := a.langFor(r)
	principal := browserPrincipal(r)
	data.Person = principal.Label
	a.rememberRepoOrg(w, r)
	data.CSRFToken = csrfOf(r)
	data.Interactive = fromSignIn(r)
	if !data.Interactive && principal.TokenID != 0 {
		data.DeviceSession, data.DeviceName = true, principal.Machine
	}
	if until, ok := r.Context().Value(linkSessionKey{}).(time.Time); ok {
		data.LinkSession, data.LinkUntil = true, until.Local().Format("15:04")
	}
	data.ServerVersion = version.Label(a.buildVersion)
	data.Shell = a.shellFor(r, name)
	data.Repo = repoFrom(r)
	data.MentionRepo = mentionRepoOf(data)
	data.HashStrict = name == "coord"
	data.Styles, data.Scripts = pageAssets[name].CSS, pageAssets[name].JS
	switch name {
	case "inbox":
		data.NavSection = "inbox"
	case "dashboard":
		data.NavSection = "dashboard"
	case "overview", "setup":
		data.NavSection = "overview"
	case "agents", "agentmodels":
		data.NavSection = "agents"
	case "requests", "request", "requesttoolarge":
		data.NavSection = "requests"
	case "knowledge", "knowledgeitem", "search":
		data.NavSection = "knowledge"
	case "review":
		data.NavSection = "review"
	case "sessions", "session":
		data.NavSection = "sessions"
	case "coord":
		data.NavSection = "coord"
	case "context":
		data.NavSection = "context"
	case "tokens", "device", "devicecheck", "devicedone", "interactive":
		data.NavSection = "tokens"
	case "orgs":
		data.NavSection = "orgs"
	case "profile":
		data.NavSection = "profile"
	}
	var note []byte
	if r.Method == http.MethodGet {
		if data.Flash = a.takeFlash(w, r); data.Flash != nil {
			var banner bytes.Buffer
			if err := l.page().ExecuteTemplate(&banner, "flashnote", data); err == nil {
				note = banner.Bytes()
			}
		}
	}
	a.renderPost(l, w, name, data, func(page []byte) []byte { return putFlashNote(a.refCards(r, l, page), note) })
}

// putFlashNote puts the note of a rejected form at the top of the page content:
// right after the opening of the first ".wrap" of the main area, else of the main
// area itself. ui-flash.js moves it over the form it belongs to.
func putFlashNote(page, note []byte) []byte {
	if len(note) == 0 {
		return page
	}
	at := bytes.Index(page, []byte("<main"))
	if at < 0 {
		return page
	}
	end := bytes.IndexByte(page[at:], '>')
	if end < 0 {
		return page
	}
	at += end + 1
	const wrap = `<div class="wrap">`
	if i := bytes.Index(page[at:min(len(page), at+400)], []byte(wrap)); i >= 0 {
		at += i + len(wrap)
	}
	out := make([]byte, 0, len(page)+len(note))
	out = append(out, page[:at]...)
	out = append(out, note...)
	return append(out, page[at:]...)
}

// sessionLinks nennt zu Sessionnummern aus Verweisen die Adresse in der
// Weboberfläche, nur für Sessions, die der Betrachter lesen darf. Ohne Eintrag
// steht kein Link; die Nummer selbst erscheint nie in einer Adresse.
func (a *app) sessionLinks(pa *store.ProjectAccess, ids []int64) map[int64]string {
	out := map[int64]string{}
	for _, id := range ids {
		if _, done := out[id]; done {
			continue
		}
		sess, err := a.store.SessionByID(id)
		if err != nil || sess.PublicID == "" || !pa.CanSeeTranscript(sess) {
			continue
		}
		out[id] = "/ui/sessions/" + sess.PublicID
	}
	return out
}

// projectParam ist das Projekt einer projektbezogenen Seite. Auf einer Seite
// unter /ui/{org}/{repo} ist es das Repo, für jede Rolle; ob der Betrachter es
// sehen darf, prüft die Seite selbst (gateList). Sonst löst es genau wie die
// Auswahl im Kopf auf (projectOptions): ein nutzbares ?project=, sonst das
// Cookie, sonst "" für alle Projekte. Nur ein Admin ohne Rolle im genannten
// Projekt darf es trotzdem öffnen; die Abfrage filtert nach seinen Rechten.
//
// Die Wahl kommt aus der Projektliste der Hülle (shellBase), nicht aus der
// Ansicht: auf Repo-Seiten zeigt die Hülle keine Projektliste, und eine leere
// Wahl hieß dort „alle Projekte“, für Gäste und Mitglieder samt fremden
// Maschinen-Einträgen (UI-Durchsicht 2026-11-09, Befund 1).
func (a *app) projectParam(r *http.Request) string {
	if repo := repoFrom(r); repo != nil && repo.Project != "" {
		return repo.Project
	}
	if p := scope.NormalizeRemote(r.URL.Query().Get("project")); p != "" && a.access(r).IsAdmin() {
		return p
	}
	return selectedProjectOf(a.shellBaseFor(r))
}

// access ist die Zugriffsprüfung der Browser-Sitzung. Sie nutzt denselben Store
// und damit denselben Schalter (GHOSTTREE_ENFORCE_ACCESS) wie die API.
func (a *app) access(r *http.Request) *store.ProjectAccess {
	return a.store.Access(browserPrincipal(r))
}

func (a *app) overfetch(limit int) int {
	return limit * 4
}

// accessDenied antwortet auf einen Zugriffsfehler mit 404 oder 403.
func (a *app) accessDenied(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrAccessForbidden):
		// The page or the form says which role it needs and whom to ask
		// (REQ-704); the wrapper (errorPageWriter) takes the sentence over.
		if need := roleNeededOf(err); need != nil {
			w.Header().Set(rejectHeader, rejectRole)
			http.Error(w, roleNeededText(a.langFor(r), need), http.StatusForbidden)
			return true
		}
		http.Error(w, "forbidden", http.StatusForbidden)
	default:
		http.NotFound(w, r)
	}
	return true
}

// gateList prüft eine Liste mit ausdrücklichem Projekt. Wer das Projekt nicht
// sehen darf, bekommt dieselbe leere Liste wie bei einem unbekannten Projekt
// (empty), nicht 404 gegen 200: der Unterschied verriete, dass es das Projekt
// gibt. stop heißt, dass die Antwort schon geschrieben ist (403).
func (a *app) gateList(w http.ResponseWriter, r *http.Request, pa *store.ProjectAccess, project string, res store.Resource) (empty, stop bool) {
	if project == "" {
		return false, false
	}
	err := pa.GateList(project, res, true)
	switch {
	case err == nil:
		return false, false
	case errors.Is(err, store.ErrAccessForbidden):
		return false, a.accessDenied(w, r, err)
	default:
		return true, false
	}
}

// keep behält die Einträge, die allow zulässt, höchstens limit viele (0 = alle).
func keep[T any](in []T, limit int, allow func(T) bool) []T {
	out := make([]T, 0, len(in))
	for _, item := range in {
		if allow(item) {
			out = append(out, item)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out
}

// Die Routentabelle der Weboberfläche: jede Route ist klassifiziert, und ein Test
// hält die Tabelle und die Registrierung deckungsgleich.
type webClass string

const (
	// webPublic: ohne Sitzung erreichbar (Login, statische Dateien).
	webPublic webClass = "public"
	// webAccount: braucht eine Sitzung und zeigt nur Kontodaten.
	webAccount webClass = "account"
	// webProject: Daten eines Projekts; die Seite filtert über ProjectAccess.
	webProject webClass = "project"
	// webCoord: Koordination; CoordAccess entscheidet.
	webCoord webClass = "coord"
	// webAdmin: Verwaltung, nur aus einer interaktiven Sitzung (#2411).
	webAdmin webClass = "admin"
)

func init() {
	for path := range (&app{}).aiPOST() {
		webRoutes["GET "+path] = webAccount
	}
}

var webRoutes = map[string]webClass{
	"GET /static/":                              webPublic,
	"GET /install.sh":                           webPublic,
	"GET /dist/{name}":                          webPublic,
	"GET /join/{code}":                          webPublic,
	"GET /join/{code}/login":                    webPublic,
	"GET /join/":                                webPublic,
	"GET /join/pair":                            webAccount,
	"GET /join/pair/state":                      webAccount,
	"POST /join/pair":                           webAdmin,
	"POST /join/pair/decide":                    webAdmin,
	"POST /join/{code}/accept":                  webAdmin,
	"POST /join/{code}/signout":                 webAccount,
	"GET /ui/login":                             webPublic,
	"POST /ui/language":                         webPublic,
	"POST /ui/login":                            webPublic,
	"POST /ui/login/oidc":                       webPublic,
	"GET /ui/login/oidc/callback":               webPublic,
	"POST /ui/login/github":                     webPublic,
	"GET /ui/login/github/callback":             webPublic,
	"GET /ui/login/code":                        webPublic,
	"GET /ui/register":                          webPublic,
	"POST /ui/register":                         webPublic,
	"POST /ui/login/code":                       webPublic,
	"POST /ui/login/password":                   webPublic,
	"GET /ui/password/forgot":                   webPublic,
	"POST /ui/mail/{purpose}/request":           webPublic,
	"POST /ui/mail/{purpose}/code":              webPublic,
	"GET /ui/mail/{purpose}/link":               webPublic,
	"POST /ui/mail/{purpose}/link":              webPublic,
	"GET /ui/email/confirm":                     webAccount,
	"POST /ui/email/confirm":                    webAdmin,
	"POST /ui/profile/email":                    webAdmin,
	"POST /ui/profile/password":                 webAdmin,
	"POST /ui/welcome/dismiss":                  webAdmin,
	"POST /ui/orgs/member/login-link":           webAdmin,
	"GET /{$}":                                  webPublic,
	"GET /":                                     webPublic,
	"GET /favicon.ico":                          webPublic,
	"GET /ui/{$}":                               webPublic,
	"GET /ui/inbox":                             webAccount,
	"POST /ui/searches":                         webProject,
	"GET /ui/refs":                              webProject,
	"GET /ui/mentions":                          webProject,
	"POST /ui/inbox/mention-read":               webProject,
	"POST /ui/comments/{id}/edit":               webProject,
	"POST /ui/comments/{id}/delete":             webProject,
	"POST /ui/reactions":                        webProject,
	"POST /ui/ideas/{id}/state":                 webProject,
	"POST /ui/issues/create":                    webProject,
	"POST /ui/inbox/mention-reply":              webProject,
	"POST /ui/inbox/reply":                      webCoord,
	"POST /ui/inbox/done":                       webCoord,
	"POST /ui/inbox/chronicle-seen":             webProject,
	"POST /ui/watch":                            webProject,
	"POST /ui/watch/object":                     webProject,
	"POST /ui/chronicle/{id}/edit":              webProject,
	"POST /ui/chronicle/{id}/confirm":           webProject,
	"POST /ui/chronicle/{id}/withdraw":          webProject,
	"GET /ui/{a}":                               webAccount,
	"GET /ui/{a}/{b}":                           webProject,
	"GET /ui/{a}/{b}/{c}":                       webProject,
	"GET /ui/{a}/{b}/{c}/{d}":                   webProject,
	"GET /ui/{a}/{b}/{c}/{d}/{rest...}":         webProject,
	"GET /ui/overview":                          webAccount,
	"GET /ui/agents":                            webCoord,
	"GET /ui/agents/{id}":                       webCoord,
	"GET /ui/agents/models":                     webAccount,
	"POST /ui/agents/{id}/seen":                 webAdmin,
	"POST /ui/agents/{id}/signal":               webAdmin,
	"GET /ui/rooms":                             webCoord,
	"POST /ui/logout":                           webAccount,
	"GET /ui/requests":                          webProject,
	"GET /ui/requests/{id}":                     webProject,
	"POST /ui/requests/{id}/criteria":           webAdmin,
	"POST /ui/requests/{id}/criteria/{cid}":     webAdmin,
	"POST /ui/requests/{id}/correct":            webAdmin,
	"POST /ui/requests/{id}/move":               webAdmin,
	"POST /ui/requests/{id}/close":              webAdmin,
	"POST /ui/requests/{id}/complete":           webAdmin,
	"POST /ui/requests/{id}/drop":               webAdmin,
	"GET /ui/knowledge":                         webProject,
	"GET /ui/knowledge/{id}":                    webProject,
	"POST /ui/knowledge/{id}/comment":           webProject,
	"POST /ui/knowledge/{id}/edit":              webAdmin,
	"POST /ui/knowledge/{id}/move":              webAdmin,
	"GET /ui/review":                            webProject,
	"GET /ui/review/held/{kind}/{id}":           webProject,
	"GET /ui/presets/{scope}/{name}":            webProject,
	"GET /ui/search":                            webProject,
	"GET /ui/search/stream":                     webProject,
	"GET /ui/search/suggest":                    webProject,
	"GET /ui/palette":                           webProject,
	"GET /ui/new":                               webProject,
	"POST /ui/review/bulk":                      webAdmin,
	"POST /ui/review/held":                      webAdmin,
	"POST /ui/review/{id}/{verdict}":            webAdmin,
	"POST /ui/review/{id}/merge":                webAdmin,
	"POST /ui/review/{id}/criterion":            webAdmin,
	"POST /ui/review/{id}/describe":             webAdmin,
	"POST /ui/review/{id}/cover":                webAdmin,
	"GET /ui/sessions":                          webProject,
	"GET /ui/sessions/{id}":                     webProject,
	"POST /ui/sessions/{id}/share":              webAdmin,
	"GET /ui/context":                           webProject,
	"GET /ui/coord":                             webCoord,
	"GET /ui/coord/events":                      webCoord,
	"GET /ui/live":                              webAccount,
	"GET /ui/avatar/{id}":                       webAccount,
	"GET /ui/avatar/org/{id}":                   webAccount,
	"GET /ui/coord/thread/{id}":                 webCoord,
	"POST /ui/coord/send":                       webCoord,
	"POST /ui/coord/thread/create":              webCoord,
	"POST /ui/coord/thread/post":                webCoord,
	"POST /ui/coord/thread/state":               webCoord,
	"POST /ui/coord/read":                       webCoord,
	"POST /ui/coord/unread":                     webCoord,
	"POST /ui/coord/attention/action":           webCoord,
	"POST /ui/coord/standing/end":               webCoord,
	"POST /ui/coord/standing/create":            webCoord,
	"POST /ui/coord/direct/start":               webCoord,
	"POST /ui/coord/group/create":               webCoord,
	"POST /ui/coord/group/update":               webCoord,
	"POST /ui/coord/group/leave":                webCoord,
	"GET /ui/device":                            webAccount,
	"POST /ui/device":                           webAdmin,
	"POST /ui/device/decide":                    webAdmin,
	"POST /ui/coord/agent/control":              webAdmin,
	"GET /ui/account/tokens":                    webAccount,
	"POST /ui/account/tokens/revoke":            webAccount,
	"POST /ui/account/tokens/revoke-unused":     webAccount,
	"GET /ui/profile":                           webAccount,
	"GET /ui/settings":                          webAccount,
	"POST /ui/profile":                          webAdmin,
	"POST /ui/profile/notifications":            webAdmin,
	"POST /ui/profile/github/link":              webAdmin,
	"POST /ui/profile/github/unlink":            webAdmin,
	"GET /ui/orgs":                              webAccount,
	"GET /ui/orgs/new":                          webAccount,
	"POST /ui/orgs/invite":                      webAdmin,
	"POST /ui/orgs/invite/revoke":               webAdmin,
	"POST /ui/orgs/member/role":                 webAdmin,
	"POST /ui/orgs/member/remove":               webAdmin,
	"POST /ui/orgs/project/move":                webAdmin,
	"POST /ui/orgs/project/role":                webAdmin,
	"POST /ui/orgs/project/create":              webAdmin,
	"POST /ui/orgs/project/visibility":          webAdmin,
	"POST /ui/orgs/source/connect":              webAdmin,
	"POST /ui/orgs/source/add":                  webAdmin,
	"POST /ui/orgs/source/remove":               webAdmin,
	"POST /ui/orgs/source/import":               webAdmin,
	"POST /ui/orgs/prefix/visibility":           webAdmin,
	"POST /ui/orgs/follow":                      webAdmin,
	"POST /ui/orgs/members/compare":             webAdmin,
	"POST /ui/orgs/members/refresh":             webAdmin,
	"POST /ui/orgs/assign":                      webAdmin,
	"POST /ui/orgs/garden":                      webAdmin,
	"POST /ui/orgs/workflows":                   webAdmin,
	"POST /ui/orgs/workflow-policy":             webAdmin,
	"POST /ui/orgs/apply-open":                  webAdmin,
	"POST /ui/orgs/session-sharing":             webAdmin,
	"POST /ui/orgs/models":                      webAdmin,
	"POST /ui/orgs/ai/connection":               webAdmin,
	"POST /ui/orgs/ai/connection/delete":        webAdmin,
	"POST /ui/orgs/ai/connection/test":          webAdmin,
	"POST /ui/orgs/ai/alias":                    webAdmin,
	"POST /ui/orgs/ai/alias/delete":             webAdmin,
	"POST /ui/orgs/ai/cap":                      webAdmin,
	"POST /ui/orgs/ai/lend":                     webAdmin,
	"POST /ui/orgs/ai/loan/revoke":              webAdmin,
	"POST /ui/orgs/ai/release":                  webAdmin,
	"POST /ui/orgs/ai/grant":                    webAdmin,
	"POST /ui/gardener/undo":                    webAdmin,
	"POST /ui/handover":                         webAdmin,
	"POST /ui/orgs/takeover":                    webAdmin,
	"GET /ui/orgs/source/callback":              webAccount,
	"POST /ui/orgs/create":                      webAdmin,
	"POST /ui/orgs/rename":                      webAdmin,
	"POST /ui/orgs/accept":                      webAccount,
	"POST /ui/profile/session-sharing":          webAdmin,
	"POST /ui/profile/session-sharing/backfill": webAdmin,

	"GET /ui/tasks":               webProject,
	"POST /ui/tasks/done":         webAdmin,
	"POST /ui/inbox/answer":       webAdmin,
	"POST /ui/inbox/bulk":         webAdmin,
	"POST /ui/inbox/proposals":    webAdmin,
	"POST /ui/inbox/hint-read":    webProject,
	"GET /ui/pains":               webProject,
	"GET /ui/pains/{id}":          webProject,
	"POST /ui/pains/{id}/state":   webAdmin,
	"POST /ui/pains/{id}/idea":    webAdmin,
	"POST /ui/pains/{id}/correct": webAdmin,
	"POST /ui/ideas/{id}/correct": webProject,

	"POST /ui/labels/create":        webAdmin,
	"POST /ui/labels/{id}/update":   webAdmin,
	"POST /ui/labels/{id}/delete":   webAdmin,
	"POST /ui/labels/assign":        webAdmin,
	"POST /ui/packages/create":      webAdmin,
	"POST /ui/labels/make":          webAdmin,
	"POST /ui/features/create":      webAdmin,
	"POST /ui/features/{id}/edit":   webAdmin,
	"POST /ui/features/{id}/link":   webAdmin,
	"POST /ui/features/{id}/adopt":  webAdmin,
	"POST /ui/features/{id}/unlink": webAdmin,
	"POST /ui/packages/{id}/update": webAdmin,
	"POST /ui/packages/{id}/state":  webAdmin,
	"POST /ui/packages/{id}/add":    webAdmin,
	"POST /ui/packages/{id}/remove": webAdmin,
	"POST /ui/runbooks/write":       webAdmin,
	"POST /ui/workflows/save":       webAdmin,
	"POST /ui/workflows/visual":     webAdmin,
	"POST /ui/workflows/check":      webProject,
	"POST /ui/workflows/enabled":    webAdmin,
	"POST /ui/workflows/template":   webAdmin,
	"POST /ui/workflows/undo":       webAdmin,
	"POST /ui/workflows/rerun":      webAdmin,
	"POST /ui/workflows/run":        webAdmin,
	"POST /ui/pulls/override":       webAdmin,
}

// handle registriert eine Route und bricht ab, wenn sie nicht klassifiziert ist.
// h ist ein http.Handler oder eine Funktion (w, r).
func (a *app) handle(mux *http.ServeMux, pattern string, h any) {
	if _, ok := webRoutes[pattern]; !ok {
		panic("web: route " + pattern + " is not classified in webRoutes")
	}
	a.registered = append(a.registered, pattern)
	if loggedRoutes[pattern] {
		switch f := h.(type) {
		case http.Handler:
			h = a.observed(pattern, f)
		case func(http.ResponseWriter, *http.Request):
			h = a.observed(pattern, http.HandlerFunc(f))
		}
	}
	switch h := h.(type) {
	case http.Handler:
		mux.Handle(pattern, h)
	case func(http.ResponseWriter, *http.Request):
		mux.HandleFunc(pattern, h)
	default:
		panic("web: unsupported handler type for " + pattern)
	}
}

// WebRouteClasses gibt die Tabelle zur Ansicht her.
func WebRouteClasses() map[string]string {
	out := make(map[string]string, len(webRoutes))
	for pattern, class := range webRoutes {
		out[pattern] = string(class)
	}
	return out
}
