package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

// Der Stand des Lastenhefts eines PRs für den Check-Run (REQ-601 AC-3): nur Zahlen
// je Request, ohne Titel, Kriterientext und Nachweise. Der Check-Run steht auf
// GitHub und ist für jeden sichtbar, der den PR lesen darf; wer in ghosttree etwas
// nicht lesen darf, soll es dort nicht erfahren. Den Text zeigt die Seite des Pakets
// hinter der Anmeldung.

const lastenheftSchema = `
CREATE TABLE IF NOT EXISTS github_check_runs(
  project TEXT NOT NULL,
  pr INTEGER NOT NULL,
  head_sha TEXT NOT NULL,
  digest TEXT NOT NULL,
  published_at TEXT NOT NULL,
  PRIMARY KEY(project, pr)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS github_pr_sections(
  project TEXT NOT NULL,
  pr INTEGER NOT NULL,
  digest TEXT NOT NULL,
  published_at TEXT NOT NULL,
  PRIMARY KEY(project, pr)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS github_repo_visibility(
  remote TEXT PRIMARY KEY,
  private INTEGER NOT NULL CHECK(private IN (0,1)),
  updated_at TEXT NOT NULL) WITHOUT ROWID;
`

// LastenheftMember ist ein Request im Paket mit den Zahlen seiner Kriterien.
type LastenheftMember struct {
	RequestID         int64
	Role, State       string
	Open, Met, Waived int
}

// Lastenheft ist der Stand des Pakets eines PRs.
type Lastenheft struct {
	Project   string
	PR        int64
	PackageID int64
	Members   []LastenheftMember
}

// Required zählt die Pflichtmitglieder und ihre Kriterien.
func (l Lastenheft) Required() (requests, open, met, waived int) {
	for _, m := range l.Members {
		if m.Role != requestdomain.RolePflicht {
			continue
		}
		requests++
		open += m.Open
		met += m.Met
		waived += m.Waived
	}
	return
}

// Conclusion: ohne Pflichtrequest gibt es nichts zu prüfen (neutral), mit offenen
// Pflichtkriterien ist es nicht grün (failure), sonst success.
func (l Lastenheft) Conclusion() string {
	requests, open, _, _ := l.Required()
	switch {
	case requests == 0:
		return "neutral"
	case open > 0:
		return "failure"
	}
	return "success"
}

// Digest ändert sich genau dann, wenn sich ein Wert ändert, den der Check-Run zeigt.
func (l Lastenheft) Digest() string {
	var b strings.Builder
	fmt.Fprintf(&b, "pkg:%d", l.PackageID)
	for _, m := range l.Members {
		fmt.Fprintf(&b, "|%d:%s:%s:%d/%d/%d", m.RequestID, m.Role, m.State, m.Open, m.Met, m.Waived)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// PullLastenheft liest das Paket eines PRs mit den Zahlen je Request, ohne Sichtprüfung:
// der Aufrufer ist der Server selbst und gibt nur Zahlen weiter. ok ist false, wenn
// der PR kein offenes Paket trägt.
func (s *Store) PullLastenheft(project string, pr int64) (Lastenheft, bool, error) {
	if s.reader != nil {
		return s.reader.PullLastenheft(project, pr)
	}
	project = scopeNormalize(project)
	var pkgID int64
	err := s.db.QueryRow(`SELECT id FROM work_packages WHERE project=? AND pr=? AND state='open'`, project, pr).Scan(&pkgID)
	if err == sql.ErrNoRows {
		return Lastenheft{}, false, nil
	}
	if err != nil {
		return Lastenheft{}, false, err
	}
	rows, err := s.db.Query(`SELECT m.request_id, m.role, r.state, r.origin, r.person, r.session_ref, r.machine,
			COALESCE(SUM(c.state='open'),0), COALESCE(SUM(c.state='met'),0), COALESCE(SUM(c.state='waived'),0)
		FROM work_package_requests m JOIN requests r ON r.id=m.request_id
		LEFT JOIN request_criteria c ON c.request_id=m.request_id
		WHERE m.package_id=? GROUP BY m.request_id, m.role, r.state, r.origin, r.person, r.session_ref, r.machine ORDER BY m.request_id`, pkgID)
	if err != nil {
		return Lastenheft{}, false, err
	}
	l := Lastenheft{Project: project, PR: pr, PackageID: pkgID}
	type held struct {
		origin, person, ref, machine string
	}
	var marks []held
	for rows.Next() {
		var m LastenheftMember
		var h held
		if err := rows.Scan(&m.RequestID, &m.Role, &m.State, &h.origin, &h.person, &h.ref, &h.machine, &m.Open, &m.Met, &m.Waived); err != nil {
			rows.Close()
			return Lastenheft{}, false, err
		}
		l.Members = append(l.Members, m)
		marks = append(marks, h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return Lastenheft{}, false, err
	}
	rows.Close()
	// Was der Besitzer einer privaten Session noch nicht übernommen hat und was an
	// eine Maschine gebunden ist, steht nicht auf GitHub, auch nicht als Nummer: der
	// Check-Run und der PR-Text sind für jeden Leser des PRs sichtbar. Die Zahlen und
	// der Digest kommen nur aus dem, was bleibt. (Nach dem Schließen der Zeilen: die
	// Prüfung fragt die Datenbank selbst.)
	kept := l.Members[:0]
	for i, m := range l.Members {
		if marks[i].machine != "" || s.requestHeld(marks[i].origin, marks[i].person, marks[i].ref) {
			continue
		}
		kept = append(kept, m)
	}
	l.Members = kept
	return l, true, nil
}

// LastenheftTarget ist ein offener PR mit Paket, bekanntem Head-Commit und
// Installation: das, woran ein Check-Run hängen kann.
type LastenheftTarget struct {
	Project        string
	PR             int64
	HeadSHA        string
	InstallationID int64
}

// maxLastenheftTargets begrenzt einen Durchlauf.
const maxLastenheftTargets = 200

const lastenheftTargetSelect = `SELECT g.project, g.number, g.head_sha, gs.installation_id
		FROM git_pull_requests g
		JOIN work_packages w ON w.project=g.project AND w.pr=g.number AND w.state='open'
		JOIN projects p ON p.remote=g.project
		JOIN github_repo_visibility v ON v.remote=g.project AND v.private=1
		JOIN git_sources gs ON gs.org_id=p.org_id AND gs.installation_id>0 AND g.project LIKE 'github.com/' || gs.login || '/%'
		WHERE g.state='open' AND g.head_sha!=''`

// LastenheftTargets liefert die offenen PRs mit Paket in privaten Repos, jüngste
// Änderung zuerst.
func (s *Store) LastenheftTargets() ([]LastenheftTarget, error) {
	if s.reader != nil {
		return s.reader.LastenheftTargets()
	}
	rows, err := s.db.Query(lastenheftTargetSelect+` ORDER BY g.updated_at DESC LIMIT ?`, maxLastenheftTargets)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LastenheftTarget
	for rows.Next() {
		var t LastenheftTarget
		if err := rows.Scan(&t.Project, &t.PR, &t.HeadSHA, &t.InstallationID); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// LastenheftTargetFor ist LastenheftTargets für einen PR: der aktuelle Stand aus der
// Datenbank. ok ist false, wenn der PR kein Ziel ist (nicht offen, kein offenes Paket,
// kein privates Repo, kein Head-Commit).
func (s *Store) LastenheftTargetFor(project string, pr int64) (t LastenheftTarget, ok bool, err error) {
	if s.reader != nil {
		return s.reader.LastenheftTargetFor(project, pr)
	}
	err = s.db.QueryRow(lastenheftTargetSelect+` AND g.project=? AND g.number=?`, scopeNormalize(project), pr).Scan(&t.Project, &t.PR, &t.HeadSHA, &t.InstallationID)
	if err == sql.ErrNoRows {
		return LastenheftTarget{}, false, nil
	}
	return t, err == nil, err
}

// LastenheftCheckRunID ist die Nummer des Check-Runs, den der letzte Schreibvorgang
// am vermerkten Commit angelegt hat (0, wenn keiner bekannt ist).
func (s *Store) LastenheftCheckRunID(project string, pr int64) (int64, error) {
	if s.reader != nil {
		return s.reader.LastenheftCheckRunID(project, pr)
	}
	var id int64
	err := s.db.QueryRow(`SELECT check_run_id FROM github_check_runs WHERE project=? AND pr=?`, scopeNormalize(project), pr).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}

// LastenheftPublished sagt, an welchen Commit und mit welchem Stand der Check-Run
// zuletzt geschrieben wurde; leer, wenn noch nie.
func (s *Store) LastenheftPublished(project string, pr int64) (headSHA, digest string, err error) {
	if s.reader != nil {
		return s.reader.LastenheftPublished(project, pr)
	}
	err = s.db.QueryRow(`SELECT head_sha, digest FROM github_check_runs WHERE project=? AND pr=?`, scopeNormalize(project), pr).Scan(&headSHA, &digest)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return headSHA, digest, err
}

// MarkLastenheftPublished merkt sich, was geschrieben wurde und unter welcher Nummer
// GitHub den Check-Run führt: eine spätere Änderung am selben Commit aktualisiert
// ihn, statt einen neuen anzulegen.
func (s *Store) MarkLastenheftPublished(project string, pr int64, headSHA, digest string, checkRunID int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{project, pr, headSHA, digest, checkRunID}, func(d *Store, p []any) error {
			return d.MarkLastenheftPublished(p[0].(string), p[1].(int64), p[2].(string), p[3].(string), p[4].(int64))
		})
	}
	_, err := s.db.Exec(`INSERT INTO github_check_runs(project,pr,head_sha,digest,published_at,check_run_id) VALUES(?,?,?,?,?,?)
		ON CONFLICT(project,pr) DO UPDATE SET head_sha=excluded.head_sha, digest=excluded.digest, published_at=excluded.published_at, check_run_id=excluded.check_run_id`,
		scopeNormalize(project), pr, headSHA, digest, now(), checkRunID)
	return err
}

func setRepoPrivateTx(q execQueryer, remote string, private bool, ts string) error {
	_, err := q.Exec(`INSERT INTO github_repo_visibility(remote,private,updated_at) VALUES(?,?,?)
		ON CONFLICT(remote) DO UPDATE SET private=excluded.private, updated_at=excluded.updated_at`, remote, boolInt(private), ts)
	return err
}

// SetRepoVisibility merkt sich, welche Repos GitHub als privat und welche als
// öffentlich meldet. Es kommt nur aus Quellen, die GitHub selbst sind: dem Abgleich der
// Installation und dem signierten Webhook. Remotes, die keine GitHub-Remote sind,
// werden übergangen. (Zwei Listen statt einer Karte: die Schreibwarteschlange nimmt
// nur Karten von Text auf Text.)
func (s *Store) SetRepoVisibility(private, public []string) error {
	if s.writer != nil {
		return queueWrite(s, []any{private, public}, func(d *Store, p []any) error {
			return d.SetRepoVisibility(p[0].([]string), p[1].([]string))
		})
	}
	if len(private)+len(public) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := now()
	for flag, list := range [][]string{public, private} {
		for _, raw := range list {
			remote, err := normalizeRemote(raw)
			if err != nil || !strings.HasPrefix(remote, "github.com/") {
				continue
			}
			if err := setRepoPrivateTx(tx, remote, flag == 1, ts); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// RepoPrivate sagt, ob das Repo bekanntermaßen privat ist. Unbekannt heißt false.
func (s *Store) RepoPrivate(project string) (bool, error) {
	if s.reader != nil {
		return s.reader.RepoPrivate(project)
	}
	var private int
	err := s.db.QueryRow(`SELECT private FROM github_repo_visibility WHERE remote=?`, scopeNormalize(project)).Scan(&private)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return private == 1, err
}

// LastenheftSectionDigest sagt, mit welchem Stand der Abschnitt im PR-Text zuletzt
// geschrieben wurde; leer, wenn noch nie.
func (s *Store) LastenheftSectionDigest(project string, pr int64) (string, error) {
	if s.reader != nil {
		return s.reader.LastenheftSectionDigest(project, pr)
	}
	var d string
	err := s.db.QueryRow(`SELECT digest FROM github_pr_sections WHERE project=? AND pr=?`, scopeNormalize(project), pr).Scan(&d)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return d, err
}

// MarkLastenheftSection merkt sich den Stand des Abschnitts im PR-Text.
func (s *Store) MarkLastenheftSection(project string, pr int64, digest string) error {
	if s.writer != nil {
		return queueWrite(s, []any{project, pr, digest}, func(d *Store, p []any) error {
			return d.MarkLastenheftSection(p[0].(string), p[1].(int64), p[2].(string))
		})
	}
	_, err := s.db.Exec(`INSERT INTO github_pr_sections(project,pr,digest,published_at) VALUES(?,?,?,?)
		ON CONFLICT(project,pr) DO UPDATE SET digest=excluded.digest, published_at=excluded.published_at`,
		scopeNormalize(project), pr, digest, now())
	return err
}
