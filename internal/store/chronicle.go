package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/redact"
)

// The chronicle of a repository (REQ-836): a short, running story of what
// changed, one entry per merge into a followed branch and a chapter now and then
// that sums up the entries since the last one. An entry is written by a
// workflow run through the gate (kind of result "chronicle") or edited by an
// owner; every edit is a new version, nothing is overwritten.
//
// Watching (REQ-836 part A): a person follows a repository on one of four levels,
// and single issues, packages and pull requests on or off. The chronicle is
// delivered to the inbox by reading, not by writing a row per person: an entry is
// for a person when their level and the object they follow say so, until they
// mark it seen (chronicle_seen) or it is two weeks old.

// ChronicleKinds of an entry.
const (
	ChronicleEntry   = "entry"
	ChronicleChapter = "chapter"
)

// Limits of the text of an entry (REQ-836): a headline, a few sentences, and what
// is still open after it. Kept short on purpose: the chronicle is high level.
const (
	ChronicleHeadlineMax = 90
	ChronicleSentenceMax = 4
	ChronicleOpenMax     = 3
	ChronicleOpenRunes   = 160
	ChronicleBodyRunes   = 900
)

// ErrChronicle: the text of an entry breaks a limit or names something that does
// not exist.
var ErrChronicle = fmt.Errorf("%w: chronicle entry", ErrInvalidInput)

const chronicleSchema = `
CREATE TABLE IF NOT EXISTS chronicle_entries(
  id INTEGER PRIMARY KEY,
  project TEXT NOT NULL CHECK(project != ''),
  branch TEXT NOT NULL,
  kind TEXT NOT NULL CHECK(kind IN ('entry','chapter')),
  headline TEXT NOT NULL,
  body TEXT NOT NULL DEFAULT '',
  refs TEXT NOT NULL DEFAULT '[]',
  open_after TEXT NOT NULL DEFAULT '[]',
  pr INTEGER NOT NULL DEFAULT 0,
  run_id INTEGER NOT NULL DEFAULT 0,
  auto INTEGER NOT NULL DEFAULT 0,
  revision INTEGER NOT NULL DEFAULT 1,
  edited_by TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS chronicle_entries_branch ON chronicle_entries(project, branch, id DESC);
CREATE UNIQUE INDEX IF NOT EXISTS chronicle_entries_run ON chronicle_entries(run_id, kind) WHERE run_id>0;
CREATE TABLE IF NOT EXISTS chronicle_versions(
  entry_id INTEGER NOT NULL REFERENCES chronicle_entries(id) ON DELETE CASCADE,
  revision INTEGER NOT NULL,
  headline TEXT NOT NULL,
  body TEXT NOT NULL,
  refs TEXT NOT NULL,
  open_after TEXT NOT NULL,
  by TEXT NOT NULL DEFAULT '',
  at TEXT NOT NULL,
  PRIMARY KEY(entry_id, revision)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS chronicle_tombstones(
  project TEXT NOT NULL,
  branch TEXT NOT NULL,
  pr INTEGER NOT NULL,
  kind TEXT NOT NULL CHECK(kind IN ('entry','chapter')),
  at TEXT NOT NULL,
  PRIMARY KEY(project, branch, pr, kind)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS repo_watch(
  account_id INTEGER NOT NULL REFERENCES persons(id) ON DELETE CASCADE,
  project TEXT NOT NULL,
  level TEXT NOT NULL CHECK(level IN ('participating','branches','releases','off')),
  branches TEXT NOT NULL DEFAULT '[]',
  set_at TEXT NOT NULL,
  PRIMARY KEY(account_id, project)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS object_watch(
  account_id INTEGER NOT NULL REFERENCES persons(id) ON DELETE CASCADE,
  project TEXT NOT NULL,
  kind TEXT NOT NULL CHECK(kind IN ('request','package','pull')),
  object_id INTEGER NOT NULL,
  set_at TEXT NOT NULL,
  PRIMARY KEY(account_id, project, kind, object_id)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS chronicle_seen(
  account_id INTEGER NOT NULL REFERENCES persons(id) ON DELETE CASCADE,
  entry_id INTEGER NOT NULL REFERENCES chronicle_entries(id) ON DELETE CASCADE,
  at TEXT NOT NULL,
  PRIMARY KEY(account_id, entry_id)) WITHOUT ROWID;
`

// ChronicleEntryRow is one entry of the chronicle.
type ChronicleEntryRow struct {
	ID      int64  `json:"id"`
	Project string `json:"project"`
	Branch  string `json:"branch"`
	Kind    string `json:"kind"`
	// Headline is at most ChronicleHeadlineMax characters, Body at most
	// ChronicleSentenceMax sentences, OpenAfter at most ChronicleOpenMax points.
	Headline  string   `json:"headline"`
	Body      string   `json:"body,omitempty"`
	Refs      []string `json:"refs,omitempty"`
	OpenAfter []string `json:"open_after,omitempty"`
	PR        int64    `json:"pr,omitempty"`
	// RunID is the workflow run that wrote it, 0 for an entry people wrote.
	RunID int64 `json:"run_id,omitempty"`
	// Auto: applied by the owner's automatic approval and not read by a person
	// since ("automatic, unchecked"); an edit or a confirmation clears it.
	Auto     bool   `json:"auto,omitempty"`
	Revision int    `json:"revision"`
	EditedBy string `json:"edited_by,omitempty"`
	// CreatedAt and UpdatedAt are RFC 3339 times.
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// ChronicleVersion is one earlier text of an entry.
type ChronicleVersion struct {
	Revision  int      `json:"revision"`
	Headline  string   `json:"headline"`
	Body      string   `json:"body,omitempty"`
	Refs      []string `json:"refs,omitempty"`
	OpenAfter []string `json:"open_after,omitempty"`
	By        string   `json:"by,omitempty"`
	At        string   `json:"at"`
}

var sentenceEnd = regexp.MustCompile(`[.!?…]["')\]]*(?:\s+|$)`)

// ChronicleSentences counts the sentences of a text; a text without a full stop
// is one.
func ChronicleSentences(text string) int {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0
	}
	locs := sentenceEnd.FindAllStringIndex(text, -1)
	n := len(locs)
	if n == 0 || strings.TrimSpace(text[locs[n-1][1]:]) != "" {
		// A last sentence without its stop counts too.
		n++
	}
	return n
}

var chronicleRefRE = regexp.MustCompile(`^(?:FEAT-\d{1,9}|PKG-\d{1,9}|PR#\d{1,9})$`)

// ChronicleRefOK says whether a reference has the form FEAT-n, PKG-n or PR#n.
func ChronicleRefOK(ref string) bool { return chronicleRefRE.MatchString(ref) }

// CheckChronicleText applies the limits to the text of an entry or chapter.
func CheckChronicleText(headline, body string, open []string) error {
	h := strings.TrimSpace(headline)
	switch {
	case h == "":
		return fmt.Errorf("%w: a headline is required", ErrChronicle)
	case utf8.RuneCountInString(h) > ChronicleHeadlineMax:
		return fmt.Errorf("%w: the headline is at most %d characters", ErrChronicle, ChronicleHeadlineMax)
	case strings.ContainsAny(h, "\n\r"):
		return fmt.Errorf("%w: the headline is one line", ErrChronicle)
	case ChronicleSentences(body) > ChronicleSentenceMax:
		return fmt.Errorf("%w: at most %d sentences", ErrChronicle, ChronicleSentenceMax)
	case utf8.RuneCountInString(body) > ChronicleBodyRunes:
		return fmt.Errorf("%w: the text is at most %d characters", ErrChronicle, ChronicleBodyRunes)
	case len(open) > ChronicleOpenMax:
		return fmt.Errorf("%w: at most %d open points", ErrChronicle, ChronicleOpenMax)
	}
	for _, o := range open {
		if strings.TrimSpace(o) == "" || utf8.RuneCountInString(o) > ChronicleOpenRunes {
			return fmt.Errorf("%w: an open point is at most %d characters", ErrChronicle, ChronicleOpenRunes)
		}
	}
	// Model text from foreign input is shown to people: no escape or bidi characters.
	if hasHiddenRunes(h, false) || hasHiddenRunes(body, true) {
		return fmt.Errorf("%w: control and invisible formatting characters are not allowed", ErrChronicle)
	}
	for _, o := range open {
		if hasHiddenRunes(o, false) {
			return fmt.Errorf("%w: control and invisible formatting characters are not allowed", ErrChronicle)
		}
	}
	return nil
}

// hasHiddenRunes finds control characters (ESC, NUL, ...) and format characters
// (bidi overrides, zero-width marks) or invalid UTF-8; a text of several lines
// may keep its line breaks and tabs.
func hasHiddenRunes(s string, multiline bool) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if multiline && (r == '\n' || r == '\r' || r == '\t') {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return true
		}
	}
	return false
}

func chronJSON(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func chronList(raw string) []string {
	var v []string
	_ = json.Unmarshal([]byte(raw), &v)
	return v
}

const chronicleCols = `id,project,branch,kind,headline,body,refs,open_after,pr,run_id,auto,revision,edited_by,created_at,updated_at`

func scanChronicle(row interface{ Scan(...any) error }) (ChronicleEntryRow, error) {
	var e ChronicleEntryRow
	var refs, open string
	var auto int
	err := row.Scan(&e.ID, &e.Project, &e.Branch, &e.Kind, &e.Headline, &e.Body, &refs, &open, &e.PR, &e.RunID, &auto, &e.Revision, &e.EditedBy, &e.CreatedAt, &e.UpdatedAt)
	e.Refs, e.OpenAfter, e.Auto = chronList(refs), chronList(open), auto == 1
	return e, err
}

// ErrChronicleNotFound: no such entry.
var ErrChronicleNotFound = errors.New("no such chronicle entry")

// InsertChronicle writes the entry a run produced (its first version). A run
// writes at most one entry and one chapter: a second call for the same run and
// kind returns the one that is there.
func (s *Store) InsertChronicle(e ChronicleEntryRow) (int64, error) {
	if s.writer != nil {
		return queueValue(s, []any{e}, func(d *Store, p []any) (int64, error) { return d.InsertChronicle(p[0].(ChronicleEntryRow)) })
	}
	e.Project = scopeNormalize(e.Project)
	if e.Kind != ChronicleEntry && e.Kind != ChronicleChapter {
		return 0, fmt.Errorf("%w: kind", ErrChronicle)
	}
	if err := CheckChronicleText(e.Headline, e.Body, e.OpenAfter); err != nil {
		return 0, err
	}
	for _, r := range e.Refs {
		if !ChronicleRefOK(r) {
			return 0, fmt.Errorf("%w: reference %q", ErrChronicle, r)
		}
	}
	if e.Project == "" || strings.TrimSpace(e.Branch) == "" {
		return 0, fmt.Errorf("%w: project and branch", ErrChronicle)
	}
	if e.RunID > 0 {
		var id int64
		if s.db.QueryRow(`SELECT id FROM chronicle_entries WHERE run_id=? AND kind=?`, e.RunID, e.Kind).Scan(&id) == nil {
			return id, nil
		}
	}
	ts := now()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO chronicle_entries(project,branch,kind,headline,body,refs,open_after,pr,run_id,auto,revision,edited_by,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,1,?,?,?)`, e.Project, strings.TrimSpace(e.Branch), e.Kind, strings.TrimSpace(e.Headline), strings.TrimSpace(e.Body),
		chronJSON(e.Refs), chronJSON(e.OpenAfter), e.PR, e.RunID, boolInt(e.Auto), e.EditedBy, ts, ts)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if _, err := tx.Exec(`INSERT INTO chronicle_versions(entry_id,revision,headline,body,refs,open_after,by,at) VALUES(?,?,?,?,?,?,?,?)`,
		id, 1, strings.TrimSpace(e.Headline), strings.TrimSpace(e.Body), chronJSON(e.Refs), chronJSON(e.OpenAfter), e.EditedBy, ts); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// ChronicleByID reads one entry.
func (s *Store) ChronicleByID(id int64) (ChronicleEntryRow, error) {
	if s.reader != nil {
		return s.reader.ChronicleByID(id)
	}
	e, err := scanChronicle(s.db.QueryRow(`SELECT `+chronicleCols+` FROM chronicle_entries WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrChronicleNotFound
	}
	return e, err
}

// ChronicleFilter selects entries of one project.
type ChronicleFilter struct {
	// Branch limits to one branch, "" for all.
	Branch string
	// Since is an RFC 3339 time or a day; entries created before it are left out.
	Since string
	// Kind limits to entries or chapters, "" for both.
	Kind  string
	Limit int
}

// ChronicleList reads the entries of a project, newest first. The caller has
// checked that the viewer may read the repository and leaves out the branches
// they may not see.
func (s *Store) ChronicleList(project string, f ChronicleFilter) ([]ChronicleEntryRow, error) {
	if s.reader != nil {
		return s.reader.ChronicleList(project, f)
	}
	q := `SELECT ` + chronicleCols + ` FROM chronicle_entries WHERE project=?`
	args := []any{scopeNormalize(project)}
	if f.Branch != "" {
		q += ` AND branch=?`
		args = append(args, f.Branch)
	}
	if f.Kind != "" {
		q += ` AND kind=?`
		args = append(args, f.Kind)
	}
	if f.Since != "" {
		q += ` AND created_at>=?`
		args = append(args, f.Since)
	}
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	q += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, f.Limit)
	return s.chronicleQuery(q, args...)
}

func (s *Store) chronicleQuery(q string, args ...any) ([]ChronicleEntryRow, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChronicleEntryRow
	for rows.Next() {
		e, err := scanChronicle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ChronicleBranches are the branches the project's chronicle has entries for,
// the most used first.
func (s *Store) ChronicleBranches(project string) ([]string, error) {
	if s.reader != nil {
		return s.reader.ChronicleBranches(project)
	}
	rows, err := s.db.Query(`SELECT branch FROM chronicle_entries WHERE project=? GROUP BY branch ORDER BY COUNT(*) DESC, branch`, scopeNormalize(project))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ChronicleSinceChapter are the entries of a branch after its last chapter, the
// oldest first: what the next chapter sums up. Entries only, never chapters.
func (s *Store) ChronicleSinceChapter(project, branch string, limit int) ([]ChronicleEntryRow, error) {
	if s.reader != nil {
		return s.reader.ChronicleSinceChapter(project, branch, limit)
	}
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	return s.chronicleQuery(`SELECT `+chronicleCols+` FROM chronicle_entries WHERE project=? AND branch=? AND kind='entry' AND auto=0
		AND id>COALESCE((SELECT MAX(id) FROM chronicle_entries WHERE project=? AND branch=? AND kind='chapter'),0) ORDER BY id LIMIT ?`,
		scopeNormalize(project), branch, scopeNormalize(project), branch, limit)
}

// ChronicleVersions are the texts an entry had, newest first.
func (s *Store) ChronicleVersions(id int64) ([]ChronicleVersion, error) {
	if s.reader != nil {
		return s.reader.ChronicleVersions(id)
	}
	rows, err := s.db.Query(`SELECT revision,headline,body,refs,open_after,by,at FROM chronicle_versions WHERE entry_id=? ORDER BY revision DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChronicleVersion
	for rows.Next() {
		var v ChronicleVersion
		var refs, open string
		if err := rows.Scan(&v.Revision, &v.Headline, &v.Body, &refs, &open, &v.By, &v.At); err != nil {
			return nil, err
		}
		v.Refs, v.OpenAfter = chronList(refs), chronList(open)
		out = append(out, v)
	}
	return out, rows.Err()
}

// EditChronicle writes a new version of an entry: the text an owner changed,
// the references as they were (an edit never adds a reference: those come from
// the run, which checked them). The editor and an automatic mark are settled
// here: after an edit by a person the entry no longer counts as unchecked.
func (s *Store) EditChronicle(id int64, by, headline, body string, open []string) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, by, headline, body, open}, func(d *Store, p []any) error {
			return d.EditChronicle(p[0].(int64), p[1].(string), p[2].(string), p[3].(string), p[4].([]string))
		})
	}
	if err := CheckChronicleText(headline, body, open); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	e, err := scanChronicle(tx.QueryRow(`SELECT `+chronicleCols+` FROM chronicle_entries WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrChronicleNotFound
	}
	if err != nil {
		return err
	}
	headline, body = strings.TrimSpace(headline), strings.TrimSpace(body)
	if headline == e.Headline && body == e.Body && slices.Equal(open, e.OpenAfter) {
		return nil
	}
	ts := now()
	rev := e.Revision + 1
	if _, err := tx.Exec(`UPDATE chronicle_entries SET headline=?,body=?,open_after=?,auto=0,revision=?,edited_by=?,updated_at=? WHERE id=?`,
		headline, body, chronJSON(open), rev, by, ts, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO chronicle_versions(entry_id,revision,headline,body,refs,open_after,by,at) VALUES(?,?,?,?,?,?,?,?)`,
		id, rev, headline, body, chronJSON(e.Refs), chronJSON(open), by, ts); err != nil {
		return err
	}
	return tx.Commit()
}

// ConfirmChronicle marks an automatic entry as read and found right by a person,
// without a new version.
func (s *Store) ConfirmChronicle(id int64, by string) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, by}, func(d *Store, p []any) error { return d.ConfirmChronicle(p[0].(int64), p[1].(string)) })
	}
	res, err := s.db.Exec(`UPDATE chronicle_entries SET auto=0, edited_by=CASE WHEN edited_by='' THEN ? ELSE edited_by END WHERE id=?`, by, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrChronicleNotFound
	}
	return nil
}

// RetireChronicle removes an entry (the undo of a run's result, or an owner's withdrawal);
// a version history goes with it.
//
// It leaves a tombstone for the pull request and kind (KN-5766): a rerun for the same pull request
// does not publish the withdrawn entry again.
func (s *Store) RetireChronicle(id int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{id}, func(d *Store, p []any) error { return d.RetireChronicle(p[0].(int64)) })
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT OR IGNORE INTO chronicle_tombstones(project,branch,pr,kind,at)
		SELECT project,branch,pr,kind,? FROM chronicle_entries WHERE id=? AND pr>0`, now(), id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM chronicle_entries WHERE id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// ChronicleWithdrawn says whether an owner took back the entry (kind "entry" or "chapter") of a
// pull request on a branch.
func (s *Store) ChronicleWithdrawn(project, branch string, pr int64, kind string) bool {
	if s.reader != nil {
		return s.reader.ChronicleWithdrawn(project, branch, pr, kind)
	}
	var one int
	return s.db.QueryRow(`SELECT 1 FROM chronicle_tombstones WHERE project=? AND branch=? AND pr=? AND kind=?`, scopeNormalize(project), branch, pr, kind).Scan(&one) == nil
}

var (
	chronicleURLRE   = regexp.MustCompile(`(?i)://|\bwww\.`)
	chronicleEmailRE = regexp.MustCompile(`[\p{L}\p{N}._%+\-]+@[\p{L}\p{N}\-]+\.[\p{L}\p{N}.\-]+`)
	chroniclePathRE  = regexp.MustCompile(`[\p{L}\p{N}_.~\-]*(?:/[\p{L}\p{N}_.~\-]+)*/[\p{L}\p{N}_\-]+\.[A-Za-z][A-Za-z0-9]{0,5}\b`)
)

// CheckChronicleAuto is the deterministic lock for text that is published without a person
// reading it (KN-5766): the text of a chronicle entry written from foreign input must hold no URL,
// no path of a file, no e-mail address and nothing that looks like a secret. An entry that fails
// is not published by itself; it stays a proposal an owner can read and accept.
func CheckChronicleAuto(headline, body string, open []string) error {
	texts := append([]string{headline, body}, open...)
	for _, t := range texts {
		switch {
		case chronicleURLRE.MatchString(t):
			return fmt.Errorf("%w: no web address in an automatic entry", ErrChronicle)
		case chronicleEmailRE.MatchString(t):
			return fmt.Errorf("%w: no e-mail address in an automatic entry", ErrChronicle)
		case chroniclePathRE.MatchString(t):
			return fmt.Errorf("%w: no file path in an automatic entry", ErrChronicle)
		case redact.Redact(t) != t:
			return fmt.Errorf("%w: no secret in an automatic entry", ErrChronicle)
		}
	}
	return nil
}

// Watch levels of a repository.
const (
	WatchParticipating = "participating"
	WatchBranches      = "branches"
	WatchReleases      = "releases"
	WatchOff           = "off"
)

// WatchLevels in the order the menu shows them.
var WatchLevels = []string{WatchParticipating, WatchBranches, WatchReleases, WatchOff}

// Kinds of single objects a person follows.
const (
	WatchRequest = "request"
	WatchPackage = "package"
	WatchPull    = "pull"
)

// WatchKinds are the objects that can be followed one by one.
var WatchKinds = []string{WatchRequest, WatchPackage, WatchPull}

// RepoWatch is what a person chose for a repository.
type RepoWatch struct {
	Level    string   `json:"level"`
	Branches []string `json:"branches,omitempty"`
}

// ErrWatch: an unknown level, kind or account, or the level "branches" without a branch.
var ErrWatch = fmt.Errorf("%w: watch", ErrInvalidInput)

// RepoWatchOf is the choice of a person for a project; without a row it is the
// default, "participating".
func (s *Store) RepoWatchOf(principalID, project string) (RepoWatch, error) {
	if s.reader != nil {
		return s.reader.RepoWatchOf(principalID, project)
	}
	out := RepoWatch{Level: WatchParticipating}
	id, ok := accountNumericID(principalID)
	if !ok {
		return out, nil
	}
	var raw string
	err := s.db.QueryRow(`SELECT level,branches FROM repo_watch WHERE account_id=? AND project=?`, id, scopeNormalize(project)).Scan(&out.Level, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return RepoWatch{Level: WatchParticipating}, nil
	}
	out.Branches = chronList(raw)
	return out, err
}

// SetRepoWatch stores the choice. "participating" is the default and removes the
// row; "branches" needs at least one branch.
func (s *Store) SetRepoWatch(principalID, project string, w RepoWatch) error {
	if s.writer != nil {
		return queueWrite(s, []any{principalID, project, w}, func(d *Store, p []any) error {
			return d.SetRepoWatch(p[0].(string), p[1].(string), p[2].(RepoWatch))
		})
	}
	id, ok := accountNumericID(principalID)
	project = scopeNormalize(project)
	if !ok || project == "" || !slices.Contains(WatchLevels, w.Level) {
		return ErrWatch
	}
	var branches []string
	for _, b := range w.Branches {
		if b = strings.TrimSpace(b); b != "" && !slices.Contains(branches, b) && len(b) <= 200 {
			branches = append(branches, b)
		}
	}
	if w.Level == WatchBranches && len(branches) == 0 {
		return fmt.Errorf("%w: choose at least one branch", ErrWatch)
	}
	if w.Level == WatchParticipating {
		_, err := s.db.Exec(`DELETE FROM repo_watch WHERE account_id=? AND project=?`, id, project)
		return err
	}
	if w.Level != WatchBranches {
		branches = nil
	}
	var one int
	if err := s.db.QueryRow(`SELECT 1 FROM persons WHERE id=?`, id).Scan(&one); err != nil {
		return ErrWatch
	}
	_, err := s.db.Exec(`INSERT INTO repo_watch(account_id,project,level,branches,set_at) VALUES(?,?,?,?,?)
		ON CONFLICT(account_id,project) DO UPDATE SET level=excluded.level, branches=excluded.branches, set_at=excluded.set_at`,
		id, project, w.Level, chronJSON(branches), now())
	return err
}

// ObjectWatched says whether the person follows the object.
func (s *Store) ObjectWatched(principalID, project, kind string, objectID int64) bool {
	if s.reader != nil {
		return s.reader.ObjectWatched(principalID, project, kind, objectID)
	}
	id, ok := accountNumericID(principalID)
	if !ok {
		return false
	}
	var one int
	return s.db.QueryRow(`SELECT 1 FROM object_watch WHERE account_id=? AND project=? AND kind=? AND object_id=?`, id, scopeNormalize(project), kind, objectID).Scan(&one) == nil
}

// SetObjectWatch follows or unfollows a single issue, package or pull request.
func (s *Store) SetObjectWatch(principalID, project, kind string, objectID int64, on bool) error {
	if s.writer != nil {
		return queueWrite(s, []any{principalID, project, kind, objectID, on}, func(d *Store, p []any) error {
			return d.SetObjectWatch(p[0].(string), p[1].(string), p[2].(string), p[3].(int64), p[4].(bool))
		})
	}
	id, ok := accountNumericID(principalID)
	if !ok || !slices.Contains(WatchKinds, kind) || objectID <= 0 {
		return ErrWatch
	}
	if !on {
		_, err := s.db.Exec(`DELETE FROM object_watch WHERE account_id=? AND project=? AND kind=? AND object_id=?`, id, scopeNormalize(project), kind, objectID)
		return err
	}
	var one int
	if err := s.db.QueryRow(`SELECT 1 FROM persons WHERE id=?`, id).Scan(&one); err != nil {
		return ErrWatch
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO object_watch(account_id,project,kind,object_id,set_at) VALUES(?,?,?,?,?)`, id, scopeNormalize(project), kind, objectID, now())
	return err
}

// MarkChronicleSeen takes entries out of a person's inbox.
func (s *Store) MarkChronicleSeen(principalID string, ids ...int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{principalID, ids}, func(d *Store, p []any) error { return d.MarkChronicleSeen(p[0].(string), p[1].([]int64)...) })
	}
	id, ok := accountNumericID(principalID)
	if !ok {
		return ErrWatch
	}
	for _, e := range ids {
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO chronicle_seen(account_id,entry_id,at) SELECT ?,id,? FROM chronicle_entries WHERE id=?`, id, now(), e); err != nil {
			return err
		}
	}
	return nil
}

// ChronicleDeliveries are the entries of the last `days` days that are for the
// person by what they follow and that they did not mark seen, newest first. It
// does not look at what the person may read: the caller filters by project and
// branch rights, so nothing reaches the inbox that the repository page would not
// show.
//
//	off            nothing, also from single objects of the project
//	participating  only entries that name an object the person follows
//	branches       every entry and chapter of the chosen branches, and the same objects
//	releases       the chapters of any branch, and the same objects
func (s *Store) ChronicleDeliveries(principalID string, days, limit int) ([]ChronicleEntryRow, error) {
	if s.reader != nil {
		return s.reader.ChronicleDeliveries(principalID, days, limit)
	}
	id, ok := accountNumericID(principalID)
	if !ok {
		return nil, nil
	}
	watch := map[string]RepoWatch{}
	rows, err := s.db.Query(`SELECT project,level,branches FROM repo_watch WHERE account_id=?`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p, raw string
		var w RepoWatch
		if err := rows.Scan(&p, &w.Level, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		w.Branches = chronList(raw)
		watch[p] = w
	}
	rows.Close()
	objects := map[string]map[string]bool{}
	add := func(project, ref string) {
		if objects[project] == nil {
			objects[project] = map[string]bool{}
		}
		objects[project][ref] = true
	}
	orows, err := s.db.Query(`SELECT project,kind,object_id FROM object_watch WHERE account_id=?`, id)
	if err != nil {
		return nil, err
	}
	for orows.Next() {
		var p, kind string
		var oid int64
		if err := orows.Scan(&p, &kind, &oid); err != nil {
			orows.Close()
			return nil, err
		}
		switch kind {
		case WatchPackage:
			add(p, fmt.Sprintf("PKG-%d", oid))
		case WatchPull:
			add(p, fmt.Sprintf("PR#%d", oid))
		case WatchRequest:
			// An issue is followed through the packages that hold it.
			prows, err := s.db.Query(`SELECT package_id FROM work_package_requests WHERE request_id=?`, oid)
			if err != nil {
				orows.Close()
				return nil, err
			}
			for prows.Next() {
				var pk int64
				if prows.Scan(&pk) == nil {
					add(p, fmt.Sprintf("PKG-%d", pk))
				}
			}
			prows.Close()
		}
	}
	orows.Close()
	if days <= 0 {
		days = 14
	}
	if limit <= 0 || limit > 300 {
		limit = 100
	}
	cut := time.Now().UTC().AddDate(0, 0, -days).Format(time.RFC3339)
	// Only projects the person follows can deliver anything: one with a level other than off, or
	// with an object they follow. Filter first, then limit: the entries that count are found
	// in pages of the newest, so that a busy repository nobody follows cannot crowd out a quiet
	// one somebody does.
	var projects []string
	for p := range objects {
		if w, has := watch[p]; !has || w.Level != WatchOff {
			projects = append(projects, p)
		}
	}
	for p, w := range watch {
		if w.Level != WatchOff && !slices.Contains(projects, p) {
			projects = append(projects, p)
		}
	}
	if len(projects) == 0 {
		return nil, nil
	}
	slices.Sort(projects)
	marks := strings.TrimSuffix(strings.Repeat("?,", len(projects)), ",")
	const page, maxScan = 200, 5000
	var out []ChronicleEntryRow
	for offset := 0; offset < maxScan; offset += page {
		args := []any{cut, id}
		for _, p := range projects {
			args = append(args, p)
		}
		args = append(args, page, offset)
		batch, err := s.chronicleQuery(`SELECT `+chronicleCols+` FROM chronicle_entries WHERE created_at>=?
			AND id NOT IN (SELECT entry_id FROM chronicle_seen WHERE account_id=?) AND project IN (`+marks+`)
			ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, args...)
		if err != nil {
			return nil, err
		}
		for _, e := range batch {
			w, has := watch[e.Project]
			if !has {
				w = RepoWatch{Level: WatchParticipating}
			}
			hit := false
			switch w.Level {
			case WatchOff:
				continue
			case WatchBranches:
				hit = slices.Contains(w.Branches, e.Branch)
			case WatchReleases:
				hit = e.Kind == ChronicleChapter
			}
			if !hit {
				for _, r := range e.Refs {
					if objects[e.Project][r] {
						hit = true
						break
					}
				}
			}
			if hit {
				out = append(out, e)
				if len(out) == limit {
					return out, nil
				}
			}
		}
		if len(batch) < page {
			break
		}
	}
	return out, nil
}

// ChroniclePRExists says whether the project has the pull request.
func (s *Store) ChroniclePRExists(project string, pr int64) bool {
	if s.reader != nil {
		return s.reader.ChroniclePRExists(project, pr)
	}
	var one int
	return s.db.QueryRow(`SELECT 1 FROM git_pull_requests WHERE project=? AND number=?`, scopeNormalize(project), pr).Scan(&one) == nil
}
