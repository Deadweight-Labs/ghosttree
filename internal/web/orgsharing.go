package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// WithSourceProver schaltet "GitHub verbinden" ein. Ohne ihn, oder solange die
// Zugangsdaten auf dem Server fehlen, zeigt die Seite "Nicht eingerichtet".
func WithSourceProver(p forge.Prover) Option { return func(a *app) { a.prover = p } }

const (
	sourceFlowTTL            = 10 * time.Minute
	maxSourceFlows           = 200
	maxSourceFlowsPerAccount = 3
	sourcePathPrefix         = "/ui/orgs/source/"
)

// flowLink ist der Zweck eines Ablaufs, der das GitHub-Konto des Menschen mit
// seinem ghosttree-Konto verbindet (Profilbild). Ein Ablauf ohne Zweck verbindet
// eine GitHub-Organisation. Beide teilen die Rückkehradresse, weil die App nur zu
// hinterlegten Adressen zurückleitet.
const flowLink = "link"

type sourceFlow struct {
	account string
	org     string
	purpose string
	until   time.Time
	// accounts ist gesetzt, sobald der Nachweis geliefert wurde.
	accounts []forge.Account
}

// sourceFlows hält die offenen Verbindungsabläufe im Speicher, nur für den
// Konto-Inhaber, der sie begonnen hat. Das Zugriffstoken von GitHub wird nie
// gehalten: es lebt nur während des Aufrufs in forge.Prover.Prove.
type sourceFlows struct {
	mu    sync.Mutex
	flows map[string]sourceFlow
	now   func() time.Time
}

func newSourceFlows() *sourceFlows {
	return &sourceFlows{flows: map[string]sourceFlow{}, now: time.Now}
}

func randomToken() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func (f *sourceFlows) start(account, org string) (string, error) {
	return f.begin(sourceFlow{account: account, org: org})
}

// startLink beginnt einen Ablauf, der nur das eigene GitHub-Konto verbindet.
func (f *sourceFlows) startLink(account string) (string, error) {
	return f.begin(sourceFlow{account: account, purpose: flowLink})
}

func (f *sourceFlows) begin(fl sourceFlow) (string, error) {
	tok, err := randomToken()
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruneLocked()
	// One account cannot push out the flows of others: it keeps a few of its
	// own, and a full table drops its oldest entry instead of all of them.
	f.dropOldestLocked(func(v sourceFlow) bool { return v.account == fl.account }, maxSourceFlowsPerAccount)
	f.dropOldestLocked(func(sourceFlow) bool { return true }, maxSourceFlows)
	fl.until = f.now().Add(sourceFlowTTL)
	f.flows[tok] = fl
	return tok, nil
}

// take löst einen Ablauf ein und verbraucht ihn.
func (f *sourceFlows) take(tok, account string) (sourceFlow, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.flows[tok]
	if !ok || f.now().After(fl.until) || fl.account != account {
		return sourceFlow{}, false
	}
	delete(f.flows, tok)
	return fl, true
}

func (f *sourceFlows) get(tok, account string) (sourceFlow, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.flows[tok]
	if !ok || f.now().After(fl.until) || fl.account != account {
		return sourceFlow{}, false
	}
	return fl, true
}

func (f *sourceFlows) put(tok string, fl sourceFlow) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.flows[tok] = fl
}

// dropOldestLocked removes the entries that expire first among those matching
// keep until fewer than limit match.
func (f *sourceFlows) dropOldestLocked(match func(sourceFlow) bool, limit int) {
	for {
		n, oldest, first := 0, "", time.Time{}
		for k, v := range f.flows {
			if !match(v) {
				continue
			}
			n++
			if oldest == "" || v.until.Before(first) {
				oldest, first = k, v.until
			}
		}
		if n < limit {
			return
		}
		delete(f.flows, oldest)
	}
}

func (f *sourceFlows) pruneLocked() {
	now := f.now()
	for k, v := range f.flows {
		if now.After(v.until) {
			delete(f.flows, k)
		}
	}
}

// sourceRow ist eine verbundene Quelle mit dem Präfix, das sie belegt.
type sourceRow struct {
	store.Source
	Prefix store.OrgPrefix
	Shared bool
	// Toggle ist die Sichtbarkeit, auf die der Schalter das Präfix stellt.
	Toggle string
	// Members is the comparison with the GitHub organization (REQ-613), set for
	// an owner when the server can read the members through the installation.
	Members *store.MemberComparison
}

// sourcePick sind die GitHub-Organisationen, in denen der Mensch Admin ist und
// die er jetzt verbinden kann.
type sourcePick struct {
	Token string
	// Accounts sind alle nachgewiesenen Organisationen. Ist eine davon schon als
	// Quelle verbunden, steht sie auch in Adopt: dann hängt "Hinzufügen" nur die
	// nachgewiesene Installation an die bestehende Quelle ("Installation
	// übernehmen") und lässt Präfix und Sichtbarkeit unberührt.
	Accounts []string
	Adopt    map[string]bool
	// InstallURL führt zur Installation der App, für Organisationen ohne
	// Installation. Leer, wenn der Prover keine kennt.
	InstallURL string
}

func (a *app) sourceReady() bool { return a.prover != nil && a.prover.Configured() }

func (a *app) callbackURL(r *http.Request) string {
	return a.joinBase(r) + sourcePathPrefix + "callback"
}

// orgProjectVisibility schaltet ein Projekt zwischen "mit der Org geteilt" und
// "privat". Die Regeln prüft der Store.
func (a *app) orgProjectVisibility(w http.ResponseWriter, r *http.Request) {
	o, err := a.formOrg(r)
	var remote string
	var shared bool
	if err == nil {
		p, known := a.store.ProjectByRemote(r.FormValue("remote"))
		if !known || p.OrgID != o.ID {
			err = store.ErrProjectNotFound
		} else {
			shared = r.FormValue("shared") == "1"
			remote = p.Remote
			err = a.store.SetProjectVisibility(browserPrincipal(r).ID, p.Remote, shared)
		}
	}
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	l := a.langFor(r)
	text := l.msg("adm.done.private", remote)
	if shared {
		text = l.msg("adm.done.shared", remote, o.Name)
	}
	a.orgDone(w, r, o.Slug, "visibility", doneNote{Text: text, Row: rowAnchor("p", remote)})
}

// orgSourceConnect schickt den Browser des Owners zu GitHub, wo er die App für
// seine Organisation bestätigt.
func (a *app) orgSourceConnect(w http.ResponseWriter, r *http.Request) {
	o, err := a.formOrg(r)
	if err == nil && !a.access(r).CanOrg(o.ID, store.RightOrgProjects) {
		err = store.ErrNotOrgOwner
	}
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	if !a.sourceReady() {
		a.orgFailure(w, r, forge.ErrNotConfigured)
		return
	}
	state, err := a.sourceFlows.start(browserPrincipal(r).ID, o.Slug)
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	http.Redirect(w, r, a.prover.AuthorizeURL(state, a.callbackURL(r)), http.StatusSeeOther)
}

// orgSourceCallback ist die Rückkehr von GitHub: der state bindet sie an den
// Browser, der sie begonnen hat. Der Nachweis (Admin welcher GitHub-Organisation)
// wird geholt und für den nächsten Schritt kurz gemerkt; das Token ist dann
// schon weg.
func (a *app) orgSourceCallback(w http.ResponseWriter, r *http.Request) {
	me := browserPrincipal(r).ID
	fl, ok := a.sourceFlows.take(r.URL.Query().Get("state"), me)
	if !ok {
		http.Redirect(w, r, "/ui/orgs?notice=source_failed"+noticeAnchor("source_failed"), http.StatusSeeOther)
		return
	}
	if fl.purpose == flowLink {
		a.finishGitHubLink(w, r, me)
		return
	}
	if !a.sourceReady() || r.URL.Query().Get("code") == "" {
		orgRedirect(w, r, fl.org, "source_failed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	var accounts []forge.Account
	var err error
	// Die Installation aus der Adresse kommt vom Browser und gilt nur als
	// Hinweis: die GitHub-App prüft sie gegen die Installationen des Nutzers.
	if ip, ok := a.prover.(forge.InstallProver); ok && r.URL.Query().Get("installation_id") != "" {
		id, perr := strconv.ParseInt(r.URL.Query().Get("installation_id"), 10, 64)
		if perr != nil || id <= 0 {
			orgRedirect(w, r, fl.org, "source_failed")
			return
		}
		accounts, err = ip.ProveInstallation(ctx, r.URL.Query().Get("code"), a.callbackURL(r), id)
	} else {
		accounts, err = a.prover.Prove(ctx, r.URL.Query().Get("code"), a.callbackURL(r))
	}
	if err != nil {
		orgRedirect(w, r, fl.org, "source_failed")
		return
	}
	pick, err := a.sourceFlows.start(me, fl.org)
	if err != nil {
		orgRedirect(w, r, fl.org, "source_failed")
		return
	}
	fl.accounts, fl.until = accounts, a.sourceFlows.now().Add(sourceFlowTTL)
	a.sourceFlows.put(pick, fl)
	http.Redirect(w, r, "/ui/orgs?org="+url.QueryEscape(fl.org)+"&notice=source_proved&pick="+pick+noticeAnchor("source_proved"), http.StatusSeeOther)
}

// orgSourceAdd verbindet eine der nachgewiesenen GitHub-Organisationen und
// beansprucht ihr Präfix mit der gewählten Sichtbarkeit für neue Projekte.
func (a *app) orgSourceAdd(w http.ResponseWriter, r *http.Request) {
	o, err := a.formOrg(r)
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	me := browserPrincipal(r).ID
	fl, ok := a.sourceFlows.get(r.FormValue("pick"), me)
	login := strings.ToLower(strings.TrimSpace(r.FormValue("login")))
	// A state of the link flow (purpose link) proves a person, never an organization.
	if !ok || fl.org != o.Slug || fl.purpose != "" {
		orgRedirect(w, r, o.Slug, "source_failed")
		return
	}
	var proven *forge.Account
	for i := range fl.accounts {
		if fl.accounts[i].Login == login {
			proven = &fl.accounts[i]
		}
	}
	if proven == nil {
		orgRedirect(w, r, o.Slug, "source_failed")
		return
	}
	for _, src := range a.sourceListFor(me, o.ID) {
		if src.Login == proven.Login {
			// Schon verbunden: nur die Installation (und die Repo-Liste) nachtragen.
			if _, err := a.store.ConnectSourceWithInstallation(me, o.ID, store.SourceGitHub, proven.Login, proven.InstallationID, proven.Repos); err != nil {
				a.orgFailure(w, r, err)
				return
			}
			a.recordRepoVisibility(proven.Login, proven.Visibility)
			orgRedirect(w, r, a.mirrorGitHubOrg(r.Context(), o, proven.Login, proven.InstallationID).Slug, "source_added")
			return
		}
	}
	visibility := store.VisibilityPrivate
	if r.FormValue("visibility") == store.VisibilityShared {
		visibility = store.VisibilityShared
	}
	if _, err := a.store.ConnectSourceWithInstallation(me, o.ID, store.SourceGitHub, proven.Login, proven.InstallationID, proven.Repos); err != nil {
		a.orgFailure(w, r, err)
		return
	}
	a.recordRepoVisibility(proven.Login, proven.Visibility)
	if _, err := a.store.ClaimPrefix(me, o.ID, "github.com/"+proven.Login+"/*", visibility); err != nil {
		a.orgFailure(w, r, err)
		return
	}
	orgRedirect(w, r, a.mirrorGitHubOrg(r.Context(), o, proven.Login, proven.InstallationID).Slug, "source_added")
}

// mirrorGitHubOrg takes over name, picture and address of the connected GitHub
// organization (REQ-623). Without the GitHub App, or when GitHub does not
// answer, the org stays as it is; the next connect or refresh tries again.
func (a *app) mirrorGitHubOrg(ctx context.Context, o store.Org, login string, installationID int64) store.Org {
	profiler, ok := a.prover.(forge.OrgProfiler)
	if !ok || installationID <= 0 || !a.sourceReady() {
		return o
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p, err := profiler.OrgProfile(ctx, installationID, login)
	if err != nil {
		return o
	}
	if got, err := a.store.MirrorGitHubOrg(o.ID, login, p.Login, p.Name); err == nil {
		return got
	}
	return o
}

func (a *app) orgSourceRemove(w http.ResponseWriter, r *http.Request) {
	o, err := a.formOrg(r)
	if err == nil {
		err = a.store.DisconnectSource(browserPrincipal(r).ID, o.ID, store.SourceGitHub, r.FormValue("login"))
	}
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	orgRedirect(w, r, o.Slug, "source_removed")
}

func (a *app) orgSourceImport(w http.ResponseWriter, r *http.Request) {
	o, err := a.formOrg(r)
	if err == nil {
		var src store.Source
		for _, s := range a.sourceListFor(browserPrincipal(r).ID, o.ID) {
			if s.Login == strings.ToLower(strings.TrimSpace(r.FormValue("login"))) {
				src = s
			}
		}
		a.refreshSourceRepos(r.Context(), browserPrincipal(r).ID, o.ID, src)
		_, err = a.store.ImportSourceRepos(browserPrincipal(r).ID, o.ID, src.ID)
		if err == nil && src.ID != 0 {
			o = a.mirrorGitHubOrg(r.Context(), o, src.Login, src.InstallationID)
		}
	}
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	orgRedirect(w, r, o.Slug, "imported")
}

// refreshSourceRepos liest die Repo-Liste einer Quelle über ihre Installation neu,
// damit "Projekte anlegen" auch Repos erfasst, deren Webhook ausblieb. Scheitert
// das, gilt die bisherige Liste.
func (a *app) refreshSourceRepos(ctx context.Context, me string, orgID int64, src store.Source) {
	lister, ok := a.prover.(forge.RepoLister)
	if !ok || src.InstallationID <= 0 || !a.sourceReady() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	var repos []string
	var visibility map[string]bool
	if vl, ok := a.prover.(forge.RepoVisibilityLister); ok {
		infos, err := vl.InstallationRepoInfos(ctx, src.InstallationID)
		if err != nil {
			return
		}
		visibility = map[string]bool{}
		for _, r := range infos {
			repos = append(repos, r.Remote)
			visibility[r.Remote] = r.Private
		}
	} else {
		var err error
		if repos, err = lister.InstallationRepos(ctx, src.InstallationID); err != nil {
			return
		}
	}
	_, _ = a.store.ConnectSourceWithInstallation(me, orgID, src.Kind, src.Login, 0, repos)
	a.recordRepoVisibility(src.Login, visibility)
}

// orgPrefixVisibility ändert, was ein Präfix neuen Projekten als Sichtbarkeit mitgibt.
func (a *app) orgPrefixVisibility(w http.ResponseWriter, r *http.Request) {
	o, err := a.formOrg(r)
	if err == nil {
		_, err = a.store.ClaimPrefix(browserPrincipal(r).ID, o.ID, r.FormValue("prefix"), r.FormValue("visibility"))
	}
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	orgRedirect(w, r, o.Slug, "visibility")
}

// orgFollowGitHub lets an owner decide whether name and address follow the
// connected GitHub organization (security review 4). Switched on, the mirror
// runs right away through the first source with an installation.
func (a *app) orgFollowGitHub(w http.ResponseWriter, r *http.Request) {
	o, err := a.formOrg(r)
	follow := r.FormValue("follow") == "1"
	me := browserPrincipal(r).ID
	if err == nil {
		err = a.store.SetOrgFollowGitHub(me, o.ID, follow)
	}
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	if follow {
		if cur, err := a.store.OrgByRef(o.Slug); err == nil {
			o = cur
		}
		for _, src := range a.sourceListFor(me, o.ID) {
			if src.InstallationID > 0 {
				o = a.mirrorGitHubOrg(r.Context(), o, src.Login, src.InstallationID)
				break
			}
		}
	}
	orgRedirect(w, r, o.Slug, "follow")
}

func (a *app) sourceListFor(me string, orgID int64) []store.Source {
	list, _ := a.store.ListSources(me, orgID)
	return list
}

// fillSources sammelt die verbundenen Quellen und, nach der Rückkehr von GitHub,
// die zur Wahl stehenden Organisationen.
func (a *app) fillSources(r *http.Request, v *orgsView, me string) {
	v.SourceReady = a.sourceReady()
	prefixes, _ := a.store.ListOrgPrefixes(me, v.Selected.ID)
	byPrefix := map[string]store.OrgPrefix{}
	for _, p := range prefixes {
		byPrefix[p.Prefix] = p
	}
	connected := map[string]bool{}
	for _, s := range a.sourceListFor(me, v.Selected.ID) {
		connected[s.Login] = true
		row := sourceRow{Source: s}
		if v.Owner && s.InstallationID > 0 && a.membersReady() {
			if cmp, err := a.store.MemberCompare(me, v.Selected.ID, s.Login); err == nil {
				row.Members = &cmp
			}
		}
		if p, ok := byPrefix["github.com/"+s.Login]; ok {
			row.Prefix, row.Shared = p, p.Visibility == store.VisibilityShared
			row.Toggle = map[bool]string{true: store.VisibilityPrivate, false: store.VisibilityShared}[row.Shared]
		}
		v.Sources = append(v.Sources, row)
	}
	if tok := r.URL.Query().Get("pick"); tok != "" && v.Owner {
		if fl, ok := a.sourceFlows.get(tok, me); ok && fl.org == v.Selected.Slug {
			pick := &sourcePick{Token: tok, Accounts: []string{}, Adopt: map[string]bool{}}
			for _, acct := range fl.accounts {
				pick.Accounts = append(pick.Accounts, acct.Login)
				if connected[acct.Login] {
					pick.Adopt[acct.Login] = true
				}
			}
			if ins, ok := a.prover.(forge.Installer); ok {
				if state, err := a.sourceFlows.start(me, v.Selected.Slug); err == nil {
					pick.InstallURL = ins.InstallURL(state)
				}
			}
			v.Pick = pick
		}
	}
}

func sourceError(err error) bool { return errors.Is(err, forge.ErrNotConfigured) }

// recordRepoVisibility merkt sich, welche Repos des Kontos GitHub als privat meldet.
// Nur Repos unter dem Login der Quelle zählen; ein Fehler ist keiner: ohne Wissen
// gilt ein Repo als öffentlich, und der Check-Run am PR bleibt aus.
func (a *app) recordRepoVisibility(login string, visibility map[string]bool) {
	prefix := "github.com/" + strings.ToLower(login) + "/"
	var private, public []string
	for remote, isPrivate := range visibility {
		switch {
		case !strings.HasPrefix(remote, prefix):
		case isPrivate:
			private = append(private, remote)
		default:
			public = append(public, remote)
		}
	}
	_ = a.store.SetRepoVisibility(private, public)
}

// membersReady: the server holds the GitHub App and the App can list members.
func (a *app) membersReady() bool {
	_, ok := a.prover.(forge.MemberLister)
	return ok && a.sourceReady()
}

// memberSource finds the source of the form (org and login) for an owner of the
// organization, with its installation.
func (a *app) memberSource(r *http.Request) (store.Org, store.Source, error) {
	o, err := a.formOrg(r)
	if err != nil {
		return store.Org{}, store.Source{}, err
	}
	me := browserPrincipal(r).ID
	if !a.access(r).CanOrg(o.ID, store.RightOrgProjects) {
		return o, store.Source{}, store.ErrNotOrgOwner
	}
	login := strings.ToLower(strings.TrimSpace(r.FormValue("login")))
	for _, src := range a.sourceListFor(me, o.ID) {
		if src.Login == login && src.InstallationID > 0 {
			return o, src, nil
		}
	}
	return o, store.Source{}, store.ErrInvalidInput
}

// orgMembersCompare switches the comparison with the GitHub organization of a
// source on or off. It only decides whether the list is kept and shown.
func (a *app) orgMembersCompare(w http.ResponseWriter, r *http.Request) {
	o, src, err := a.memberSource(r)
	on := r.FormValue("on") == "1"
	if err == nil {
		err = a.store.SetSourceMemberCompare(browserPrincipal(r).ID, o.ID, src.Login, on)
	}
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	notice := "members_off"
	if on {
		notice = "members_on"
	}
	orgRedirect(w, r, o.Slug, notice)
}

// orgMembersRefresh reads the member list of the GitHub organization (the
// preview) and keeps it for the comparison. It changes no member here.
func (a *app) orgMembersRefresh(w http.ResponseWriter, r *http.Request) {
	o, src, err := a.memberSource(r)
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	lister, ok := a.prover.(forge.MemberLister)
	if !ok || !a.sourceReady() {
		orgRedirect(w, r, o.Slug, "members_failed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	got, err := lister.OrgMembers(ctx, src.InstallationID, src.Login)
	if err != nil {
		orgRedirect(w, r, o.Slug, "members_failed")
		return
	}
	if len(got) == 0 {
		orgRedirect(w, r, o.Slug, "members_failed")
		return
	}
	list := make([]store.GitHubMember, 0, len(got))
	for _, m := range got {
		list = append(list, store.GitHubMember{ID: m.ID, Login: m.Login})
	}
	if err := a.store.ReplaceSourceMembers(browserPrincipal(r).ID, o.ID, src.Login, list); err != nil {
		a.orgFailure(w, r, err)
		return
	}
	orgRedirect(w, r, o.Slug, "members_loaded")
}
