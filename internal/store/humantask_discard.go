package store

import (
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/humantask"
)

// DiscardTask lets the person whose card a task is clear it from their inbox
// without doing it: the task is dropped with the reason, never marked done. The
// right needed is the one to work on the task (the same as for "done"), not the
// right to edit it, so a member can clear their own card. A task the viewer may
// not see answers like an unknown one.
func (a *ProjectAccess) DiscardTask(id int64, reason string, actor humantask.Actor) error {
	reason = strings.TrimSpace(reason)
	if err := humantask.CheckText("reason", reason); err != nil {
		return err
	}
	t, err := a.st.TaskByID(id)
	if err != nil {
		a.Filtered()
		return err
	}
	if err := a.checkTaskWorkable(t, map[int64]bool{}); err != nil {
		return err
	}
	if err := validateTaskChange("drop", t, reason); err != nil {
		return err
	}
	return a.st.commitTaskChange("drop", []int64{id}, reason, actor)
}
