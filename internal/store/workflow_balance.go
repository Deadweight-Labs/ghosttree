package store

import (
	"database/sql"
	"strings"
)

// The balance of an intake run (REQ-833): per session, how many wishes the run
// found and how each was judged. It is data on the run, not text: the run page
// shows it and the insights read it later without parsing anything.

const workflowBalanceSchema = `
CREATE TABLE IF NOT EXISTS workflow_run_balances(
  run_id INTEGER NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
  session TEXT NOT NULL,
  wishes INTEGER NOT NULL DEFAULT 0,
  captured INTEGER NOT NULL DEFAULT 0,
  partial INTEGER NOT NULL DEFAULT 0,
  done INTEGER NOT NULL DEFAULT 0,
  new_idea INTEGER NOT NULL DEFAULT 0,
  new_pain INTEGER NOT NULL DEFAULT 0,
  new_request INTEGER NOT NULL DEFAULT 0,
  new_criterion INTEGER NOT NULL DEFAULT 0,
  discarded INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(run_id, session));
`

// WorkflowBalance is the tally of one session in one run. Wishes counts the
// judgements that stood (Captured + Partial + Done + the New* kinds); Discarded
// counts the ones the block threw away (no quote found, no valid reference).
type WorkflowBalance struct {
	RunID      int64  `json:"run_id,omitempty"`
	Session    string `json:"session,omitempty"`
	Wishes     int    `json:"wishes"`
	Captured   int    `json:"captured"`
	Partial    int    `json:"partial"`
	Done       int    `json:"done"`
	NewIdea    int    `json:"new_idea"`
	NewPain    int    `json:"new_pain"`
	NewRequest int    `json:"new_request"`
	// NewCriterion counts new wishes that became a criterion of an existing issue.
	NewCriterion int `json:"new_criterion"`
	Discarded    int `json:"discarded"`
	// Owner is the account whose private session this row tallies (0: a shared
	// one): the row, which names the session, is read by that account alone.
	Owner int64 `json:"-"`
}

// New is the number of wishes judged new, of any kind.
func (b WorkflowBalance) New() int { return b.NewIdea + b.NewPain + b.NewRequest + b.NewCriterion }

// Add sums another tally into this one.
func (b *WorkflowBalance) Add(o WorkflowBalance) {
	b.Wishes += o.Wishes
	b.Captured += o.Captured
	b.Partial += o.Partial
	b.Done += o.Done
	b.NewIdea += o.NewIdea
	b.NewPain += o.NewPain
	b.NewRequest += o.NewRequest
	b.NewCriterion += o.NewCriterion
	b.Discarded += o.Discarded
}

// SetWorkflowBalance stores the tally of a run, replacing an earlier one.
func (s *Store) SetWorkflowBalance(runID int64, rows []WorkflowBalance) error {
	if s.writer != nil {
		return queueWrite(s, []any{runID, rows}, func(d *Store, p []any) error {
			return d.SetWorkflowBalance(p[0].(int64), p[1].([]WorkflowBalance))
		})
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM workflow_run_balances WHERE run_id=?`, runID); err != nil {
		return err
	}
	for _, b := range rows {
		if _, err := tx.Exec(`INSERT INTO workflow_run_balances(run_id,session,wishes,captured,partial,done,new_idea,new_pain,new_request,new_criterion,discarded,owner)
			SELECT id,?,?,?,?,?,?,?,?,?,?,? FROM workflow_runs WHERE id=?`,
			b.Session, b.Wishes, b.Captured, b.Partial, b.Done, b.NewIdea, b.NewPain, b.NewRequest, b.NewCriterion, b.Discarded, b.Owner, runID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// WorkflowBalanceOf lists the tally of a run, one row per session.
func (s *Store) WorkflowBalanceOf(runID int64) ([]WorkflowBalance, error) {
	if s.reader != nil {
		return s.reader.WorkflowBalanceOf(runID)
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT run_id,session,wishes,captured,partial,done,new_idea,new_pain,new_request,new_criterion,discarded,owner
		FROM workflow_run_balances WHERE run_id=? ORDER BY session`, runID)
	if err != nil {
		return nil, err
	}
	return scanBalances(rows)
}

func scanBalances(rows *sql.Rows) ([]WorkflowBalance, error) {
	defer rows.Close()
	var out []WorkflowBalance
	for rows.Next() {
		var b WorkflowBalance
		if err := rows.Scan(&b.RunID, &b.Session, &b.Wishes, &b.Captured, &b.Partial, &b.Done, &b.NewIdea, &b.NewPain, &b.NewRequest, &b.NewCriterion, &b.Discarded, &b.Owner); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// WorkflowBalanceTotals sums the tallies of the real (not dry) runs of a
// project created since the given RFC 3339 time (empty: all). It is the figure
// the insights read: how much of what people asked for was already captured,
// done or new.
func (s *Store) WorkflowBalanceTotals(project, since string) (WorkflowBalance, error) {
	if s.reader != nil {
		return s.reader.WorkflowBalanceTotals(project, since)
	}
	var t WorkflowBalance
	q := `SELECT COALESCE(SUM(b.wishes),0),COALESCE(SUM(b.captured),0),COALESCE(SUM(b.partial),0),COALESCE(SUM(b.done),0),
		COALESCE(SUM(b.new_idea),0),COALESCE(SUM(b.new_pain),0),COALESCE(SUM(b.new_request),0),COALESCE(SUM(b.new_criterion),0),COALESCE(SUM(b.discarded),0)
		FROM workflow_run_balances b JOIN workflow_runs r ON r.id=b.run_id WHERE r.project=? AND r.dry_run=0 AND b.owner=0`
	args := []any{scopeNormalize(project)}
	if strings.TrimSpace(since) != "" {
		q += ` AND r.created_at>=?`
		args = append(args, since)
	}
	err := s.db.QueryRowContext(s.ctx(), q, args...).Scan(&t.Wishes, &t.Captured, &t.Partial, &t.Done, &t.NewIdea, &t.NewPain, &t.NewRequest, &t.NewCriterion, &t.Discarded)
	return t, err
}
