package store

import (
	"database/sql"
	"strconv"
	"time"
)

// PRPushedWindow is how long a pull request stays quiet after a pr.opened or
// pr.pushed event: at most one event per pull request in the window (REQ-833
// had 30 minutes for the intake; REQ-838 needs the review at every head and
// narrows it to 10). A push inside the window is not lost: the youngest head
// is kept (pr_review_pending) and becomes the event once the window has
// passed, so that the last commit of a series is reviewed, not the first.
const PRPushedWindow = 10 * time.Minute

// prHeadKey is the dedupe key of the event for a head commit: one event per
// commit, whichever kind it is. Without a known head commit the second makes it
// unique, as before.
func prHeadKey(project string, number int64, head, ts string) string {
	n := strconv.FormatInt(number, 10)
	if head == "" {
		return "pr.event:" + project + "#" + n + ":t" + ts
	}
	return "pr.event:" + project + "#" + n + ":" + head
}

// recordPREventTx writes the event for a pull request that was opened,
// reopened or pushed to (kind EventPROpened or EventPRPushed). The window is
// read from the event log itself, so a restart or a second server process
// debounces the same way. Inside the window the push only moves the pending
// entry to the newest head.
func recordPREventTx(tx *sql.Tx, kind, project string, number int64, base, head, title, headSHA, ts string) error {
	n := strconv.FormatInt(number, 10)
	since := time.Now().UTC().Add(-PRPushedWindow).Format(time.RFC3339)
	var lastN sql.NullString
	err := tx.QueryRow(`SELECT MAX(created_at) FROM workflow_events WHERE kind IN (?,?) AND project=? AND subject_kind='pr' AND subject_id=? AND created_at>=?`,
		EventPROpened, EventPRPushed, project, n, since).Scan(&lastN)
	if err != nil {
		return err
	}
	last := lastN.String
	if last != "" {
		// A commit that already has its event needs no second one.
		var known int
		if headSHA != "" {
			if err := tx.QueryRow(`SELECT COUNT(*) FROM workflow_events WHERE dedupe_key=?`, prHeadKey(project, number, headSHA, ts)).Scan(&known); err != nil {
				return err
			}
		}
		if known > 0 {
			return nil
		}
		due := ts
		if t, perr := time.Parse(time.RFC3339, last); perr == nil {
			due = t.Add(PRPushedWindow).UTC().Format(time.RFC3339)
		}
		_, err := tx.Exec(`INSERT INTO pr_review_pending(project,pr,kind,base,head_ref,title,head_sha,due_at) VALUES(?,?,?,?,?,?,?,?)
			ON CONFLICT(project,pr) DO UPDATE SET kind=excluded.kind, base=excluded.base, head_ref=excluded.head_ref, title=excluded.title, head_sha=excluded.head_sha`,
			project, number, kind, base, head, title, headSHA, due)
		return err
	}
	if _, err := tx.Exec(`DELETE FROM pr_review_pending WHERE project=? AND pr=?`, project, number); err != nil {
		return err
	}
	return emitPREventTx(tx, kind, project, number, base, head, title, headSHA, ts)
}

func emitPREventTx(tx *sql.Tx, kind, project string, number int64, base, head, title, headSHA, ts string) error {
	n := strconv.FormatInt(number, 10)
	data := map[string]string{"pr": n, "base": base, "head": head, "title": title}
	if headSHA != "" {
		data["head_sha"] = headSHA
	}
	_, _, err := recordWorkflowEventTx(tx, WorkflowEventInput{Kind: kind, Project: project, SubjectKind: "pr", SubjectID: n,
		Data:   data,
		Origin: EventOrigin{Kind: OriginSystem, Person: "github"}, DedupeKey: prHeadKey(project, number, headSHA, ts)})
	return err
}

// flushPRPendingTx turns the pending entries whose window has passed into
// events. It returns how many there were.
func flushPRPendingTx(tx *sql.Tx) (int, error) {
	type pending struct {
		project, kind, base, head, title, sha string
		pr                                    int64
	}
	rows, err := tx.Query(`SELECT project, pr, kind, base, head_ref, title, head_sha FROM pr_review_pending WHERE due_at<=?`, now())
	if err != nil {
		return 0, err
	}
	var list []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.project, &p.pr, &p.kind, &p.base, &p.head, &p.title, &p.sha); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, p := range list {
		// Only a pull request that is still open gets its event.
		var state string
		if err := tx.QueryRow(`SELECT state FROM git_pull_requests WHERE project=? AND number=?`, p.project, p.pr).Scan(&state); err == nil && state == "open" {
			if err := emitPREventTx(tx, p.kind, p.project, p.pr, p.base, p.head, p.title, p.sha, now()); err != nil {
				return 0, err
			}
		}
		if _, err := tx.Exec(`DELETE FROM pr_review_pending WHERE project=? AND pr=?`, p.project, p.pr); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}
