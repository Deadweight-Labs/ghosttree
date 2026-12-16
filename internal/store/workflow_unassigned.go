package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/Deadweight-Labs/ghosttree/internal/rawcodec"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

// What the daily look at the turns no pull request or package carries needs of
// the store beyond the check-ins (REQ-881, AC-881.9): reading a session from its
// newest end, the sessions it still owes a look, what every run about any
// subject read of a session, and its own run per owner.

const workflowUnassignedSchema = `
CREATE TABLE IF NOT EXISTS workflow_unassigned_pending(
  project TEXT NOT NULL,
  session_id INTEGER NOT NULL,
  not_before TEXT NOT NULL DEFAULT '',
  at TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(project, session_id)) WITHOUT ROWID;
`

// SessionLastSeq is the line number of the last line of a session, -1 when it
// has none.
func (s *Store) SessionLastSeq(id int64) (int, error) {
	if s.reader != nil {
		return s.reader.SessionLastSeq(id)
	}
	var n int
	err := s.db.QueryRowContext(s.ctx(), `SELECT COALESCE(MAX(seq),-1) FROM session_chunks WHERE session_id=?`, id).Scan(&n)
	return n, err
}

// ReadSessionBefore reads up to limit lines of a session before a line, the
// newest of them, in the order of the session: a reader that cannot take a
// whole session keeps its newest part.
func (s *Store) ReadSessionBefore(id int64, beforeSeq, limit int) ([]Chunk, error) {
	if s.reader != nil {
		return s.reader.ReadSessionBefore(id, beforeSeq, limit)
	}
	if limit <= 0 {
		limit = 200
	}
	harness := s.sessionHarness(id)
	rows, err := s.db.QueryContext(s.ctx(), `SELECT seq, role, text, raw FROM session_chunks
		WHERE session_id = ? AND seq < ? ORDER BY seq DESC LIMIT ?`, id, beforeSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Chunk{}
	for rows.Next() {
		var c Chunk
		var raw rawcodec.Value
		if err := rows.Scan(&c.Seq, &c.Role, &c.Text, &raw); err != nil {
			return nil, err
		}
		if c.Raw, err = s.rawLine(raw); err != nil {
			return nil, fmt.Errorf("session %d chunk %d: %w", id, c.Seq, err)
		}
		c.Text = chunkTextOf(harness, c.Text, c.Raw)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// SessionReadState is what the runs about any subject of a project examined of one
// session: per subject ("pr:42", "package:7", "unassigned:project") the line
// of the last typed message, and when the daily look first read the session.
type SessionReadState struct {
	Seq     map[string]int
	FirstAt string
}

// SeenKey names a subject in SessionReadState.Seq.
func SeenKey(kind, id string) string { return kind + ":" + id }

// WorkflowSeenOfSession is what the runs about any subject of the project
// examined of a session (REQ-881): the daily look reads a turn whose pull request
// was merged only when no run about that pull request read it.
func (s *Store) WorkflowSeenOfSession(project, session string) SessionReadState {
	if s.reader != nil {
		return s.reader.WorkflowSeenOfSession(project, session)
	}
	out := SessionReadState{Seq: map[string]int{}}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT subject_kind, subject_id, seq, first_at FROM workflow_checkin_seen WHERE project=? AND session=? AND seq>=0`, scopeNormalize(project), session)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var kind, id, first string
		var seq int
		if rows.Scan(&kind, &id, &seq, &first) != nil {
			continue
		}
		out.Seq[SeenKey(kind, id)] = seq
		if kind == CheckinUnassigned {
			out.FirstAt = first
		}
	}
	return out
}

// UnassignedPending lists the sessions the daily look still owes a look, with
// the time back to which it reads a session it never read (RFC 3339): those a
// look left for its caps and those whose messages did not fit into the merge of
// their pull request. They are read whether or not they were active lately.
func (s *Store) UnassignedPending(project string) (map[int64]string, error) {
	if s.reader != nil {
		return s.reader.UnassignedPending(project)
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT session_id, not_before FROM workflow_unassigned_pending WHERE project=? ORDER BY not_before, session_id`, scopeNormalize(project))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var nb string
		if err := rows.Scan(&id, &nb); err != nil {
			return nil, err
		}
		out[id] = nb
	}
	return out, rows.Err()
}

// PendingSession is a session the daily look owes a look, with the time back to
// which it reads the session when it never read it (RFC 3339, "" for no bound).
type PendingSession struct {
	SessionID int64
	NotBefore string
}

// SetUnassignedPending notes sessions the daily look owes a look (add, keeping
// the earlier bound of a session noted before) and drops those it read whole
// (done).
func (s *Store) SetUnassignedPending(project string, add []PendingSession, done []int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{project, add, done}, func(d *Store, p []any) error {
			return d.SetUnassignedPending(p[0].(string), p[1].([]PendingSession), p[2].([]int64))
		})
	}
	project = scopeNormalize(project)
	if project == "" {
		return ErrInvalidInput
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := now()
	for _, id := range done {
		if _, err := tx.Exec(`DELETE FROM workflow_unassigned_pending WHERE project=? AND session_id=?`, project, id); err != nil {
			return err
		}
	}
	for _, p := range add {
		if _, err := tx.Exec(`INSERT INTO workflow_unassigned_pending(project,session_id,not_before,at) VALUES(?,?,?,?)
			ON CONFLICT(project,session_id) DO UPDATE SET not_before=MIN(not_before, excluded.not_before), at=excluded.at`, project, p.SessionID, p.NotBefore, ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PackagesOfRequest lists the packages an issue belongs to.
func (s *Store) PackagesOfRequest(requestID int64) ([]requestdomain.Package, error) {
	if s.reader != nil {
		return s.reader.PackagesOfRequest(requestID)
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT `+packageCols+` FROM work_packages WHERE id IN (SELECT package_id FROM work_package_requests WHERE request_id=?) ORDER BY id`, requestID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []requestdomain.Package
	for rows.Next() {
		var p requestdomain.Package
		if err := scanPackage(rows, &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ErrWorkflowPartRun: the run to split is unknown.
var ErrWorkflowPartRun = errors.New("the run to split is unknown")

// QueueWorkflowPartRun queues a run of the same workflow and trigger for one
// part of what a run looks at, as its own run with its own subject: the daily
// intake looks at the turns of each owner's private sessions in a run of its
// own, so that one private session hides only its owner's run and not the
// whole day (REQ-881). The part is idempotent per run and subject, keeps the
// chain depth, the dry run and the person who started the run, and is
// dispatched at once so that it starts nothing else. created is false when
// the part was queued before.
func (s *Store) QueueWorkflowPartRun(parentID int64, subjectKind, subjectID string, data map[string]string) (WorkflowRun, bool, error) {
	if s.writer != nil {
		type out struct {
			run     WorkflowRun
			created bool
		}
		o, err := queueValue(s, []any{parentID, subjectKind, subjectID, data}, func(d *Store, p []any) (out, error) {
			run, created, err := d.QueueWorkflowPartRun(p[0].(int64), p[1].(string), p[2].(string), p[3].(map[string]string))
			return out{run, created}, err
		})
		return o.run, o.created, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return WorkflowRun{}, false, err
	}
	defer tx.Rollback()
	parent, err := scanWorkflowRun(tx.QueryRow(`SELECT `+workflowRunCols+workflowRunFrom+` WHERE r.id=?`, parentID))
	if errors.Is(err, sql.ErrNoRows) {
		return WorkflowRun{}, false, ErrWorkflowPartRun
	}
	if err != nil {
		return WorkflowRun{}, false, err
	}
	ev, err := scanWorkflowEvent(tx.QueryRow(`SELECT `+workflowEventCols+` FROM workflow_events WHERE id=?`, parent.EventID))
	if err != nil {
		return WorkflowRun{}, false, err
	}
	key := "part:" + strconv.FormatInt(parent.ID, 10) + ":" + subjectKind + ":" + subjectID
	var have int64
	if err := tx.QueryRow(`SELECT r.id FROM workflow_runs r JOIN workflow_events e ON e.id=r.event_id WHERE e.dedupe_key=?`, key).Scan(&have); err == nil {
		run, err := scanWorkflowRun(tx.QueryRow(`SELECT `+workflowRunCols+workflowRunFrom+` WHERE r.id=?`, have))
		return run, false, err
	}
	merged := map[string]string{}
	for k, v := range ev.Data {
		merged[k] = v
	}
	for k, v := range data {
		merged[k] = v
	}
	raw, _ := json.Marshal(merged)
	ts := now()
	res, err := tx.Exec(`INSERT INTO workflow_events(kind,project,org_id,subject_kind,subject_id,data,origin_kind,origin_person,origin_run_id,chain_depth,dedupe_key,created_at,dispatched_at)
		VALUES(?,?,?,?,?,?,?,?,0,?,?,?,?)`,
		ev.Kind, ev.Project, ev.OrgID, subjectKind, subjectID, string(raw), ev.Origin.Kind, ev.Origin.Person, ev.ChainDepth, key, ts, ts)
	if err != nil {
		return WorkflowRun{}, false, err
	}
	evID, _ := res.LastInsertId()
	res, err = tx.Exec(`INSERT INTO workflow_runs(org_id,project,workflow,trigger_id,event_id,chain_depth,state,created_at,dry_run,started_by) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		parent.OrgID, parent.Project, parent.Workflow, parent.TriggerID, evID, parent.ChainDepth, RunQueued, ts, boolInt(parent.DryRun), parent.StartedBy)
	if err != nil {
		return WorkflowRun{}, false, err
	}
	runID, _ := res.LastInsertId()
	run, err := scanWorkflowRun(tx.QueryRow(`SELECT `+workflowRunCols+workflowRunFrom+` WHERE r.id=?`, runID))
	if err != nil {
		return WorkflowRun{}, false, err
	}
	return run, true, tx.Commit()
}
