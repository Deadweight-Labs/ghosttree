package store

import (
	"database/sql"
	"sort"
	"strings"
)

// Eigene Sessions mit dem Projekt teilen, als Einstellung je Konto und Projekt
// (REQ-833). Der Weg ist derselbe wie beim Teilen einer einzelnen Session:
// setVisibility schreibt die Stufe, den Spiegel shared und den Audit-Eintrag.
// Neu sind nur die gemerkte Einstellung und das Nachfüllen.
//
// Die Einstellung wirkt beim Anlegen einer Session und wenn sie zum ersten Mal
// diesem Projekt zugeordnet wird; eine Session, die der Besitzer danach wieder
// privat stellt, bleibt privat. Das Ausschalten nimmt nichts zurück, was schon
// geteilt ist (wie bei GitHub).
const sessionShareSchema = `
CREATE TABLE IF NOT EXISTS session_share_defaults(
  account_id INTEGER NOT NULL REFERENCES persons(id) ON DELETE CASCADE,
  project TEXT NOT NULL,
  set_at TEXT NOT NULL,
  PRIMARY KEY(account_id, project)) WITHOUT ROWID;
`

// SessionShareSetting ist die Zeile einer Person für ein Projekt.
type SessionShareSetting struct {
	Project string `json:"project"`
	// Default: neue Sessions dieser Person in diesem Projekt werden geteilt.
	Default bool `json:"default"`
	// Mine zählt die eigenen Sessions im Projekt, Private davon die noch nicht
	// geteilten.
	Mine    int `json:"mine"`
	Private int `json:"private"`
}

// ownSessionClause wählt die Sessions eines Kontos; Altbestand ohne Konto
// gehört dem Instanz-Owner.
const ownSessionClause = `(account_id = ? OR (account_id = 0 AND ? = ?))`

// ownPrivateWhere: eigene, noch nicht geteilte Sessions eines Projekts. Eine
// alte Zeile mit shared=1 ohne Stufe gilt als geteilt (scanSession).
const ownPrivateWhere = `project = ? AND ` + ownSessionClause + ` AND shared = 0 AND visibility IN ('', 'private')`

// memberOfProject prüft die Mitgliedschaft des Kontos; wer keine hat, erfährt
// nichts vom Projekt.
func memberOfProjectTx(q rowQuerier, remote string, account int64) bool {
	return projectRoleTx(q, remote, account).Any()
}

// SessionShareSettings listet die Projekte, in denen das Konto Mitglied ist und
// eigene Sessions hat oder die Einstellung gesetzt hat.
func (s *Store) SessionShareSettings(principal string) ([]SessionShareSetting, error) {
	if s.reader != nil {
		return s.reader.SessionShareSettings(principal)
	}
	acct, err := parsePersonPrincipalID(principal)
	if err != nil {
		return nil, ErrNotSessionOwner
	}
	roles, _ := s.AccountRoles(principal)
	owner := instanceOwnerID(s.db)
	byProject := map[string]*SessionShareSetting{}
	rows, err := s.db.Query(`SELECT project, COUNT(*),
		SUM(CASE WHEN shared = 0 AND visibility IN ('', 'private') THEN 1 ELSE 0 END)
		FROM sessions WHERE project <> '' AND `+ownSessionClause+` GROUP BY project`, acct, acct, owner)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p string
		var n, priv int
		if err := rows.Scan(&p, &n, &priv); err != nil {
			rows.Close()
			return nil, err
		}
		if roles[p].Any() {
			byProject[p] = &SessionShareSetting{Project: p, Mine: n, Private: priv}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	drows, err := s.db.Query(`SELECT project FROM session_share_defaults WHERE account_id=?`, acct)
	if err != nil {
		return nil, err
	}
	defer drows.Close()
	for drows.Next() {
		var p string
		if err := drows.Scan(&p); err != nil {
			return nil, err
		}
		if !roles[p].Any() {
			continue
		}
		if byProject[p] == nil {
			byProject[p] = &SessionShareSetting{Project: p}
		}
		byProject[p].Default = true
	}
	if err := drows.Err(); err != nil {
		return nil, err
	}
	out := make([]SessionShareSetting, 0, len(byProject))
	for _, v := range byProject {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Project < out[j].Project })
	return out, nil
}

// SessionShareDefault sagt, ob das Konto für das Projekt teilt.
func (s *Store) SessionShareDefault(principal, remote string) bool {
	if s.reader != nil {
		return s.reader.SessionShareDefault(principal, remote)
	}
	acct, err := parsePersonPrincipalID(principal)
	if err != nil {
		return false
	}
	return sessionShareDefaultTx(s.db, acct, remote)
}

func sessionShareDefaultTx(q rowQuerier, acct int64, remote string) bool {
	var n int
	_ = q.QueryRow(`SELECT COUNT(*) FROM session_share_defaults WHERE account_id=? AND project=?`, acct, remote).Scan(&n)
	return n > 0
}

// sessionShareTarget prüft Person und Projekt: nur die eigene Person, nur ein
// Projekt, in dem sie Mitglied ist. Alles andere antwortet wie ein Projekt, das
// es nicht gibt.
func (s *Store) sessionShareTarget(principal, remote string) (int64, string, error) {
	acct, err := parsePersonPrincipalID(principal)
	if err != nil {
		return 0, "", ErrNotSessionOwner
	}
	remote, err = normalizeRemote(remote)
	if err != nil {
		return 0, "", err
	}
	if !memberOfProjectTx(s.db, remote, acct) {
		return 0, "", ErrProjectNotFound
	}
	return acct, remote, nil
}

// SetSessionShareDefault schaltet die Einstellung für das Konto und das Projekt.
// Ausschalten lässt geteilte Sessions geteilt.
func (s *Store) SetSessionShareDefault(principal, remote string, on bool) error {
	if s.writer != nil {
		return queueWrite(s, []any{principal, remote, on}, func(d *Store, p []any) error {
			return d.SetSessionShareDefault(p[0].(string), p[1].(string), p[2].(bool))
		})
	}
	acct, remote, err := s.sessionShareTarget(principal, remote)
	if err != nil {
		return err
	}
	if on {
		_, err = s.db.Exec(`INSERT INTO session_share_defaults(account_id, project, set_at) VALUES(?,?,?)
			ON CONFLICT(account_id, project) DO NOTHING`, acct, remote, now())
		return err
	}
	_, err = s.db.Exec(`DELETE FROM session_share_defaults WHERE account_id=? AND project=?`, acct, remote)
	return err
}

// CountOwnPrivateSessions ist die Vorschau des Nachfüllens: wie viele eigene
// Sessions im Projekt noch privat sind.
func (s *Store) CountOwnPrivateSessions(principal, remote string) (int, error) {
	if s.reader != nil {
		return s.reader.CountOwnPrivateSessions(principal, remote)
	}
	acct, remote, err := s.sessionShareTarget(principal, remote)
	if err != nil {
		return 0, err
	}
	var n int
	err = s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE `+ownPrivateWhere,
		remote, acct, acct, instanceOwnerID(s.db)).Scan(&n)
	return n, err
}

// ShareOwnSessions teilt alle eigenen, noch privaten Sessions des Projekts mit
// dem Projekt (Stufe project) und schreibt je Session den Audit-Eintrag, den
// auch das Teilen einer einzelnen Session schreibt. Es antwortet mit der Zahl.
func (s *Store) ShareOwnSessions(principal, remote string) (int, error) {
	if s.writer != nil {
		return queueValue(s, []any{principal, remote}, func(d *Store, p []any) (int, error) {
			return d.ShareOwnSessions(p[0].(string), p[1].(string))
		})
	}
	acct, remote, err := s.sessionShareTarget(principal, remote)
	if err != nil {
		return 0, err
	}
	// Read before the transaction: a store with one connection would wait on itself.
	args := []any{remote, acct, acct, instanceOwnerID(s.db)}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	ts := now()
	if _, err := tx.Exec(`INSERT INTO session_share_events(session_id, old_level, new_level, actor, created_at)
		SELECT id, 'private', ?, ?, ? FROM sessions WHERE `+ownPrivateWhere,
		append([]any{VisProject, principalOfID(acct), ts}, args...)...); err != nil {
		return 0, err
	}
	res, err := tx.Exec(`UPDATE sessions SET visibility=?, shared=1 WHERE `+ownPrivateWhere,
		append([]any{VisProject}, args...)...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(n), nil
}

// applyShareDefault teilt eine Session, die gerade angelegt oder zum ersten Mal
// einem Projekt zugeordnet wurde, wenn ihr Besitzer das für das Projekt will.
// Ein Fehler lässt die Session privat; der Upload gilt.
func applyShareDefault(db *sql.DB, id, acct int64, project string) error {
	project = strings.TrimSpace(project)
	if project == "" || !(sessionShareDefaultTx(db, acct, project) || orgShareOnForProject(db, project)) || !memberOfProjectTx(db, project, acct) {
		return nil
	}
	// The organization's setting shares only what members who may read
	// transcripts wrote, not a guest's.
	if !sessionShareDefaultTx(db, acct, project) && !projectRoleTx(db, project, acct).Has(RightTranscriptReadShared) {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE sessions SET visibility=?, shared=1 WHERE id=? AND shared=0 AND visibility IN ('', 'private')`, VisProject, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		if _, err := tx.Exec(`INSERT INTO session_share_events(session_id, old_level, new_level, actor, created_at) VALUES(?,?,?,?,?)`,
			id, VisPrivate, VisProject, principalOfID(acct), now()); err != nil {
			return err
		}
	}
	return tx.Commit()
}
