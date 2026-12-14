package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/llmusage"
	"github.com/Deadweight-Labs/ghosttree/internal/mail"
	"github.com/Deadweight-Labs/ghosttree/internal/privatefile"
	"github.com/Deadweight-Labs/ghosttree/internal/proxytrust"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/secretbox"
	"github.com/Deadweight-Labs/ghosttree/internal/server"
	"github.com/Deadweight-Labs/ghosttree/internal/snapshot"
	"github.com/Deadweight-Labs/ghosttree/internal/snapshotmirror"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/web"
)

type serveConfig struct {
	DB             string
	Listen         string
	SnapshotLimits snapshot.Limits
	SnapshotRoots  map[string]string
	Writer         store.WriterConfig
	// SessionText is stored or derived (store.ParseSessionText).
	SessionText string
	OIDC        web.OIDCConfig
	PublicURL   string
	// CheckPublicURL is the address written into the GitHub check run of a pull
	// request. The check run is visible to everyone who can read the pull request, so
	// it carries links only when this is set on purpose (a host that may be seen
	// there); empty, it carries none.
	CheckPublicURL string
	Language       string
	// LanguageSet says the operator chose a language (flag or environment). Language
	// is then that one; without a choice it is en for the generated texts, and the
	// web interface leaves the decision to the person and the browser (REQ-715).
	LanguageSet bool
	DistDir     string
	// TLS is the server's own certificate (Let's Encrypt), the alternative to a
	// reverse proxy; off unless a host is named.
	TLS            tlsConfig
	TrustedProxies proxytrust.Set
	Explain        ExplainConfig
	// AIBox seals the keys of AI connections; nil when the server has no key.
	AIBox *secretbox.Box
	// AIProxyURL is the model proxy on loopback; the gardener's runs get it.
	AIProxyURL string
	// AITester tests a connection with one minimal call; nil without one.
	AITester web.AITester
	// GardenLimits are shown to administrators; the gardener itself runs as a command.
	GardenLimits llmusage.Limits
	// Embed configures hybrid search; without a URL it is off.
	Embed embedSettings
	// Mail is how the server sends mail (SMTP or a file mailbox); empty means no
	// mail. Mailer is the sender built from it. PasswordLogin switches on e-mail +
	// password sign-in (it needs mail). REQ-676.
	Mail          mail.Config
	Mailer        mail.Sender
	PasswordLogin bool
}

const (
	envOIDCIssuer       = "GHOSTTREE_OIDC_ISSUER"
	envOIDCClientID     = "GHOSTTREE_OIDC_CLIENT_ID"
	envOIDCClientSecret = "GHOSTTREE_OIDC_CLIENT_SECRET"
	// envOIDCClientSecretFile names a file with the secret, so it can come from a
	// systemd credential instead of the environment.
	envOIDCClientSecretFile = "GHOSTTREE_OIDC_CLIENT_SECRET_FILE"
	envOIDCRedirectURL      = "GHOSTTREE_OIDC_REDIRECT_URL"
	envOIDCName             = "GHOSTTREE_OIDC_NAME"
	envOIDCSignup           = "GHOSTTREE_OIDC_SIGNUP"
	// envEnforceAccess: die Rollen werden durchgesetzt, solange nichts anderes
	// dasteht. Nur der ausdrückliche Wert "0" schaltet in den Log-Modus, in dem
	// innerhalb der Org nur protokolliert wird ("access: would deny"), für
	// Instanzen mit einem einzigen Nutzer. Org-Rand, private Transkripte und
	// Snapshots gelten in beiden Modi.
	envEnforceAccess = "GHOSTTREE_ENFORCE_ACCESS"
	// envPublicURL and envTrustedProxies describe the TLS/proxy boundary; see
	// the section "Running behind TLS or a reverse proxy" in docs/operations.md.
	envPublicURL      = "GHOSTTREE_PUBLIC_URL"
	envCheckPublicURL = "GHOSTTREE_CHECK_PUBLIC_URL"
	envTrustedProxies = "GHOSTTREE_TRUSTED_PROXIES"
	// envGitHubLogin switches the sign-in with GitHub on ("1"); off otherwise
	// (REQ-613 AC-5). It also needs the GitHub App and its callback address.
	envGitHubLogin = "GHOSTTREE_GITHUB_LOGIN"
	// envGitHubLoginWithOIDC additionally allows it where an identity provider is
	// configured; without it the provider is the only way in.
	envGitHubLoginWithOIDC = "GHOSTTREE_GITHUB_LOGIN_WITH_OIDC"
	// envMetricsToken is the bearer token with which a scraper reads /metrics from
	// outside the machine; without it only the machine itself reads them.
	envMetricsToken = "GHOSTTREE_METRICS_TOKEN"
	// envDistDir names a directory with the ctx release archives and
	// checksums.txt; the server then serves /install.sh and /dist/.
	envDistDir = "GHOSTTREE_DIST_DIR"
	// Mail and password sign-in (REQ-676). The SMTP password is read from a file,
	// never from a flag or the environment: both show in the process list or in
	// /proc.
	envSMTPHost         = "GHOSTTREE_SMTP_HOST"
	envSMTPPort         = "GHOSTTREE_SMTP_PORT"
	envSMTPSecurity     = "GHOSTTREE_SMTP_SECURITY"
	envSMTPFrom         = "GHOSTTREE_SMTP_FROM"
	envSMTPUser         = "GHOSTTREE_SMTP_USER"
	envSMTPPasswordFile = "GHOSTTREE_SMTP_PASSWORD_FILE"
	envMailDir          = "GHOSTTREE_MAIL_DIR"
	envPasswordLogin    = "GHOSTTREE_PASSWORD_LOGIN"
	// envLanguage picks the language of the web interface: en (default) or de.
	envLanguage = "GHOSTTREE_LANGUAGE"

	// envSessionText picks whether the server stores the text of transcript
	// chunks (stored, the default) or leaves it to be derived from the stored
	// line (derived).
	envSessionText = "GHOSTTREE_SESSION_TEXT"
)

// indexGapDelay is how long after the index backfill the search for chunks
// without an index row waits, so that it does not compete with the requests
// that follow a start.
var indexGapDelay = 2 * time.Minute

// rawDictDelay is how long after the start the server looks whether the
// database has a dictionary for packing transcript lines.
var rawDictDelay = 90 * time.Second

// webSessionPruneEvery is how often ended browser sessions are removed.
const webSessionPruneEvery = time.Hour

type snapshotRootValues []string

func (v *snapshotRootValues) String() string { return strings.Join(*v, ",") }
func (v *snapshotRootValues) Set(value string) error {
	*v = append(*v, value)
	return nil
}

func cmdServe(args []string, stdout io.Writer) int {
	cfg, err := parseServeConfig(args, stdout)
	if err != nil {
		fmt.Fprintf(stdout, "serve configuration: %v\n", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	st, err := store.OpenRuntimeWithText(cfg.DB, cfg.Writer, cfg.SessionText)
	if err != nil {
		fmt.Fprintf(stdout, "open db: %v\n", err)
		return 1
	}
	defer st.Close()
	// Das Ausführen von Abläufen (REQ-604, Stufe 2) ist ein Schalter und steht
	// aus: erst der Betreiber schaltet es ein.
	if os.Getenv("GHOSTTREE_RUNBOOK_EXEC") == "1" {
		store.SetRunbookExecution(true)
	}
	code := runServer(ctx, st, cfg, stdout, os.Stderr)
	if err := st.Close(); err != nil {
		fmt.Fprintf(stdout, "close store: %v\n", err)
		return 1
	}
	return code
}

func parseServeConfig(args []string, output io.Writer) (serveConfig, error) {
	limits := snapshot.DefaultLimits()
	cfg := serveConfig{SnapshotLimits: limits, Writer: store.DefaultWriterConfig()}
	var roots snapshotRootValues
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(output)
	fs.StringVar(&cfg.DB, "db", "ghosttree.db", "path to the sqlite database")
	fs.StringVar(&cfg.Listen, "listen", "127.0.0.1:8474", "listen address")
	fs.IntVar(&cfg.Writer.MaxOperations, "writer-max-operations", cfg.Writer.MaxOperations, "maximum accepted unfinished writer operations")
	fs.Int64Var(&cfg.Writer.MaxBytes, "writer-max-bytes", cfg.Writer.MaxBytes, "maximum reserved writer payload bytes including active work")
	fs.IntVar(&cfg.Writer.MaxBatch, "writer-max-batch", cfg.Writer.MaxBatch, "maximum contiguous chunk operations per commit")
	fs.IntVar(&cfg.Writer.ReadConnections, "writer-read-connections", cfg.Writer.ReadConnections, "read-only pool connection limit")
	fs.Int64Var(&cfg.SnapshotLimits.MaxEntryPayloadBytes, "snapshot-max-entry-bytes", limits.MaxEntryPayloadBytes, "maximum payload bytes per snapshot entry")
	fs.Int64Var(&cfg.SnapshotLimits.MaxEntriesPerSnapshot, "snapshot-max-entries", limits.MaxEntriesPerSnapshot, "maximum entries per snapshot")
	fs.Int64Var(&cfg.SnapshotLimits.MaxSnapshotPayloadBytes, "snapshot-max-payload-bytes", limits.MaxSnapshotPayloadBytes, "maximum payload bytes per snapshot")
	fs.Int64Var(&cfg.SnapshotLimits.MaxCanonicalHeadBytes, "snapshot-max-head-bytes", limits.MaxCanonicalHeadBytes, "maximum canonical head bytes per snapshot")
	fs.Int64Var(&cfg.SnapshotLimits.MaxSnapshotLogicalBytes, "snapshot-max-logical-bytes", limits.MaxSnapshotLogicalBytes, "maximum logical bytes per snapshot")
	fs.Int64Var(&cfg.SnapshotLimits.MaxSnapshotsPerProject, "snapshot-max-project-count", limits.MaxSnapshotsPerProject, "maximum snapshots per project")
	fs.Int64Var(&cfg.SnapshotLimits.MaxProjectLogicalBytes, "snapshot-max-project-bytes", limits.MaxProjectLogicalBytes, "maximum logical snapshot bytes per project")
	fs.Int64Var(&cfg.SnapshotLimits.MaxSnapshotsPerStore, "snapshot-max-store-count", limits.MaxSnapshotsPerStore, "maximum snapshots in the store")
	fs.Int64Var(&cfg.SnapshotLimits.MaxStoreLogicalBytes, "snapshot-max-store-bytes", limits.MaxStoreLogicalBytes, "maximum logical snapshot bytes in the store")
	fs.StringVar(&cfg.OIDC.Issuer, "oidc-issuer", os.Getenv(envOIDCIssuer), "OIDC issuer URL, e.g. https://id.example.com (env "+envOIDCIssuer+")")
	fs.StringVar(&cfg.OIDC.ClientID, "oidc-client-id", os.Getenv(envOIDCClientID), "OIDC client id (env "+envOIDCClientID+")")
	fs.StringVar(&cfg.OIDC.RedirectURL, "oidc-redirect-url", os.Getenv(envOIDCRedirectURL), "OIDC redirect URL, https://<public host>/ui/login/oidc/callback (env "+envOIDCRedirectURL+")")
	fs.StringVar(&cfg.OIDC.Name, "oidc-name", os.Getenv(envOIDCName), "provider name on the sign-in button, e.g. ZITADEL; empty names no provider (env "+envOIDCName+")")
	fs.StringVar(&cfg.OIDC.Signup, "oidc-signup", os.Getenv(envOIDCSignup), "offer \"Create an account\" on invitation links (OIDC prompt=create): 1 always, 0 never, empty only when the provider lists it (env "+envOIDCSignup+")")
	fs.StringVar(&cfg.PublicURL, "public-url", os.Getenv(envPublicURL), "external base URL, e.g. https://ghosttree.example.com; an https URL makes every cookie Secure (env "+envPublicURL+")")
	fs.StringVar(&cfg.CheckPublicURL, "check-public-url", os.Getenv(envCheckPublicURL), "base URL for the links in the GitHub check run of a pull request; empty writes no links into the check run of a public repository, because it is readable by everyone; the check run \"ghosttree Review\" of a private repository then links with --public-url (env "+envCheckPublicURL+")")
	fs.StringVar(&cfg.DistDir, "dist-dir", os.Getenv(envDistDir), "directory with ctx_<version>_<os>_<arch>.tar.gz archives and checksums.txt; enables /install.sh and /dist/ (env "+envDistDir+")")
	smtpPort := 0
	if v := os.Getenv(envSMTPPort); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return serveConfig{}, fmt.Errorf("%s: %q is not a port number", envSMTPPort, v)
		}
		smtpPort = n
	}
	fs.StringVar(&cfg.Mail.Host, "smtp-host", os.Getenv(envSMTPHost), "SMTP server for sign-in codes and confirmations; empty sends no mail (env "+envSMTPHost+")")
	fs.IntVar(&cfg.Mail.Port, "smtp-port", smtpPort, "SMTP port; default 587 (starttls), 465 (tls) or 25 (none) (env "+envSMTPPort+")")
	fs.StringVar(&cfg.Mail.Security, "smtp-security", os.Getenv(envSMTPSecurity), "starttls (default), tls or none; none only for a relay on this host (env "+envSMTPSecurity+")")
	fs.StringVar(&cfg.Mail.From, "smtp-from", os.Getenv(envSMTPFrom), "sender address of the mails, e.g. ghosttree <noreply@example.com> (env "+envSMTPFrom+")")
	fs.StringVar(&cfg.Mail.User, "smtp-user", os.Getenv(envSMTPUser), "SMTP user (env "+envSMTPUser+")")
	fs.StringVar(&cfg.Mail.PasswordFile, "smtp-password-file", os.Getenv(envSMTPPasswordFile), "file with the SMTP password, one line; there is no flag for the password itself (env "+envSMTPPasswordFile+")")
	fs.StringVar(&cfg.Mail.Dir, "mail-dir", os.Getenv(envMailDir), "write every mail as an .eml file into this directory instead of sending it, for tests and local instances; needs --smtp-from (env "+envMailDir+")")
	fs.BoolVar(&cfg.PasswordLogin, "password-login", os.Getenv(envPasswordLogin) == "1", "offer sign-in with e-mail and password besides the mail code; needs mail (env "+envPasswordLogin+"=1)")
	sessionText := fs.String("session-text", os.Getenv(envSessionText), "text of transcript chunks: stored (default) writes it next to the line, derived leaves it out and reads derive it from the line; see ctx db slim-text (env "+envSessionText+")")
	fs.StringVar(&cfg.Language, "language", os.Getenv(envLanguage), "language of the web interface: en (default) or de (env "+envLanguage+")")
	explainMode := os.Getenv(envExplain)
	if explainMode == "" {
		explainMode = "auto"
	}
	fs.StringVar(&cfg.Explain.Mode, "explain", explainMode, "\"In short\" notes: auto (generate missing ones when a model is configured) or off (env "+envExplain+")")
	fs.StringVar(&cfg.Explain.Model, "explain-model", os.Getenv(envExplainModel), "model for the notes, overriding the provider configuration (env "+envExplainModel+")")
	explainLimits := addLimitFlags(fs, llmusage.JobExplain, "explain-")
	embedFlagSet := addEmbedFlags(fs, true)
	fs.StringVar(&cfg.TLS.Host, "tls-acme-host", os.Getenv(envTLSACMEHost), "DNS name of this server: it then gets its own certificate from Let's Encrypt and answers https on --tls-listen, besides --listen; ports 80 and 443 must be reachable from the internet (env "+envTLSACMEHost+")")
	fs.StringVar(&cfg.TLS.Dir, "tls-acme-dir", os.Getenv(envTLSACMEDir), "directory that keeps the certificate and the account key, default <database directory>/acme (env "+envTLSACMEDir+")")
	fs.StringVar(&cfg.TLS.Email, "tls-acme-email", os.Getenv(envTLSACMEEmail), "contact address for Let's Encrypt notices, optional (env "+envTLSACMEEmail+")")
	fs.StringVar(&cfg.TLS.HTTPSAddr, "tls-listen", ":443", "address of the https listener of the built-in TLS")
	fs.StringVar(&cfg.TLS.HTTPAddr, "tls-http-listen", ":80", "address of the http listener of the built-in TLS (certificate challenge and redirect to https)")
	trusted := fs.String("trusted-proxies", os.Getenv(envTrustedProxies), "comma-separated CIDRs/IPs of reverse proxies whose X-Forwarded-Proto/Host are believed; loopback is always trusted, nothing else by default (env "+envTrustedProxies+")")
	// Das Secret gibt es bewusst nur über die Umgebung: ein Flag stünde in der Prozessliste.
	cfg.OIDC.ClientSecret = os.Getenv(envOIDCClientSecret)
	fs.Var(&roots, "snapshot-root", "project mirror root as PROJECT=ABSOLUTE_PATH; repeatable")
	if err := fs.Parse(args); err != nil {
		return serveConfig{}, err
	}
	if fs.NArg() != 0 {
		return serveConfig{}, fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	secret, err := oidcClientSecret(cfg.OIDC.ClientSecret, os.Getenv(envOIDCClientSecretFile))
	if err != nil {
		return serveConfig{}, err
	}
	cfg.OIDC.ClientSecret = secret
	if err := cfg.OIDC.Validate(); err != nil {
		return serveConfig{}, err
	}
	var mailErr error
	if cfg.Mailer, mailErr = mail.New(cfg.Mail); mailErr != nil {
		return serveConfig{}, fmt.Errorf("mail: %w", mailErr)
	}
	// A link in a mail to someone else's address is built from the configured public
	// address, never from the Host header of whoever asked for the mail.
	if cfg.Mail.Host != "" && cfg.PublicURL == "" {
		return serveConfig{}, fmt.Errorf("--smtp-host needs --public-url (%s): the links in the mails are built from it", envPublicURL)
	}
	if cfg.PasswordLogin && cfg.Mailer == nil {
		return serveConfig{}, fmt.Errorf("--password-login needs mail (--smtp-host or --mail-dir): a password is set and reset through a confirmed address")
	}
	lang, err := web.ParseLanguage(cfg.Language)
	if err != nil {
		return serveConfig{}, fmt.Errorf("--language: %w", err)
	}
	cfg.LanguageSet = strings.TrimSpace(cfg.Language) != ""
	cfg.Language = lang
	if *sessionText == "" {
		*sessionText = store.SessionTextStored
	}
	if cfg.SessionText, err = store.ParseSessionText(*sessionText); err != nil {
		return serveConfig{}, fmt.Errorf("--session-text: %w", err)
	}
	if cfg.Embed, err = embedFlagSet.resolve(); err != nil {
		return serveConfig{}, err
	}
	cfg.Explain.Language = lang
	if cfg.Explain.Limits, err = explainLimits(); err != nil {
		return serveConfig{}, err
	}
	gardenLimits, err := jobLimits(llmusage.JobGarden)
	if err != nil {
		return serveConfig{}, err
	}
	cfg.GardenLimits = gardenLimits
	if cfg.Explain.Mode != "auto" && cfg.Explain.Mode != "off" {
		return serveConfig{}, fmt.Errorf("--explain must be auto or off, got %q", cfg.Explain.Mode)
	}
	if cfg.TLS.enabled() && cfg.TLS.Dir == "" {
		cfg.TLS.Dir = filepath.Join(filepath.Dir(cfg.DB), "acme")
	}
	if err := cfg.TLS.validate(); err != nil {
		return serveConfig{}, err
	}
	if cfg.TLS.enabled() && cfg.PublicURL == "" {
		cfg.PublicURL = "https://" + cfg.TLS.Host
	}
	if cfg.PublicURL != "" {
		u, err := normalizeBaseURL("--public-url", cfg.PublicURL)
		if err != nil {
			return serveConfig{}, err
		}
		cfg.PublicURL = u
	}
	if cfg.TLS.enabled() && cfg.PublicURL != "https://"+cfg.TLS.Host {
		return serveConfig{}, fmt.Errorf("--public-url %s does not match --tls-acme-host %s: the certificate is for that name only", cfg.PublicURL, cfg.TLS.Host)
	}
	if cfg.CheckPublicURL != "" {
		u, err := normalizeBaseURL("--check-public-url", cfg.CheckPublicURL)
		if err != nil {
			return serveConfig{}, err
		}
		cfg.CheckPublicURL = u
	}
	if cfg.DistDir != "" {
		if _, err := web.CheckDistDir(cfg.DistDir); err != nil {
			return serveConfig{}, fmt.Errorf("--dist-dir %q: %w", cfg.DistDir, err)
		}
	}
	proxies, err := proxytrust.Parse(*trusted)
	if err != nil {
		return serveConfig{}, fmt.Errorf("--trusted-proxies: %w", err)
	}
	cfg.TrustedProxies = proxies
	if err := validateSnapshotLimits(cfg.SnapshotLimits); err != nil {
		return serveConfig{}, err
	}
	if cfg.Writer.MaxOperations <= 0 || cfg.Writer.MaxBytes <= 0 || cfg.Writer.MaxBatch <= 0 || cfg.Writer.ReadConnections <= 0 {
		return serveConfig{}, fmt.Errorf("writer limits must be positive finite values")
	}
	if cfg.Writer.MaxBytes < cfg.SnapshotLimits.MaxSnapshotLogicalBytes {
		return serveConfig{}, fmt.Errorf("--writer-max-bytes must be at least --snapshot-max-logical-bytes")
	}
	parsedRoots, err := parseSnapshotRoots(roots)
	if err != nil {
		return serveConfig{}, err
	}
	cfg.SnapshotRoots = parsedRoots
	return cfg, nil
}

func validateSnapshotLimits(limits snapshot.Limits) error {
	values := []struct {
		name  string
		value int64
	}{
		{"snapshot-max-entry-bytes", limits.MaxEntryPayloadBytes},
		{"snapshot-max-entries", limits.MaxEntriesPerSnapshot},
		{"snapshot-max-payload-bytes", limits.MaxSnapshotPayloadBytes},
		{"snapshot-max-head-bytes", limits.MaxCanonicalHeadBytes},
		{"snapshot-max-logical-bytes", limits.MaxSnapshotLogicalBytes},
		{"snapshot-max-project-count", limits.MaxSnapshotsPerProject},
		{"snapshot-max-project-bytes", limits.MaxProjectLogicalBytes},
		{"snapshot-max-store-count", limits.MaxSnapshotsPerStore},
		{"snapshot-max-store-bytes", limits.MaxStoreLogicalBytes},
	}
	for _, value := range values {
		if value.value <= 0 {
			return fmt.Errorf("--%s must be a positive finite value", value.name)
		}
	}
	return nil
}

func parseSnapshotRoots(values []string) (map[string]string, error) {
	roots := make(map[string]string, len(values))
	for _, value := range values {
		project, root, ok := strings.Cut(value, "=")
		project = scope.NormalizeRemote(project)
		if !ok || project == "" || root == "" {
			return nil, fmt.Errorf("--snapshot-root must be PROJECT=ABSOLUTE_PATH")
		}
		if _, duplicate := roots[project]; duplicate {
			return nil, fmt.Errorf("duplicate --snapshot-root project %q", project)
		}
		if !filepath.IsAbs(root) {
			return nil, fmt.Errorf("snapshot root for %q must be absolute", project)
		}
		root = filepath.Clean(root)
		info, err := os.Lstat(root)
		if err != nil {
			return nil, fmt.Errorf("snapshot root for %q: %w", project, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, fmt.Errorf("snapshot root for %q must be a real directory", project)
		}
		roots[project] = root
	}
	return roots, nil
}

func runServer(ctx context.Context, st *store.Store, cfg serveConfig, stdout, stderr io.Writer) int {
	// Open creates missing tables but never alters an existing one, so an
	// out-of-date knowledge table would only surface as puzzling SQL errors
	// once an agent writes. Refuse to serve instead.
	if current, err := store.SchemaCurrent(st.DB()); err != nil {
		fmt.Fprintf(stdout, "cannot inspect schema: %v\n", err)
		return 1
	} else if !current {
		fmt.Fprintf(stdout, "database schema is out of date - run 'ctx upgrade-schema --db %s' first\n", cfg.DB)
		return 1
	}
	if current, err := store.SchemaHasNewTypes(st.DB()); err != nil {
		fmt.Fprintf(stdout, "cannot inspect knowledge types: %v\n", err)
		return 1
	} else if !current {
		fmt.Fprintf(stdout, "database schema is out of date - run 'ctx upgrade-schema --db %s' first\n", cfg.DB)
		return 1
	}
	if err := serveSnapshotSchemaReady(context.Background(), st.DB()); err != nil {
		fmt.Fprintf(stdout, "context snapshot schema is not ready: %v\n", err)
		return 1
	}
	if _, err := st.ApplyStaleness(time.Now(), 90*24*time.Hour); err != nil {
		fmt.Fprintf(stdout, "apply knowledge staleness: %v\n", err)
		return 1
	}
	if err := prepareBootstrapCode(st, cfg.DB, stdout); err != nil {
		fmt.Fprintf(stdout, "bootstrap code: %v\n", err)
		return 1
	}
	if ctx.Err() != nil {
		return 0
	}
	// AI connections (REQ-694): the server key, llm.json as the server
	// connection, and the model proxy on loopback for runs.
	aiCtx, stopAI := context.WithCancel(ctx)
	defer stopAI()
	ai, err := startAI(aiCtx, st, slog.New(slog.NewJSONHandler(stderr, nil)))
	if err != nil {
		fmt.Fprintf(stdout, "ai connections: %v\n", err)
		return 1
	}
	cfg.AIBox, cfg.AIProxyURL = ai.Box, ai.BaseURL
	if ai.Tester != nil {
		cfg.AITester = ai.Tester
	}
	fmt.Fprintf(stdout, "ghosttree %s listening on %s (db %s, ui /ui/)\n", version, cfg.Listen, cfg.DB)
	fmt.Fprintln(stdout, mailStartLine(cfg))
	if accessEnforcedByEnv() {
		slog.New(slog.NewJSONHandler(stderr, nil)).Info("access_mode", "enforce", true, "env", envEnforceAccess)
	} else {
		fmt.Fprintln(stderr, accessLogModeWarning)
		slog.New(slog.NewJSONHandler(stderr, nil)).Warn("access_mode", "enforce", false, "env", envEnforceAccess,
			"note", accessLogModeWarning)
	}
	if note := proxyConfigWarning(cfg); note != "" {
		slog.New(slog.NewJSONHandler(stderr, nil)).Warn("proxy_config", "public_url", cfg.PublicURL, "note", note)
	}
	if cfg.DistDir != "" {
		logger := slog.New(slog.NewJSONHandler(stderr, nil))
		if versions, _ := web.CheckDistDir(cfg.DistDir); len(versions) > 1 {
			logger.Warn("dist_dir", "dir", cfg.DistDir, "versions", versions, "note", "checksums.txt lists several ctx versions; install.sh refuses an ambiguous list, keep one version per directory")
		} else if len(versions) == 0 {
			logger.Warn("dist_dir", "dir", cfg.DistDir, "note", "checksums.txt lists no ctx_<version>_<os>_<arch>.tar.gz archive")
		}
		if cfg.PublicURL == "" {
			logger.Warn("dist_dir", "note", "without "+envPublicURL+" (https) /install.sh is served only to loopback hosts or via a trusted proxy sending X-Forwarded-Proto/Host")
		}
	}
	slog.New(slog.NewJSONHandler(stderr, nil)).Info("writer_config", "max_operations", cfg.Writer.MaxOperations, "max_bytes", cfg.Writer.MaxBytes, "max_batch", cfg.Writer.MaxBatch, "read_connections", cfg.Writer.ReadConnections)
	if a, ok := st.GardenerAccount(); ok {
		slog.New(slog.NewJSONHandler(stderr, nil)).Info("gardener_account", "set", true, "account", a.ID, "name", a.Name)
	} else {
		slog.New(slog.NewJSONHandler(stderr, nil)).Info("gardener_account", "set", false, "note", "nobody may write gardener entries; set the account with: ctx account set-gardener <name> --db <database>")
	}
	// The session search index of chunks written before it existed is caught up
	// in the background, in small resumable steps; serving does not wait for it.
	indexCtx, stopIndex := context.WithCancel(ctx)
	indexDone := make(chan struct{})
	go func() {
		defer close(indexDone)
		logger := slog.New(slog.NewJSONHandler(stderr, nil))
		started := time.Now()
		if err := st.RunIndexBackfill(indexCtx, store.BackfillOptions{}); err != nil {
			if indexCtx.Err() == nil {
				logger.Error("session_index_backfill", "error", err.Error())
			}
			return
		}
		logger.Info("session_index_backfill", "state", "complete", "seconds", int(time.Since(started).Seconds()))
		// Once per start, after serving has settled: chunks without an index
		// row below the highest indexed one, which the cheap check at
		// startup cannot see.
		select {
		case <-indexCtx.Done():
			return
		case <-time.After(indexGapDelay):
		}
		started = time.Now()
		rep, err := st.RepairIndexGaps(indexCtx, store.IndexGapOptions{})
		if err != nil {
			if indexCtx.Err() == nil {
				logger.Error("session_index_gaps", "error", err.Error())
			}
			return
		}
		logger.Info("session_index_gaps", "checked", rep.Checked, "missing", rep.Missing, "sessions", rep.Sessions, "repaired", rep.Repaired, "seconds", int(time.Since(started).Seconds()))
	}()
	// Browser sessions that ended are removed at the start and then every hour,
	// so the table stays small without a sign-in having to happen.
	pruneDone := make(chan struct{})
	go func() {
		defer close(pruneDone)
		t := time.NewTicker(webSessionPruneEvery)
		defer t.Stop()
		for {
			if err := st.PruneWebSessions(); err != nil && indexCtx.Err() == nil {
				slog.New(slog.NewJSONHandler(stderr, nil)).Warn("web_session_prune", "error", err.Error())
			}
			select {
			case <-indexCtx.Done():
				return
			case <-t.C:
			}
		}
	}()
	// Transcript lines are packed with a dictionary learned from the database
	// itself (REQ-622). A database without one learns it once, a little after
	// the start; until then lines are packed without one. The sample is read
	// through the reader, the writer only stores the one row.
	dictDone := make(chan struct{})
	go func() {
		defer close(dictDone)
		select {
		case <-indexCtx.Done():
			return
		case <-time.After(rawDictDelay):
		}
		info, trained, err := store.EnsureRawDict(indexCtx, st)
		logger := slog.New(slog.NewJSONHandler(stderr, nil))
		switch {
		case err != nil && indexCtx.Err() == nil:
			logger.Error("raw_dictionary", "error", err.Error())
		case trained:
			logger.Info("raw_dictionary", "version", info.Version, "bytes", info.Bytes, "sample_lines", info.SampleLines)
		}
	}()
	// Hybrid search and the background job that feeds it are only started with an
	// embedding server configured. The job begins late and works in small, paused
	// steps in a goroutine of its own, so serving does not wait for it either.
	embedCtx, stopEmbed := context.WithCancel(ctx)
	waitEmbed := startEmbedding(embedCtx, st, cfg.Embed, slog.New(slog.NewJSONHandler(stderr, nil)))
	mirrorCtx, stopMirror := context.WithCancel(ctx)
	mirrorApp := forge.NewGitHubApp(forge.AppConfigFromOS())
	waitMirror := startOrgMirror(mirrorCtx, st, mirrorApp, mirrorApp.Configured(), slog.New(slog.NewJSONHandler(stderr, nil)))
	judgeCtx, stopJudge := context.WithCancel(ctx)
	waitJudge := startUsageJudge(judgeCtx, st, slog.New(slog.NewJSONHandler(stderr, nil)))
	workflowCtx, stopWorkflows := context.WithCancel(ctx)
	waitWorkflows := startWorkflows(workflowCtx, st, slog.New(slog.NewJSONHandler(stderr, nil)), ai, cfg.CheckPublicURL, cfg.PublicURL)
	handler := buildServerHandler(st, cfg, stderr)
	var acme *acmeServers
	if cfg.TLS.enabled() {
		if acme, err = newACMEServers(cfg.TLS, handler); err == nil {
			fmt.Fprintf(stdout, "built-in TLS for %s: https on %s, http on %s (certificate challenge, redirect), certificates in %s\n", cfg.TLS.Host, cfg.TLS.HTTPSAddr, cfg.TLS.HTTPAddr, cfg.TLS.Dir)
		}
	}
	if err == nil {
		err = serveAllUntilCanceled(ctx, newHTTPServer(cfg.Listen, handler), acme)
	}
	stopWorkflows()
	waitWorkflows()
	stopAI()
	ai.Wait()
	stopJudge()
	waitJudge()
	stopMirror()
	waitMirror()
	stopEmbed()
	waitEmbed()
	stopIndex()
	<-indexDone
	<-dictDone
	<-pruneDone
	if err != nil {
		fmt.Fprintf(stdout, "serve: %v\n", err)
		return 1
	}
	return 0
}

// mailStartLine tells the operator which way mail takes at this start, and what
// is switched off when there is none.
func mailStartLine(cfg serveConfig) string {
	if cfg.Mailer == nil {
		return "mail: off (no sign-in by email, no confirmation of addresses; ways back in: login link from an owner, ctx web; set --smtp-host or --mail-dir)"
	}
	line := "mail: " + cfg.Mailer.Mode() + ", from " + cfg.Mail.From
	if cfg.PasswordLogin {
		line += "; sign-in with email and password: on"
	}
	return line
}

// accessEnforcedByEnv: Durchsetzen ist der Standard; nur "0" nimmt es zurück.
func accessEnforcedByEnv() bool { return strings.TrimSpace(os.Getenv(envEnforceAccess)) != "0" }

const accessLogModeWarning = "WARNING: GHOSTTREE_ENFORCE_ACCESS=0: roles inside an organization are only logged (\"access: would deny\"), " +
	"not enforced. Only use this on a server with a single user. Organization borders, private transcripts and snapshots are enforced anyway."

// minMetricsToken is the shortest token that counts: a short one is guessed.
const minMetricsToken = 16

func buildServerHandler(st *store.Store, cfg serveConfig, stderr io.Writer) http.Handler {
	root := http.NewServeMux()
	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	options := []server.Option{
		server.WithContextSnapshotLimits(cfg.SnapshotLimits),
		server.WithLogger(logger),
		server.WithBuildVersion(version),
		server.WithRepoHref(web.RepoHref),
		server.WithTrustedProxies(cfg.TrustedProxies),
		server.WithAIProxy(cfg.AIProxyURL),
	}
	if forge.NewGitHubApp(forge.AppConfigFromOS()).Configured() {
		options = append(options, server.WithCapabilities("github_app"))
	}
	if cfg.PublicURL != "" {
		options = append(options, server.WithPublicURL(cfg.PublicURL))
	}
	if token := strings.TrimSpace(os.Getenv(envMetricsToken)); token != "" {
		if len(token) < minMetricsToken {
			logger.Warn("metrics_token", "note", envMetricsToken+" is shorter than 16 characters and is ignored; /metrics stays for this machine only")
		} else {
			options = append(options, server.WithMetricsToken(token))
		}
	}
	if len(cfg.SnapshotRoots) > 0 {
		options = append(options, server.WithSnapshotMirror(&rootedSnapshotMirror{source: st, roots: cfg.SnapshotRoots}))
	}
	st.SetAccessMode(store.AccessMode{Enforce: accessEnforcedByEnv(), Logger: logger})
	apiHandler := server.New(st, options...)
	root.Handle("/api/", apiHandler)
	root.Handle("/metrics", apiHandler)
	webOptions := []web.Option{web.WithBootstrapFile(bootstrapCodePath(cfg.DB)), web.WithTrustedProxies(cfg.TrustedProxies), web.WithLogger(logger)}
	if cfg.PublicURL != "" {
		webOptions = append(webOptions, web.WithPublicURL(cfg.PublicURL))
	}
	if cfg.DistDir != "" {
		webOptions = append(webOptions, web.WithDistDir(cfg.DistDir))
	}
	if cfg.OIDC.Enabled() {
		webOptions = append(webOptions, web.WithOIDC(cfg.OIDC))
	}
	if cfg.Mailer != nil {
		webOptions = append(webOptions, web.WithMail(cfg.Mailer), web.WithPasswordLogin(cfg.PasswordLogin))
	}
	webOptions = append(webOptions, web.WithLanguage(serverLanguage(cfg)), web.WithAvatarCache(filepath.Join(filepath.Dir(cfg.DB), "avatars")), web.WithBuildVersion(version))
	explainCfg := cfg.Explain
	explainCfg.Language = cfg.Language
	webOptions = append(webOptions, web.WithExplainer(newExplainer(st, explainCfg, logger)))
	webOptions = append(webOptions, web.WithGardenLimits(cfg.GardenLimits))
	webOptions = append(webOptions, web.WithAIConnections(cfg.AIBox), web.WithAITester(cfg.AITester))
	// Automatic approvals of the gardener (REQ-624), for the namespaces whose
	// owners switched rules on. They run in the server because they act through
	// the same plans as the review page; the loop lives as long as the process.
	webOptions = append(webOptions, web.WithGardenAuto(context.Background(), 10*time.Minute, slog.New(slog.NewJSONHandler(stderr, nil))))
	// Die GitHub-App hat Vorrang, sobald sie eingerichtet ist; ohne sie bleibt die
	// OAuth-App der Rückfall. Der Webhook der App antwortet nur mit gültiger Signatur.
	ghApp := forge.NewGitHubApp(forge.AppConfigFromOS())
	webOptions = append(webOptions, web.WithSourceProver(forge.Prefer(ghApp, forge.NewGitHub(forge.ConfigFromOS()))))
	webOptions = append(webOptions, web.WithGitHubLogin(strings.TrimSpace(os.Getenv(envGitHubLogin)) == "1"), web.WithGitHubLoginAlongsideOIDC(strings.TrimSpace(os.Getenv(envGitHubLoginWithOIDC)) == "1"))
	if ghApp.WebhookConfigured() {
		// Finished checks and member changes (REQ-613). Both only record: a green
		// check is a suggestion for a reviewer, the member list only feeds the
		// comparison an owner reads; neither meets a criterion or changes a role.
		ghApp.SetCISync(func(ev forge.CIEvent) error {
			_, err := st.RecordCIResult(ev.InstallationID, ev.Remote, store.CIResult{HeadSHA: ev.HeadSHA, Name: ev.Name, Conclusion: ev.Conclusion, ExternalID: ev.ID, Kind: ev.Kind, AppID: ev.AppID})
			return err
		})
		ghApp.SetMemberSync(func(ev forge.MemberEvent) error {
			return st.ApplyGitHubMemberEvent(ev.InstallationID, ev.Org, ev.Action, store.GitHubMember{ID: ev.ID, Login: ev.Login})
		})
		root.Handle("/api/github/webhook", ghApp.WebhookHandlerWithVisibility(func(installationID int64, add, remove []string) error {
			_, err := st.SyncInstallationRepos(installationID, add, remove)
			return err
		}, lastenheftWebhook(st, ghApp, cfg.CheckPublicURL, logger), func(installationID int64, from, to string) error {
			_, err := st.RenameInstallationRepo(installationID, from, to)
			return err
		}, func(remote string, private bool) error {
			// Ein Repo, das öffentlich wird, verliert sofort, was ghosttree nur für
			// private Repos auf GitHub schreibt (KN-4509).
			if private {
				return st.SetRepoVisibility([]string{remote}, nil)
			}
			return st.SetRepoVisibility(nil, []string{remote})
		}, func(err error) { logger.Error("github_webhook", "error", err.Error()) }))
	}
	root.Handle("/", web.New(st, webOptions...))
	return root
}

func bootstrapCodePath(db string) string {
	return filepath.Join(filepath.Dir(db), "bootstrap-code")
}

// prepareBootstrapCode legt auf einer leeren Instanz einen Bootstrap-Code an
// und schreibt ihn in <Datenverzeichnis>/bootstrap-code (0600). Der Pfad wird
// einmal gemeldet, der Code nie. Auf einer Instanz mit Konten bleibt keine
// alte Datei liegen.
func prepareBootstrapCode(st *store.Store, db string, stdout io.Writer) error {
	path := bootstrapCodePath(db)
	code, ok, err := st.EnsureBootstrapCode()
	if err != nil {
		return err
	}
	if !ok {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := privatefile.Write(path, []byte(code+"\n")); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "empty instance: one-time bootstrap code written to %s (valid %s); present it on the sign-in page to create the first account\n", path, store.BootstrapCodeTTL)
	return nil
}

type rootedSnapshotMirror struct {
	source any
	roots  map[string]string
}

func (m *rootedSnapshotMirror) Rebuild(ctx context.Context, project string) error {
	root, ok := m.roots[scope.NormalizeRemote(project)]
	if !ok {
		return nil
	}
	lister, ok := m.source.(snapshotmirror.SnapshotLister)
	if !ok {
		return fmt.Errorf("snapshot store does not support listing snapshots")
	}
	return snapshotmirror.Rebuild(ctx, lister, root, scope.NormalizeRemote(project))
}

func serveSnapshotSchemaReady(ctx context.Context, db *sql.DB) error {
	current, err := store.ContextSnapshotSchemaCurrent(db)
	if err != nil {
		return err
	}
	if !current {
		return fmt.Errorf("database schema is out of date")
	}
	return store.ProbeContextSnapshotSchema(ctx, db)
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
}

// proxyConfigWarning nennt das Problem, wenn eine öffentliche URL (also ein
// Proxy davor) gesetzt ist, aber kein vertrauenswürdiger Proxy: dann haben alle
// Clients die Adresse des Proxys, und die Grenzen je Adresse (Einladungsseite,
// Geräte-Login) gelten für alle zusammen.
func proxyConfigWarning(cfg serveConfig) string {
	if cfg.PublicURL == "" || cfg.TrustedProxies.Configured() {
		return ""
	}
	return envPublicURL + " is set but " + envTrustedProxies + " is empty: behind a reverse proxy every client shares the proxy address, so the per-address limits (join page, device logins) apply to all clients together"
}

// lastenheftWebhook ist der Empfänger der pull_request-Ereignisse mit dem Check-Run
// „Lastenheft“ (lastenheft.go). Dazu läuft eine Schleife, die geänderten Stand
// nachträgt, solange der Prozess lebt.
func lastenheftWebhook(st *store.Store, ghApp *forge.GitHubApp, publicURL string, logger *slog.Logger) forge.PullSync {
	lh := newLastenheftPublisher(st, ghApp, publicURL, func(err error) { logger.Error("github_check_run", "error", err.Error()) }).withSectionWriter(ghApp)
	go lh.loop(context.Background(), lastenheftSweepEvery)
	hook, _ := pullWebhookWith(st, ghApp, lh, func(err error) { logger.Error("github_pull_commits", "error", err.Error()) })
	return hook
}

// normalizeBaseURL prüft eine Basisadresse (Schema, Host, Port, kein Pfad) und gibt
// sie ohne Standardport zurück.
func normalizeBaseURL(flagName, raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%s must be http(s)://host[:port] without path, got %q", flagName, raw)
	}
	if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	if !web.ValidPublicHost(u.Host) {
		return "", fmt.Errorf("%s host %q has characters outside letters, digits, . : [ ] -", flagName, u.Host)
	}
	return u.Scheme + "://" + u.Host, nil
}

// serverLanguage is the language the operator set for the web interface, "" when
// none: then every person's own choice and the browser decide.
func serverLanguage(cfg serveConfig) string {
	if !cfg.LanguageSet {
		return ""
	}
	return cfg.Language
}
