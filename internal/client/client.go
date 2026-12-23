// Package client talks to a ghosttree server over the REST API.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/activation"
	"github.com/Deadweight-Labs/ghosttree/internal/config"
	"github.com/Deadweight-Labs/ghosttree/internal/deliverylog"
	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	"github.com/Deadweight-Labs/ghosttree/internal/ghost"
	"github.com/Deadweight-Labs/ghosttree/internal/gitanchor"
	"github.com/Deadweight-Labs/ghosttree/internal/humantask"
	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	"github.com/Deadweight-Labs/ghosttree/internal/pain"
	"github.com/Deadweight-Labs/ghosttree/internal/profile"
	"github.com/Deadweight-Labs/ghosttree/internal/redact"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/snapshot"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/termsafe"
	"github.com/Deadweight-Labs/ghosttree/internal/version"
)

// ClientVersion is the version of this ctx binary; main sets it. Every request
// carries it so the server can tell the briefing when this client is old.
var ClientVersion string

// TerminalPerson says that this process runs for a person typing in a
// terminal, not inside an agent (main decides it once). Every client of the
// process then marks its writes with actor.ViaHeader; the server takes it as a
// self-report (REQ-620).
var TerminalPerson bool

type Client struct {
	cfg  config.Config
	http *http.Client
	// anchor ermittelt den Git-Anker für schreibende Aufrufe (SetAnchorSource).
	anchor func() gitanchor.Anchor
	// originSession ist die Session, die beim Schreiben mitgeht (SetOriginSession).
	originSession string
	// readOnly refuses every request that is not a read (SetReadOnly).
	readOnly bool
	// readRetries is how often a read is repeated when the server is not there
	// (SetReadRetries).
	readRetries int
}

// ErrReadOnly answers a write of a client that only reads: GHOSTTREE_HOOKS=off
// keeps a test run's agents from writing to a real server (REQ-623).
var ErrReadOnly = errors.New("GHOSTTREE_HOOKS=off: this session only reads; nothing was written")

// SetReadOnly makes the client refuse every request but GET and HEAD before it
// leaves the machine.
func (c *Client) SetReadOnly() { c.readOnly = true }

type SearchResult struct {
	Knowledge []store.Knowledge         `json:"knowledge"`
	Sessions  []store.SessionHit        `json:"sessions"`
	Requests  []requestdomain.SearchHit `json:"requests"`
	// Die folgenden kommen nur aus einer Suchzeile mit Qualifiern (REQ-600).
	Pains    []pain.Pain          `json:"pains,omitempty"`
	Ideas    []idea.Idea          `json:"ideas,omitempty"`
	Features []feature.Feature    `json:"features,omitempty"`
	Criteria []store.CriterionHit `json:"criteria,omitempty"`
	Tasks    []humantask.Task     `json:"tasks,omitempty"`
	Files    []store.GhostFile    `json:"files,omitempty"`
	Messages []store.MessageHit   `json:"messages,omitempty"`
	// Query ist die Suchzeile, wie der Server sie gelesen hat.
	Query string `json:"query,omitempty"`
	// Unavailable nennt die Bereiche, die ausfielen; die übrigen sind vollständig.
	Unavailable []store.SearchGap `json:"unavailable,omitempty"`
}

type APIError struct {
	Status            int            `json:"-"`
	Code              string         `json:"code"`
	Message           string         `json:"message"`
	Resolution        string         `json:"resolution"`
	Details           map[string]any `json:"details,omitempty"`
	Retryable         bool           `json:"retryable"`
	RetryAfterSeconds int            `json:"retry_after_seconds,omitempty"`
}

type ConflictError struct {
	HeadRevision int    `json:"head_revision"`
	Person       string `json:"person"`
	At           string `json:"at"`
	Message      string `json:"message"`
}

func (e *ConflictError) Error() string {
	return termsafe.Strip(fmt.Sprintf("revision conflict: head is %d by %s at %s", e.HeadRevision, e.Person, e.At))
}

// HTTPStatus ist der Statuscode der Antwort.
func (e *APIError) HTTPStatus() int { return e.Status }

func (e *APIError) Error() string {
	return termsafe.Strip(fmt.Sprintf("HTTP %d: %s: %s", e.Status, e.Code, e.Message))
}

// StatusError ist eine Fehlerantwort ohne strukturierten APIError-Körper.
type StatusError struct {
	Method string
	Path   string
	Status int
	Body   string
}

// HTTPStatus ist der Statuscode der Antwort.
func (e *StatusError) HTTPStatus() int { return e.Status }

func (e *StatusError) Error() string {
	if !isHTML(e.Body) {
		return termsafe.Strip(fmt.Sprintf("%s %s: %d: %s", e.Method, e.Path, e.Status, e.Body))
	}
	// An error page comes from a proxy in front of the server, not from the
	// server: the reader is an agent, and the markup tells it nothing.
	msg := fmt.Sprintf("%s %s: %d %s", e.Method, e.Path, e.Status, http.StatusText(e.Status))
	if !unavailable(e.Status) {
		return msg + " (an HTML error page from a proxy, not an answer of the server)"
	}
	msg += ": the server is not answering behind its proxy, usually because it restarts. Try again in a few seconds."
	if e.Method != http.MethodGet && e.Method != http.MethodHead {
		msg += " Whether this write arrived is not known; read the state before you repeat it."
	}
	return msg
}

func isHTML(body string) bool {
	head := strings.ToLower(strings.TrimSpace(body))
	if len(head) > 200 {
		head = head[:200]
	}
	return strings.HasPrefix(head, "<!doctype html") || strings.HasPrefix(head, "<html") || strings.Contains(head, "<head>")
}

// unavailable are the answers of a proxy whose server is not there.
func unavailable(status int) bool {
	return status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

// SetReadRetries makes the client repeat a read up to n times when the server
// is not there or busy: the connection fails, a proxy answers 502, 503 or 504, or
// the server answers search_busy (an answer with a JSON body counts as well; a
// Retry-After of up to three seconds lengthens the pause). A
// restart of the server takes a few seconds, and an agent that reads during
// them otherwise gets an error it can only answer by calling again. Writes are
// never repeated, whether one arrived is not known; the one exception is a
// request creation that carries an idempotency key, which the server answers
// with the request the first try made. A hook leaves this off,
// because it must not make a person wait.
func (c *Client) SetReadRetries(n int) { c.readRetries = n }

// defaultReadRetries is what New gives every client: how often a read is
// repeated by the commands a person or a script runs (REQ-436 AC-6). main sets
// it once, before any client exists, and leaves it at 0 for what must not make
// anybody wait (hooks, the collector, the terminal interface, diagnosis).
// NewWithTimeout, which hooks use, never takes it.
var defaultReadRetries int

// SetDefaultReadRetries sets the repetitions New gives a client. Call it once
// at the start of the process.
func SetDefaultReadRetries(n int) { defaultReadRetries = n }

// readRetryWait is the pause before the n-th repetition (from 0).
var readRetryWait = func(n int) time.Duration { return time.Duration(n+1) * 700 * time.Millisecond }

// maxRetryAfter caps the pause a server asks for with Retry-After: the call of an
// agent must not sleep for as long as a server is willing to be asked again.
const maxRetryAfter = 3 * time.Second

// retryPause is the pause before the n-th repetition: the usual backoff, or the
// Retry-After of the server when that is longer, up to maxRetryAfter.
func retryPause(err error, n int) time.Duration {
	d := readRetryWait(n)
	var ae *APIError
	if errors.As(err, &ae) && ae.RetryAfterSeconds > 0 {
		if asked := min(time.Duration(ae.RetryAfterSeconds)*time.Second, maxRetryAfter); asked > d {
			d = asked
		}
	}
	return d
}

// worthRepeating says whether a failed read may succeed a moment later.
func worthRepeating(err error) bool {
	var se *StatusError
	if errors.As(err, &se) {
		return unavailable(se.Status)
	}
	// An answer with a JSON body is an APIError, not a StatusError: a server that
	// is busy (search_busy, writer_busy) or a proxy that passes on its 502, 503
	// or 504 says "not now", whatever the body looks like.
	var ae *APIError
	if errors.As(err, &ae) {
		return unavailable(ae.Status) || ae.Code == "search_busy"
	}
	// A resolver that did not answer in time or is momentarily out of order
	// (a timeout, a temporary failure) is a short outage, and the budget of
	// the call is not spent. A name that does not exist is an answer.
	var de *net.DNSError
	if errors.As(err, &de) {
		return !de.IsNotFound
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		// A timeout already cost the whole budget of the call.
		return !ue.Timeout() && !errors.Is(err, context.Canceled)
	}
	return false
}

// IsRouteMissing sagt, ob der Server die Route gar nicht kennt. Das tut ein
// älterer Server: der Router antwortet mit 404 und Klartext oder mit 405. Ein
// 404 mit JSON-Körper ist dagegen eine echte Antwort des Handlers ("Ziel
// nicht gefunden") und zählt nicht.
func IsRouteMissing(err error) bool {
	var se *StatusError
	if !errors.As(err, &se) {
		return false
	}
	switch se.Status {
	case http.StatusMethodNotAllowed:
		return true
	case http.StatusNotFound:
		return !strings.HasPrefix(se.Body, "{")
	}
	return false
}

func New(cfg config.Config) *Client {
	return &Client{cfg: cfg, http: &http.Client{Timeout: 30 * time.Second, CheckRedirect: noDowngrade}, readRetries: defaultReadRetries}
}

// NewWithTimeout is for callers that sit in front of a person waiting. The
// relevance hook runs between pressing enter and the model seeing the prompt, so
// a server that is merely slow has to look the same as one that is absent.
func NewWithTimeout(cfg config.Config, d time.Duration) *Client {
	return &Client{cfg: cfg, http: &http.Client{Timeout: d, CheckRedirect: noDowngrade}}
}

// Relevant returns knowledge the text gives a reason to deliver. An empty
// result is the usual answer. The session is the harness session id: the server
// remembers per session what it delivered and does not deliver it again, and
// counts what the start-up briefing carried (Bootstrap takes the same id).
// Without one, every call is the first of its session.
func (c *Client) Relevant(text string, ax scope.Axes, limit int, session string) (string, error) {
	d, err := c.RelevantDelivered(text, ax, limit, session)
	return d.Text, err
}

// RelevantDelivered is Relevant that also returns how the server says the
// answer divides into entries.
func (c *Client) RelevantDelivered(text string, ax scope.Axes, limit int, session string) (Delivered, error) {
	q := axesQuery(ax)
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if session != "" {
		q.Set("session", session)
	}
	text = ForServer(text)
	// The text goes in the body, not in the address: a prompt may hold what
	// nobody should find in a proxy's access log.
	var d Delivered
	err := c.do("POST", "/api/context/relevant", q, map[string]string{"q": text}, &d)
	if IsRouteMissing(err) {
		// An older server knows only the GET form. The text is redacted and cut
		// here as well.
		q.Set("q", text)
		d = Delivered{}
		err = c.do("GET", "/api/context/relevant", q, nil, &d)
	}
	return d, err
}

// maxPromptBytes is the most of a prompt or command that leaves the machine to
// ask for context: what the question needs is the first part.
const maxPromptBytes = 8000

// ForServer makes text typed by a person or an agent (a prompt, a shell
// command) fit to send: secrets blacked out as the collector does before an
// upload, and cut to a length the question needs.
func ForServer(s string) string {
	s = redact.Redact(s)
	if len(s) > maxPromptBytes {
		s = strings.ToValidUTF8(s[:maxPromptBytes], "")
	}
	return s
}

func (c *Client) Machine() string { return c.cfg.Machine }

// ServerURL is the server's base address, the root of the web addresses that
// cards and links carry (REQ-603). It is the address the client talks to; a
// token never belongs to it.
func (c *Client) ServerURL() string { return c.cfg.ServerURL }

func (c *Client) WhoAmI() (store.Principal, error) {
	var principal store.Principal
	err := c.do("GET", "/api/whoami", nil, nil, &principal)
	return principal, err
}

// WebLogin asks the server for a one-time sign-in code for the web interface,
// for the account and machine of this client's token (ctx web).
func (c *Client) WebLogin() (code string, expiresIn int, err error) {
	var out struct {
		Code      string `json:"code"`
		ExpiresIn int    `json:"expires_in"`
	}
	if err := c.do("POST", "/api/auth/web-login", nil, struct{}{}, &out); err != nil {
		return "", 0, err
	}
	return out.Code, out.ExpiresIn, nil
}

// do performs a request; out may be a *string to capture a raw text body.
func (c *Client) do(method, path string, query url.Values, in, out any) error {
	return c.doContext(context.Background(), method, path, query, in, out)
}

func (c *Client) doContext(ctx context.Context, method, path string, query url.Values, in, out any) error {
	return c.doRepeating(ctx, method == http.MethodGet || method == http.MethodHead, method, path, query, in, out)
}

// doRepeating is doContext with the decision whether the call may be repeated
// made by the caller: a read always may, a write only when repeating it cannot
// do harm because the server recognises it (a request creation with an
// idempotency key). A write without such a key is never repeated, because
// after a failure nobody knows whether it arrived.
func (c *Client) doRepeating(ctx context.Context, repeatable bool, method, path string, query url.Values, in, out any) error {
	err := c.doOnce(ctx, method, path, query, in, out)
	if !repeatable {
		return err
	}
	for n := 0; n < c.readRetries && err != nil && worthRepeating(err); n++ {
		select {
		case <-ctx.Done():
			return err
		case <-time.After(retryPause(err, n)):
		}
		err = c.doOnce(ctx, method, path, query, in, out)
	}
	return err
}

func (c *Client) doOnce(ctx context.Context, method, path string, query url.Values, in, out any) error {
	if c.readOnly && method != http.MethodGet && method != http.MethodHead && path != "/api/context/relevant" {
		return ErrReadOnly
	}
	if err := c.checkServerURL(); err != nil {
		return err
	}
	u := strings.TrimSuffix(c.cfg.ServerURL, "/") + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	}
	c.setAnchor(req, method, path)
	if ClientVersion != "" {
		req.Header.Set("X-Ctx-Version", ClientVersion)
		req.Header.Set("X-Ctx-Protocol", strconv.Itoa(version.Protocol))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > maxResponseBytes {
		return fmt.Errorf("the answer of %s is over %d MB; the client stops reading it", path, maxResponseBytes>>20)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if resp.StatusCode == http.StatusConflict {
			var fields map[string]json.RawMessage
			if json.Unmarshal(raw, &fields) == nil {
				if _, legacyDocumentConflict := fields["head_revision"]; legacyDocumentConflict {
					var conflict ConflictError
					if json.Unmarshal(raw, &conflict) == nil {
						return &conflict
					}
				}
			}
		}
		if strings.HasPrefix(path, "/api/context-snapshots") {
			var rule snapshot.RuleError
			if json.Unmarshal(raw, &rule) == nil && rule.Code != "" {
				if rule.ExistingDigest == "" {
					rule.ExistingDigest, _ = rule.Details["existing_digest"].(string)
				}
				if rule.RequestedDigest == "" {
					rule.RequestedDigest, _ = rule.Details["requested_digest"].(string)
				}
				return &rule
			}
		}
		var apiErr APIError
		if json.Unmarshal(raw, &apiErr) == nil && apiErr.Code != "" {
			apiErr.Status = resp.StatusCode
			apiErr.RetryAfterSeconds = 0
			if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && seconds > 0 {
				apiErr.RetryAfterSeconds = seconds
			}
			return &apiErr
		}
		return &StatusError{Method: method, Path: path, Status: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	}
	switch o := out.(type) {
	case nil:
		return nil
	case *string:
		*o = string(raw)
		return nil
	case *Delivered:
		o.Text = string(raw)
		o.Parts = deliverylog.ParseHeader(resp.Header.Get(deliverylog.HeaderName))
		return nil
	default:
		return json.Unmarshal(raw, out)
	}
}

func (c *Client) CreateDocument(d store.Document, body, message string) (store.Document, error) {
	in := struct {
		store.Document
		Body    string `json:"body"`
		Message string `json:"message"`
	}{Document: d, Body: body, Message: message}
	var out store.Document
	err := c.do("POST", "/api/documents", nil, in, &out)
	return out, err
}

func (c *Client) Documents(project, kind string, includeArchived bool) ([]store.Document, error) {
	q := url.Values{"project": {project}}
	if kind != "" {
		q.Set("kind", kind)
	}
	if includeArchived {
		q.Set("include_archived", "1")
	}
	var out []store.Document
	err := c.do("GET", "/api/documents", q, nil, &out)
	return out, err
}

// SearchDocuments finds the active documents whose title, slug or text match the
// query, best first; the ones that only the meaning of the query found carry
// match "semantic". An empty project searches every project the account may read.
func (c *Client) SearchDocuments(project, query, kind string, limit int) ([]store.Document, error) {
	q := url.Values{"q": {query}}
	if project != "" {
		q.Set("project", project)
	}
	if kind != "" {
		q.Set("kind", kind)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out []store.Document
	err := c.do("GET", "/api/documents", q, nil, &out)
	return out, err
}

func (c *Client) Document(id int64) (store.Document, error) {
	var out store.Document
	err := c.do("GET", "/api/documents/"+strconv.FormatInt(id, 10), nil, nil, &out)
	return out, err
}

func (c *Client) PatchDocument(id int64, patch map[string]string) (store.Document, error) {
	var out store.Document
	err := c.do("PATCH", "/api/documents/"+strconv.FormatInt(id, 10), nil, patch, &out)
	return out, err
}

func (c *Client) PushDocumentRevision(id int64, base int, body, message string) (store.Document, error) {
	in := map[string]any{"base_revision": base, "body": body, "message": message}
	var out store.Document
	err := c.do("PUT", "/api/documents/"+strconv.FormatInt(id, 10)+"/revisions", nil, in, &out)
	return out, err
}

func (c *Client) DocumentRevisions(id int64) ([]store.DocumentRevision, error) {
	var out []store.DocumentRevision
	err := c.do("GET", "/api/documents/"+strconv.FormatInt(id, 10)+"/revisions", nil, nil, &out)
	return out, err
}

func (c *Client) DocumentRevision(id int64, revision int) (store.DocumentRevision, error) {
	var out store.DocumentRevision
	path := "/api/documents/" + strconv.FormatInt(id, 10) + "/revisions/" + strconv.Itoa(revision)
	err := c.do("GET", path, nil, nil, &out)
	return out, err
}

func axesQuery(ax scope.Axes) url.Values {
	q := url.Values{}
	if ax.Project != "" {
		q.Set("project", ax.Project)
	}
	if ax.Branch != "" {
		q.Set("branch", ax.Branch)
	}
	if ax.Machine != "" {
		q.Set("machine", ax.Machine)
	}
	// Repeated rather than joined: a branch name may contain anything a ref
	// allows, and inventing a separator is inventing a way to split wrongly.
	for _, ancestor := range ax.Lineage {
		q.Add("lineage", ancestor)
	}
	if ax.AnyBranch {
		q.Set("any_branch", "1")
	}
	return q
}

func (c *Client) Health() error {
	var res struct {
		OK bool `json:"ok"`
	}
	if err := c.do("GET", "/api/health", nil, nil, &res); err != nil {
		return err
	}
	if !res.OK {
		return fmt.Errorf("server reported not ok")
	}
	return nil
}

// Version reads GET /api/version. A server that predates the route answers 404
// or 401; that comes back as the error, and callers treat it as "unknown".
func (c *Client) Version() (version.Info, error) {
	var res version.Info
	err := c.do("GET", "/api/version", nil, nil, &res)
	return res, err
}

func (c *Client) UpsertSession(s store.Session) (int64, error) {
	var res struct {
		ID int64 `json:"id"`
	}
	err := c.do("POST", "/api/sessions", nil, s, &res)
	return res.ID, err
}

func (c *Client) AppendChunks(id int64, chunks []store.Chunk) error {
	return c.AppendChunksRef(store.SessionRef{ID: id}, chunks)
}

// UpsertSessionRef legt die Session an und liefert, wie der Server sie
// anspricht: Mitglieder bekommen Nummer und Adresse, Gäste nur die Adresse.
func (c *Client) UpsertSessionRef(s store.Session) (store.SessionRef, error) {
	var ref store.SessionRef
	// refs=public_id sagt dem Server, dass dieser Client ohne Nummer auskommt.
	err := c.do("POST", "/api/sessions", url.Values{"refs": {"public_id"}}, s, &ref)
	return ref, err
}

// AppendChunksRef lädt Chunks in die Session, die ref bezeichnet.
func (c *Client) AppendChunksRef(ref store.SessionRef, chunks []store.Chunk) error {
	body := map[string]any{"chunks": chunks}
	return c.do("POST", "/api/sessions/"+url.PathEscape(ref.PathSegment())+"/chunks", nil, body, nil)
}

// ShareSession gibt das Transkript einer eigenen Session für die Mitglieder des
// Projekts frei oder nimmt die Freigabe zurück.
func (c *Client) ShareSession(id int64, shared bool) error {
	return c.do("PUT", "/api/sessions/"+strconv.FormatInt(id, 10)+"/share", nil, map[string]bool{"shared": shared}, nil)
}

// SessionShareSettings lists, per project, whether the account shares new
// sessions by default and how many of its sessions are still private.
func (c *Client) SessionShareSettings() ([]store.SessionShareSetting, error) {
	var out []store.SessionShareSetting
	err := c.do("GET", "/api/account/session-sharing", nil, nil, &out)
	return out, err
}

// SetSessionShareDefault turns "share my new sessions with the project" on or off.
func (c *Client) SetSessionShareDefault(project string, on bool) error {
	return c.do("PUT", "/api/account/session-sharing", nil, map[string]any{"project": project, "default": on}, nil)
}

// BackfillSessionShare shares the account's existing private sessions of a
// project. Without confirm it only counts them.
func (c *Client) BackfillSessionShare(project string, confirm bool) (int, error) {
	var out struct {
		Count int `json:"count"`
	}
	err := c.do("POST", "/api/account/session-sharing/backfill", nil, map[string]any{"project": project, "confirm": confirm}, &out)
	return out.Count, err
}

func (c *Client) Sessions(filter scope.Axes, limit int) ([]store.Session, error) {
	q := axesQuery(filter)
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out []store.Session
	err := c.do("GET", "/api/sessions", q, nil, &out)
	return out, err
}

func (c *Client) ReadSession(id int64, from, limit int) ([]store.Chunk, error) {
	return c.ReadSessionRef(store.SessionRef{ID: id}, from, limit)
}

// ReadSessionRef liest eine Session über Nummer oder Adresse.
func (c *Client) ReadSessionRef(ref store.SessionRef, from, limit int) ([]store.Chunk, error) {
	q := url.Values{"from": {strconv.Itoa(from)}}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out []store.Chunk
	err := c.do("GET", "/api/sessions/"+url.PathEscape(ref.PathSegment()), q, nil, &out)
	return out, err
}

// RawSession returns a session's original transcript as newline-delimited JSON.
func (c *Client) RawSession(id int64) (string, error) {
	var raw string
	err := c.do("GET", "/api/sessions/"+strconv.FormatInt(id, 10)+"/raw", nil, nil, &raw)
	return raw, err
}

// Remember writes a knowledge entry. When k.Scope is empty, autoCtx drives the
// server-side write defaults.
func (c *Client) Remember(k store.Knowledge, autoCtx scope.Axes) (store.Knowledge, error) {
	return c.RememberSuperseding(k, autoCtx, nil, "")
}

// RememberSuperseding writes an entry and, in the same call, supersedes older
// ones: the server checks the right on every one of them before it writes
// anything, so a refusal leaves no follow-up entry behind.
func (c *Client) RememberSuperseding(k store.Knowledge, autoCtx scope.Axes, supersedes []int64, reason string) (store.Knowledge, error) {
	return c.RememberShared(k, autoCtx, supersedes, reason, nil)
}

// RememberShared is RememberSuperseding that also shares an entry with a machine
// scope with organizations for which the machine is shared. Without orgs the
// entry stays private (on a machine that belongs to an organization it goes to
// that organization, the server decides).
func (c *Client) RememberShared(k store.Knowledge, autoCtx scope.Axes, supersedes []int64, reason string, shareWithOrgs []string) (store.Knowledge, error) {
	body := map[string]any{
		"type": k.Type, "title": k.Title, "body": k.Body,
		"scope": k.Scope, "confidence": k.Confidence, "status": k.Status,
		"origin":  k.Origin,
		"harness": k.Harness, "session_ref": k.SessionRef,
		"auto_scope": map[string]any{"context": autoCtx},
	}
	if k.Explanation != "" {
		body["explanation"] = k.Explanation
	}
	if len(supersedes) > 0 {
		body["supersedes"] = supersedes
		body["supersede_reason"] = reason
	}
	if len(shareWithOrgs) > 0 {
		body["share_with_orgs"] = shareWithOrgs
	}
	var saved store.Knowledge
	err := c.do("POST", "/api/knowledge", nil, body, &saved)
	return saved, err
}

// PendingEntry mirrors the server's pending payload: the entry plus the
// evidence and recurrence a human needs in order to judge it.
type PendingEntry struct {
	Knowledge         store.Knowledge          `json:"knowledge"`
	Evidence          []store.Evidence         `json:"evidence"`
	MigrationEvidence *store.MigrationEvidence `json:"migration_evidence,omitempty"`
	Recurrence        int                      `json:"recurrence"`
}

func (c *Client) Pending(project string, limit int) ([]PendingEntry, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if project != "" {
		q.Set("project", project)
	}
	var out []PendingEntry
	err := c.do("GET", "/api/knowledge/pending", q, nil, &out)
	return out, err
}

func (c *Client) PatchKnowledge(id int64, patch map[string]string) error {
	return c.do("PATCH", "/api/knowledge/"+strconv.FormatInt(id, 10), nil, patch, nil)
}

// SetRegressionCover records what guards a fixed defect: the test that would
// catch its return, or that none exists, or that there is nothing to test here.
func (c *Client) SetRegressionCover(id int64, state, test string) error {
	body := map[string]string{"state": state, "test": test}
	return c.do("PUT", "/api/knowledge/"+strconv.FormatInt(id, 10)+"/regression", nil, body, nil)
}

// RegressionGaps returns the fixes nothing guards, and how many entries nobody
// has judged yet. The second number keeps a short list from reading as all-clear.
func (c *Client) RegressionGaps(ax scope.Axes) ([]store.Knowledge, int, error) {
	var out struct {
		Gaps       []store.Knowledge `json:"gaps"`
		Unreviewed int               `json:"unreviewed"`
	}
	err := c.do("GET", "/api/knowledge/regression-gaps", axesQuery(ax), nil, &out)
	return out.Gaps, out.Unreviewed, err
}

// SetKnowledgeEverywhere sets or takes back the flag "applies everywhere" of a
// machine or global entry: the briefing of every project then carries it.
func (c *Client) SetKnowledgeEverywhere(id int64, on bool) error {
	return c.do("PUT", "/api/knowledge/"+strconv.FormatInt(id, 10)+"/everywhere", nil, map[string]bool{"everywhere": on}, nil)
}

// TriageEntry is one proposal of the review of broad knowledge.
type TriageEntry struct {
	Knowledge  store.Knowledge  `json:"knowledge"`
	Kind       store.TriageKind `json:"kind"`
	Project    string           `json:"project,omitempty"`
	Deliveries int              `json:"deliveries,omitempty"`
}

// TriageReport is the answer of the review. UnusedSkipped is set when the list
// of entries nobody picked up is missing because the delivery log reaches back
// only LogDays days (an older server leaves both fields out).
type TriageReport struct {
	Items         []TriageEntry `json:"items"`
	UnusedSkipped bool          `json:"unused_skipped,omitempty"`
	LogDays       int           `json:"log_days,omitempty"`
}

// KnowledgeTriage lists machine and global entries for review: those that arose
// in exactly one project, and those nobody has picked up for 90 days. It changes
// nothing.
func (c *Client) KnowledgeTriage(project string, limit int) (TriageReport, error) {
	q := url.Values{}
	if project != "" {
		q.Set("project", project)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out TriageReport
	err := c.do("GET", "/api/knowledge-triage", q, nil, &out)
	return out, err
}

// KnowledgeByID fetches one entry with its body intact, for the case where
// somebody asked for exactly this entry rather than for an overview.
func (c *Client) KnowledgeByID(id int64) (store.Knowledge, error) {
	var out store.Knowledge
	err := c.do("GET", "/api/knowledge/"+strconv.FormatInt(id, 10), nil, nil, &out)
	return out, err
}

func (c *Client) Knowledge(ax scope.Axes) ([]store.Knowledge, error) {
	var out []store.Knowledge
	err := c.do("GET", "/api/knowledge", axesQuery(ax), nil, &out)
	return out, err
}

// DeliverableKnowledge is Knowledge limited to what may be handed on to agents
// and files: the server applies the delivery test of the bootstrap.
func (c *Client) DeliverableKnowledge(ax scope.Axes) ([]store.Knowledge, error) {
	q := axesQuery(ax)
	q.Set("deliverable", "1")
	var out []store.Knowledge
	err := c.do("GET", "/api/knowledge", q, nil, &out)
	return out, err
}

func (c *Client) ProjectKnowledge(project string, includeArchived bool) ([]store.Knowledge, error) {
	q := axesQuery(scope.Axes{Project: project})
	if includeArchived {
		q.Set("include_archived", "1")
	}
	var out []store.Knowledge
	err := c.do("GET", "/api/knowledge", q, nil, &out)
	return out, err
}

func (c *Client) InsertMigrated(in store.MigratedEntry) (store.MigratedResult, error) {
	var out store.MigratedResult
	err := c.do("POST", "/api/migrated-knowledge", nil, in, &out)
	return out, err
}

func (c *Client) BeginMigration(project string, artifacts map[string]string) (int64, error) {
	var out struct {
		ID int64 `json:"id"`
	}
	err := c.do("POST", "/api/migrations", nil, map[string]any{"project": project, "artifacts": artifacts}, &out)
	return out.ID, err
}

func (c *Client) CompleteMigration(id int64) error {
	return c.do("PUT", "/api/migrations/"+strconv.FormatInt(id, 10)+"/complete", nil, nil, nil)
}

func (c *Client) CompletedMigrationArtifacts(project string) (map[string][]string, error) {
	q := url.Values{"project": {project}}
	var out map[string][]string
	err := c.do("GET", "/api/migrations", q, nil, &out)
	return out, err
}

func (c *Client) InsertDocumentMigration(runID int64, source, digest string, documentID int64, revision int) error {
	body := map[string]any{
		"source": source, "digest": digest, "document_id": documentID, "revision": revision,
	}
	return c.do("POST", "/api/migrations/"+strconv.FormatInt(runID, 10)+"/documents", nil, body, nil)
}

func (c *Client) ImportDocument(in store.MigratedDocument) (store.Document, error) {
	var out store.Document
	err := c.do("POST", "/api/migrations/"+strconv.FormatInt(in.RunID, 10)+"/documents/import", nil, in, &out)
	return out, err
}

func (c *Client) CompletedDocumentArtifacts(project string) (map[string][]string, error) {
	q := url.Values{"project": {project}}
	var out map[string][]string
	err := c.do("GET", "/api/migrations/documents", q, nil, &out)
	return out, err
}

func (c *Client) Search(q, kind string, filter scope.Axes, limit int) (SearchResult, error) {
	return c.search(q, kind, filter, "", limit, false)
}

func (c *Client) SearchExcludingSession(q, kind string, filter scope.Axes, session string, limit int) (SearchResult, error) {
	return c.search(q, kind, filter, session, limit, false)
}

// SearchUnion searches knowledge along the scope union of the given context
// instead of matching the axes exactly.
func (c *Client) SearchUnion(q, kind string, ax scope.Axes, limit int) (SearchResult, error) {
	return c.search(q, kind, ax, "", limit, true)
}

func (c *Client) search(q, kind string, filter scope.Axes, excludeSession string, limit int, union bool) (SearchResult, error) {
	return c.searchWith(q, kind, filter, excludeSession, limit, union, AnchorFilter{})
}

func (c *Client) searchWith(q, kind string, filter scope.Axes, excludeSession string, limit int, union bool, af AnchorFilter) (SearchResult, error) {
	return c.searchContext(context.Background(), q, kind, filter, excludeSession, limit, union, af)
}

// SearchContext is one search that ends with ctx: an area of context_search
// with a time budget of its own. excludeSession leaves out the asking session.
func (c *Client) SearchContext(ctx context.Context, q, kind string, filter scope.Axes, excludeSession string, limit int, union bool, af AnchorFilter) (SearchResult, error) {
	return c.searchContext(ctx, q, kind, filter, excludeSession, limit, union, af)
}

func (c *Client) searchContext(ctx context.Context, q, kind string, filter scope.Axes, excludeSession string, limit int, union bool, af AnchorFilter) (SearchResult, error) {
	query := axesQuery(filter)
	af.apply(query)
	query.Set("q", q)
	if union {
		query.Set("scope", "union")
	}
	if kind != "" {
		query.Set("kind", kind)
	}
	if excludeSession != "" {
		query.Set("exclude_session", excludeSession)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	var out SearchResult
	err := c.doContext(ctx, "GET", "/api/search", query, nil, &out)
	return out, err
}

func (c *Client) InterruptedWork(ax scope.Axes, excludeSession string) ([]store.InterruptedThread, error) {
	q := axesQuery(ax)
	if excludeSession != "" {
		q.Set("session", excludeSession)
	}
	var out []store.InterruptedThread
	err := c.do("GET", "/api/context/interrupted", q, nil, &out)
	return out, err
}

// session ist die Kennung der fragenden Sitzung. Sie dient dem Server allein
// dazu, ihren eigenen angefangenen Faden nicht als unterbrochen zu melden; leer
// heisst, dass der Aufrufer sie nicht kennt.
func (c *Client) Bootstrap(ax scope.Axes, actx activation.Context, budget int, session string) (string, error) {
	d, err := c.BootstrapDelivered(ax, actx, budget, session)
	return d.Text, err
}

// BootstrapDelivered is Bootstrap that also returns how the server says the
// briefing divides into entries and sections.
func (c *Client) BootstrapDelivered(ax scope.Axes, actx activation.Context, budget int, session string) (Delivered, error) {
	return c.BootstrapDeliveredFor(ax, actx, budget, session, profile.Full)
}

// BootstrapDeliveredFor is BootstrapDelivered for a session of the given
// profile (REQ-643): the lean profile asks for the short briefing. A server
// that does not know the parameter answers with the whole briefing, which the
// hook budget of the profile still bounds.
func (c *Client) BootstrapDeliveredFor(ax scope.Axes, actx activation.Context, budget int, session string, p profile.Profile) (Delivered, error) {
	q := axesQuery(ax)
	if p == profile.Lean {
		q.Set("profile", string(p))
	}
	if session != "" {
		q.Set("session", session)
	}
	if actx.RepoPath != "" {
		q.Set("repo_path", actx.RepoPath)
	}
	for _, p := range actx.Paths {
		q.Add("path", p)
	}
	if budget > 0 {
		q.Set("budget", strconv.Itoa(budget))
	}
	var d Delivered
	err := c.do("GET", "/api/context/bootstrap", q, nil, &d)
	return d, err
}

func (c *Client) PutGhost(g store.GhostFile) (int64, error) {
	var out struct {
		ID int64 `json:"id"`
	}
	err := c.do("POST", "/api/ghosts", nil, g, &out)
	return out.ID, err
}

// PutGhostAnchored writes a description at the git state given, not at the one
// of the working directory: the gardener anchors what it writes on the merge
// commit it describes.
func (c *Client) PutGhostAnchored(g store.GhostFile, a gitanchor.Anchor) (int64, error) {
	prev := c.anchor
	c.anchor = func() gitanchor.Anchor { return a }
	defer func() { c.anchor = prev }()
	return c.PutGhost(g)
}

// GhostsForPath liefert die Beschreibung dieses Pfades und die seiner
// Vorfahren, jede einmal je Session.
//
// Der git-Blob reiste hier einmal mit, damit eine verschobene Datei ihre
// Beschreibung behält. Das ist entfallen: der Server kann Verschiebung und
// Kopie nicht unterscheiden, weil er die Repositorien nicht hat, und hängte
// deshalb bei einer Dateikopie die Beschreibung des Originals um (REQ-179).
// Der Umzug wird jetzt beim Baumschreiben erkannt, wo die Dateiliste vorliegt.
func (c *Client) GhostsForPath(project, path, sessionKey string) ([]store.GhostFile, error) {
	q := url.Values{}
	q.Set("project", project)
	q.Set("path", path)
	q.Set("session", sessionKey)
	var out []store.GhostFile
	err := c.do("GET", "/api/ghosts", q, nil, &out)
	return out, err
}

// MoveGhost hängt eine Beschreibung samt ihrer Historie auf einen neuen Pfad.
// Aufgerufen wird das nur aus dem Baumschreiben, nach ghost.DetectMoves.
func (c *Client) MoveGhost(project, from, to string) error {
	body := map[string]string{"project": project, "from": from, "to": to}
	return c.do("POST", "/api/ghosts/move", nil, body, nil)
}

// GhostHistoryCount ist die Zahl ohne den Text — der Hook nennt nur, DASS es
// Vorfassungen gibt.
func (c *Client) GhostHistoryCount(project, path string) (int, error) {
	q := url.Values{}
	q.Set("project", project)
	q.Set("path", path)
	q.Set("count", "1")
	var out struct {
		Count int `json:"count"`
	}
	err := c.do("GET", "/api/ghosts/history", q, nil, &out)
	return out.Count, err
}

// GhostHistory liefert die abgelösten Fassungen eines Pfades, neueste zuerst.
func (c *Client) GhostHistory(project, path string, limit int) ([]store.GhostVersion, error) {
	return c.ghostVersions(project, path, limit, false)
}

// GhostChain liefert dasselbe mit der aktuellen Fassung an der Spitze. Wer den
// Unterschied zwischen zwei Fassungen zeigen will, braucht sie: der Nachfolger
// der neuesten abgelösten Fassung ist die Beschreibung, die heute gilt.
func (c *Client) GhostChain(project, path string, limit int) ([]store.GhostVersion, error) {
	return c.ghostVersions(project, path, limit, true)
}

func (c *Client) ghostVersions(project, path string, limit int, chain bool) ([]store.GhostVersion, error) {
	q := url.Values{}
	q.Set("project", project)
	q.Set("path", path)
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if chain {
		q.Set("chain", "1")
	}
	var out []store.GhostVersion
	err := c.do("GET", "/api/ghosts/history", q, nil, &out)
	return out, err
}

// GhostsForPathAt ist GhostsForPath auf einem Branch: je Pfad gilt die
// Beschreibung des Branches, sonst eines Vorfahren, sonst der Projektebene.
func (c *Client) GhostsForPathAt(project, path, sessionKey string, ax scope.Axes) ([]store.GhostFile, error) {
	q := axesQuery(scope.Axes{Branch: ax.Branch, Lineage: ax.Lineage})
	q.Set("project", project)
	q.Set("path", path)
	q.Set("session", sessionKey)
	var out []store.GhostFile
	err := c.do("GET", "/api/ghosts", q, nil, &out)
	return out, err
}

// GhostTreeAt ist GhostTree auf einem Branch: der Baum folgt Branch und
// Abstammung wie das Wissen.
func (c *Client) GhostTreeAt(project, prefix string, ax scope.Axes) ([]store.GhostFile, error) {
	q := axesQuery(scope.Axes{Branch: ax.Branch, Lineage: ax.Lineage})
	q.Set("project", project)
	q.Set("prefix", prefix)
	var out []store.GhostFile
	err := c.do("GET", "/api/ghosts/tree", q, nil, &out)
	return out, err
}

func (c *Client) GhostTree(project, prefix string) ([]store.GhostFile, error) {
	q := url.Values{}
	q.Set("project", project)
	q.Set("prefix", prefix)
	var out []store.GhostFile
	err := c.do("GET", "/api/ghosts/tree", q, nil, &out)
	return out, err
}

// GhostTreeWithheld ist GhostTree und dazu, ohne Text und mit Withheld, die
// Beschreibungen, die Agenten nicht bekommen. Ein älterer Server nennt sie nicht.
func (c *Client) GhostTreeWithheld(project string) ([]store.GhostFile, error) {
	var out []store.GhostFile
	err := c.do("GET", "/api/ghosts/tree", url.Values{"project": {project}, "prefix": {""}, "withheld": {"1"}}, nil, &out)
	return out, err
}

func (c *Client) SearchGhosts(q string, project string, limit int) ([]store.GhostFile, error) {
	v := url.Values{}
	v.Set("q", q)
	v.Set("project", project)
	if limit > 0 {
		v.Set("limit", strconv.Itoa(limit))
	}
	var out []store.GhostFile
	err := c.do("GET", "/api/ghosts/search", v, nil, &out)
	return out, err
}

// PutGhostReview meldet, dass ein Pfad angesehen und absichtlich nicht
// beschrieben wurde. Der Blob muss mitkommen: ohne ihn gälte die Entscheidung
// jeder künftigen Fassung der Datei.
func (c *Client) PutGhostReview(r store.GhostReview) error {
	return c.do("POST", "/api/ghosts/reviews", nil, r, nil)
}

func (c *Client) GhostReviews(project, prefix string) ([]store.GhostReview, error) {
	q := url.Values{}
	q.Set("project", project)
	q.Set("prefix", prefix)
	var out []store.GhostReview
	err := c.do("GET", "/api/ghosts/reviews", q, nil, &out)
	return out, err
}

// PutGhostInventory reports the tracked files of a checkout with their blobs,
// for the coverage of the descriptions.
func (c *Client) PutGhostInventory(inv store.GhostInventory) error {
	return c.do("POST", "/api/ghosts/inventory", nil, inv, nil)
}

// GhostCoverage is the coverage of a project below a prefix; state asks for the
// paths of one state (described, stale, exempt, missing, permanent, temporary).
func (c *Client) GhostCoverage(project, prefix, state string) (ghost.CoverageAnswer, error) {
	q := url.Values{}
	q.Set("project", project)
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	if state != "" {
		q.Set("state", state)
	}
	var out ghost.CoverageAnswer
	err := c.do("GET", "/api/ghosts/coverage", q, nil, &out)
	return out, err
}

// ExemptGhost records that a path or pattern needs no description.
func (c *Client) ExemptGhost(in ghost.ExemptionRequest) (int64, error) {
	var out struct {
		ID int64 `json:"id"`
	}
	err := c.do("POST", "/api/ghosts/exemptions", nil, in, &out)
	return out.ID, err
}

// GhostExemptions lists the exemptions of a project in force; withEnded adds
// the revoked ones. With path, what covers that path, ended ones included.
func (c *Client) GhostExemptions(project, path string, withRevoked bool) ([]store.GhostExemption, error) {
	q := url.Values{}
	q.Set("project", project)
	if path != "" {
		q.Set("path", path)
	}
	if withRevoked {
		q.Set("revoked", "1")
	}
	var out []store.GhostExemption
	err := c.do("GET", "/api/ghosts/exemptions", q, nil, &out)
	return out, err
}

// RevokeGhostExemption takes an exemption back.
func (c *Client) RevokeGhostExemption(project string, id int64) error {
	return c.do("POST", "/api/ghosts/exemptions/revoke", nil, map[string]any{"project": project, "id": id}, nil)
}

// maxResponseBytes bounds what the client reads of one answer. The largest
// honest answers are documents (5 MB) and snapshots; a server that sends more
// would fill the memory of every hook and command.
const maxResponseBytes = 64 << 20

// AllowInsecureEnv, set to 1, lets the client send its token over plain http to
// a host that is not this machine (a network that is encrypted otherwise).
const AllowInsecureEnv = "GHOSTTREE_ALLOW_HTTP"

// checkServerURL refuses a server address the token must not travel to: another
// scheme than http(s), and http to a host that is not this machine, where the
// token would cross the network in the clear. A client without a token (the
// first contact of ctx login) sends nothing secret and passes.
func (c *Client) checkServerURL() error {
	u, err := url.Parse(c.cfg.ServerURL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("server_url %q is not an address", c.cfg.ServerURL)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if c.cfg.Token == "" || isLoopbackHost(u.Hostname()) || os.Getenv(AllowInsecureEnv) == "1" {
			return nil
		}
		return fmt.Errorf("server_url %q uses plain http to another machine, so the token would travel unencrypted: use https (or set %s=1 if the network is encrypted otherwise)", c.cfg.ServerURL, AllowInsecureEnv)
	}
	return fmt.Errorf("server_url %q: only http and https addresses are used", c.cfg.ServerURL)
}

func isLoopbackHost(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// noDowngrade stops a redirect from https to http: the token would follow it.
func noDowngrade(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) > 0 && via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return fmt.Errorf("refusing a redirect from https to %s", req.URL.Scheme)
	}
	return nil
}
