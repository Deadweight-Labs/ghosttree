package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
)

// allowEventPRPushed (REQ-833) lets the event log and the triggers know the
// event pr.pushed. The CHECK lists of both tables name the kinds, and an
// existing database cannot store a new kind without a change of that text;
// SQLite has no ALTER for it. The list only gets wider, which the documented
// procedure for such a change allows without rebuilding the tables (they hang
// on workflow_runs by foreign key): the definition in sqlite_master is
// replaced and the schema version raised, both in ONE write transaction, so
// that no connection sees one without the other and a second process waits.
// writable_schema is switched on for that connection only and back off before
// the connection returns to the pool; a failure to switch it off is an error,
// and the connection is then dropped instead of pooled. A database that knows
// the event is left alone.
func allowEventPRPushed(db *sql.DB) error {
	return widenEventKinds(db, "'pr.merged','idea.created'", "'pr.merged','pr.pushed','idea.created'")
}

// widenEventKinds replaces the list of kinds old by widened in the CHECK of both
// tables (see allowEventPRPushed for why and how; REQ-838 uses it for pr.opened too).
func widenEventKinds(db *sql.DB, old, widened string) error {
	var pending int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('workflow_events','workflow_triggers') AND instr(sql, ?)>0`, old).Scan(&pending); err != nil || pending == 0 {
		return err
	}
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		}
	}()
	// Another process may have done it while this one waited for the lock.
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('workflow_events','workflow_triggers') AND instr(sql, ?)>0`, old).Scan(&pending); err != nil || pending == 0 {
		return err
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA writable_schema=ON`); err != nil {
		return err
	}
	var rerr error
	if _, err := conn.ExecContext(ctx, `UPDATE sqlite_master SET sql=replace(sql, ?, ?) WHERE type='table' AND name IN ('workflow_events','workflow_triggers')`, old, widened); err != nil {
		rerr = err
	}
	var version int
	if rerr == nil {
		rerr = conn.QueryRowContext(ctx, `PRAGMA schema_version`).Scan(&version)
	}
	if rerr == nil {
		_, rerr = conn.ExecContext(ctx, fmt.Sprintf(`PRAGMA schema_version=%d`, version+1))
	}
	if rerr == nil {
		_, rerr = conn.ExecContext(ctx, `COMMIT`)
		committed = rerr == nil
	}
	if _, offErr := conn.ExecContext(ctx, `PRAGMA writable_schema=OFF`); offErr != nil {
		// Never hand a connection back that can still rewrite the schema.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return errors.Join(rerr, fmt.Errorf("switch writable_schema off: %w", offErr))
	}
	return rerr
}
