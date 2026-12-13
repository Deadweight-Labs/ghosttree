package store

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The events of sessions (REQ-848): session.ended when the SessionEnd hook
// closes a session, session.idle when the agent of a session is alive and has
// been quiet for the threshold of a trigger. Both name the session by its
// external id; what a workflow reads about it, it reads itself.

// Thresholds of session.idle in minutes: the default of a trigger that names
// none, and the bounds a trigger may set.
const (
	SessionIdleDefault = 120
	SessionIdleMin     = 5
	SessionIdleMax     = 24 * 60
	// sessionIdleMaxAge is how long after its last sign of life a session still
	// counts as idle: older than that it is gone, not quiet, and says nothing.
	sessionIdleMaxAge = 24 * time.Hour
)

// IdleMinutes is the silence after which a trigger on session.idle fires.
func (t WorkflowTrigger) IdleMinutes() int {
	if t.EveryMinutes <= 0 {
		return SessionIdleDefault
	}
	return t.EveryMinutes
}

// allowEventSession lets the event log and the triggers know session.ended and
// session.idle (see allowEventPRPushed for why the CHECK lists are widened in
// place).
func allowEventSession(db *sql.DB) error {
	return widenEventKinds(db, "'idea.discussion_closed','schedule')", "'idea.discussion_closed','schedule','session.ended','session.idle')")
}

// sessionEventProjectTx is the project an event of a session belongs to: the
// project room the agent registered in, else the project of the uploaded
// session. The session must be the agent's own: a row of another account is
// never used, so that nobody can raise an event in a project through a
// session id that is not theirs. "" when no project is known.
func sessionEventProjectTx(tx *sql.Tx, roomKey, sessionID string, account int64) string {
	if account <= 0 {
		return ""
	}
	if remote, ok := strings.CutPrefix(roomKey, "project:"); ok {
		var foreign int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM sessions WHERE external_id=? AND account_id<>0 AND account_id<>?`, sessionID, account).Scan(&foreign)
		if foreign > 0 {
			return ""
		}
		return scopeNormalize(remote)
	}
	var project string
	_ = tx.QueryRow(`SELECT project FROM sessions WHERE external_id=? AND project<>'' AND account_id=? ORDER BY last_seen_at DESC LIMIT 1`, sessionID, account).Scan(&project)
	return scopeNormalize(project)
}

// sessionEndedMinGap is the least time between two session.ended events of one
// session: a hook that fires in a loop writes one event a minute at most.
const sessionEndedMinGap = time.Minute

// projectHasTriggerTx says whether a project has an enabled trigger on the
// kind of event. An event nobody waits for is not written: sessions end all
// day, and most projects run no workflow on it.
func projectHasTriggerTx(tx *sql.Tx, project, kind string) bool {
	var one int
	return tx.QueryRow(`SELECT 1 FROM workflow_triggers WHERE project=? AND event_kind=? AND enabled=1 LIMIT 1`, project, kind).Scan(&one) == nil
}

// recordSessionEndedTx writes session.ended for an agent whose SessionEnd hook
// just arrived, inside the transaction of the registration. It is best effort:
// the hook must never fail on it.
func recordSessionEndedTx(tx *sql.Tx, a CoordAgent, at string) {
	account := AccountIDOf(a.PrincipalID)
	project := sessionEventProjectTx(tx, a.RoomKey, a.SessionID, account)
	if project == "" || !projectHasTriggerTx(tx, project, EventSessionEnded) {
		return
	}
	var recent int
	cut := time.Now().UTC().Add(-sessionEndedMinGap).Format(time.RFC3339)
	if tx.QueryRow(`SELECT COUNT(*) FROM workflow_events WHERE kind=? AND project=? AND subject_id=? AND created_at>?`, EventSessionEnded, project, a.SessionID, cut).Scan(&recent) == nil && recent > 0 {
		return
	}
	data := map[string]string{"session": a.SessionID, "agent": a.ExternalID, "ended_at": at, "account": strconv.FormatInt(account, 10)}
	_, _, _ = recordWorkflowEventTx(tx, WorkflowEventInput{Kind: EventSessionEnded, Project: project, SubjectKind: "session", SubjectID: a.SessionID,
		Data: data, Origin: EventOrigin{Kind: OriginSystem, Person: "hook"}, DedupeKey: fmt.Sprintf("%s:%s:%s:%s", EventSessionEnded, project, a.SessionID, at)})
}

// idleCandidate is an agent that has been quiet for a trigger's threshold.
type idleCandidate struct {
	project, session, agent, principal, last string
	threshold                                int
	turnOpen                                 bool
}

// idleCandidates lists, for every enabled trigger on session.idle, the agents
// of its project that are alive (no SessionEnd), have a session and have given
// no sign for the threshold, but did within sessionIdleMaxAge. It only reads.
func idleCandidates(q interface {
	Query(query string, args ...any) (*sql.Rows, error)
}, at time.Time) ([]idleCandidate, error) {
	triggers, err := workflowTriggersTx(q, `event_kind=? AND enabled=1`, EventSessionIdle)
	if err != nil || len(triggers) == 0 {
		return nil, err
	}
	var out []idleCandidate
	seen := map[string]bool{}
	for _, t := range triggers {
		rows, err := q.Query(`SELECT a.external_id, a.session_id, a.principal_id, COALESCE(NULLIF(a.last_hook_at,''), a.last_seen_at), a.turn_open
			FROM coord_agents a
			WHERE a.ended_at='' AND a.session_id<>'' AND COALESCE(a.parent_external_id,'')=''
			AND (a.room_key=? OR EXISTS(SELECT 1 FROM sessions s WHERE s.external_id=a.session_id AND s.project=? AND s.account_id<>0 AND s.account_id=CAST(substr(a.principal_id,8) AS INTEGER)))`, RoomKeyForProject(t.Project), t.Project)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			c := idleCandidate{project: t.Project, threshold: t.IdleMinutes()}
			var open int
			if err := rows.Scan(&c.agent, &c.session, &c.principal, &c.last, &open); err != nil {
				rows.Close()
				return nil, err
			}
			c.turnOpen = open == 1
			last, ok := parseAt(c.last)
			if !ok || at.Sub(last) < time.Duration(c.threshold)*time.Minute || at.Sub(last) > sessionIdleMaxAge {
				continue
			}
			key := idleKey(c)
			if !seen[key] {
				seen[key] = true
				out = append(out, c)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func idleKey(c idleCandidate) string {
	return fmt.Sprintf("%s:%s:%s:%s:%d", EventSessionIdle, c.project, c.session, c.last, c.threshold)
}

// SessionIdleDue says whether a session has gone quiet for the threshold of a
// trigger and has no event for it yet. It only reads, so an idle tick can skip
// EmitSessionIdle and the writer.
func (s *Store) SessionIdleDue(at time.Time) bool {
	if s.reader != nil {
		return s.reader.SessionIdleDue(at)
	}
	cands, err := idleCandidates(s.db, at)
	if err != nil {
		return false
	}
	for _, c := range cands {
		var one int
		if s.db.QueryRow(`SELECT 1 FROM workflow_events WHERE dedupe_key=?`, idleKey(c)).Scan(&one) == sql.ErrNoRows {
			return true
		}
	}
	return false
}

// EmitSessionIdle writes session.idle once for each session, sign of life and
// threshold: the agent giving a new sign starts a new quiet period. It returns
// how many events it wrote.
func (s *Store) EmitSessionIdle(at time.Time) (int, error) {
	if s.writer != nil {
		return queueValue(s, []any{at.UTC()}, func(d *Store, p []any) (int, error) { return d.EmitSessionIdle(p[0].(time.Time)) })
	}
	cands, err := idleCandidates(s.db, at)
	if err != nil || len(cands) == 0 {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n := 0
	for _, c := range cands {
		data := map[string]string{"session": c.session, "agent": c.agent, "last": c.last, "threshold": strconv.Itoa(c.threshold),
			"account": strconv.FormatInt(AccountIDOf(c.principal), 10), "mid_turn": boolFlag(c.turnOpen)}
		_, created, err := recordWorkflowEventTx(tx, WorkflowEventInput{Kind: EventSessionIdle, Project: c.project, SubjectKind: "session", SubjectID: c.session,
			Data: data, Origin: EventOrigin{Kind: OriginSystem, Person: "clock"}, DedupeKey: idleKey(c)})
		if err != nil {
			return n, err
		}
		if created {
			n++
		}
	}
	return n, tx.Commit()
}

func boolFlag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
