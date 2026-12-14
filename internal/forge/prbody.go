package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Ein markierter Abschnitt im Text eines Pull Requests (REQ-601 AC-3). Der Text
// gehört dem Autor: ghosttree ändert nur, was zwischen den beiden Marken steht, und
// hängt den Abschnitt an, wenn es ihn noch nicht gibt. Der übrige Text bleibt Byte
// für Byte, wie er war. Das Schreiben braucht das Recht „Pull requests: write“, das
// die App nicht von selbst hat; fehlt es, kommt ErrPermissionMissing.

// Marken des Abschnitts. Sie stehen als HTML-Kommentare im Text und sind auf GitHub
// nicht zu sehen.
const (
	SectionBegin = "<!-- ghosttree:lastenheft:begin -->"
	SectionEnd   = "<!-- ghosttree:lastenheft:end -->"
	// maxPullBody ist die Grenze von GitHub für den Text eines PRs.
	maxPullBody = 65536
)

// ErrSectionBroken: die Marken im Text stehen nicht als Paar da (nur eine, doppelt,
// oder das Ende vor dem Anfang). ghosttree rät dann nicht, sondern lässt den Text
// unberührt.
var ErrSectionBroken = errors.New("the markers of the ghosttree section in the pull request text are not a clean pair")

// ErrBodyTooLong: mit dem Abschnitt wäre der Text länger als GitHub erlaubt.
var ErrBodyTooLong = errors.New("the pull request text would exceed what GitHub allows")

// WithSection gibt body zurück, in dem der markierte Abschnitt durch section ersetzt
// ist (oder, wenn es ihn nicht gibt, am Ende angehängt). section ist der Inhalt ohne
// Marken. Ist der Abschnitt schon genau so da, ist changed false. Der Text außerhalb
// der Marken wird nie angefasst. Ein leeres section entfernt den Abschnitt samt
// Marken.
func WithSection(body, section string) (out string, changed bool, err error) {
	begins, ends := strings.Count(body, SectionBegin), strings.Count(body, SectionEnd)
	switch {
	case begins == 0 && ends == 0:
		if strings.TrimSpace(section) == "" {
			return body, false, nil
		}
		sep := "\n\n"
		switch {
		case body == "":
			sep = ""
		case strings.HasSuffix(body, "\n\n"):
			sep = ""
		case strings.HasSuffix(body, "\n"):
			sep = "\n"
		}
		out = body + sep + SectionBegin + "\n" + strings.TrimSpace(section) + "\n" + SectionEnd + "\n"
	case begins == 1 && ends == 1:
		i, j := strings.Index(body, SectionBegin), strings.Index(body, SectionEnd)
		if j < i {
			return body, false, ErrSectionBroken
		}
		after := j + len(SectionEnd)
		if strings.TrimSpace(section) == "" {
			out = strings.TrimRight(body[:i], " \t") + strings.TrimPrefix(body[after:], "\n")
			break
		}
		out = body[:i] + SectionBegin + "\n" + strings.TrimSpace(section) + "\n" + SectionEnd + body[after:]
	default:
		return body, false, ErrSectionBroken
	}
	if len([]rune(out)) > maxPullBody {
		return body, false, ErrBodyTooLong
	}
	return out, out != body, nil
}

// SetPullSection liest den Text des PRs, setzt den markierten Abschnitt und schreibt
// ihn zurück, wenn er sich geändert hat. Es gibt zurück, ob geschrieben wurde. Ein
// Lesen-Ändern-Schreiben ohne Sperre: ändert der Autor den Text in diesen
// Millisekunden, geht seine Änderung verloren; darum schreibt es nur bei einer
// wirklichen Änderung des Abschnitts. Ein Text, in dem die Marken kein sauberes Paar
// sind, bleibt unberührt (ErrSectionBroken).
func (g *GitHubApp) SetPullSection(ctx context.Context, installationID int64, repo string, pr int64, section string) (bool, error) {
	parts, ok := repoParts(repo)
	if !ok || pr <= 0 {
		return false, fmt.Errorf("pull request section: repo must look like github.com/owner/repo and the number must be positive")
	}
	tok, err := g.installationToken(ctx, installationID, map[string]string{"pull_requests": "write"})
	if err != nil {
		return false, tokenRefusal(err)
	}
	target := g.cfg.APIBase + "/repos/" + url.PathEscape(parts[1]) + "/" + url.PathEscape(parts[2]) + "/pulls/" + fmt.Sprint(pr)
	call := func(method string, payload any, out any) error {
		var rd *bytes.Reader
		if payload != nil {
			raw, err := json.Marshal(payload)
			if err != nil {
				return err
			}
			rd = bytes.NewReader(raw)
		} else {
			rd = bytes.NewReader(nil)
		}
		req, err := http.NewRequestWithContext(ctx, method, target, rd)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", "application/vnd.github+json")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		return g.do(req, out)
	}
	var cur struct {
		Body  *string `json:"body"`
		State string  `json:"state"`
	}
	if err := call(http.MethodGet, nil, &cur); err != nil {
		return false, prBodyRefusal(err)
	}
	if cur.State != "open" {
		return false, nil
	}
	body := ""
	if cur.Body != nil {
		body = *cur.Body
	}
	next, changed, err := WithSection(body, section)
	if err != nil || !changed {
		return false, err
	}
	if err := call(http.MethodPatch, map[string]string{"body": next}, nil); err != nil {
		return false, prBodyRefusal(err)
	}
	return true, nil
}

// prBodyRefusal: 403 heißt, dass dem Token das Recht fehlt (gilt für die ganze
// Installation); alles andere bleibt, wie es ist.
func prBodyRefusal(err error) error {
	var se *statusError
	if errors.As(err, &se) && se.code == http.StatusForbidden {
		return ErrPermissionMissing
	}
	return err
}
