package store

import "database/sql"

// allowEventPROpened (REQ-838) lets the event log and the triggers know the
// event pr.opened, the way allowEventPRPushed did for pr.pushed.
func allowEventPROpened(db *sql.DB) error {
	return widenEventKinds(db, "'pr.merged','pr.pushed','idea.created'", "'pr.merged','pr.opened','pr.pushed','idea.created'")
}
