package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"time"
)

// webSessionSchema is the table of browser sessions. A row is keyed by the
// SHA-256 of the session id; the id itself (the cookie value) is never stored, so
// a copy of the database cannot be turned into a login.
const webSessionSchema = `
CREATE TABLE IF NOT EXISTS web_sessions(
  id_hash TEXT PRIMARY KEY,
  account_id TEXT NOT NULL,
  principal TEXT NOT NULL,
  link INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS web_sessions_account ON web_sessions(account_id);
CREATE INDEX IF NOT EXISTS web_sessions_expiry ON web_sessions(expires_at);`

// WebSession is a browser session as stored: who it is for, whether it came from
// a one-time login link, and when it ends.
type WebSession struct {
	Principal Principal
	Link      bool
	Expires   time.Time
}

// webSessionHash is the key a session id is stored under. The prefix keeps it
// apart from other hashes of random values (tokens, codes).
func webSessionHash(id string) string {
	sum := sha256.Sum256([]byte("web-session\x00" + id))
	return hex.EncodeToString(sum[:])
}

// webTimeLayout has a fixed width (nine fractional digits, always), so the
// stored text sorts like the time it names; RFC3339Nano drops trailing zeros,
// which breaks a text comparison.
const webTimeLayout = "2006-01-02T15:04:05.000000000Z"

func webTime(t time.Time) string { return t.UTC().Format(webTimeLayout) }

// CreateWebSession stores a session under the hash of id. Sessions that ended are
// removed on the way, so the table does not grow.
func (s *Store) CreateWebSession(id string, p Principal, link bool, expires time.Time) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, p, link, expires.UTC()}, func(d *Store, v []any) error {
			return d.CreateWebSession(v[0].(string), v[1].(Principal), v[2].(bool), v[3].(time.Time))
		})
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM web_sessions WHERE expires_at < ?`, webTime(time.Now())); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO web_sessions(id_hash, account_id, principal, link, created_at, expires_at) VALUES(?,?,?,?,?,?)`,
		webSessionHash(id), p.ID, string(raw), link, webTime(time.Now()), webTime(expires)); err != nil {
		return err
	}
	return tx.Commit()
}

// PruneWebSessions removes the sessions that have ended. It runs on the index
// web_sessions_expiry, so it touches only what expired since the last run.
func (s *Store) PruneWebSessions() error {
	if s.writer != nil {
		return queueWrite(s, []any{}, func(d *Store, _ []any) error { return d.PruneWebSessions() })
	}
	_, err := s.db.Exec(`DELETE FROM web_sessions WHERE expires_at < ?`, webTime(time.Now()))
	return err
}

// WebSession returns the session stored for id. A session that has ended is not
// returned (and is removed by the next prune or create).
func (s *Store) WebSession(id string) (WebSession, bool) {
	if s.reader != nil {
		return s.reader.WebSession(id)
	}
	var raw, expires string
	var link bool
	err := s.db.QueryRow(`SELECT principal, link, expires_at FROM web_sessions WHERE id_hash=?`, webSessionHash(id)).Scan(&raw, &link, &expires)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("web_session_read_failed", "error", err)
		}
		return WebSession{}, false
	}
	end, err := time.Parse(time.RFC3339Nano, expires)
	if err != nil || !time.Now().Before(end) {
		return WebSession{}, false
	}
	var p Principal
	if json.Unmarshal([]byte(raw), &p) != nil {
		return WebSession{}, false
	}
	return WebSession{Principal: p, Link: link, Expires: end}, true
}

// WebSessionAlive says whether a session of id exists and has not ended. It is a
// primary-key lookup that neither decodes the principal nor extends the session,
// so an open stream can ask every tick.
func (s *Store) WebSessionAlive(id string) bool {
	if s.reader != nil {
		return s.reader.WebSessionAlive(id)
	}
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM web_sessions WHERE id_hash=? AND expires_at > ?`, webSessionHash(id), webTime(time.Now())).Scan(&one)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("web_session_alive_failed", "error", err)
	}
	return err == nil
}

// ExtendWebSession moves the end of a session.
func (s *Store) ExtendWebSession(id string, expires time.Time) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, expires.UTC()}, func(d *Store, v []any) error {
			return d.ExtendWebSession(v[0].(string), v[1].(time.Time))
		})
	}
	_, err := s.db.Exec(`UPDATE web_sessions SET expires_at=? WHERE id_hash=?`, webTime(expires), webSessionHash(id))
	return err
}

// DeleteWebSession ends one session at once.
func (s *Store) DeleteWebSession(id string) error {
	if s.writer != nil {
		return queueWrite(s, []any{id}, func(d *Store, v []any) error { return d.DeleteWebSession(v[0].(string)) })
	}
	_, err := s.db.Exec(`DELETE FROM web_sessions WHERE id_hash=?`, webSessionHash(id))
	return err
}

// DeleteWebSessionsOf ends every session of an account but the one named keep
// (empty: none is kept).
func (s *Store) DeleteWebSessionsOf(accountID, keep string) error {
	if s.writer != nil {
		return queueWrite(s, []any{accountID, keep}, func(d *Store, v []any) error {
			return d.DeleteWebSessionsOf(v[0].(string), v[1].(string))
		})
	}
	keepHash := ""
	if keep != "" {
		keepHash = webSessionHash(keep)
	}
	_, err := s.db.Exec(`DELETE FROM web_sessions WHERE account_id=? AND id_hash<>?`, accountID, keepHash)
	return err
}

// RelabelWebSessions gives every session of an account its new display name.
func (s *Store) RelabelWebSessions(accountID, label string) error {
	if s.writer != nil {
		return queueWrite(s, []any{accountID, label}, func(d *Store, v []any) error {
			return d.RelabelWebSessions(v[0].(string), v[1].(string))
		})
	}
	_, err := s.db.Exec(`UPDATE web_sessions SET principal = json_set(principal, '$.label', ?) WHERE account_id=?`, label, accountID)
	return err
}
