package store

import (
	"database/sql"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/humantask"
)

// A person clears a card from their inbox without doing it (REQ-839). What that
// does to the task depends on whose it is: a task assigned to the person by name,
// or one they may edit, is dropped for everybody, with the reason. A task for
// "everyone", for somebody else, or without an assignee stays as it is and only
// leaves this person's inbox: one member must not be able to discard another's
// work, or a task the whole project is waiting on.

const humanTaskHiddenSchema = `
CREATE TABLE IF NOT EXISTS human_task_hidden(
  account INTEGER NOT NULL,
  task_id INTEGER NOT NULL REFERENCES human_tasks(id),
  hidden_at TEXT NOT NULL,
  PRIMARY KEY(account, task_id));
`

func ensureHumanTaskHidden(db *sql.DB) error {
	_, err := db.Exec(humanTaskHiddenSchema)
	return err
}

// DiscardTask clears a task from the inbox of the actor. dropped says the task
// itself was dropped (it was the actor's own, or the actor may edit it); false
// means it was only hidden for the actor and its state is unchanged. The right
// needed to try is the one to work on the task, the same as for "done"; a task
// the viewer may not see answers like an unknown one.
func (a *ProjectAccess) DiscardTask(id int64, reason string, actor humantask.Actor) (dropped bool, err error) {
	reason = strings.TrimSpace(reason)
	if err := humantask.CheckText("reason", reason); err != nil {
		return false, err
	}
	t, err := a.st.TaskByID(id)
	if err != nil {
		a.Filtered()
		return false, err
	}
	if err := a.checkTaskWorkable(t, map[int64]bool{}); err != nil {
		return false, err
	}
	own := t.AssigneeAccount != 0 && t.AssigneeAccount == actor.AccountID
	if own || a.CheckTask(t, ActEdit) == nil {
		if err := validateTaskChange("drop", t, reason); err != nil {
			return false, err
		}
		return true, a.st.commitTaskChange("drop", []int64{id}, reason, actor)
	}
	return false, a.st.hideTask(actor.AccountID, id)
}

func (s *Store) hideTask(account, id int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{account, id}, func(d *Store, p []any) error {
			return d.hideTask(p[0].(int64), p[1].(int64))
		})
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO human_task_hidden(account,task_id,hidden_at) VALUES(?,?,?)`, account, id, now())
	return err
}

// HiddenTasks are the tasks this account cleared from its own inbox.
func (s *Store) HiddenTasks(account int64) (map[int64]bool, error) {
	if s.reader != nil {
		return s.reader.HiddenTasks(account)
	}
	out := map[int64]bool{}
	rows, err := s.db.Query(`SELECT task_id FROM human_task_hidden WHERE account=?`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
