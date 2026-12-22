package store

import (
	"database/sql"
	"errors"
	"fmt"
)

// Closing what the automatic application finds outdated (REQ-918): the target of
// the proposal is settled or gone, so nobody has to look at it again. It ends as
// a person's no ends it: the result is rejected and the note archived. The reason
// ApplyOutdated on the result says that nobody decided it, and the closing can be
// taken back.

// CloseOutdatedProposal closes the open proposal a staged note stands for. by is
// the owner on whose authority the rule or the kind applies. A gardener's note
// whose run is not recorded yet has no result; one that was decided meanwhile is
// left alone (ErrNotCurrent, ErrWorkflowResult). log is the line the gardener's
// rules keep about it, written in the same transaction; nil for a workflow's.
func (s *Store) CloseOutdatedProposal(noteID, by int64, editor string, log *GardenAuto) error {
	if s.writer != nil {
		return queueWrite(s, []any{noteID, by, editor, log}, func(d *Store, p []any) error {
			return d.CloseOutdatedProposal(p[0].(int64), p[1].(int64), p[2].(string), p[3].(*GardenAuto))
		})
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if status, confidence, err := noteStateTx(tx, noteID); err != nil {
		return err
	} else if status != "active" || confidence != "staged" {
		return ErrNotCurrent
	}
	var settled int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM workflow_run_results WHERE note_id=? AND state<>'proposed'`, noteID).Scan(&settled); err != nil {
		return err
	}
	if settled > 0 {
		return ErrWorkflowResult
	}
	// Before the note: its trigger would reject the result without a reason.
	if _, err := tx.Exec(`UPDATE workflow_run_results SET state='rejected', reason=?, decided_by=? WHERE note_id=? AND state='proposed'`, ApplyOutdated, by, noteID); err != nil {
		return err
	}
	if err := setNoteStatusTx(tx, noteID, "deprecated", editor); err != nil {
		return err
	}
	if log != nil {
		if _, err := recordGardenAutoTx(tx, *log); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReopenOutdatedProposal takes CloseOutdatedProposal back: the note is staged
// and open again and its result waits. undone_at stays on the result and on the
// line of the gardener's log, so that the next pass does not close again what a
// person reopened. The caller checks that the proposal was closed that way; a
// note that changed since is left alone (ErrApplyUndo).
func (s *Store) ReopenOutdatedProposal(noteID, by int64, editor string) error {
	if s.writer != nil {
		return queueWrite(s, []any{noteID, by, editor}, func(d *Store, p []any) error {
			return d.ReopenOutdatedProposal(p[0].(int64), p[1].(int64), p[2].(string))
		})
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if status, confidence, err := noteStateTx(tx, noteID); err != nil {
		return err
	} else if status != "deprecated" || confidence != "staged" {
		return ErrApplyUndo
	}
	ts := now()
	if _, err := tx.Exec(`UPDATE workflow_run_results SET state='proposed', reason='', decided_by=0, undone_by=?, undone_at=? WHERE note_id=? AND state='rejected' AND reason=?`,
		by, ts, noteID, ApplyOutdated); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE garden_auto_log SET undone_by=?, undone_at=? WHERE note_id=? AND target_kind=? AND undone_at=''`, by, ts, noteID, GardenAutoClosed); err != nil {
		return err
	}
	if err := setNoteStatusTx(tx, noteID, "active", editor); err != nil {
		return err
	}
	return tx.Commit()
}

// ClosedResultOfNote is the result of a note that CloseOutdatedProposal closed.
func (s *Store) ClosedResultOfNote(noteID int64) (WorkflowResult, error) {
	if s.reader != nil {
		return s.reader.ClosedResultOfNote(noteID)
	}
	w, err := scanWorkflowResult(s.db.QueryRowContext(s.ctx(), `SELECT `+workflowResultCols+` FROM workflow_run_results WHERE note_id=? AND state='rejected' AND reason=?`, noteID, ApplyOutdated))
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrWorkflowResult
	}
	return w, err
}

// ClosedAsOutdated says whether the automatic application closed the proposal.
func (r WorkflowResult) ClosedAsOutdated() bool {
	return r.State == ResultRejected && r.Reason == ApplyOutdated && r.NoteID > 0
}

// objectTables are the tables of what a proposal can be about.
var objectTables = map[string]string{"request": "requests", "idea": "ideas", "pain": "pains", "feature": "features", "knowledge": "knowledge", "package": "work_packages"}

// ObjectExists says whether an object is there at all, whoever may read it. The
// answer is for the server's own decisions and never for a viewer.
func (s *Store) ObjectExists(kind string, id int64) (bool, error) {
	if s.reader != nil {
		return s.reader.ObjectExists(kind, id)
	}
	table, ok := objectTables[kind]
	if !ok {
		return false, fmt.Errorf("unknown kind of object %q", kind)
	}
	var n int
	err := s.db.QueryRowContext(s.ctx(), `SELECT COUNT(*) FROM `+table+` WHERE id=?`, id).Scan(&n)
	return n > 0, err
}

func noteStateTx(tx *sql.Tx, id int64) (status, confidence string, err error) {
	err = tx.QueryRow(`SELECT status, confidence FROM knowledge WHERE id=?`, id).Scan(&status, &confidence)
	return status, confidence, err
}

func setNoteStatusTx(tx *sql.Tx, id int64, status, editor string) error {
	patch := map[string]string{"status": status}
	sets, args := patchColumns(patch)
	return updateKnowledgeTx(tx, id, patch, sets, args, editor, false)
}
