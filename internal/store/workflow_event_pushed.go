package store

import (
	"context"
	"database/sql"
	"fmt"
)

// allowEventPRPushed (REQ-833) lets the event log and the triggers know the
// event pr.pushed. SQLite does not change a CHECK condition, but this one only
// gets wider, which the documented procedure allows without rebuilding the
// tables (writable_schema, then a new schema version so that every connection
// reads the definition again). A database that knows the event is left alone.
func allowEventPRPushed(db *sql.DB) error {
	const old = "'pr.merged','idea.created'"
	const widened = "'pr.merged','pr.pushed','idea.created'"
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
	if _, err := conn.ExecContext(ctx, `PRAGMA writable_schema=ON`); err != nil {
		return err
	}
	defer conn.ExecContext(ctx, `PRAGMA writable_schema=OFF`)
	if _, err := conn.ExecContext(ctx, `UPDATE sqlite_master SET sql=replace(sql, ?, ?) WHERE type='table' AND name IN ('workflow_events','workflow_triggers')`, old, widened); err != nil {
		return err
	}
	var version int
	if err := conn.QueryRowContext(ctx, `PRAGMA schema_version`).Scan(&version); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, fmt.Sprintf(`PRAGMA schema_version=%d`, version+1))
	return err
}
