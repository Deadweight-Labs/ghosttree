package store

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/gitanchor"
)

// The machine check of the gardener's proposals (KN-5767). A workflow may take
// over a proposal of the gardener without a person, but only for the three
// kinds whose claim can be checked against the default branch by a program, and
// only when an owner switched that kind on. This file keeps what the store has
// to do for it: the switch per kind, the open proposals the check may look at,
// the one place that applies a taken-over proposal and the one that takes it
// back, and the log that gives every takeover its reason.
//
// A taken-over proposal is accepted and its effect is applied, marked as
// machine-checked: the note becomes trusted with nobody as confirmer. The trust
// level verified, which only a person sets, is never touched. Nothing is
// deleted: the effect of every kind is a value that goes back to what it was.

// The kinds of proposal a machine check may take over.
const (
	// CheckKindDescription: the description proposed for a file fits the blob
	// of the file on the default branch, and the file has none yet.
	CheckKindDescription = "description"
	// CheckKindTest: the test a pitfall names exists in the code and the last CI
	// run of the commit is green; the pitfall is recorded as covered by it.
	CheckKindTest = "test"
	// CheckKindStale: the entry names a path or symbol that does not exist at
	// the state any more; the entry is marked stale (not deprecated, not deleted).
	CheckKindStale = "stale"
)

// GardenerCheckKinds lists the kinds in the order the settings show them.
var GardenerCheckKinds = []string{CheckKindDescription, CheckKindTest, CheckKindStale}

// GardenerCheckCaps bound what the check may take over: per run of the block
// and, per project, per 24 hours. A day is counted from the log, so a second
// run does not start the count again.
var GardenerCheckCaps = struct{ PerRun, PerDay int }{PerRun: 10, PerDay: 25}

// GardenerCheckEditor is the name the history of a changed entry shows for what
// the check did.
const GardenerCheckEditor = "ghosttree/gardener-check"

// GardenerCheckBy is what the review page and the description show as the one
// who decided: nobody, the machine, with the name of the check.
const GardenerCheckBy = "maschinell geprüft (" + GardenerCheckEditor + ")"

// gardenGhostNoteRef is the reference a description carries once a proposal
// of the gardener was adopted; the undo of a person's adoption recognizes it
// the same way, so both take back exactly what they wrote.
const gardenGhostNoteRef = "gardener:ghost-note:"

// GardenerCheckStaleDelay is how long a proposal of "outdated" waits before the
// machine takes it over: a day in which a person or the next run may still
// say otherwise. A variable so that a test need not wait.
var GardenerCheckStaleDelay = 24 * time.Hour

var (
	aliasRe    = regexp.MustCompile(`^[\p{L}0-9][\p{L}0-9_.\-]{0,39}$`)
	requiredRe = regexp.MustCompile(`^(?:app:[0-9]{1,12}|[A-Za-z0-9][A-Za-z0-9 ._/:()#,+\-@]{0,79})$`)
)

// checkGardenerCheckPolicy holds what the owner typed for the machine check to its shape.
func checkGardenerCheckPolicy(p WorkflowPolicy) error {
	if p.CheckJudgeAlias != "" && !aliasRe.MatchString(p.CheckJudgeAlias) {
		return ErrWorkflowSettings
	}
	if len(p.CheckRequired) > 20 || len(p.CheckBranches) > 200 {
		return ErrWorkflowSettings
	}
	for _, r := range p.CheckRequired {
		// An App is named by its number; a name is a name, not an App in disguise.
		if num, isApp := strings.CutPrefix(r, "app:"); isApp {
			if _, err := strconv.ParseUint(num, 10, 40); err != nil || num == "" || len(num) > 12 {
				return ErrWorkflowSettings
			}
		} else if !requiredRe.MatchString(r) {
			return ErrWorkflowSettings
		}
	}
	for project, branch := range p.CheckBranches {
		if norm, err := normalizeRemote(project); err != nil || norm != project || strings.Count(norm, "/") != 2 {
			return ErrWorkflowSettings
		}
		if _, ok := cleanRef(branch); !ok || strings.HasPrefix(branch, "-") || strings.Contains(branch, "..") {
			return ErrWorkflowSettings
		}
	}
	return nil
}

// CheckBranch is the branch the work of a project happens on, "" when the owner
// named none.
func (p WorkflowPolicy) CheckBranch(project string) string {
	return p.CheckBranches[scopeNormalize(project)]
}

// GhostPathEverSeen says whether a path was ever described in the project, now or
// in an earlier version: the proof that it once lay in the repository.
func (s *Store) GhostPathEverSeen(project, path string) bool {
	if s.reader != nil {
		return s.reader.GhostPathEverSeen(project, path)
	}
	var n int
	_ = s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM ghost_files WHERE project=? AND path=?) + (SELECT COUNT(*) FROM ghost_file_versions WHERE project=? AND path=?)`,
		scopeNormalize(project), path, scopeNormalize(project), path).Scan(&n)
	return n > 0
}

// EntryHeldBack says whether an entry is held back from the project (a
// quarantined distilled entry, or one a reviewer has not released): not the
// machine's to judge.
func (s *Store) EntryHeldBack(k Knowledge) bool {
	if s.reader != nil {
		return s.reader.EntryHeldBack(k)
	}
	// Quarantined distilled knowledge is held back whether or not it names a session.
	if k.Origin == "distilled" && k.Confidence == "quarantined" {
		return true
	}
	_, held := s.heldIndex()[HeldKnowledge][k.ID]
	return held
}

// ErrGardenerCheck: the proposal is not (or no longer) what the check may take
// over; nothing was changed.
var ErrGardenerCheck = errors.New("the proposal cannot be taken over by the machine check")

// CheckKind says whether the owner switched the machine check on for a kind.
func (p WorkflowPolicy) CheckKind(kind string) bool { return slices.Contains(p.CheckGardener, kind) }

const gardenerCheckSchema = `
CREATE TABLE IF NOT EXISTS gardener_check_log(
  id INTEGER PRIMARY KEY,
  project TEXT NOT NULL, note_id INTEGER NOT NULL, kind TEXT NOT NULL,
  check_name TEXT NOT NULL, quote TEXT NOT NULL, model TEXT NOT NULL DEFAULT '',
  commit_sha TEXT NOT NULL DEFAULT '', run_id INTEGER NOT NULL DEFAULT 0,
  target TEXT NOT NULL DEFAULT '', before TEXT NOT NULL DEFAULT '', after TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL, undone_at TEXT NOT NULL DEFAULT '', undone_by INTEGER NOT NULL DEFAULT 0);
CREATE UNIQUE INDEX IF NOT EXISTS gardener_check_note ON gardener_check_log(note_id);
CREATE INDEX IF NOT EXISTS gardener_check_project ON gardener_check_log(project, created_at);
`

func ensureGardenerCheck(db *sql.DB) error {
	_, err := db.Exec(gardenerCheckSchema)
	return err
}

// GardenerCheckRecord is one takeover with its reason.
type GardenerCheckRecord struct {
	ID      int64  `json:"id"`
	Project string `json:"project"`
	NoteID  int64  `json:"note_id"`
	Kind    string `json:"kind"`
	// Check names the mechanical check that held; Quote is the verbatim quote of
	// the second model that was found in the code (in the entry, for stale).
	Check  string `json:"check"`
	Quote  string `json:"quote"`
	Model  string `json:"model,omitempty"`
	Commit string `json:"commit,omitempty"`
	RunID  int64  `json:"run_id,omitempty"`
	// Target is what the takeover changed (the path, the pitfall, the entry);
	// Before and After are the values it replaced and wrote.
	Target    string `json:"target"`
	Before    string `json:"before,omitempty"`
	After     string `json:"after,omitempty"`
	CreatedAt string `json:"created_at"`
	UndoneAt  string `json:"undone_at,omitempty"`
	UndoneBy  int64  `json:"undone_by,omitempty"`
}

const gardenerCheckCols = `id, project, note_id, kind, check_name, quote, model, commit_sha, run_id, target, before, after, created_at, undone_at, undone_by`

func scanGardenerCheck(r rowScanner) (GardenerCheckRecord, error) {
	var g GardenerCheckRecord
	err := r.Scan(&g.ID, &g.Project, &g.NoteID, &g.Kind, &g.Check, &g.Quote, &g.Model, &g.Commit, &g.RunID, &g.Target, &g.Before, &g.After, &g.CreatedAt, &g.UndoneAt, &g.UndoneBy)
	return g, err
}

// GardenerCheckOfNote is the takeover logged for a proposal, if there is one.
func (s *Store) GardenerCheckOfNote(noteID int64) (GardenerCheckRecord, bool) {
	if s.reader != nil {
		return s.reader.GardenerCheckOfNote(noteID)
	}
	g, err := scanGardenerCheck(s.db.QueryRow(`SELECT `+gardenerCheckCols+` FROM gardener_check_log WHERE note_id=?`, noteID))
	return g, err == nil
}

// GardenerCheckCountSince counts the takeovers of a project since a time, those
// that were taken back included: an undone takeover still used up its place of
// the day.
func (s *Store) GardenerCheckCountSince(project string, since time.Time) int {
	if s.reader != nil {
		return s.reader.GardenerCheckCountSince(project, since)
	}
	return gardenerCheckCountTx(s.db, project, since)
}

func gardenerCheckCountTx(q rowQuerier, project string, since time.Time) int {
	var n int
	_ = q.QueryRow(`SELECT COUNT(*) FROM gardener_check_log WHERE project=? AND created_at>=?`, scopeNormalize(project), since.UTC().Format(time.RFC3339)).Scan(&n)
	return n
}

// GardenerProposal is an open proposal of the gardener the check may look at:
// the note on the review page and the result of the gardener's run it stands for.
type GardenerProposal struct {
	Note   Knowledge
	Result WorkflowResult
}

// OpenGardenerProposals lists the proposals of the gardener of a project that
// wait for a person: its note is active and staged, its result is proposed,
// belongs to a run of the gardener (not of the engine) and comes from no private
// session (owner 0). A proposal the check handled before, taken back or not, is
// not listed again.
func (s *Store) OpenGardenerProposals(project string, limit int) ([]GardenerProposal, error) {
	if s.reader != nil {
		return s.reader.OpenGardenerProposals(project, limit)
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.db.Query(`SELECT r.id FROM workflow_run_results r
		JOIN workflow_runs w ON w.id=r.run_id AND w.trigger_id<0
		JOIN knowledge k ON k.id=r.note_id
		WHERE r.project=? AND r.state=? AND r.owner=0 AND r.parked_at='' AND r.note_id>0
		AND k.status='active' AND k.confidence='staged' AND k.harness=?
		AND NOT EXISTS (SELECT 1 FROM gardener_check_log g WHERE g.note_id=r.note_id)
		ORDER BY r.id LIMIT ?`, scopeNormalize(project), ResultProposed, GardenerHarness, limit)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	var out []GardenerProposal
	for _, id := range ids {
		res, err := s.WorkflowResultByID(id)
		if err != nil {
			continue
		}
		k, err := s.KnowledgeByID(res.NoteID)
		if err != nil {
			continue
		}
		out = append(out, GardenerProposal{Note: k, Result: res})
	}
	return out, nil
}

// GardenerCheckApply is what the block hands the store to take one proposal
// over: the reason (check, quote, model, commit) and the effect of its kind.
type GardenerCheckApply struct {
	Project string
	NoteID  int64
	Kind    string
	// Check, Quote, Model, Commit and RunID are logged as the reason.
	Check, Quote, Model, Commit string
	RunID                       int64
	// Description: the path and what the note holds of it.
	Path                   string
	Description, SHA, Blob string
	Lines                  int
	// Test: the pitfall and the test it is covered by.
	PitfallID int64
	Test      string
	// Stale: the entry the note is about.
	EntryID int64
}

// ApplyGardenerCheck takes a proposal of the gardener over: it applies the
// effect of its kind, makes the note trusted (never verified, nobody as
// confirmer), settles the result of the gardener's run as automatic and writes
// the log with its reason. It checks everything again, with what stands now:
// that the note is the gardener's and unedited, that nobody decided it
// meanwhile, that the effect still has its place (no description at the path, the
// pitfall unjudged, the entry live and not verified by a person) and that the
// project's day is not used up. A step that fails after the effect was applied
// takes the effect back.
func (s *Store) ApplyGardenerCheck(in GardenerCheckApply) (GardenerCheckRecord, error) {
	if s.writer != nil {
		return queueValue(s, []any{in}, func(d *Store, p []any) (GardenerCheckRecord, error) {
			return d.ApplyGardenerCheck(p[0].(GardenerCheckApply))
		})
	}
	project := scopeNormalize(in.Project)
	if !slices.Contains(GardenerCheckKinds, in.Kind) || in.NoteID <= 0 || strings.TrimSpace(in.Check) == "" || strings.TrimSpace(in.Quote) == "" {
		return GardenerCheckRecord{}, ErrGardenerCheck
	}
	if !s.WorkflowPolicyOfProject(project).CheckKind(in.Kind) {
		return GardenerCheckRecord{}, ErrGardenerCheck
	}
	if gardenerCheckCountTx(s.db, project, time.Now().UTC().Add(-24*time.Hour)) >= GardenerCheckCaps.PerDay {
		return GardenerCheckRecord{}, ErrGardenerCheck
	}
	note, err := s.KnowledgeByID(in.NoteID)
	if err != nil || note.Scope.Project != project || note.Harness != GardenerHarness || note.Status != "active" || note.Confidence != "staged" || !s.WrittenByGardener(note) {
		return GardenerCheckRecord{}, ErrGardenerCheck
	}
	// An edited note is not what the gardener wrote.
	if history, err := s.KnowledgeHistory(note.ID); err != nil || len(history) > 0 {
		return GardenerCheckRecord{}, ErrGardenerCheck
	}
	res, err := s.WorkflowResultOfNote(note.ID)
	if err != nil || res.Owner != 0 || res.Project != project {
		return GardenerCheckRecord{}, ErrGardenerCheck
	}
	if run, _, err := s.WorkflowRunByID(res.RunID); err != nil || run.TriggerID >= 0 {
		return GardenerCheckRecord{}, ErrGardenerCheck
	}
	if _, ok := s.GardenerCheckOfNote(note.ID); ok {
		return GardenerCheckRecord{}, ErrGardenerCheck
	}
	if !s.targetBelongsToNote(in, note) {
		return GardenerCheckRecord{}, ErrGardenerCheck
	}
	rec := GardenerCheckRecord{Project: project, NoteID: note.ID, Kind: in.Kind, Check: cutRunes(in.Check, 80), Quote: cutRunes(strings.TrimSpace(in.Quote), 400),
		Model: cutRunes(in.Model, 80), Commit: cutRunes(in.Commit, 200), RunID: in.RunID}
	revert, err := s.applyCheckEffect(&rec, in, note)
	if err != nil {
		return GardenerCheckRecord{}, err
	}
	fail := func(err error) (GardenerCheckRecord, error) {
		revert()
		return GardenerCheckRecord{}, err
	}
	rec.CreatedAt = now()
	tx, err := s.db.Begin()
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	r, err := tx.Exec(`INSERT INTO gardener_check_log(project,note_id,kind,check_name,quote,model,commit_sha,run_id,target,before,after,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.Project, rec.NoteID, rec.Kind, rec.Check, rec.Quote, rec.Model, rec.Commit, rec.RunID, rec.Target, rec.Before, rec.After, rec.CreatedAt)
	if err != nil {
		return fail(err)
	}
	rec.ID, _ = r.LastInsertId()
	// Trusted, with nobody as confirmer: what only a person may set stays theirs.
	patch := map[string]string{"confidence": "trusted", "confirmed_by": ""}
	sets, args := patchColumns(patch)
	if err := updateKnowledgeTx(tx, note.ID, patch, sets, args, GardenerCheckEditor, false); err != nil {
		return fail(err)
	}
	// The confirmation settles the result of the run as accepted (trigger); a
	// machine's decision counts as automatic, and nobody decided it.
	if _, err := tx.Exec(`UPDATE workflow_run_results SET state=?, decided_by=0 WHERE note_id=? AND state IN (?,?)
		AND run_id IN (SELECT id FROM workflow_runs WHERE trigger_id<0)`, ResultAuto, note.ID, ResultProposed, ResultAccepted); err != nil {
		return fail(err)
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return rec, nil
}

// targetBelongsToNote holds the entry or pitfall the caller names to the one the
// note's own reference names, and the entry to what the note judged: it is not
// held back, and nobody changed it after the note was written. For an outdated
// entry only a note, and only after a day of waiting.
func (s *Store) targetBelongsToNote(in GardenerCheckApply, note Knowledge) bool {
	var id int64
	switch in.Kind {
	case CheckKindStale:
		id = in.EntryID
		if raw, ok := strings.CutPrefix(note.SessionRef, "gardener:check-knowledge:"); !ok || raw != strconv.FormatInt(id, 10) {
			return false
		}
		if created, err := time.Parse(time.RFC3339Nano, note.CreatedAt); err != nil || time.Since(created) < GardenerCheckStaleDelay {
			return false
		}
	case CheckKindTest:
		id = in.PitfallID
		if raw, ok := strings.CutPrefix(note.SessionRef, "gardener:regression:"); !ok || !strings.HasPrefix(raw, strconv.FormatInt(id, 10)+":") {
			return false
		}
	default:
		return true
	}
	k, err := s.KnowledgeByID(id)
	if err != nil || s.EntryHeldBack(k) {
		return false
	}
	if in.Kind == CheckKindStale && k.Type != "note" {
		return false
	}
	changed, err1 := time.Parse(time.RFC3339Nano, k.UpdatedAt)
	written, err2 := time.Parse(time.RFC3339Nano, note.CreatedAt)
	return err1 == nil && err2 == nil && !changed.After(written)
}

// applyCheckEffect writes the effect of the kind and fills the target, before
// and after of the record. The returned function takes the effect back.
func (s *Store) applyCheckEffect(rec *GardenerCheckRecord, in GardenerCheckApply, note Knowledge) (func(), error) {
	switch in.Kind {
	case CheckKindDescription:
		if !ValidGhostPath(in.Path) || in.Blob == "" || in.SHA == "" {
			return nil, ErrGardenerCheck
		}
		desc, why := CleanGhostDescription(in.Description)
		if why != "" || in.Path != strings.TrimPrefix(note.SessionRef, "gardener:ghost:") {
			return nil, ErrGardenerCheck
		}
		// A description that stands is never replaced by a machine.
		if _, err := s.GhostFileByPath(note.Scope.Project, in.Path); err == nil {
			return nil, ErrGardenerCheck
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		ref := gardenGhostNoteRef + strconv.FormatInt(note.ID, 10)
		if _, err := s.PutGhostFile(GhostFile{Project: note.Scope.Project, Path: in.Path, Kind: "file", Description: desc, ContentSHA: in.SHA, GitBlob: in.Blob,
			LineCount: in.Lines, Person: GardenerCheckBy, Harness: GardenerHarness, SessionRef: ref, GitAnchor: gitanchor.Web()}); err != nil {
			return nil, err
		}
		rec.Target, rec.After = in.Path, cutRunes(desc, 200)
		project := note.Scope.Project
		return func() { _, _ = s.UndoGardenGhost(project, in.Path, ref) }, nil
	case CheckKindTest:
		k, err := s.KnowledgeByID(in.PitfallID)
		if err != nil || k.Type != "pitfall" || k.Scope.Project != note.Scope.Project || (k.Status != "active" && k.Status != "stale") || k.RegressionState != "" || strings.TrimSpace(in.Test) == "" {
			return nil, ErrGardenerCheck
		}
		if err := s.SetRegressionCover(k.ID, "covered", in.Test); err != nil {
			return nil, err
		}
		rec.Target, rec.Before, rec.After = knowledgeRef(k.ID), "", in.Test
		return func() { _ = s.SetRegressionCover(k.ID, "", "") }, nil
	case CheckKindStale:
		k, err := s.KnowledgeByID(in.EntryID)
		// An entry a person verified is theirs to call stale; a machine never does.
		if err != nil || k.Scope.Project != note.Scope.Project || k.Status != "active" || k.Confidence == "verified" {
			return nil, ErrGardenerCheck
		}
		if err := s.updateKnowledge(k.ID, map[string]string{"status": "stale"}, GardenerCheckEditor, false); err != nil {
			return nil, err
		}
		rec.Target, rec.Before, rec.After = knowledgeRef(k.ID), k.Status, "stale"
		return func() { _ = s.updateKnowledge(k.ID, map[string]string{"status": "active"}, GardenerCheckEditor, false) }, nil
	}
	return nil, ErrGardenerCheck
}

// UndoGardenerCheck takes a takeover back: the effect goes back to what it was
// (the description it wrote is removed, the pitfall is unjudged again, the entry
// is active again), but only while it still is what the check wrote: what a
// person changed since is left alone and the undo is refused. The note goes back
// to staged, so that it waits on the review page again, and its result is undone.
// The record stays, so that the check never takes the proposal over again.
func (s *Store) UndoGardenerCheck(noteID, by int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{noteID, by}, func(d *Store, p []any) error { return d.UndoGardenerCheck(p[0].(int64), p[1].(int64)) })
	}
	rec, ok := s.GardenerCheckOfNote(noteID)
	if !ok || rec.UndoneAt != "" {
		return ErrGardenerCheck
	}
	switch rec.Kind {
	case CheckKindDescription:
		ok, err := s.UndoGardenGhost(rec.Project, rec.Target, gardenGhostNoteRef+strconv.FormatInt(noteID, 10))
		if err != nil {
			return err
		}
		if !ok {
			return ErrGardenerCheck
		}
	case CheckKindTest:
		id, _ := strconv.ParseInt(strings.TrimPrefix(rec.Target, "KN-"), 10, 64)
		k, err := s.KnowledgeByID(id)
		if err != nil || k.RegressionState != "covered" || k.RegressionTest != rec.After {
			return ErrGardenerCheck
		}
		if err := s.TakeBackRegressionCover(id, "", ""); err != nil {
			return err
		}
	case CheckKindStale:
		id, _ := strconv.ParseInt(strings.TrimPrefix(rec.Target, "KN-"), 10, 64)
		k, err := s.KnowledgeByID(id)
		if err != nil || k.Status != "stale" {
			return ErrGardenerCheck
		}
		if err := s.updateKnowledge(id, map[string]string{"status": rec.Before}, GardenerCheckEditor, false); err != nil {
			return err
		}
	default:
		return ErrGardenerCheck
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := now()
	if r, err := tx.Exec(`UPDATE gardener_check_log SET undone_at=?, undone_by=? WHERE note_id=? AND undone_at=''`, ts, by, noteID); err != nil {
		return err
	} else if n, _ := r.RowsAffected(); n == 0 {
		return ErrGardenerCheck
	}
	// The note waits on the review page again; nothing a person confirmed is touched.
	var cur string
	if err := tx.QueryRow(`SELECT confidence FROM knowledge WHERE id=? AND status='active' AND confirmed_by=''`, noteID).Scan(&cur); err == nil && cur == "trusted" {
		patch := map[string]string{"confidence": "staged", "confirmed_by": ""}
		sets, args := patchColumns(patch)
		if err := updateKnowledgeTx(tx, noteID, patch, sets, args, GardenerCheckEditor, false); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE workflow_run_results SET state=?, undone_by=?, undone_at=? WHERE note_id=? AND state=?`, ResultUndone, by, ts, noteID, ResultAuto); err != nil {
		return err
	}
	return tx.Commit()
}

// GardenerCheckLog lists the takeovers of a project, newest first.
func (s *Store) GardenerCheckLog(project string, limit int) ([]GardenerCheckRecord, error) {
	if s.reader != nil {
		return s.reader.GardenerCheckLog(project, limit)
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT `+gardenerCheckCols+` FROM gardener_check_log WHERE project=? ORDER BY id DESC LIMIT ?`, scopeNormalize(project), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GardenerCheckRecord
	for rows.Next() {
		g, err := scanGardenerCheck(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// gardenerCheckTriggerTx asks for a run of the machine check in a project right
// after a run of the gardener ended: it writes the schedule event of every
// enabled schedule trigger of the project whose workflow is the check, with a
// key of its own, so a trigger fires once per run of the gardener and not more.
// It is best effort: the end of a run never fails on it.
func gardenerCheckTriggerTx(tx *sql.Tx, project string, gardenRunID int64) {
	triggers, err := workflowTriggersTx(tx, `project=? AND event_kind=? AND enabled=1`, project, EventSchedule)
	if err != nil {
		return
	}
	for _, t := range triggers {
		if !workflowUsesBlockTx(tx, project, t.Workflow, GardenerCheckBlock) {
			continue
		}
		_, _, _ = recordWorkflowEventTx(tx, WorkflowEventInput{Kind: EventSchedule, Project: project, SubjectKind: "schedule", SubjectID: strconv.FormatInt(t.ID, 10),
			Data:      map[string]string{"slot": time.Now().UTC().Format(time.RFC3339), "after": "garden_run"},
			Origin:    EventOrigin{Kind: OriginSystem, Person: "gardener"},
			DedupeKey: fmt.Sprintf("gardener-check:%d:%d", t.ID, gardenRunID)})
	}
}

// GardenerCheckBlock is the block of the machine check among the workflows.
const GardenerCheckBlock = "ghosttree/gardener-check"

// workflowUsesBlockTx says whether the workflow of a trigger runs the block: it
// names the block itself, or its stored definition does.
func workflowUsesBlockTx(q rowQuerier, project, workflow, block string) bool {
	if name, _, _ := strings.Cut(workflow, "@"); name == block {
		return true
	}
	var uses string
	if q.QueryRow(`SELECT uses FROM workflow_defs WHERE project=? AND name=?`, project, workflow).Scan(&uses) != nil {
		return false
	}
	name, _, _ := strings.Cut(strings.TrimSpace(uses), "@")
	return name == block
}
