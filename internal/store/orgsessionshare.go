package store

// Sessions im Projekt standardmäßig teilen, als Einstellung der Organisation
// (REQ-833, AC-833.10, KN-5650). Ist sie an, gelten alle Sessions der Projekte
// der Organisation als mit deren Mitgliedern geteilt: die vorhandenen werden
// beim Einschalten geteilt (Stufe project, mit dem Audit-Eintrag des Teilens
// einer Session), neue beim Anlegen (applyShareDefault). Ausschalten nimmt
// nichts zurück; eine Session, die ihr Besitzer danach privat stellt, bleibt
// privat. Nur ein Owner der Organisation darf; die Oberfläche und die API
// verlangen dazu eine Web-Sitzung, kein Token (wie KN-5633).
const orgSessionShareSchema = `
CREATE TABLE IF NOT EXISTS org_session_share(
  org_id INTEGER PRIMARY KEY REFERENCES orgs(id) ON DELETE CASCADE,
  set_by INTEGER NOT NULL DEFAULT 0,
  set_at TEXT NOT NULL DEFAULT '');
`

// orgPrivateWhere: Sessions der Projekte einer Organisation, die noch nicht
// geteilt sind. Eine alte Zeile mit shared=1 ohne Stufe gilt als geteilt.
const orgPrivateWhere = `project IN (SELECT remote FROM projects WHERE org_id = ?) AND shared = 0 AND visibility IN ('', 'private')`

func orgSessionShareOnTx(q rowQuerier, orgID int64) bool {
	var n int
	_ = q.QueryRow(`SELECT COUNT(*) FROM org_session_share WHERE org_id=?`, orgID).Scan(&n)
	return n > 0
}

// orgShareOnForProject: die Organisation des Projekts teilt Sessions standardmäßig.
func orgShareOnForProject(q rowQuerier, project string) bool {
	p, ok := projectTx(q, project)
	return ok && orgSessionShareOnTx(q, p.OrgID)
}

// orgShareable sind die privaten Sessions der Projekte der Organisation, die das
// Einschalten teilt: nur die von Konten, die aktiv sind und im Projekt Mitglied
// mit Transkript-Recht (keine Gäste, keine ehemaligen Mitglieder).
func (s *Store) orgShareable(orgID int64) ([]int64, error) {
	rows, err := s.db.Query(`SELECT id, account_id, project FROM sessions WHERE `+orgPrivateWhere, orgID)
	if err != nil {
		return nil, err
	}
	type cand struct {
		id, account int64
		project     string
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.account, &c.project); err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	owner := instanceOwnerID(s.db)
	ok := map[[2]any]bool{}
	var out []int64
	for _, c := range cands {
		acct := effectiveOwner(c.account, owner)
		key := [2]any{c.project, acct}
		v, seen := ok[key]
		if !seen {
			var state string
			v = s.db.QueryRow(`SELECT state FROM persons WHERE id=?`, acct).Scan(&state) == nil && state == "active" &&
				projectRoleTx(s.db, c.project, acct).Has(RightTranscriptReadShared)
			ok[key] = v
		}
		if v {
			out = append(out, c.id)
		}
	}
	return out, nil
}

// OrgSessionShare ist die Einstellung einer Organisation und die Zahl der
// privaten Sessions, die das Einschalten teilen würde.
type OrgSessionShare struct {
	OrgID   int64 `json:"org_id"`
	On      bool  `json:"on"`
	Private int   `json:"private"`
}

// ownerOfOrg prüft, dass das Konto Owner der Organisation ist; wer es nicht ist,
// erfährt nichts von der Einstellung.
func (s *Store) ownerOfOrg(principal string, orgID int64) (int64, error) {
	acct, err := parsePersonPrincipalID(principal)
	if err != nil {
		return 0, ErrNotOrgOwner
	}
	// The right is the owner's alone (org.ai is held by no other role).
	if !orgCanTx(s.db, orgID, acct, RightOrgAI) {
		return 0, ErrNotOrgOwner
	}
	return acct, nil
}

// OrgSessionShareOf liest die Einstellung für einen Owner der Organisation.
func (s *Store) OrgSessionShareOf(principal string, orgID int64) (OrgSessionShare, error) {
	if s.reader != nil {
		return s.reader.OrgSessionShareOf(principal, orgID)
	}
	if _, err := s.ownerOfOrg(principal, orgID); err != nil {
		return OrgSessionShare{}, err
	}
	out := OrgSessionShare{OrgID: orgID, On: orgSessionShareOnTx(s.db, orgID)}
	ids, err := s.orgShareable(orgID)
	out.Private = len(ids)
	return out, err
}

// SetOrgSessionShare schaltet die Einstellung. Einschalten teilt die
// vorhandenen privaten Sessions der Projekte der Organisation und antwortet mit
// ihrer Zahl; Ausschalten lässt alles, wie es ist.
func (s *Store) SetOrgSessionShare(principal string, orgID int64, on bool) (int, error) {
	if s.writer != nil {
		return queueValue(s, []any{principal, orgID, on}, func(d *Store, p []any) (int, error) {
			return d.SetOrgSessionShare(p[0].(string), p[1].(int64), p[2].(bool))
		})
	}
	acct, err := s.ownerOfOrg(principal, orgID)
	if err != nil {
		return 0, err
	}
	if !on {
		_, err := s.db.Exec(`DELETE FROM org_session_share WHERE org_id=?`, orgID)
		return 0, err
	}
	ids, err := s.orgShareable(orgID)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	ts := now()
	if _, err := tx.Exec(`INSERT INTO org_session_share(org_id, set_by, set_at) VALUES(?,?,?) ON CONFLICT(org_id) DO NOTHING`, orgID, acct, ts); err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		res, err := tx.Exec(`UPDATE sessions SET visibility=?, shared=1 WHERE id=? AND shared=0 AND visibility IN ('', 'private')`, VisProject, id)
		if err != nil {
			return 0, err
		}
		if c, _ := res.RowsAffected(); c > 0 {
			n++
			if _, err := tx.Exec(`INSERT INTO session_share_events(session_id, old_level, new_level, actor, created_at) VALUES(?,?,?,?,?)`, id, VisPrivate, VisProject, principalOfID(acct), ts); err != nil {
				return 0, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}
