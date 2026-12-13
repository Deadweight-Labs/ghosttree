package store

import (
	"database/sql"
	"strconv"
	"time"
)

// PRPushedWindow is how long a pull request stays quiet after a pr.pushed
// event: a push inside the window makes no event of its own (REQ-833: at most
// one check-in per pull request and 30 minutes). The run that the first push
// starts reads everything up to then; what is pushed later is read by the
// next event after the window, by the daily schedule or by hand.
const PRPushedWindow = 30 * time.Minute

// recordPRPushedTx writes the event for new commits on an open pull request,
// unless the pull request had one inside the window. The window is read from
// the event log itself, so a restart or a second server process debounces the
// same way.
func recordPRPushedTx(tx *sql.Tx, project string, number int64, base, head, title, ts string) error {
	n := strconv.FormatInt(number, 10)
	since := time.Now().UTC().Add(-PRPushedWindow).Format(time.RFC3339)
	var recent int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM workflow_events WHERE kind=? AND project=? AND subject_kind='pr' AND subject_id=? AND created_at>=?`,
		EventPRPushed, project, n, since).Scan(&recent); err != nil {
		return err
	}
	if recent > 0 {
		return nil
	}
	// The key is unique per second: a repeated delivery of the same push makes
	// no second event, and the window above keeps different pushes apart.
	_, _, err := recordWorkflowEventTx(tx, WorkflowEventInput{Kind: EventPRPushed, Project: project, SubjectKind: "pr", SubjectID: n,
		Data:   map[string]string{"pr": n, "base": base, "head": head, "title": title},
		Origin: EventOrigin{Kind: OriginSystem, Person: "github"}, DedupeKey: EventPRPushed + ":" + project + "#" + n + ":" + ts})
	return err
}
