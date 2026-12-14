package store

import (
	"errors"
	"strings"
)

// Ghost coverage (REQ-433): which paths of a project are described, out of date,
// deliberately exempt or missing. The server has no checkout, so two things
// come from the client: the inventory (every tracked file with its blob, as of
// the last checkout that reported) and, for the exemptions, the blob a
// temporary one was bound to. The state of a path is derived from those and the
// stored descriptions (ghost.DeriveCoverage), never stored.

// Kinds of exemption.
const (
	// ExemptPermanent holds for a path or a pattern until someone takes it back.
	ExemptPermanent = "permanent"
	// ExemptTemporary holds for one path and ends when the file changes
	// markedly, at its expiry date or when the named request is done.
	ExemptTemporary = "temporary"
)

// GhostExemption is the decision that a path or a pattern needs no description,
// with the reason, the author and the time. A revoked one stays as a row, so
// the next agent sees what was decided before.
type GhostExemption struct {
	ID      int64  `json:"id"`
	Project string `json:"project"`
	// Pattern is a path, a directory or a glob (ghost.MatchPattern). A temporary
	// exemption names one file.
	Pattern string `json:"pattern"`
	Kind    string `json:"kind"`
	Reason  string `json:"reason"`
	Person  string `json:"person,omitempty"`
	At      string `json:"at"`
	// GitBlob is the version of the file the temporary exemption was decided on.
	GitBlob string `json:"git_blob,omitempty"`
	// ExpiresAt and RequestID end a temporary exemption: a date, or the
	// completion of that request. Both are optional.
	ExpiresAt string `json:"expires_at,omitempty"`
	RequestID int64  `json:"request_id,omitempty"`
	RevokedAt string `json:"revoked_at,omitempty"`
	// Default marks a pattern copied from the built-in starting list.
	Default bool `json:"default,omitempty"`
	// Affected is the number of files of the last file list the pattern covers;
	// worked out when the exemption is shown, never stored.
	Affected int `json:"affected,omitempty"`
	// ByLead: a lead set it. Members' exemptions are checked again with every new
	// file list; Paused ones do not count until a lead sets them again.
	ByLead bool `json:"by_lead,omitempty"`
	Paused bool `json:"paused,omitempty"`
}

// GhostInventoryEntry is one tracked file as the last reporting checkout saw it.
type GhostInventoryEntry struct {
	Path    string `json:"path"`
	GitBlob string `json:"git_blob"`
	Lines   int    `json:"lines,omitempty"`
	// Drift is how much of the file changed against the version that was
	// described or exempted, in percent; -1 when it is unknown or there is
	// nothing to compare against.
	Drift int `json:"drift"`
}

// GhostInventory is the snapshot of a project's files.
type GhostInventory struct {
	Project string                `json:"project"`
	Branch  string                `json:"branch,omitempty"`
	At      string                `json:"at,omitempty"`
	Entries []GhostInventoryEntry `json:"entries"`
}

// MaxGhostInventory bounds one snapshot; a repository above it is not one this
// number is meant for, and the coverage says so instead of cutting silently.
const MaxGhostInventory = 50000

// PutGhostInventory replaces the snapshot of a project.
func (s *Store) PutGhostInventory(inv GhostInventory) error {
	if s.writer != nil {
		return queueWrite(s, []any{inv}, func(d *Store, p []any) error { return d.PutGhostInventory(p[0].(GhostInventory)) })
	}
	if inv.Project == "" {
		return errors.New("project is required")
	}
	if len(inv.Entries) > MaxGhostInventory {
		return errors.New("inventory too large")
	}
	for _, e := range inv.Entries {
		if len(e.Path) > 1024 {
			return errors.New("path too long")
		}
	}
	at := inv.At
	if at == "" {
		at = now()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM ghost_inventory WHERE project=?`, inv.Project); err != nil {
		return err
	}
	st, err := tx.Prepare(`INSERT OR REPLACE INTO ghost_inventory(project,path,git_blob,lines,drift) VALUES(?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, e := range inv.Entries {
		if e.Path == "" {
			continue
		}
		if _, err := st.Exec(inv.Project, e.Path, e.GitBlob, e.Lines, e.Drift); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO ghost_inventory_meta(project,branch,at) VALUES(?,?,?)
		ON CONFLICT(project) DO UPDATE SET branch=excluded.branch, at=excluded.at`, inv.Project, inv.Branch, at); err != nil {
		return err
	}
	return tx.Commit()
}

// GhostInventoryOf returns the snapshot of a project; none yet is an empty one.
func (s *Store) GhostInventoryOf(project string) (GhostInventory, error) {
	if s.reader != nil {
		return s.reader.GhostInventoryOf(project)
	}
	inv := GhostInventory{Project: project, Entries: []GhostInventoryEntry{}}
	_ = s.db.QueryRow(`SELECT branch, at FROM ghost_inventory_meta WHERE project=?`, project).Scan(&inv.Branch, &inv.At)
	rows, err := s.db.Query(`SELECT path,git_blob,lines,drift FROM ghost_inventory WHERE project=? ORDER BY path`, project)
	if err != nil {
		return inv, err
	}
	defer rows.Close()
	for rows.Next() {
		var e GhostInventoryEntry
		if err := rows.Scan(&e.Path, &e.GitBlob, &e.Lines, &e.Drift); err != nil {
			return inv, err
		}
		inv.Entries = append(inv.Entries, e)
	}
	return inv, rows.Err()
}

// MaxGhostExemptions bounds the exemptions in force in one project; each is
// matched against every file.
const MaxGhostExemptions = 500

// ErrTooManyExemptions: the project has MaxGhostExemptions in force already.
var ErrTooManyExemptions = errors.New("too many exemptions in force in this project; take some back first")

// GhostExemptionsSeeded says whether the starting list was copied into the project.
func (s *Store) GhostExemptionsSeeded(project string) (bool, error) {
	if s.reader != nil {
		return s.reader.GhostExemptionsSeeded(project)
	}
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM ghost_exemption_seeded WHERE project=?`, project).Scan(&n)
	return n > 0, err
}

// AddGhostExemption records an exemption and returns its number. A permanent
// pattern that is already in force is not added twice.
func (s *Store) AddGhostExemption(e GhostExemption) (int64, error) {
	if err := refuseSecrets("reason", e.Reason); err != nil {
		return 0, err
	}
	if s.writer != nil {
		return queueValue(s, []any{e}, func(d *Store, p []any) (int64, error) { return d.AddGhostExemption(p[0].(GhostExemption)) })
	}
	e.Pattern = strings.Trim(strings.TrimSpace(e.Pattern), "/")
	e.Reason = strings.TrimSpace(e.Reason)
	switch {
	case e.Project == "" || e.Pattern == "":
		return 0, errors.New("project and pattern are required")
	case e.Kind != ExemptPermanent && e.Kind != ExemptTemporary:
		return 0, errors.New("kind is permanent or temporary")
	case e.Reason == "":
		return 0, errors.New("a reason is required")
	case len(e.Reason) > 500:
		return 0, errors.New("reason too long (500 characters at most)")
	}
	if e.At == "" {
		e.At = now()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var inForce int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM ghost_exemptions WHERE project=? AND revoked_at='' AND pattern<>?`, e.Project, e.Pattern).Scan(&inForce)
	if inForce >= MaxGhostExemptions {
		return 0, ErrTooManyExemptions
	}
	// A newer decision about the same pattern replaces the one in force; the old
	// row stays as revoked, so the history is not lost.
	if _, err := tx.Exec(`UPDATE ghost_exemptions SET revoked_at=? WHERE project=? AND pattern=? AND revoked_at=''`,
		e.At, e.Project, e.Pattern); err != nil {
		return 0, err
	}
	defInt, leadInt := 0, 0
	if e.Default {
		defInt = 1
	}
	if e.ByLead {
		leadInt = 1
	}
	res, err := tx.Exec(`INSERT INTO ghost_exemptions(project,pattern,kind,reason,person,at,git_blob,expires_at,request_id,is_default,by_lead)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		e.Project, e.Pattern, e.Kind, e.Reason, e.Person, e.At, e.GitBlob, e.ExpiresAt, e.RequestID, defInt, leadInt)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// RevokeGhostExemption takes an exemption back. It reports false when there is
// none in force with that number in that project.
func (s *Store) RevokeGhostExemption(project string, id int64) (bool, error) {
	if s.writer != nil {
		return queueValue(s, []any{project, id}, func(d *Store, p []any) (bool, error) {
			return d.RevokeGhostExemption(p[0].(string), p[1].(int64))
		})
	}
	res, err := s.db.Exec(`UPDATE ghost_exemptions SET revoked_at=? WHERE id=? AND project=? AND revoked_at=''`, now(), id, project)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SeedGhostExemptions copies the starting list into a project, once. After that
// the list is the project's: a default taken back is not brought back.
func (s *Store) SeedGhostExemptions(project string, defaults []GhostExemption) error {
	if s.writer != nil {
		return queueWrite(s, []any{project, defaults}, func(d *Store, p []any) error {
			return d.SeedGhostExemptions(p[0].(string), p[1].([]GhostExemption))
		})
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT OR IGNORE INTO ghost_exemption_seeded(project, at) VALUES(?,?)`, project, now())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	for _, e := range defaults {
		if _, err := tx.Exec(`INSERT INTO ghost_exemptions(project,pattern,kind,reason,person,at,is_default)
			VALUES(?,?,?,?,'',?,1)`, project, e.Pattern, ExemptPermanent, e.Reason, now()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GhostExemptionsOf lists the exemptions of a project, newest first. Revoked
// ones are included only on request.
func (s *Store) GhostExemptionsOf(project string, withRevoked bool) ([]GhostExemption, error) {
	if s.reader != nil {
		return s.reader.GhostExemptionsOf(project, withRevoked)
	}
	q := `SELECT id,project,pattern,kind,reason,person,at,git_blob,expires_at,request_id,revoked_at,is_default,by_lead,paused
		FROM ghost_exemptions WHERE project=?`
	if !withRevoked {
		q += ` AND revoked_at=''`
	}
	rows, err := s.db.Query(q+` ORDER BY id DESC LIMIT 2000`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GhostExemption{}
	for rows.Next() {
		var e GhostExemption
		var def, lead, paused int
		if err := rows.Scan(&e.ID, &e.Project, &e.Pattern, &e.Kind, &e.Reason, &e.Person, &e.At,
			&e.GitBlob, &e.ExpiresAt, &e.RequestID, &e.RevokedAt, &def, &lead, &paused); err != nil {
			return nil, err
		}
		e.Default, e.ByLead, e.Paused = def == 1, lead == 1, paused == 1
		out = append(out, e)
	}
	return out, rows.Err()
}

// RequestStatesOf returns the state (open, done, dropped) of the requests named
// that belong to the project; other numbers are left out, so the answer never
// tells of a request of another project.
func (s *Store) RequestStatesOf(project string, ids []int64) (map[int64]string, error) {
	if s.reader != nil {
		return s.reader.RequestStatesOf(project, ids)
	}
	out := map[int64]string{}
	for _, id := range ids {
		var st string
		if err := s.db.QueryRow(`SELECT state FROM requests WHERE id=? AND project=?`, id, project).Scan(&st); err == nil {
			out[id] = st
		}
	}
	return out, nil
}

// SetGhostExemptionsPaused sets the paused mark of exemptions in force, by number.
func (s *Store) SetGhostExemptionsPaused(project string, paused map[int64]bool) error {
	if s.writer != nil {
		return queueWrite(s, []any{project, paused}, func(d *Store, p []any) error {
			return d.SetGhostExemptionsPaused(p[0].(string), p[1].(map[int64]bool))
		})
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, on := range paused {
		v := 0
		if on {
			v = 1
		}
		if _, err := tx.Exec(`UPDATE ghost_exemptions SET paused=? WHERE id=? AND project=? AND revoked_at=''`, v, id, project); err != nil {
			return err
		}
	}
	return tx.Commit()
}
