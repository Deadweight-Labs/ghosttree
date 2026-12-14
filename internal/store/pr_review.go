package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// What the review of a pull request leaves behind (REQ-838): one row per pull
// request and head commit with the verdict per criterion, the state of what
// GitHub shows for it, one comment per pull request that later pushes update,
// and the overrides an owner gave. The review is a result of its own kind: it is
// never written as a met criterion.

// States of a review.
const (
	ReviewRunning = "running"
	ReviewPass    = "pass"
	ReviewBlock   = "block"
	// ReviewFailed: the run ended without a verdict (model, budget, timeout, a
	// run that died). GitHub shows it as action required (failure without a link) with the reason; ghosttree holds the
	// merge until an owner releases it or a new run gives a verdict.
	ReviewFailed = "failed"
	// ReviewSkipped: no run reviewed this commit (the dispatcher or the engine
	// skipped it); shown and held like ReviewFailed.
	ReviewSkipped = "skipped"
	// ReviewEmpty: the pull request touches no request; there is nothing to
	// judge. GitHub shows it neutral, ghosttree releases it.
	ReviewEmpty = "empty"
)

// Why a review is empty (PRReview.Reason of a ReviewEmpty review). Legacy rows have
// no reason and stay neutral on GitHub.
const (
	// ReviewReasonNoRequest: the pull request names no request and its package holds
	// none, and nothing exempts it. GitHub shows action required (KN-5766).
	ReviewReasonNoRequest = "no_request"
	// ReviewReasonExempt: the same, but the branch prefix or the bot author exempts
	// the pull request. GitHub shows neutral.
	ReviewReasonExempt = "exempt"
)

// Verdicts per criterion.
const (
	VerdictProven       = "proven"
	VerdictOpen         = "open"
	VerdictContradicted = "contradicted"
	// VerdictDone: the criterion is met or waived in the ledger already (an earlier
	// pull request did it). It is not judged again and counts neither as open nor
	// as proven.
	VerdictDone = "done"
)

// What the check run on GitHub shows for a review (PRReview.CheckState).
const (
	CheckStateNone           = ""
	CheckStateInProgress     = "in_progress"
	CheckStateSuccess        = "success"
	CheckStateFailure        = "failure"
	CheckStateNeutral        = "neutral"
	CheckStateActionRequired = "action_required"
)

// Why nothing is on GitHub (PRReview.PublishNote); the run page and the pull
// request say it instead of failing silently.
const (
	PublishNoApp        = "no_app"
	PublishNoPermission = "no_checks_permission"
	PublishCommitGone   = "commit_gone"
	PublishError        = "error"
)

// ReviewItem is the verdict on one criterion of a touched request.
type ReviewItem struct {
	Ref       string `json:"ref"`
	RequestID int64  `json:"request_id"`
	Number    int    `json:"number"`
	Text      string `json:"text"`
	// State is the state of the criterion in ghosttree (open, met, waived).
	State string `json:"state"`
	// Required: the criterion belongs to a mandatory request of the package.
	Required bool `json:"required"`
	// Source says how the request came in: package, text or session.
	Source  string `json:"source,omitempty"`
	Verdict string `json:"verdict"`
	// Where is the file of the diff that shows it; Quote the passage, word for
	// word from the diff. Both empty for an open criterion.
	Where string `json:"where,omitempty"`
	Quote string `json:"quote,omitempty"`
	// Commit is a commit of the pull request that carries the change (only one
	// the server knows from the pull request itself).
	Commit string `json:"commit,omitempty"`
	Note   string `json:"note,omitempty"`
}

// Blocks says whether the criterion holds the merge: a contradiction always
// does, an open criterion of a mandatory request does unless the diff proves it
// or a person already met or waived it.
func (i ReviewItem) Blocks() bool {
	if i.Verdict == VerdictDone {
		return false
	}
	if i.Verdict == VerdictContradicted {
		return true
	}
	return i.Required && i.Verdict != VerdictProven && i.State != "met" && i.State != "waived"
}

// What a note of a review is (ReviewNote.Kind).
const (
	// NoteRegression: the change removes, renames or skips a test that is entered
	// as the cover of a pitfall (regression_cover).
	NoteRegression = "regression"
	// NoteAnchor: a pitfall or decision anchored to a file the change touches.
	NoteAnchor = "anchor"
)

// What a change does to a covering test (ReviewNote.Change).
const (
	NoteRemoved = "removed"
	NoteRenamed = "renamed"
	NoteSkipped = "skipped"
)

// ReviewNote is a finding of the review that needs no model (REQ-849): the entry
// of the knowledge it is about by number, and, for a regression, what happened
// to which test. Title is the entry's title; TitleOK says it may leave ghosttree
// in a private repository (the entry does not come from a private session). On a
// public repository only the number is ever shown (KN-4509).
type ReviewNote struct {
	Kind        string `json:"kind"`
	KnowledgeID int64  `json:"kn"`
	Type        string `json:"type,omitempty"`
	Confidence  string `json:"confidence,omitempty"`
	Title       string `json:"title,omitempty"`
	TitleOK     bool   `json:"title_ok,omitempty"`
	Change      string `json:"change,omitempty"`
	Test        string `json:"test,omitempty"`
	File        string `json:"file,omitempty"`
}

// PRReview is the stored review of one head commit.
type PRReview struct {
	ID, RunID                           int64
	Project                             string
	PR                                  int64
	HeadSHA, State                      string
	Items                               []ReviewItem
	Proven, Open, Contradicted, Blocked int
	// Done counts the criteria the ledger had met or waived before (VerdictDone);
	// it is read from Items, not stored. Notes are the findings without a model.
	Done                    int
	Notes                   []ReviewNote
	CheckRunID              int64
	CheckState, PublishNote string
	CreatedAt, FinishedAt   string
	// Reason says why a review has no verdict (failed, skipped). Bot: the workflow
	// asked for the comment and the review of the bot.
	Reason string
	// Rev is a number that no other state of any review has: it changes with every
	// start and every verdict, so an owner's override names the state the page showed.
	Rev int64
	Bot bool
}

// Passed says the review found nothing that holds the merge.
func (r PRReview) Passed() bool { return r.State == ReviewPass }

// PRReviewOverride is an owner's decision to release a pull request at a head
// commit although its review blocks.
type PRReviewOverride struct {
	ID        int64
	Project   string
	PR        int64
	HeadSHA   string
	Person    string
	Reason    string
	CreatedAt string
}

// Gate states of a pull request.
const (
	GateNone       = "none"
	GatePending    = "pending"
	GateReleased   = "released"
	GateBlocked    = "blocked"
	GateOverridden = "overridden"
)

// PRGate is what ghosttree says about the merge of a pull request.
type PRGate struct {
	State    string
	Review   *PRReview
	Override *PRReviewOverride
	// Blocking are the criteria that hold the merge.
	Blocking []ReviewItem
}

const prReviewSchema = `
CREATE TABLE IF NOT EXISTS pr_review_pending(
  project TEXT NOT NULL,
  pr INTEGER NOT NULL,
  kind TEXT NOT NULL,
  base TEXT NOT NULL DEFAULT '',
  head_ref TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL DEFAULT '',
  head_sha TEXT NOT NULL DEFAULT '',
  due_at TEXT NOT NULL,
  PRIMARY KEY(project, pr));
CREATE TABLE IF NOT EXISTS pr_reviews(
  id INTEGER PRIMARY KEY,
  project TEXT NOT NULL,
  pr INTEGER NOT NULL,
  head_sha TEXT NOT NULL,
  run_id INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL CHECK(state IN ('running','pass','block','failed','skipped','empty')),
  reason TEXT NOT NULL DEFAULT '',
  bot INTEGER NOT NULL DEFAULT 0,
  items TEXT NOT NULL DEFAULT '[]',
  proven INTEGER NOT NULL DEFAULT 0,
  open_n INTEGER NOT NULL DEFAULT 0,
  contradicted INTEGER NOT NULL DEFAULT 0,
  blocked INTEGER NOT NULL DEFAULT 0,
  check_run_id INTEGER NOT NULL DEFAULT 0,
  check_state TEXT NOT NULL DEFAULT '',
  publish_note TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  finished_at TEXT NOT NULL DEFAULT '',
  rev INTEGER NOT NULL DEFAULT 0,
  UNIQUE(project, pr, head_sha));
CREATE TABLE IF NOT EXISTS pr_review_comments(
  project TEXT NOT NULL,
  pr INTEGER NOT NULL,
  comment_id INTEGER NOT NULL DEFAULT 0,
  review_head TEXT NOT NULL DEFAULT '',
  changes_review_id INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(project, pr));
CREATE TABLE IF NOT EXISTS pr_review_overrides(
  id INTEGER PRIMARY KEY,
  project TEXT NOT NULL,
  pr INTEGER NOT NULL,
  head_sha TEXT NOT NULL,
  person TEXT NOT NULL,
  reason TEXT NOT NULL,
  created_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS pr_review_overrides_pr ON pr_review_overrides(project, pr, id DESC);
`

func ensurePRReview(db *sql.DB) error {
	if _, err := db.Exec(prReviewSchema); err != nil {
		return err
	}
	return addColumnIfMissing(db, "pr_reviews", "notes", "TEXT NOT NULL DEFAULT '[]'")
}

const prReviewCols = `id, run_id, project, pr, head_sha, state, items, proven, open_n, contradicted, blocked, check_run_id, check_state, publish_note, created_at, finished_at, reason, bot, rev, notes`

func scanPRReview(r rowScanner) (PRReview, error) {
	var v PRReview
	var items, notes string
	if err := r.Scan(&v.ID, &v.RunID, &v.Project, &v.PR, &v.HeadSHA, &v.State, &items, &v.Proven, &v.Open, &v.Contradicted, &v.Blocked,
		&v.CheckRunID, &v.CheckState, &v.PublishNote, &v.CreatedAt, &v.FinishedAt, &v.Reason, &v.Bot, &v.Rev, &notes); err != nil {
		return v, err
	}
	_ = json.Unmarshal([]byte(items), &v.Items)
	_ = json.Unmarshal([]byte(notes), &v.Notes)
	for _, i := range v.Items {
		if i.Verdict == VerdictDone {
			v.Done++
		}
	}
	return v, nil
}

// BeginPRReview marks a review of a head commit as running; a review of the
// same commit that exists is started over (the check run on GitHub stays the
// same one).
func (s *Store) BeginPRReview(project string, pr int64, headSHA string, runID int64, bot bool) (PRReview, error) {
	if s.writer != nil {
		return queueValue(s, []any{project, pr, headSHA, runID, bot}, func(d *Store, p []any) (PRReview, error) {
			return d.BeginPRReview(p[0].(string), p[1].(int64), p[2].(string), p[3].(int64), p[4].(bool))
		})
	}
	project = scopeNormalize(project)
	if pr <= 0 || headSHA == "" {
		return PRReview{}, errors.New("pr review: a pull request and a head commit are needed")
	}
	ts := now()
	if _, err := s.db.Exec(`INSERT INTO pr_reviews(project,pr,head_sha,run_id,state,created_at,bot,rev) VALUES(?,?,?,?,?,?,?,(SELECT COALESCE(MAX(rev),0)+1 FROM pr_reviews))
		ON CONFLICT(project,pr,head_sha) DO UPDATE SET run_id=excluded.run_id, state=excluded.state, items='[]', notes='[]', proven=0, open_n=0, contradicted=0, blocked=0, finished_at='', reason='', publish_note='', created_at=excluded.created_at, bot=excluded.bot, rev=(SELECT COALESCE(MAX(rev),0)+1 FROM pr_reviews)`,
		project, pr, headSHA, runID, ReviewRunning, ts, boolInt(bot)); err != nil {
		return PRReview{}, err
	}
	return scanPRReview(s.db.QueryRow(`SELECT `+prReviewCols+` FROM pr_reviews WHERE project=? AND pr=? AND head_sha=?`, project, pr, headSHA))
}

// FinishPRReview stores the verdict of a review. state is ReviewPass,
// ReviewBlock or ReviewFailed.
func (s *Store) FinishPRReview(id int64, state string, items []ReviewItem, reason string) (PRReview, error) {
	if s.writer != nil {
		return queueValue(s, []any{id, state, items, reason}, func(d *Store, p []any) (PRReview, error) {
			return d.FinishPRReview(p[0].(int64), p[1].(string), p[2].([]ReviewItem), p[3].(string))
		})
	}
	switch state {
	case ReviewPass, ReviewBlock, ReviewFailed, ReviewEmpty, ReviewSkipped:
	default:
		return PRReview{}, errors.New("pr review: unknown state")
	}
	var proven, open, contradicted, blocked int
	for _, i := range items {
		switch i.Verdict {
		case VerdictProven:
			proven++
		case VerdictContradicted:
			contradicted++
		case VerdictDone:
			// Settled before this pull request: neither open nor proven.
		default:
			open++
		}
		if i.Blocks() {
			blocked++
		}
	}
	raw, _ := json.Marshal(items)
	if _, err := s.db.Exec(`UPDATE pr_reviews SET state=?, items=?, proven=?, open_n=?, contradicted=?, blocked=?, finished_at=?, reason=?, rev=(SELECT COALESCE(MAX(rev),0)+1 FROM pr_reviews) WHERE id=?`,
		state, string(raw), proven, open, contradicted, blocked, now(), cutRunes(reason, 300), id); err != nil {
		return PRReview{}, err
	}
	return scanPRReview(s.db.QueryRow(`SELECT `+prReviewCols+` FROM pr_reviews WHERE id=?`, id))
}

// SetPRReviewNotes stores the findings of a review that need no model.
func (s *Store) SetPRReviewNotes(id int64, notes []ReviewNote) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, notes}, func(d *Store, p []any) error {
			return d.SetPRReviewNotes(p[0].(int64), p[1].([]ReviewNote))
		})
	}
	if notes == nil {
		notes = []ReviewNote{}
	}
	raw, _ := json.Marshal(notes)
	_, err := s.db.Exec(`UPDATE pr_reviews SET notes=? WHERE id=?`, string(raw), id)
	return err
}

// SetPRReviewPublished records what GitHub shows for a review: the check run,
// its state, and the reason when nothing could be written.
func (s *Store) SetPRReviewPublished(id, checkRunID int64, checkState, note string) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, checkRunID, checkState, note}, func(d *Store, p []any) error {
			return d.SetPRReviewPublished(p[0].(int64), p[1].(int64), p[2].(string), p[3].(string))
		})
	}
	_, err := s.db.Exec(`UPDATE pr_reviews SET check_run_id=CASE WHEN ?>0 THEN ? ELSE check_run_id END, check_state=?, publish_note=? WHERE id=?`, checkRunID, checkRunID, checkState, note, id)
	return err
}

// PRReviewByID reads one review.
func (s *Store) PRReviewByID(id int64) (PRReview, error) {
	if s.reader != nil {
		return s.reader.PRReviewByID(id)
	}
	return scanPRReview(s.db.QueryRow(`SELECT `+prReviewCols+` FROM pr_reviews WHERE id=?`, id))
}

// PRReviewOfRun reads the review a run made; false when it made none.
func (s *Store) PRReviewOfRun(runID int64) (PRReview, bool, error) {
	if s.reader != nil {
		return s.reader.PRReviewOfRun(runID)
	}
	v, err := scanPRReview(s.db.QueryRow(`SELECT `+prReviewCols+` FROM pr_reviews WHERE run_id=?`, runID))
	if errors.Is(err, sql.ErrNoRows) {
		return PRReview{}, false, nil
	}
	return v, err == nil, err
}

// PRReviewsOf lists the reviews of a pull request, newest first.
func (s *Store) PRReviewsOf(project string, pr int64) ([]PRReview, error) {
	if s.reader != nil {
		return s.reader.PRReviewsOf(project, pr)
	}
	rows, err := s.db.Query(`SELECT `+prReviewCols+` FROM pr_reviews WHERE project=? AND pr=? ORDER BY id DESC`, scopeNormalize(project), pr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PRReview
	for rows.Next() {
		v, err := scanPRReview(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// PRHeadSHA is the head commit ghosttree knows for a pull request.
func (s *Store) PRHeadSHA(project string, pr int64) string {
	if s.reader != nil {
		return s.reader.PRHeadSHA(project, pr)
	}
	var sha string
	_ = s.db.QueryRow(`SELECT head_sha FROM git_pull_requests WHERE project=? AND number=?`, scopeNormalize(project), pr).Scan(&sha)
	return sha
}

// PRReviewOverrides lists the overrides of a pull request, newest first.
func (s *Store) PRReviewOverrides(project string, pr int64) ([]PRReviewOverride, error) {
	if s.reader != nil {
		return s.reader.PRReviewOverrides(project, pr)
	}
	rows, err := s.db.Query(`SELECT id, project, pr, head_sha, person, reason, created_at FROM pr_review_overrides WHERE project=? AND pr=? ORDER BY id DESC`, scopeNormalize(project), pr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PRReviewOverride
	for rows.Next() {
		var o PRReviewOverride
		if err := rows.Scan(&o.ID, &o.Project, &o.PR, &o.HeadSHA, &o.Person, &o.Reason, &o.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ErrOverrideRefused: the override has no reason, or the pull request has no
// review that blocks its head commit.
var ErrOverrideRefused = errors.New("override refused")

// OverridePRGate lets an owner release a pull request at its current head
// commit although its review blocks, with a reason. The override is kept in
// its own table and written as an activity on every request of the package, so
// that it shows on the pull request and on the issues. A new commit needs a new
// decision. It returns the override.
func (s *Store) OverridePRGate(actorPrincipal, project string, pr int64, seenHead string, seenRev int64, reason string) (PRReviewOverride, error) {
	if s.writer != nil {
		return queueValue(s, []any{actorPrincipal, project, pr, seenHead, seenRev, reason}, func(d *Store, p []any) (PRReviewOverride, error) {
			return d.OverridePRGate(p[0].(string), p[1].(string), p[2].(int64), p[3].(string), p[4].(int64), p[5].(string))
		})
	}
	actor, err := parsePersonPrincipalID(actorPrincipal)
	if err != nil {
		return PRReviewOverride{}, err
	}
	project = scopeNormalize(project)
	reason = strings.TrimSpace(reason)
	if n := len([]rune(reason)); n < 8 || n > 1000 {
		return PRReviewOverride{}, fmt.Errorf("%w: give a reason of 8 to 1000 characters", ErrOverrideRefused)
	}
	person := ""
	if acc, err := s.AccountByPrincipalID(actorPrincipal); err == nil {
		person = acc.Name
	}
	if person == "" {
		person = actorPrincipal
	}
	tx, err := s.db.Begin()
	if err != nil {
		return PRReviewOverride{}, err
	}
	defer tx.Rollback()
	if !canTx(tx, project, actor, RightPRGateOverride) {
		return PRReviewOverride{}, ErrAccessForbidden
	}
	var head string
	if err := tx.QueryRow(`SELECT head_sha FROM git_pull_requests WHERE project=? AND number=? AND state='open'`, project, pr).Scan(&head); err != nil || head == "" {
		return PRReviewOverride{}, fmt.Errorf("%w: no open pull request with a known head commit", ErrOverrideRefused)
	}
	// The owner decides on what the page showed: a push between reading the page
	// and the click moved the head, and the new commit is not the one seen.
	if seenHead == "" || seenHead != head {
		return PRReviewOverride{}, fmt.Errorf("%w: the pull request has moved, please look at it again", ErrOverrideRefused)
	}
	ts := now()
	var state string
	var rev int64
	switch err := tx.QueryRow(`SELECT state, rev FROM pr_reviews WHERE project=? AND pr=? AND head_sha=?`, project, pr, head).Scan(&state, &rev); {
	case errors.Is(err, sql.ErrNoRows):
		// No run has reviewed this commit (it is pending, or its run was skipped):
		// the owner may release it all the same. A placeholder review gives the
		// check run on GitHub something to be written for.
		if seenRev != 0 {
			return PRReviewOverride{}, fmt.Errorf("%w: the review has changed, please look at it again", ErrOverrideRefused)
		}
		if _, err := tx.Exec(`INSERT INTO pr_reviews(project,pr,head_sha,state,reason,created_at,finished_at,rev) VALUES(?,?,?,?,?,?,?,(SELECT COALESCE(MAX(rev),0)+1 FROM pr_reviews))`,
			project, pr, head, ReviewSkipped, "no review ran for this commit", ts, ts); err != nil {
			return PRReviewOverride{}, err
		}
		state = ReviewSkipped
	case err != nil:
		return PRReviewOverride{}, err
	case seenRev != rev:
		return PRReviewOverride{}, fmt.Errorf("%w: the review has changed, please look at it again", ErrOverrideRefused)
	}
	if state == ReviewPass || state == ReviewEmpty {
		return PRReviewOverride{}, fmt.Errorf("%w: the review does not block", ErrOverrideRefused)
	}
	res, err := tx.Exec(`INSERT INTO pr_review_overrides(project,pr,head_sha,person,reason,created_at) VALUES(?,?,?,?,?,?)`, project, pr, head, person, reason, ts)
	if err != nil {
		return PRReviewOverride{}, err
	}
	id, _ := res.LastInsertId()
	rows, err := tx.Query(`SELECT m.request_id FROM work_package_requests m JOIN work_packages p ON p.id=m.package_id WHERE p.project=? AND p.pr=?`, project, pr)
	if err != nil {
		return PRReviewOverride{}, err
	}
	var reqs []int64
	for rows.Next() {
		var rid int64
		if err := rows.Scan(&rid); err != nil {
			rows.Close()
			return PRReviewOverride{}, err
		}
		reqs = append(reqs, rid)
	}
	rows.Close()
	data := fmt.Sprintf("PR #%d at %s — %s", pr, shortSHA(head), reason)
	for _, rid := range reqs {
		if _, err := tx.Exec(`INSERT INTO request_activity(request_id,kind,person,data,created_at) VALUES(?,'gate.overridden',?,?,?)`, rid, person, data, ts); err != nil {
			return PRReviewOverride{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return PRReviewOverride{}, err
	}
	return PRReviewOverride{ID: id, Project: project, PR: pr, HeadSHA: head, Person: person, Reason: reason, CreatedAt: ts}, nil
}

func shortSHA(s string) string {
	if len(s) > 10 {
		return s[:10]
	}
	return s
}

// PRGateFor says what ghosttree makes of the merge of a pull request: no word
// where it never reviewed it, pending while the head commit has no verdict,
// released or blocked by the review of the head commit, or released by an
// owner's override of exactly that commit.
func (s *Store) PRGateFor(project string, pr int64) (PRGate, error) {
	if s.reader != nil {
		return s.reader.PRGateFor(project, pr)
	}
	reviews, err := s.PRReviewsOf(project, pr)
	if err != nil || len(reviews) == 0 {
		return PRGate{State: GateNone}, err
	}
	head := s.PRHeadSHA(project, pr)
	var cur *PRReview
	for i := range reviews {
		if reviews[i].HeadSHA == head {
			cur = &reviews[i]
			break
		}
	}
	g := PRGate{State: GateReleased, Review: cur}
	holds := cur == nil || (cur.State != ReviewPass && cur.State != ReviewEmpty)
	if holds {
		g.State = GateBlocked
		if cur == nil || cur.State == ReviewRunning {
			g.State = GatePending
		}
		if cur != nil {
			for _, i := range cur.Items {
				if i.Blocks() {
					g.Blocking = append(g.Blocking, i)
				}
			}
		}
		// An owner's override of exactly this commit, also while it is pending.
		overrides, err := s.PRReviewOverrides(project, pr)
		if err != nil {
			return g, err
		}
		for _, o := range overrides {
			if o.HeadSHA == head {
				o := o
				g.State, g.Override = GateOverridden, &o
				break
			}
		}
	}
	return g, nil
}

// FailStalePRReviews ends the reviews that have been running since before the
// cut (a run that died with the process, a block that never returned): they
// become failed with a reason, so that the check run does not hang on running
// and an owner can release the commit. It returns how many there were.
func (s *Store) FailStalePRReviews(before time.Time) (int, error) {
	if s.writer != nil {
		return queueValue(s, []any{before.UTC().Format(time.RFC3339)}, func(d *Store, p []any) (int, error) {
			t, err := time.Parse(time.RFC3339, p[0].(string))
			if err != nil {
				return 0, err
			}
			return d.FailStalePRReviews(t)
		})
	}
	ts := now()
	res, err := s.db.Exec(`UPDATE pr_reviews SET state=?, reason=?, finished_at=?, rev=(SELECT COALESCE(MAX(rev),0)+1 FROM pr_reviews) WHERE state=? AND created_at<?`,
		ReviewFailed, "the run did not finish", ts, ReviewRunning, before.UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// SkipOrphanPRReviews writes a skipped review for every open pull request whose
// head commit no run has reviewed although a workflow of the review is switched
// on: the dispatcher or the engine skipped the run (rate, rights of the author),
// or it ended without a verdict. The required check would otherwise be missing
// for ever. A head that waits in the window, has a queued or running run, or is
// younger than quiet is left alone, and so is a pull request not updated for seven
// days (the sweep must not write old pull requests; an owner can still release
// one by hand). It returns the reviews it made.
func (s *Store) SkipOrphanPRReviews(quiet time.Duration, limit int) ([]PRReview, error) {
	if s.writer != nil {
		return queueValue(s, []any{int64(quiet / time.Second), limit}, func(d *Store, p []any) ([]PRReview, error) {
			return d.SkipOrphanPRReviews(time.Duration(p[0].(int64))*time.Second, p[1].(int))
		})
	}
	cut := time.Now().UTC().Add(-quiet).Format(time.RFC3339)
	recent := time.Now().UTC().Add(-7 * 24 * time.Hour).Format(time.RFC3339)
	rows, err := s.db.Query(`SELECT p.project, p.number, p.head_sha FROM git_pull_requests p
		WHERE p.state='open' AND p.head_sha!='' AND p.head_at<=? AND p.updated_at>=?
		AND EXISTS(SELECT 1 FROM workflow_defs d WHERE d.project=p.project AND d.enabled=1 AND d.uses LIKE 'ghosttree/pr-review%' AND d.event IN ('pr.opened','pr.pushed'))
		AND NOT EXISTS(SELECT 1 FROM pr_reviews r WHERE r.project=p.project AND r.pr=p.number AND r.head_sha=p.head_sha)
		AND NOT EXISTS(SELECT 1 FROM pr_review_pending q WHERE q.project=p.project AND q.pr=p.number)
		AND NOT EXISTS(SELECT 1 FROM workflow_events e WHERE e.project=p.project AND e.subject_kind='pr' AND e.subject_id=CAST(p.number AS TEXT) AND e.kind IN ('pr.opened','pr.pushed') AND e.dispatched_at='')
		AND NOT EXISTS(SELECT 1 FROM workflow_runs w JOIN workflow_events e ON e.id=w.event_id WHERE e.project=p.project AND e.subject_kind='pr' AND e.subject_id=CAST(p.number AS TEXT) AND w.state IN ('queued','running'))
		ORDER BY p.number LIMIT ?`, cut, recent, limit)
	if err != nil {
		return nil, err
	}
	type orphan struct {
		project, head string
		pr            int64
	}
	var list []orphan
	for rows.Next() {
		var o orphan
		if err := rows.Scan(&o.project, &o.pr, &o.head); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []PRReview
	for _, o := range list {
		reason := "no run reviewed this commit"
		var state, why string
		if err := s.db.QueryRow(`SELECT w.state, w.reason FROM workflow_runs w JOIN workflow_events e ON e.id=w.event_id
			WHERE e.project=? AND e.subject_kind='pr' AND e.subject_id=? ORDER BY w.id DESC LIMIT 1`, o.project, fmt.Sprint(o.pr)).Scan(&state, &why); err == nil && why != "" {
			reason = "the run was " + state + ": " + why
		}
		ts := now()
		res, err := s.db.Exec(`INSERT OR IGNORE INTO pr_reviews(project,pr,head_sha,state,reason,created_at,finished_at,rev) VALUES(?,?,?,?,?,?,?,(SELECT COALESCE(MAX(rev),0)+1 FROM pr_reviews))`,
			o.project, o.pr, o.head, ReviewSkipped, cutRunes(reason, 300), ts, ts)
		if err != nil {
			return out, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			rv, err := scanPRReview(s.db.QueryRow(`SELECT `+prReviewCols+` FROM pr_reviews WHERE project=? AND pr=? AND head_sha=?`, o.project, o.pr, o.head))
			if err != nil {
				return out, err
			}
			out = append(out, rv)
		}
	}
	return out, nil
}

// PRReviewsToSync lists the reviews whose check run on GitHub differs from what
// it should show: the verdict is in but the run still says running or nothing,
// or an owner overrode a blocked head commit. The publisher writes them.
func (s *Store) PRReviewsToSync(limit int) ([]PRReview, error) {
	if s.reader != nil {
		return s.reader.PRReviewsToSync(limit)
	}
	rows, err := s.db.Query(`SELECT `+prReviewCols+` FROM pr_reviews r WHERE r.state IN ('pass','block','failed','skipped','empty') AND r.publish_note NOT IN ('no_app','commit_gone')
		AND (r.check_state NOT IN ('success','failure','neutral','action_required') OR
		     (r.check_state IN ('failure','neutral','action_required') AND EXISTS(SELECT 1 FROM pr_review_overrides o WHERE o.project=r.project AND o.pr=r.pr AND o.head_sha=r.head_sha)))
		AND r.finished_at>=? ORDER BY r.id LIMIT ?`, time.Now().UTC().Add(-24*time.Hour).Format(time.RFC3339), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PRReview
	for rows.Next() {
		v, err := scanPRReview(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// PRReviewOverridden says whether an owner overrode the review of this head commit.
func (s *Store) PRReviewOverridden(project string, pr int64, head string) bool {
	if s.reader != nil {
		return s.reader.PRReviewOverridden(project, pr, head)
	}
	var one int
	return s.db.QueryRow(`SELECT 1 FROM pr_review_overrides WHERE project=? AND pr=? AND head_sha=? LIMIT 1`, scopeNormalize(project), pr, head).Scan(&one) == nil
}

// RequestsWorkedBy lists the requests the given sessions started work on
// (request_start_work), oldest first.
func (s *Store) RequestsWorkedBy(sessionIDs []int64) ([]int64, error) {
	if s.reader != nil {
		return s.reader.RequestsWorkedBy(sessionIDs)
	}
	if len(sessionIDs) == 0 {
		return nil, nil
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(sessionIDs)), ",")
	args := make([]any, len(sessionIDs))
	for i, id := range sessionIDs {
		args[i] = id
	}
	rows, err := s.db.Query(`SELECT DISTINCT request_id FROM request_work WHERE session_id IN (`+marks+`) ORDER BY request_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// OverridePRGate is the override of a viewer: only who holds the right (an
// owner of the project) may give it.
func (a *ProjectAccess) OverridePRGate(project string, pr int64, seenHead string, seenRev int64, reason string) (PRReviewOverride, error) {
	if !a.Can(project, RightPRGateOverride) {
		return PRReviewOverride{}, ErrAccessForbidden
	}
	return a.st.OverridePRGate(a.principal.ID, project, pr, seenHead, seenRev, reason)
}

// OpenPullRequestsIn lists the open pull requests of a project, newest first: what
// a run of the review by hand can be aimed at.
func (s *Store) OpenPullRequestsIn(project string, limit int) ([]MergedPullRequest, error) {
	if s.reader != nil {
		return s.reader.OpenPullRequestsIn(project, limit)
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT number, title FROM git_pull_requests WHERE project=? AND state='open' ORDER BY number DESC LIMIT ?`, scopeNormalize(project), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MergedPullRequest
	for rows.Next() {
		var p MergedPullRequest
		if err := rows.Scan(&p.Number, &p.Title); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// OpenPullRequests lists the open pull requests for a viewer who sees the workflows.
func (a *ProjectAccess) OpenPullRequests(project string, limit int) ([]MergedPullRequest, error) {
	if err := a.Check(project, ResWorkflow, ActRead, Object{}); err != nil {
		return nil, err
	}
	return a.st.OpenPullRequestsIn(project, limit)
}
