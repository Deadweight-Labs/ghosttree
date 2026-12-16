package store

import "database/sql"

// Check-ins of the intake (REQ-833, AC-833.7): a run that looks at a pull
// request while it is open (a push, the daily schedule, a start by hand) reads
// only what came after the last look, and writes its result into ONE note per
// pull request or package that is carried forward, not into new proposals per
// run. The note lives here, in ghosttree; nothing is written to GitHub.
//
// workflow_checkin_seen remembers per session how many of the typed messages
// were examined; the next check-in starts after them. workflow_checkins holds
// the sums the note shows. A dry run records neither.

const workflowCheckinSchema = `
CREATE TABLE IF NOT EXISTS workflow_checkins(
  project TEXT NOT NULL,
  subject_kind TEXT NOT NULL,
  subject_id TEXT NOT NULL,
  owner INTEGER NOT NULL DEFAULT 0,
  checkins INTEGER NOT NULL DEFAULT 0,
  captured INTEGER NOT NULL DEFAULT 0,
  done INTEGER NOT NULL DEFAULT 0,
  new_wishes INTEGER NOT NULL DEFAULT 0,
  last_run INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(project, subject_kind, subject_id, owner)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS workflow_checkin_seen(
  project TEXT NOT NULL,
  subject_kind TEXT NOT NULL,
  subject_id TEXT NOT NULL,
  session TEXT NOT NULL,
  messages INTEGER NOT NULL DEFAULT 0,
  at TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(project, subject_kind, subject_id, session)) WITHOUT ROWID;
`

// Subjects a check-in is kept for.
const (
	CheckinPR      = "pr"
	CheckinPackage = "package"
	// CheckinUnassigned keeps, per project, what the daily look at the turns no
	// pull request or issue carries has read (REQ-881, AC-881.9).
	CheckinUnassigned = "unassigned"
)

// WorkflowCheckin is the note of a pull request or package: what the intake
// found over all its check-ins. Open is what still waits for a person among
// the proposals the viewer may read.
type WorkflowCheckin struct {
	Project     string `json:"project"`
	SubjectKind string `json:"subject_kind"`
	SubjectID   string `json:"subject_id"`
	Checkins    int    `json:"checkins"`
	// Captured counts the wishes that were already recorded (also in part),
	// Done those the change delivered, New those that became a proposal.
	Captured  int    `json:"captured"`
	Done      int    `json:"done"`
	New       int    `json:"new"`
	Open      int    `json:"open"`
	LastRun   int64  `json:"last_run"`
	UpdatedAt string `json:"updated_at"`
}

// WorkflowCheckinInput is what one check-in adds.
type WorkflowCheckinInput struct {
	Project, SubjectKind, SubjectID string
	RunID                           int64
	// Owner: the account whose private sessions the counts are about, 0 for shared ones.
	Owner int64
	// Seen is, per session (public address), how many typed messages the run
	// has now examined (a slice: the writer queue takes no map of numbers).
	Seen                []CheckinSeen
	Captured, Done, New int
}

// CheckinSeen is how many typed messages of a session a check-in examined, and
// the line of the last one (REQ-881: a run reads the turns of a session that
// came after it; -1 when unknown).
type CheckinSeen struct {
	Session  string
	Messages int
	Seq      int
}

// WorkflowCheckinSeen is, per session, how many typed messages earlier
// check-ins examined.
func (s *Store) WorkflowCheckinSeen(project, kind, id string) map[string]int {
	if s.reader != nil {
		return s.reader.WorkflowCheckinSeen(project, kind, id)
	}
	out := map[string]int{}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT session, messages FROM workflow_checkin_seen WHERE project=? AND subject_kind=? AND subject_id=?`, scopeNormalize(project), kind, id)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var ses string
		var n int
		if rows.Scan(&ses, &n) == nil {
			out[ses] = n
		}
	}
	return out
}

// WorkflowSeenSeq is, per session, the line of the last typed message earlier
// runs about the subject examined (REQ-881). Sessions only a run before turns
// were read looked at have no line and are left out: their messages are read
// again, and what was proposed from them is not proposed twice
// (WorkflowProposedWishes).
func (s *Store) WorkflowSeenSeq(project, kind, id string) map[string]int {
	if s.reader != nil {
		return s.reader.WorkflowSeenSeq(project, kind, id)
	}
	out := map[string]int{}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT session, seq FROM workflow_checkin_seen WHERE project=? AND subject_kind=? AND subject_id=? AND seq>=0`, scopeNormalize(project), kind, id)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var ses string
		var n int
		if rows.Scan(&ses, &n) == nil {
			out[ses] = n
		}
	}
	return out
}

// RecordWorkflowSeen remembers what a run examined of each session without a
// note: a merge reads what came after the check-ins of its pull request, and
// the daily look at what no pull request carries reads every message once
// (REQ-881). The line only grows.
func (s *Store) RecordWorkflowSeen(project, kind, id string, seen []CheckinSeen) error {
	if s.writer != nil {
		return queueWrite(s, []any{project, kind, id, seen}, func(d *Store, p []any) error {
			return d.RecordWorkflowSeen(p[0].(string), p[1].(string), p[2].(string), p[3].([]CheckinSeen))
		})
	}
	project = scopeNormalize(project)
	if project == "" || kind == "" || id == "" {
		return ErrInvalidInput
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := putSeen(tx, project, kind, id, seen, now()); err != nil {
		return err
	}
	return tx.Commit()
}

func putSeen(tx *sql.Tx, project, kind, id string, seen []CheckinSeen, ts string) error {
	for _, v := range seen {
		if _, err := tx.Exec(`INSERT INTO workflow_checkin_seen(project,subject_kind,subject_id,session,messages,seq,at,first_at) VALUES(?,?,?,?,?,?,?,?)
			ON CONFLICT(project,subject_kind,subject_id,session) DO UPDATE SET messages=MAX(messages, excluded.messages), seq=MAX(seq, excluded.seq), at=excluded.at,
			first_at=CASE WHEN first_at='' THEN excluded.first_at ELSE first_at END`,
			project, kind, id, v.Session, v.Messages, v.Seq, ts, ts); err != nil {
			return err
		}
	}
	return nil
}

// RecordWorkflowCheckin carries the note of a subject forward by one check-in.
// What was examined only grows: a session never goes back to a smaller count.
func (s *Store) RecordWorkflowCheckin(in WorkflowCheckinInput) error {
	if s.writer != nil {
		return queueWrite(s, []any{in}, func(d *Store, p []any) error { return d.RecordWorkflowCheckin(p[0].(WorkflowCheckinInput)) })
	}
	project := scopeNormalize(in.Project)
	if project == "" || in.SubjectKind == "" || in.SubjectID == "" {
		return ErrInvalidInput
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := now()
	if _, err := tx.Exec(`INSERT INTO workflow_checkins(project,subject_kind,subject_id,owner,checkins,captured,done,new_wishes,last_run,updated_at) VALUES(?,?,?,?,1,?,?,?,?,?)
		ON CONFLICT(project,subject_kind,subject_id,owner) DO UPDATE SET checkins=checkins+1, captured=captured+excluded.captured, done=done+excluded.done,
		new_wishes=new_wishes+excluded.new_wishes, last_run=excluded.last_run, updated_at=excluded.updated_at`,
		project, in.SubjectKind, in.SubjectID, in.Owner, in.Captured, in.Done, in.New, in.RunID, ts); err != nil {
		return err
	}
	if err := putSeen(tx, project, in.SubjectKind, in.SubjectID, in.Seen, ts); err != nil {
		return err
	}
	return tx.Commit()
}

// WorkflowCheckinOf reads the note of a subject for a viewer; ok is false
// without a check-in. Open counts the proposals of the examined sessions that
// still wait and that the viewer may read: a proposal from somebody's private
// session is counted for its owner only.
func (s *Store) WorkflowCheckinOf(project, kind, id string, viewer int64) (WorkflowCheckin, bool) {
	if s.reader != nil {
		return s.reader.WorkflowCheckinOf(project, kind, id, viewer)
	}
	project = scopeNormalize(project)
	c := WorkflowCheckin{Project: project, SubjectKind: kind, SubjectID: id}
	// Summed over what the viewer may read: the shared counts and their own.
	var n int
	err := s.db.QueryRowContext(s.ctx(), `SELECT COUNT(*), COALESCE(MAX(checkins),0), COALESCE(SUM(captured),0), COALESCE(SUM(done),0), COALESCE(SUM(new_wishes),0), COALESCE(MAX(last_run),0), COALESCE(MAX(updated_at),'')
		FROM workflow_checkins WHERE project=? AND subject_kind=? AND subject_id=? AND (owner=0 OR owner=?)`,
		project, kind, id, viewer).Scan(&n, &c.Checkins, &c.Captured, &c.Done, &c.New, &c.LastRun, &c.UpdatedAt)
	if err != nil || n == 0 {
		return WorkflowCheckin{}, false
	}
	_ = s.db.QueryRowContext(s.ctx(), `SELECT COUNT(*) FROM workflow_run_results r WHERE r.project=? AND r.state='proposed' AND (r.owner=0 OR r.owner=?)
		AND json_valid(r.payload) AND json_extract(r.payload,'$.session') IN (SELECT session FROM workflow_checkin_seen WHERE project=? AND subject_kind=? AND subject_id=?)`,
		project, viewer, project, kind, id).Scan(&c.Open)
	return c, true
}

// The first form of workflow_checkins had no owner and a key of three columns.
// parkOldCheckins renames such a table out of the way before the schema makes
// the new one; copyOldCheckins moves its rows over (as shared counts) and drops
// it. Both can run again after a stop in between, and do nothing on a database
// that never had the old table.
func parkOldCheckins(db *sql.DB) error {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('workflow_checkins') WHERE name='owner'`).Scan(&n); err != nil {
		return err
	}
	var exists int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='workflow_checkins'`).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 || n > 0 {
		return nil
	}
	_, err := db.Exec(`ALTER TABLE workflow_checkins RENAME TO workflow_checkins_old`)
	return err
}

func copyOldCheckins(db *sql.DB) error {
	var exists int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='workflow_checkins_old'`).Scan(&exists); err != nil || exists == 0 {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT OR IGNORE INTO workflow_checkins(project,subject_kind,subject_id,owner,checkins,captured,done,new_wishes,last_run,updated_at)
		SELECT project,subject_kind,subject_id,0,checkins,captured,done,new_wishes,last_run,updated_at FROM workflow_checkins_old`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DROP TABLE workflow_checkins_old`); err != nil {
		return err
	}
	return tx.Commit()
}
