package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

// LinkAuthorizer ist ein Prover, der für das Verbinden des eigenen GitHub-Kontos
// (Profil) und die Anmeldung mit GitHub eine eigene Adresse kennt: ohne Scope.
// Wer nur wissen will, wer jemand auf GitHub ist, braucht kein Recht; die OAuth-App
// fragt für "Organisation verbinden" dagegen read:org an (REQ-613 AC-8).
type LinkAuthorizer interface {
	AuthorizeLinkURL(state, redirectURI string) string
}

// AuthorizeLinkURL ist die Nutzer-Autorisierung ohne Scope.
func (g *GitHub) AuthorizeLinkURL(state, redirectURI string) string {
	q := url.Values{"client_id": {g.cfg.ClientID}, "redirect_uri": {redirectURI}, "state": {state}}
	return g.cfg.WebBase + "/login/oauth/authorize?" + q.Encode()
}

// AuthorizeLinkURL: die App fragt nie Scopes an, ihre Rechte stehen in den
// App-Einstellungen. Dieselbe Adresse wie AuthorizeURL.
func (g *GitHubApp) AuthorizeLinkURL(state, redirectURI string) string {
	return g.AuthorizeURL(state, redirectURI)
}

// revokeTimeout begrenzt den Widerruf; er ist ein Aufräumen und hält nichts auf.
const revokeTimeout = 10 * time.Second

// revokeUserToken widerruft das Nutzer-Token bei GitHub (DELETE
// /applications/{client_id}/token, angemeldet mit Client-Id und Geheimnis der
// App). Es wird nur für einen Aufruf gebraucht; danach soll es nirgends mehr
// gelten, auch nicht bei GitHub bis zum Ablauf. Ein Fehler bleibt still: das
// Token wurde nicht gespeichert, und der Aufrufer hat sein Ergebnis schon. Der
// Widerruf läuft auch, wenn der Kontext des Aufrufs schon beendet ist.
func revokeUserToken(ctx context.Context, client *http.Client, apiBase, clientID, clientSecret, token string) {
	if token == "" || clientID == "" || clientSecret == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), revokeTimeout)
	defer cancel()
	raw, _ := json.Marshal(map[string]string{"access_token": token})
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, apiBase+"/applications/"+url.PathEscape(clientID)+"/token", bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.SetBasicAuth(clientID, clientSecret)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		// Without the token and without the URL: only that it did not work.
		slog.Debug("github_token_revoke_failed", "error", redactErr(err).Error())
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		slog.Debug("github_token_revoke_failed", "status", resp.StatusCode)
	}
}

func (g *GitHub) revoke(ctx context.Context, token string) {
	revokeUserToken(ctx, g.client, g.cfg.APIBase, g.cfg.ClientID, g.cfg.ClientSecret, token)
}

func (g *GitHubApp) revoke(ctx context.Context, token string) {
	revokeUserToken(ctx, g.client, g.cfg.APIBase, g.cfg.ClientID, g.cfg.ClientSecret, token)
}
