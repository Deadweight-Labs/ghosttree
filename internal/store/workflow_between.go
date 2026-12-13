package store

import (
	"fmt"
	"strings"
	"time"
)

// Queries of the workflows between the merges (REQ-848): the watchdog, the
// handover at the end of a session, the tidier and the resubmission of
// deferred decisions. Each only states a fact the database holds; what to do
// about it is decided by the block, and never by age alone.

// EndedWork is an active work association whose session the hooks proved over.
type EndedWork struct {
	WorkID, RequestID, SessionRowID int64
	Role, Session, EndedAt, Title   string
	StartedAt                       string
	// Account owns the session (the instance owner for an old session without one).
	Account int64
	// Private: the session is not shared with the project; its transcript and
	// everything told from it belong to its owner (KN-5650).
	Private bool
}

// EndedSessionWork lists the active work of a project whose session is over:
// every agent of the session (subagents aside) was closed by SessionEnd and
// nothing has opened it again, and the last end is not after endedBefore. A
// session name narrows it to that session.
func (s *Store) EndedSessionWork(project, session, endedBefore string) ([]EndedWork, error) {
	if s.reader != nil {
		return s.reader.EndedSessionWork(project, session, endedBefore)
	}
	rows, err := s.db.Query(`SELECT w.id, w.request_id, s.id, w.role, s.external_id, MAX(a.ended_at), r.title, w.started_at,
			CASE WHEN s.account_id=0 THEN ? ELSE s.account_id END,
			NOT (s.shared=1 OR COALESCE(s.visibility,'') NOT IN ('','private'))
		FROM request_work w
		JOIN requests r ON r.id=w.request_id AND r.state='open' AND r.project=?
		JOIN sessions s ON s.id=w.session_id
		JOIN coord_agents a ON a.session_id=s.external_id AND a.session_id<>'' AND COALESCE(a.parent_external_id,'')=''
			AND (a.principal_id='' OR (CASE WHEN s.account_id=0 THEN ? ELSE s.account_id END)=CAST(substr(a.principal_id,8) AS INTEGER))
		WHERE w.state='active' AND (?='' OR s.external_id=?)
		GROUP BY w.id
		HAVING SUM(a.ended_at='')=0 AND MAX(a.ended_at)<=?
		ORDER BY w.id`, instanceOwnerID(s.db), scopeNormalize(project), instanceOwnerID(s.db), session, session, endedBefore)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EndedWork
	for rows.Next() {
		var w EndedWork
		var private int
		if err := rows.Scan(&w.WorkID, &w.RequestID, &w.SessionRowID, &w.Role, &w.Session, &w.EndedAt, &w.Title, &w.StartedAt, &w.Account, &private); err != nil {
			return nil, err
		}
		w.Private = private == 1
		out = append(out, w)
	}
	return out, rows.Err()
}

// HandoverFacts are what the database says a session did on a request, as far
// as the ledger shows it: no model, no transcript.
type HandoverFacts struct {
	// Met are the criteria met on the request since the work began (AC-n.m).
	Met []string
	// Open are the criteria still open (AC-n.m).
	Open []string
	// Knowledge are the entries the session wrote.
	Knowledge []int64
	// Commits are the subject lines of the commits the session made; empty for
	// a private session.
	Commits []string
}

// handoverListMax bounds each list of the facts.
const handoverListMax = 12

// SessionHandoverFacts asks the ledger what the session of the work did.
func (s *Store) SessionHandoverFacts(w EndedWork) (HandoverFacts, error) {
	if s.reader != nil {
		return s.reader.SessionHandoverFacts(w)
	}
	var f HandoverFacts
	ac := func(q string, args ...any) ([]string, error) {
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var req, n int64
			if err := rows.Scan(&req, &n); err != nil {
				return nil, err
			}
			out = append(out, fmt.Sprintf("AC-%d.%d", req, n))
		}
		return out, rows.Err()
	}
	var err error
	if f.Met, err = ac(`SELECT c.request_id, c.number FROM request_activity a JOIN request_criteria c ON ('AC-'||c.id)=a.data
		WHERE a.request_id=? AND a.kind='criterion.met' AND a.created_at>=? ORDER BY a.id LIMIT ?`, w.RequestID, w.StartedAt, handoverListMax); err != nil {
		return f, err
	}
	if f.Open, err = ac(`SELECT request_id, number FROM request_criteria WHERE request_id=? AND state='open' ORDER BY number LIMIT ?`, w.RequestID, handoverListMax); err != nil {
		return f, err
	}
	var project string
	_ = s.db.QueryRow(`SELECT project FROM requests WHERE id=?`, w.RequestID).Scan(&project)
	krows, err := s.db.Query(`SELECT id FROM knowledge WHERE session_ref=? AND project=? AND created_at>=? ORDER BY id LIMIT ?`, w.Session, project, w.StartedAt, handoverListMax)
	if err != nil {
		return f, err
	}
	for krows.Next() {
		var id int64
		if err := krows.Scan(&id); err != nil {
			krows.Close()
			return f, err
		}
		f.Knowledge = append(f.Knowledge, id)
	}
	krows.Close()
	if err := krows.Err(); err != nil || w.Private {
		return f, err
	}
	crows, err := s.db.Query(`SELECT msg_title FROM session_git_events WHERE session_id=? AND kind='commit' AND ok=1 ORDER BY seq LIMIT ?`, w.SessionRowID, handoverListMax)
	if err != nil {
		return f, err
	}
	defer crows.Close()
	for crows.Next() {
		var t string
		if err := crows.Scan(&t); err != nil {
			return f, err
		}
		f.Commits = append(f.Commits, oneLine(t, 100))
	}
	return f, crows.Err()
}

// WaitingQuestion is an open question, approval or blocker that an agent asked
// a person and that nobody answered.
type WaitingQuestion struct {
	AttentionID    int64
	Person         int64
	Reason         string
	Agent, Session string
	Asked          string
	Request        int64
}

// WaitingQuestions lists the open attention items of a project room that an
// agent still alive asked a person, asked before the given time. Agents that
// are over, and items older than a week, are left out: nobody waits there.
func (s *Store) WaitingQuestions(project, askedBefore string, now time.Time) ([]WaitingQuestion, error) {
	if s.reader != nil {
		return s.reader.WaitingQuestions(project, askedBefore, now)
	}
	since := now.UTC().AddDate(0, 0, -7).Format(time.RFC3339)
	rows, err := s.db.Query(`SELECT at.id, CAST(substr(at.recipient_principal_id,8) AS INTEGER), at.reason, COALESCE(NULLIF(a.display_name,''),a.external_id), a.session_id, at.created_at,
			COALESCE((SELECT w.request_id FROM request_work w JOIN sessions s ON s.id=w.session_id JOIN requests rq ON rq.id=w.request_id AND rq.project=? WHERE s.external_id=a.session_id AND w.state='active' ORDER BY (w.role='primary') DESC, w.id LIMIT 1),0)
		FROM coord_attention at
		JOIN coord_messages m ON m.id=at.message_id AND m.destination_kind='room' AND m.destination_id=? AND m.author_kind='agent'
		JOIN coord_agents a ON a.external_id=m.sender_external_id AND a.ended_at=''
		WHERE at.state='open' AND at.reason IN ('question','approval','blocker') AND at.recipient_principal_id LIKE 'person:%'
			AND at.created_at<=? AND at.created_at>=?
		ORDER BY at.id`, scopeNormalize(project), RoomKeyForProject(scopeNormalize(project)), askedBefore, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WaitingQuestion
	for rows.Next() {
		var q WaitingQuestion
		if err := rows.Scan(&q.AttentionID, &q.Person, &q.Reason, &q.Agent, &q.Session, &q.Asked, &q.Request); err != nil {
			return nil, err
		}
		if q.Person > 0 {
			out = append(out, q)
		}
	}
	return out, rows.Err()
}

// WaitingTask is an open task for a person on which running work hangs.
type WaitingTask struct {
	ID, Request int64
	Title       string
	// Person is who can do it: the assignee, else the person the agent that
	// asked works for.
	Person  int64
	Created string
}

// WaitingTasks lists the open human tasks of a project, created before the
// given time, whose request has active work that has not ended.
func (s *Store) WaitingTasks(project, createdBefore string) ([]WaitingTask, error) {
	if s.reader != nil {
		return s.reader.WaitingTasks(project, createdBefore)
	}
	rows, err := s.db.Query(`SELECT t.id, t.request_id, t.title, CASE WHEN t.assignee_account>0 THEN t.assignee_account ELSE t.created_by_account END, t.created_at
		FROM human_tasks t
		WHERE t.project=? AND t.state='open' AND t.created_at<=? AND EXISTS(
			SELECT 1 FROM request_work w JOIN sessions s ON s.id=w.session_id
			WHERE w.request_id=t.request_id AND w.state='active'
			AND NOT EXISTS(SELECT 1 FROM coord_agents a WHERE a.session_id=s.external_id AND a.ended_at<>''))
		ORDER BY t.id`, scopeNormalize(project), createdBefore)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WaitingTask
	for rows.Next() {
		var t WaitingTask
		if err := rows.Scan(&t.ID, &t.Request, &t.Title, &t.Person, &t.Created); err != nil {
			return nil, err
		}
		if t.Person > 0 {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

// StuckAgent is an agent that is alive, has active work and has given no sign
// for a while in the middle of a turn: out of limit, or gone without a SessionEnd.
type StuckAgent struct {
	Agent, Session, Last string
	Person               int64
	Request              int64
}

// StuckAgents lists the agents of a project that began a turn, have active work
// and gave their last sign before the given time, but not before notBefore.
func (s *Store) StuckAgents(project, quietBefore, notBefore string) ([]StuckAgent, error) {
	if s.reader != nil {
		return s.reader.StuckAgents(project, quietBefore, notBefore)
	}
	rows, err := s.db.Query(`SELECT COALESCE(NULLIF(a.display_name,''),a.external_id), a.session_id, COALESCE(NULLIF(a.last_hook_at,''),a.last_seen_at),
			CASE WHEN s.account_id=0 THEN ? ELSE s.account_id END, w.request_id
		FROM coord_agents a
		JOIN sessions s ON s.external_id=a.session_id
		JOIN request_work w ON w.session_id=s.id AND w.state='active' AND w.role='primary'
		JOIN requests r ON r.id=w.request_id AND r.project=? AND r.state='open'
		WHERE a.ended_at='' AND a.turn_open=1 AND a.turn_tracked=1 AND COALESCE(a.parent_external_id,'')=''
			AND COALESCE(NULLIF(a.last_hook_at,''),a.last_seen_at)<=? AND COALESCE(NULLIF(a.last_hook_at,''),a.last_seen_at)>=?
			AND (a.principal_id='' OR (CASE WHEN s.account_id=0 THEN ? ELSE s.account_id END)=CAST(substr(a.principal_id,8) AS INTEGER))
		GROUP BY a.external_id ORDER BY a.id`, instanceOwnerID(s.db), scopeNormalize(project), quietBefore, notBefore, instanceOwnerID(s.db))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StuckAgent
	for rows.Next() {
		var a StuckAgent
		if err := rows.Scan(&a.Agent, &a.Session, &a.Last, &a.Person, &a.Request); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ClosablePackage is an open package whose pull request ended without the
// package being closed.
type ClosablePackage struct {
	ID       int64
	Name     string
	PR       int64
	PRState  string
	MergedAt string
}

// ClosablePackages lists the open packages of a project whose pull request was
// closed without a merge, or was merged before mergedBefore and left the
// package open. A package whose branch has another pull request still open is
// left out. The server has no list of branches on GitHub, so a deleted branch
// shows only through the end of its pull request.
func (s *Store) ClosablePackages(project, mergedBefore string) ([]ClosablePackage, error) {
	if s.reader != nil {
		return s.reader.ClosablePackages(project, mergedBefore)
	}
	rows, err := s.db.Query(`SELECT p.id, p.name, pr.number, pr.state, pr.merged_at
		FROM work_packages p
		JOIN git_pull_requests pr ON pr.project=p.project AND (
			(p.pr IS NOT NULL AND pr.number=p.pr) OR
			(p.pr IS NULL AND pr.head_ref=p.branch AND pr.number=(SELECT MAX(x.number) FROM git_pull_requests x WHERE x.project=p.project AND x.head_ref=p.branch)))
		WHERE p.project=? AND p.state='open'
			AND (pr.state='closed' OR (pr.state='merged' AND pr.merged_at<>'' AND pr.merged_at<=?))
			AND NOT EXISTS(SELECT 1 FROM git_pull_requests o WHERE o.project=p.project AND o.head_ref=p.branch AND o.state='open')
		ORDER BY p.id`, scopeNormalize(project), mergedBefore)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ClosablePackage
	for rows.Next() {
		var c ClosablePackage
		if err := rows.Scan(&c.ID, &c.Name, &c.PR, &c.PRState, &c.MergedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UnconfirmedTask is a task the person marked done and nobody confirmed.
type UnconfirmedTask struct {
	ID, Request int64
	Title       string
	// Person is who asked for it: the one whose agent can confirm or reopen it.
	Person int64
	DoneAt string
}

// UnconfirmedTasks lists the tasks of a project marked done before the given
// time that are still not confirmed, reopened or dropped.
func (s *Store) UnconfirmedTasks(project, doneBefore string) ([]UnconfirmedTask, error) {
	if s.reader != nil {
		return s.reader.UnconfirmedTasks(project, doneBefore)
	}
	rows, err := s.db.Query(`SELECT id, request_id, title, created_by_account, done_at FROM human_tasks
		WHERE project=? AND state='done' AND done_at<>'' AND done_at<=? AND created_by_account>0 ORDER BY id`, scopeNormalize(project), doneBefore)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UnconfirmedTask
	for rows.Next() {
		var t UnconfirmedTask
		if err := rows.Scan(&t.ID, &t.Request, &t.Title, &t.Person, &t.DoneAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// CountOldWorkNotes says how many status lines of agents were set before the
// given time.
func (s *Store) CountOldWorkNotes(project, setBefore string) (int, error) {
	if s.reader != nil {
		return s.reader.CountOldWorkNotes(project, setBefore)
	}
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM coord_agents WHERE work_note<>'' AND work_note_at<>'' AND work_note_at<? AND (ended_at<>'' OR COALESCE(NULLIF(last_hook_at,''),last_seen_at)<?) AND (room_key=? OR EXISTS(SELECT 1 FROM sessions s WHERE s.external_id=coord_agents.session_id AND s.project=? AND s.account_id<>0 AND s.account_id=CAST(substr(coord_agents.principal_id,8) AS INTEGER)))`, setBefore, setBefore, RoomKeyForProject(scopeNormalize(project)), scopeNormalize(project)).Scan(&n)
	return n, err
}

// ClearOldWorkNotes empties the status lines of agents that were set before
// the given time and returns how many it emptied. A status line is a
// self-report that nobody keeps true: it stops saying what an agent did days ago.
func (s *Store) ClearOldWorkNotes(project, setBefore string) (int, error) {
	if s.writer != nil {
		return queueValue(s, []any{project, setBefore}, func(d *Store, p []any) (int, error) { return d.ClearOldWorkNotes(p[0].(string), p[1].(string)) })
	}
	res, err := s.db.Exec(`UPDATE coord_agents SET work_note='', work_note_at='' WHERE work_note<>'' AND work_note_at<>'' AND work_note_at<? AND (ended_at<>'' OR COALESCE(NULLIF(last_hook_at,''),last_seen_at)<?) AND (room_key=? OR EXISTS(SELECT 1 FROM sessions s WHERE s.external_id=coord_agents.session_id AND s.project=? AND s.account_id<>0 AND s.account_id=CAST(substr(coord_agents.principal_id,8) AS INTEGER)))`, setBefore, setBefore, RoomKeyForProject(scopeNormalize(project)), scopeNormalize(project))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// DeferredDecision is a decision that was set aside with a trigger.
type DeferredDecision struct {
	ID                   int64
	Project, SubjectKind string
	SubjectID            int64
	Question, Trigger    string
	SessionRef           string
	DeferredAt           string
}

// DeferredDecisions lists the deferred decisions of a project with their
// trigger, the oldest first.
func (s *Store) DeferredDecisions(project string) ([]DeferredDecision, error) {
	if s.reader != nil {
		return s.reader.DeferredDecisions(project)
	}
	rows, err := s.db.Query(`SELECT id, project, subject_kind, subject_id, question, trigger_text, session_ref, COALESCE(NULLIF(decided_at,''),updated_at)
		FROM open_decisions WHERE project=? AND state='deferred' AND trim(trigger_text)<>'' ORDER BY id`, scopeNormalize(project))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeferredDecision
	for rows.Next() {
		var d DeferredDecision
		if err := rows.Scan(&d.ID, &d.Project, &d.SubjectKind, &d.SubjectID, &d.Question, &d.Trigger, &d.SessionRef, &d.DeferredAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// NewTextSince is a new issue or pain: what a trigger in words is checked against.
type NewTextSince struct {
	Ref, Title, Text, At string
}

// NewIssuesAndPains lists the issues and pains of a project made after the
// given time, the newest first, each with its title and the start of its text.
func (s *Store) NewIssuesAndPains(project, after string, limit int) ([]NewTextSince, error) {
	if s.reader != nil {
		return s.reader.NewIssuesAndPains(project, after, limit)
	}
	project = scopeNormalize(project)
	var out []NewTextSince
	for _, q := range []struct{ prefix, sql string }{
		{"REQ-", `SELECT id, title, description, created_at FROM requests WHERE project=? AND created_at>? ORDER BY id DESC LIMIT ?`},
		{"PAIN-", `SELECT id, title, body, created_at FROM pains WHERE project=? AND created_at>? ORDER BY id DESC LIMIT ?`},
	} {
		rows, err := s.db.Query(q.sql, project, after, limit)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var t NewTextSince
			if err := rows.Scan(&id, &t.Title, &t.Text, &t.At); err != nil {
				rows.Close()
				return nil, err
			}
			t.Ref = fmt.Sprintf("%s%d", q.prefix, id)
			t.Text = strings.TrimSpace(cutRunes(t.Text, 600))
			out = append(out, t)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// SessionRefPrivate says whether the session a thing was written in is not
// open to the members: its reference names a session (as "session:<n>" or by
// the id the agent uses) that is not shared with the project. No reference
// means a person wrote it in the web page, and it is not private. A reference
// of a session that was never uploaded counts as private, the safe side.
func (s *Store) SessionRefPrivate(ref string) bool {
	if s.reader != nil {
		return s.reader.SessionRefPrivate(ref)
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return false
	}
	if m := originSessionPattern.FindStringSubmatch(ref); m != nil {
		return s.privateOrigin(ref)
	}
	// Fail closed: the ids are chosen by clients, so another account may have
	// uploaded a shared session under the same id. It is open only when every
	// row of that id is shared and all of them belong to one account.
	var rows, open, accounts int
	err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(MIN(shared=1 OR COALESCE(visibility,'') NOT IN ('','private')),0), COUNT(DISTINCT account_id) FROM sessions WHERE external_id=?`, ref).Scan(&rows, &open, &accounts)
	return err != nil || rows == 0 || open == 0 || accounts != 1
}
