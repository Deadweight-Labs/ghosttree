package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Der Abschnitt „Lastenheft“ im Text des PRs (REQ-601 AC-3). Er steht zwischen zwei
// Marken (forge.SectionBegin/SectionEnd); der Text des Autors außerhalb bleibt, wie er
// ist. Es gelten dieselben Regeln wie für den Check-Run (KN-4509), denn der Text steht
// auf GitHub und ist für jeden lesbar, der den PR lesen darf:
//
//   - nur für Repos, die GitHub als privat meldet. Ein öffentliches Repo bekommt
//     nichts: es gibt noch keine Einstellung „öffentlich lesbar“ (REQ-598), also
//     gilt jeder Request als privat, und von denen steht nie etwas im Text;
//   - nur Nummern, Rolle und Zahlen, keine Titel, Kriterientexte oder Nachweise;
//   - Links nur mit der eigens gesetzten Adresse (--check-public-url);
//   - nie für ein leeres Paket.
//
// Es braucht „Pull requests: write“. Fehlt das Recht, ruht die Installation eine
// Stunde, ohne Fehler und ohne Log je PR.

// sectionPublisher ist, was das Schreiben von der GitHub-App braucht.
type sectionPublisher interface {
	SetPullSection(ctx context.Context, installationID int64, repo string, pr int64, section string) (bool, error)
}

// withSectionWriter schaltet das Schreiben des Abschnitts ein.
func (l *lastenheftPublisher) withSectionWriter(w sectionPublisher) *lastenheftPublisher {
	l.body = w
	return l
}

// sectionKey trennt die Ruhe des Rechts „Pull requests: write“ von der des
// Check-Runs: es sind zwei Rechte der Installation.
func sectionKey(installationID int64) int64 { return -installationID }

func (l *lastenheftPublisher) publishSection(ctx context.Context, t store.LastenheftTarget) (bool, error) {
	if l.body == nil || t.InstallationID <= 0 || l.resting(sectionKey(t.InstallationID)) || l.backedOff(failKey("section", t)) {
		return false, nil
	}
	private, err := l.st.RepoPrivate(t.Project)
	if err != nil || !private {
		return false, err
	}
	lh, ok, err := l.st.PullLastenheft(t.Project, t.PR)
	if err != nil || !ok {
		return false, err
	}
	digest := lh.Digest()
	was, err := l.st.LastenheftSectionDigest(t.Project, t.PR)
	if err != nil || was == digest {
		return false, err
	}
	// Ein leeres Paket hat nichts zu zeigen. Stand schon ein Abschnitt da (was ist
	// gesetzt), wird er entfernt, damit dort keine alten Zahlen bleiben (wie beim
	// Check-Run); sonst wird nichts geschrieben.
	section := ""
	switch {
	case len(lh.Members) > 0:
		section = renderLastenheftSection(lh, l.baseURL)
	case was == "":
		return false, nil
	}
	wrote, err := l.body.SetPullSection(ctx, t.InstallationID, t.Project, t.PR, section)
	var rl *forge.RateLimitError
	switch {
	case errors.Is(err, forge.ErrPermissionMissing):
		l.restUntil(sectionKey(t.InstallationID), l.now().Add(lastenheftRetryNoRight))
		return false, nil
	case errors.Is(err, forge.ErrSectionBroken), errors.Is(err, forge.ErrBodyTooLong):
		// Der Autor hat die Marken angefasst oder der Text ist voll: nichts
		// anrühren und den Stand merken, damit es nicht bei jedem Durchlauf neu
		// versucht wird.
		return false, l.st.MarkLastenheftSection(t.Project, t.PR, digest)
	case errors.As(err, &rl):
		until := rl.Reset
		if min := l.now().Add(lastenheftRateFallback); until.Before(min) {
			until = min
		}
		l.restUntil(sectionKey(t.InstallationID), until)
		return false, err
	case err != nil:
		// 404, 422, ein PR, der auf GitHub nicht mehr offen oder archiviert ist: dieser
		// PR bleibt eine Weile in Ruhe.
		l.failed(failKey("section", t), err)
		return false, err
	}
	return wrote, l.st.MarkLastenheftSection(t.Project, t.PR, digest)
}

// renderLastenheftSection macht den Abschnitt: Überschrift und Zeilen je Request, nur
// Nummern und Zahlen.
func renderLastenheftSection(lh store.Lastenheft, baseURL string) string {
	requests, open, met, waived := lh.Required()
	link := func(path string) string {
		if baseURL == "" {
			return ""
		}
		return strings.TrimRight(baseURL, "/") + "/ui/" + strings.TrimPrefix(lh.Project, "github.com/") + path
	}
	var b strings.Builder
	b.WriteString("### Lastenheft\n\n")
	fmt.Fprintf(&b, "%d Pflicht-Requests: %d Kriterien erfüllt, %d verzichtet, %d offen. ", requests, met, waived, open)
	b.WriteString("Dieser Abschnitt wird von ghosttree gepflegt; Text außerhalb bleibt unberührt.\n\n")
	b.WriteString("| Request | Rolle | Kriterien |\n|---|---|---|\n")
	for i, m := range lh.Members {
		if i == maxLastenheftRows {
			fmt.Fprintf(&b, "| … | | %d weitere Requests |\n", len(lh.Members)-maxLastenheftRows)
			break
		}
		ref := fmt.Sprintf("REQ-%d", m.RequestID)
		if u := link("/issues/" + fmt.Sprint(m.RequestID)); u != "" {
			ref = fmt.Sprintf("[%s](%s)", ref, u)
		}
		role := "Pflicht"
		if m.Role != "pflicht" {
			role = "optional"
		}
		fmt.Fprintf(&b, "| %s | %s | %d erfüllt, %d verzichtet, %d offen |\n", ref, role, m.Met, m.Waived, m.Open)
	}
	if u := link("/packages/" + fmt.Sprint(lh.PackageID)); u != "" {
		fmt.Fprintf(&b, "\n[Arbeitspaket in ghosttree](%s)\n", u)
	}
	return b.String()
}
