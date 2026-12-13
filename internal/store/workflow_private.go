package store

import (
	"database/sql"
	"sort"
)

// Workflows read every session of a project, whatever its owner shared
// (REQ-833, AC-833.10, KN-5650). What comes out of a private session belongs to
// its owner until a person accepts it: the proposals, the verdicts, the
// quotes, the tally and the text of the run. This file holds the marks that
// say whose a thing is.
//
// An owner is the account number of the person whose private session a result
// was taken from; 0 means nobody's in particular, which every member reads. A
// run that read private sessions lists their owners; its full text (the
// inputs hold the quotes) is read by a viewer only when each of those owners is
// the viewer. Accepting a proposal sets its owner back to 0 (SettleWorkflowResult).

const workflowPrivateSchema = `
CREATE TABLE IF NOT EXISTS workflow_run_private(
  run_id INTEGER NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
  owner INTEGER NOT NULL,
  PRIMARY KEY(run_id, owner)) WITHOUT ROWID;
`

// ensureWorkflowPrivate adds the owner marks to the tables of results, dry
// results and balances.
func ensureWorkflowPrivate(db *sql.DB) error {
	for _, t := range []string{"workflow_run_results", "workflow_dry_results", "workflow_run_balances"} {
		if err := addColumnIfMissing(db, t, "owner", "INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	return nil
}

// SetWorkflowRunPrivate notes the owners of the private sessions a run read.
func (s *Store) SetWorkflowRunPrivate(runID int64, owners []int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{runID, owners}, func(d *Store, p []any) error {
			return d.SetWorkflowRunPrivate(p[0].(int64), p[1].([]int64))
		})
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM workflow_run_private WHERE run_id=?`, runID); err != nil {
		return err
	}
	for _, o := range uniqueOwners(owners) {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO workflow_run_private(run_id, owner) SELECT id, ? FROM workflow_runs WHERE id=?`, o, runID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// WorkflowRunPrivateOwners lists the owners of the private sessions a run read.
func (s *Store) WorkflowRunPrivateOwners(runID int64) []int64 {
	if s.reader != nil {
		return s.reader.WorkflowRunPrivateOwners(runID)
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT owner FROM workflow_run_private WHERE run_id=? ORDER BY owner`, runID)
	if err != nil {
		// Unknown counts as private to everybody: a failing read hides the text.
		return []int64{-1}
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var o int64
		if rows.Scan(&o) == nil {
			out = append(out, o)
		}
	}
	if rows.Err() != nil {
		return []int64{-1}
	}
	return out
}

// PrivateHiddenFrom says whether a run with these owners keeps its text from the
// viewer: unless each owner is the viewer, the inputs and the answer hold words
// of a person who did not share them.
func PrivateHiddenFrom(owners []int64, viewer int64) bool {
	for _, o := range owners {
		if o != viewer || viewer <= 0 {
			return true
		}
	}
	return false
}

// SeesOwned says whether the viewer reads a thing that belongs to an owner
// (0: nobody's in particular).
func (a *ProjectAccess) SeesOwned(owner int64) bool {
	return owner == 0 || (a != nil && a.valid && a.account != 0 && a.account == owner)
}

// ViewerAccount is the account number of the viewer, 0 for none.
func (a *ProjectAccess) ViewerAccount() int64 {
	if a == nil || !a.valid {
		return 0
	}
	return a.account
}

// SessionOwnerID is the account a session belongs to; an old session without
// an account belongs to the owner of the instance.
func (s *Store) SessionOwnerID(sess Session) int64 {
	if s.reader != nil {
		return s.reader.SessionOwnerID(sess)
	}
	return effectiveOwner(sess.AccountID, instanceOwnerID(s.db))
}

// workflowNoteOwner is the owner of the proposal a staged note of a workflow
// stands for: the account whose private session the proposal came from, 0 for
// a note of nobody's in particular or one that is no proposal.
func (s *Store) workflowNoteOwner(noteID int64) int64 {
	if s.reader != nil {
		return s.reader.workflowNoteOwner(noteID)
	}
	var owner int64
	// Whatever state the result is in: a proposal that was rejected stays its
	// owner's, and only an acceptance or a release clears the mark.
	if err := s.db.QueryRowContext(s.ctx(), `SELECT owner FROM workflow_run_results WHERE note_id=? ORDER BY id DESC LIMIT 1`, noteID).Scan(&owner); err != nil {
		// A note of a workflow without its result row (not written yet, or
		// unreadable) is held from everybody: the mark is written after the
		// note, and a failing read must not make it public (-1).
		return -1
	}
	return owner
}

// workflowNoteHeldFrom says whether a staged note of a workflow is kept from
// the viewer (a zero viewer: from everybody).
func (s *Store) workflowNoteHeldFrom(k Knowledge, viewer int64) bool {
	if k.Harness != "workflow" || k.Confidence != "staged" {
		return false
	}
	owner := s.workflowNoteOwner(k.ID)
	return owner != 0 && owner != viewer
}

// ownsWorkflowNote: the staged note is a proposal of a workflow taken from the
// private session of the viewer.
func (a *ProjectAccess) ownsWorkflowNote(k Knowledge) bool {
	if k.Harness != "workflow" || k.Confidence != "staged" {
		return false
	}
	owner := a.st.workflowNoteOwner(k.ID)
	return owner != 0 && a.ViewerAccount() == owner
}

// ReleaseWorkflowResult hands a proposal from a private session to everybody
// who may read the run: its owner decided to show it. It stays a proposal.
func (s *Store) ReleaseWorkflowResult(id int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{id}, func(d *Store, p []any) error { return d.ReleaseWorkflowResult(p[0].(int64)) })
	}
	_, err := s.db.Exec(`UPDATE workflow_run_results SET owner=0 WHERE id=? AND state='proposed'`, id)
	return err
}

// ReleaseWorkflowNote is ReleaseWorkflowResult for the result a staged note
// stands for (the API and MCP release a note by its number).
func (s *Store) ReleaseWorkflowNote(noteID int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{noteID}, func(d *Store, p []any) error { return d.ReleaseWorkflowNote(p[0].(int64)) })
	}
	_, err := s.db.Exec(`UPDATE workflow_run_results SET owner=0 WHERE note_id=? AND state='proposed'`, noteID)
	return err
}

// WorkflowNoteOwner is the owner of the proposal a note stands for (0: none).
func (s *Store) WorkflowNoteOwner(noteID int64) int64 {
	if s.reader != nil {
		return s.reader.WorkflowNoteOwner(noteID)
	}
	return s.workflowNoteOwner(noteID)
}

// uniqueOwners is a sorted list without repeats and without zeros.
func uniqueOwners(in []int64) []int64 {
	seen := map[int64]bool{}
	var out []int64
	for _, o := range in {
		if o != 0 && !seen[o] {
			seen[o] = true
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// workflowNotePrivateSQL is true for a staged note of a workflow that is not
// everybody's: taken from a private session, or without a result row (REQ-833).
// Every reader that is not the access filter (snapshots, explanations,
// embeddings) leaves such a note out with it.
func workflowNotePrivateSQL(alias string) string {
	return `(` + alias + `.harness='workflow' AND ` + alias + `.confidence='staged' AND NOT EXISTS (SELECT 1 FROM workflow_run_results w WHERE w.note_id=` + alias + `.id AND w.owner=0))`
}

// workflowNotePrivate says it for one note.
func (s *Store) workflowNotePrivate(id int64) bool {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM knowledge k WHERE k.id=? AND `+workflowNotePrivateSQL("k"), id).Scan(&n)
	return err != nil || n > 0
}
