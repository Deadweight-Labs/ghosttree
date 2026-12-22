package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// What a run creates (REQ-695, stage E2). A block hands the engine results of
// declared kinds; the engine checks kind, number and evidence and writes each
// as a proposal a person accepts on the review page, or applies it at once
// where the owner switched on the automatic approval for exactly that kind.
// workflow_run_results is the record of every result: its state, the reason a
// result was refused, what it created, and whether an automatic approval was
// undone. Reasons are codes, never model text: the row stays for good, its
// payload (the proposal's text, needed to apply it on acceptance) goes with the
// run's full text at the end of the retention (KN-4795).

// States of a result.
const (
	ResultProposed = "proposed"
	ResultAccepted = "accepted"
	ResultAuto     = "auto"
	ResultRejected = "rejected"
	ResultUndone   = "undone"
)

// Reasons a result was refused.
const (
	ResultNotDeclared = "not_declared"
	ResultOverMax     = "over_max"
	ResultNoEvidence  = "no_evidence"
	ResultPolicy      = "policy"
	ResultBadTarget   = "bad_target"
	ResultInvalid     = "invalid"
	// ResultExists: the result is already there (a wish that an open issue
	// carries); the record points to it in ref instead of proposing it again.
	ResultExists = "exists"
	// ResultForeignEvidence is no refusal: it stands on a result that applied by
	// itself although its quote is from text a stranger may have written (a pull
	// request, a web page), so that whoever reads the run sees it.
	ResultForeignEvidence = "foreign_evidence"
)

// Reasons an open proposal could not be applied by a switched-on rule; it
// stays open for a person (RecordApplyFailure), except for ApplyOutdated.
const (
	// ApplyOutdated: the target is settled or gone. The proposal is closed
	// (CloseOutdatedProposal), and its result carries the same reason.
	ApplyOutdated   = "outdated"
	ApplyChanged    = "changed"
	ApplyUnvouched  = "unvouched"
	ApplyNoRight    = "no_right"
	ApplyPrivate    = "private"
	ApplyAuthorGone = "author_gone"
	ApplyPurged     = "purged"
	ApplyLocked     = "locked"
	ApplyFailed     = "failed"
	// ApplyVerified: a person verified the entry; no rule overrides that.
	ApplyVerified = "verified"
	// ApplyNeedsPerson: the proposal asks for a judgement and has no effect of
	// its own (a contradiction, a correction without a whole text).
	ApplyNeedsPerson = "needs_person"
	// ApplyUndone: a person took the same change to the same target back before.
	ApplyUndone = "undone"
	// ApplyWaiting: a proposal of "outdated" waits a day (GardenerCheckStaleDelay).
	ApplyWaiting = "waiting"
	// ApplyDailyCap: the rules applied as many as the owner allows for a day.
	ApplyDailyCap = "daily_cap"
	// ApplyUnsynced: the commit it names as proof is not synchronized (yet).
	ApplyUnsynced = "unsynced"
)

// WorkflowAutoKinds are the kinds of result an owner may let apply without a
// person's acceptance. The chronicle and the review are not among them: they
// have no proposal an owner could switch off (workflow.ReleasePolicy).
var WorkflowAutoKinds = []string{"knowledge", "issue", "criterion", "relation", "idea", "pain", "followup",
	"criterion_met", "pain_close", "requirement", "comment", "description", "knowledge_retire", "knowledge_promote", "hint"}

var (
	ErrWorkflowResult = errors.New("unknown or settled workflow result")
)

// WorkflowPolicy is what the owner of a namespace forbids its workflows and
// which kinds of result apply without acceptance.
type WorkflowPolicy struct {
	DenyInstruction bool     `json:"deny_instruction,omitempty"`
	DenyPrompt      bool     `json:"deny_prompt,omitempty"`
	DenyResearch    bool     `json:"deny_research,omitempty"`
	DenyKinds       []string `json:"deny_kinds,omitempty"`
	AutoKinds       []string `json:"auto_kinds,omitempty"`
	// ReleaseKnowledge lets the knowledge release (REQ-95) change what it
	// judges: distilled knowledge leaves quarantine as trusted, and is taken
	// back. Only an owner sets it, like the rest of the policy; without it the
	// block runs as a dry run and writes nothing but its numbers.
	ReleaseKnowledge bool `json:"release_knowledge,omitempty"`
	// CheckGardener names the kinds of proposal of the gardener the machine
	// check (ghosttree/gardener-check, KN-5767) may take over without a person:
	// some of GardenerCheckKinds. Only an owner sets it; empty takes over nothing
	// and the block only reports what it would have done.
	CheckGardener []string `json:"check_gardener,omitempty"`
	// CheckJudgeAlias is the model alias of the second model of the check; only
	// the owner's policy names it, never a workflow file. Empty: "gründlich".
	CheckJudgeAlias string `json:"check_judge_alias,omitempty"`
	// CheckRequired are the checks of the CI the owner names as required: a name
	// or "app:<number>" of the GitHub App that wrote it. The check takes a test
	// over only if each of them is green at the commit; none named, none taken.
	CheckRequired []string `json:"check_required,omitempty"`
	// CheckBranches names, per project, the branch the work happens on (the
	// default branch of GitHub can be far behind it). An entry is outdated only if
	// the path is gone on the default branch and on this one.
	CheckBranches map[string]string `json:"check_branches,omitempty"`
}

// Auto says whether results of the kind apply without acceptance.
func (p WorkflowPolicy) Auto(kind string) bool { return slices.Contains(p.AutoKinds, kind) }

// WorkflowResult is one result of a run.
type WorkflowResult struct {
	ID      int64  `json:"id"`
	RunID   int64  `json:"run_id"`
	Project string `json:"project"`
	Kind    string `json:"kind"`
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	// Ref is what the result created: KN-n, REQ-n, a criterion REQ-n#m, a
	// relation's number.
	Ref string `json:"ref,omitempty"`
	// NoteID is the staged entry on the review page that stands for it.
	NoteID    int64  `json:"note_id,omitempty"`
	Payload   string `json:"-"`
	DecidedBy int64  `json:"decided_by,omitempty"`
	CreatedAt string `json:"created_at"`
	UndoneAt  string `json:"undone_at,omitempty"`
	// Owner is the account whose private session the result was taken from
	// (REQ-833): only that account reads it until it is accepted. 0: everybody
	// who may read the run.
	Owner int64 `json:"-"`
	// ParkedAt is when the proposal queue set it aside (REQ-847); ParkReason
	// is a code, never text. A parked result is still proposed: it waits where
	// it was, only the inbox leaves it out until somebody brings it back.
	// RestoredAt says a person did, which the queue then leaves alone. Bundle
	// names the object the queue found several proposals about.
	ParkedAt   string `json:"parked_at,omitempty"`
	ParkReason string `json:"park_reason,omitempty"`
	RestoredAt string `json:"restored_at,omitempty"`
	Bundle     string `json:"bundle,omitempty"`
}

const workflowResultSchema = `
CREATE TABLE IF NOT EXISTS workflow_run_results(
  id INTEGER PRIMARY KEY,
  run_id INTEGER NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
  project TEXT NOT NULL,
  kind TEXT NOT NULL,
  state TEXT NOT NULL CHECK(state IN ('proposed','accepted','auto','rejected','undone')),
  reason TEXT NOT NULL DEFAULT '',
  ref TEXT NOT NULL DEFAULT '',
  note_id INTEGER NOT NULL DEFAULT 0,
  payload TEXT NOT NULL DEFAULT '',
  decided_by INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  undone_at TEXT NOT NULL DEFAULT '',
  undone_by INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS workflow_run_results_run ON workflow_run_results(run_id, id);
CREATE INDEX IF NOT EXISTS workflow_run_results_note ON workflow_run_results(note_id) WHERE note_id>0;
CREATE TABLE IF NOT EXISTS proposal_apply_failures(
  note_id INTEGER PRIMARY KEY,
  project TEXT NOT NULL,
  reason TEXT NOT NULL,
  created_at TEXT NOT NULL);
`

func ensureWorkflowResults(db *sql.DB) error {
	if err := parkOldCheckins(db); err != nil {
		return err
	}
	if _, err := db.Exec(workflowResultSchema + workflowDryResultSchema + workflowBalanceSchema + workflowVerdictSchema + workflowPrivateSchema + workflowCheckinSchema + workflowUnassignedSchema + workflowResultNoteTriggers); err != nil {
		return err
	}
	if err := addColumnIfMissing(db, "workflow_settings", "policy", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// The line of the last typed message a run examined (REQ-881); -1 for a row
	// written before turns were read, which knew only a count.
	if err := addColumnIfMissing(db, "workflow_checkin_seen", "seq", "INTEGER NOT NULL DEFAULT -1"); err != nil {
		return err
	}
	// When a subject first examined a session: the daily look reads a turn of a
	// merged pull request only back to its first look at the session (REQ-881).
	if err := addColumnIfMissing(db, "workflow_checkin_seen", "first_at", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureWorkflowPrivate(db); err != nil {
		return err
	}
	if err := copyOldCheckins(db); err != nil {
		return err
	}
	return ensureWorkflowProposals(db)
}

// WorkflowPolicyFor is the policy of a namespace; the empty policy forbids
// nothing and applies nothing by itself.
func (s *Store) WorkflowPolicyFor(orgID int64) WorkflowPolicy {
	if s.reader != nil {
		return s.reader.WorkflowPolicyFor(orgID)
	}
	return workflowPolicyTx(s.db, orgID)
}

func workflowPolicyTx(q rowQuerier, orgID int64) WorkflowPolicy {
	var raw string
	var p WorkflowPolicy
	if q.QueryRow(`SELECT policy FROM workflow_settings WHERE org_id=?`, orgID).Scan(&raw) == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &p)
	}
	return p
}

// WorkflowPolicyOfProject is the policy of the namespace the project belongs
// to now.
func (s *Store) WorkflowPolicyOfProject(project string) WorkflowPolicy {
	if s.reader != nil {
		return s.reader.WorkflowPolicyOfProject(project)
	}
	p, ok := projectTx(s.db, project)
	if !ok {
		return WorkflowPolicy{}
	}
	return workflowPolicyTx(s.db, p.OrgID)
}

// SetWorkflowPolicy stores the policy of a namespace; only its owner may.
func (s *Store) SetWorkflowPolicy(actorPrincipal string, orgID int64, p WorkflowPolicy) error {
	if s.writer != nil {
		return queueWrite(s, []any{actorPrincipal, orgID, p}, func(d *Store, a []any) error {
			return d.SetWorkflowPolicy(a[0].(string), a[1].(int64), a[2].(WorkflowPolicy))
		})
	}
	actor, err := parsePersonPrincipalID(actorPrincipal)
	if err != nil {
		return err
	}
	for _, k := range p.AutoKinds {
		if !slices.Contains(WorkflowAutoKinds, k) {
			return ErrWorkflowSettings
		}
	}
	for _, k := range p.CheckGardener {
		if !slices.Contains(GardenerCheckKinds, k) {
			return ErrWorkflowSettings
		}
	}
	if err := checkGardenerCheckPolicy(p); err != nil {
		return err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if !orgCanTx(tx, orgID, actor, RightOrgAI) {
		return ErrNotOrgOwner
	}
	if _, err := tx.Exec(`INSERT INTO workflow_settings(org_id,retention_days,policy,updated_by,updated_at) VALUES(?,?,?,?,?)
		ON CONFLICT(org_id) DO UPDATE SET policy=excluded.policy, updated_by=excluded.updated_by, updated_at=excluded.updated_at`,
		orgID, WorkflowRetentionDefault, string(raw), actor, now()); err != nil {
		return err
	}
	return tx.Commit()
}

// RecordWorkflowResult writes the record of one result.
func (s *Store) RecordWorkflowResult(r WorkflowResult) (int64, error) {
	if s.writer != nil {
		return queueValue(s, []any{r}, func(d *Store, p []any) (int64, error) { return d.RecordWorkflowResult(p[0].(WorkflowResult)) })
	}
	// A dry run (REQ-832) has results of its own, WorkflowDryResult.
	res, err := s.db.Exec(`INSERT INTO workflow_run_results(run_id,project,kind,state,reason,ref,note_id,payload,decided_by,created_at,owner)
		SELECT id,?,?,?,?,?,?,?,?,?,? FROM workflow_runs WHERE id=? AND dry_run=0`,
		r.Project, r.Kind, r.State, cutRunes(r.Reason, 100), cutRunes(r.Ref, 100), r.NoteID, r.Payload, r.DecidedBy, now(), r.Owner, r.RunID)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrWorkflowRun
	}
	return res.LastInsertId()
}

const workflowResultCols = `id, run_id, project, kind, state, reason, ref, note_id, payload, decided_by, created_at, undone_at, owner, parked_at, park_reason, restored_at, bundle`

func scanWorkflowResult(r rowScanner) (WorkflowResult, error) {
	var w WorkflowResult
	err := r.Scan(&w.ID, &w.RunID, &w.Project, &w.Kind, &w.State, &w.Reason, &w.Ref, &w.NoteID, &w.Payload, &w.DecidedBy, &w.CreatedAt, &w.UndoneAt, &w.Owner, &w.ParkedAt, &w.ParkReason, &w.RestoredAt, &w.Bundle)
	return w, err
}

// WorkflowResultsOf lists the results of a run in the order they came.
func (s *Store) WorkflowResultsOf(runID int64) ([]WorkflowResult, error) {
	if s.reader != nil {
		return s.reader.WorkflowResultsOf(runID)
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT `+workflowResultCols+` FROM workflow_run_results WHERE run_id=? ORDER BY id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkflowResult
	for rows.Next() {
		w, err := scanWorkflowResult(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// OpenWorkflowResultsOfKind lists the proposals of a kind in a project that still wait for a person.
func (s *Store) OpenWorkflowResultsOfKind(project, kind string) ([]WorkflowResult, error) {
	if s.reader != nil {
		return s.reader.OpenWorkflowResultsOfKind(project, kind)
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT `+workflowResultCols+` FROM workflow_run_results WHERE project=? AND kind=? AND state=? AND owner=0 ORDER BY id`, scopeNormalize(project), kind, ResultProposed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkflowResult
	for rows.Next() {
		w, err := scanWorkflowResult(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// WorkflowResultByID reads one result.
func (s *Store) WorkflowResultByID(id int64) (WorkflowResult, error) {
	if s.reader != nil {
		return s.reader.WorkflowResultByID(id)
	}
	w, err := scanWorkflowResult(s.db.QueryRowContext(s.ctx(), `SELECT `+workflowResultCols+` FROM workflow_run_results WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrWorkflowResult
	}
	return w, err
}

// WorkflowResultOfNote is the proposed result a staged entry stands for.
func (s *Store) WorkflowResultOfNote(noteID int64) (WorkflowResult, error) {
	if s.reader != nil {
		return s.reader.WorkflowResultOfNote(noteID)
	}
	w, err := scanWorkflowResult(s.db.QueryRowContext(s.ctx(), `SELECT `+workflowResultCols+` FROM workflow_run_results WHERE note_id=? AND state='proposed'`, noteID))
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrWorkflowResult
	}
	return w, err
}

// SettleWorkflowResult moves a result on: proposed to accepted (with what it
// created), auto or accepted to undone. A result in another state is not
// touched (ErrWorkflowResult), so that a double click applies nothing twice.
func (s *Store) SettleWorkflowResult(id int64, from, to, ref string, by int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, from, to, ref, by}, func(d *Store, p []any) error {
			return d.SettleWorkflowResult(p[0].(int64), p[1].(string), p[2].(string), p[3].(string), p[4].(int64))
		})
	}
	// An accepted proposal is everybody's: the person who owned it decided. A
	// rejected or undone one stays its owner's (REQ-833).
	q := `UPDATE workflow_run_results SET state=?, decided_by=?, owner=CASE WHEN ?='accepted' THEN 0 ELSE owner END, ref=CASE WHEN ?<>'' THEN ? ELSE ref END WHERE id=? AND state=?`
	args := []any{to, by, to, ref, ref, id, from}
	if to == ResultUndone {
		q = `UPDATE workflow_run_results SET state=?, undone_by=?, undone_at=?, ref=CASE WHEN ?<>'' THEN ? ELSE ref END WHERE id=? AND state=?`
		args = []any{to, by, now(), ref, ref, id, from}
	}
	res, err := s.db.Exec(q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrWorkflowResult
	}
	return nil
}

// ClaimWorkflowResult reserves a waiting proposal for whoever is about to apply
// it: it moves to the state it will end in before anything is written, so that of
// two who accept it at once only one applies it (ErrWorkflowResult for the
// other). SettleWorkflowResult from that state to itself records what it created;
// UnclaimWorkflowResult lets it wait again when it could not be applied. The
// owner of a private proposal stays on it until it is settled.
func (s *Store) ClaimWorkflowResult(id int64, to string, by int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, to, by}, func(d *Store, p []any) error {
			return d.ClaimWorkflowResult(p[0].(int64), p[1].(string), p[2].(int64))
		})
	}
	if to != ResultAccepted && to != ResultAuto {
		return ErrWorkflowResult
	}
	res, err := s.db.Exec(`UPDATE workflow_run_results SET state=?, decided_by=? WHERE id=? AND state='proposed'`, to, by, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrWorkflowResult
	}
	return nil
}

// UnclaimWorkflowResult puts a claimed proposal back among the waiting ones.
func (s *Store) UnclaimWorkflowResult(id int64, claimed string) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, claimed}, func(d *Store, p []any) error {
			return d.UnclaimWorkflowResult(p[0].(int64), p[1].(string))
		})
	}
	_, err := s.db.Exec(`UPDATE workflow_run_results SET state='proposed', decided_by=0 WHERE id=? AND state=?`, id, claimed)
	return err
}

// WorkflowRunAccount is the account a run acts for: the author of the version
// of its workflow it ran with, or whoever switched a block on directly with a
// trigger. 0 when there is none (a trigger the operator set): such a run
// writes nothing.
func (s *Store) WorkflowRunAccount(run WorkflowRun) int64 {
	if s.reader != nil {
		return s.reader.WorkflowRunAccount(run)
	}
	var id int64
	if !strings.Contains(run.Workflow, "/") {
		_ = s.db.QueryRowContext(s.ctx(), `SELECT v.author FROM workflow_def_versions v JOIN workflow_defs d ON d.id=v.def_id
			WHERE d.project=? AND d.name=? AND CAST(v.version AS TEXT)=?`, run.Project, run.Workflow, run.WorkflowVersion).Scan(&id)
		return id
	}
	var by string
	if s.db.QueryRowContext(s.ctx(), `SELECT created_by FROM workflow_triggers WHERE id=?`, run.TriggerID).Scan(&by) == nil {
		if n, err := parsePersonPrincipalID(by); err == nil {
			id = n
		}
	}
	return id
}

// WorkflowRunActor is WorkflowRunAccount while the account may still act for
// the run: it is active and holds at least the role lead in the run's project
// now (the right it needed to save the workflow). 0 otherwise: the account was
// disabled, removed from the project or demoted after it saved the version,
// and the run writes nothing in its name.
func (s *Store) WorkflowRunActor(run WorkflowRun) int64 {
	if s.reader != nil {
		return s.reader.WorkflowRunActor(run)
	}
	account := s.WorkflowRunAccount(run)
	if account <= 0 {
		return 0
	}
	id := principalOfID(account)
	acc, err := s.AccountByPrincipalID(id)
	if err != nil || acc.State != "active" || !s.ProjectRole(run.Project, id).Has(RightWorkflowEdit) {
		return 0
	}
	return account
}

// MarkWorkflowRunVersion records the version a running run executes, as soon
// as it is known, so that its token acts for the author of that version.
func (s *Store) MarkWorkflowRunVersion(id int64, version string) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, version}, func(d *Store, p []any) error { return d.MarkWorkflowRunVersion(p[0].(int64), p[1].(string)) })
	}
	_, err := s.db.Exec(`UPDATE workflow_runs SET workflow_version=? WHERE id=? AND state='running'`, cutRunes(version, 100), id)
	return err
}

// PrincipalOfRunToken makes the token of a running run a principal (REQ-695):
// the account the run acts for, with TokenKind WorkflowRunKind and the run's
// number, so that the reserved reference "workflow-run:<id>" goes on whatever
// it writes. A token of a run that ended, or of a run that acts for nobody,
// is no principal.
func (s *Store) PrincipalOfRunToken(token string) (Principal, bool) {
	if s.reader != nil {
		return s.reader.PrincipalOfRunToken(token)
	}
	run, err := s.AIRunOfToken(token)
	if err != nil {
		return Principal{}, false
	}
	account := s.WorkflowRunActor(run)
	if account <= 0 {
		return Principal{}, false
	}
	id := principalOfID(account)
	acc, err := s.AccountByPrincipalID(id)
	if err != nil {
		return Principal{}, false
	}
	return Principal{ID: id, Label: acc.Name, TokenKind: WorkflowRunKind, RunID: run.ID}, true
}

// What a dry run (REQ-832) would have created. They live in a table of their
// own, never in workflow_run_results: nothing that counts proposals, shows the
// review page or can be accepted, undone or applied reads this table.
const (
	// DryWouldPropose: the result would wait on the review page.
	DryWouldPropose = "would_propose"
	// DryWouldApply: the owner's automatic approval would apply it at once.
	DryWouldApply = "would_apply"
	// DryRefused: the gate would refuse it; Reason says why.
	DryRefused = "refused"
	// DryLinked: it points to an issue that is already open.
	DryLinked = "linked"
)

const workflowDryResultSchema = `
CREATE TABLE IF NOT EXISTS workflow_dry_results(
  id INTEGER PRIMARY KEY,
  run_id INTEGER NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
  project TEXT NOT NULL,
  kind TEXT NOT NULL,
  outcome TEXT NOT NULL CHECK(outcome IN ('would_propose','would_apply','refused','linked')),
  reason TEXT NOT NULL DEFAULT '',
  ref TEXT NOT NULL DEFAULT '',
  evidence_ok INTEGER NOT NULL DEFAULT 0,
  payload TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS workflow_dry_results_run ON workflow_dry_results(run_id, id);
`

// WorkflowDryResult is one result of a dry run. Payload is the result as the
// block handed it over (JSON); it goes with the run's full text.
type WorkflowDryResult struct {
	ID      int64  `json:"id"`
	RunID   int64  `json:"run_id"`
	Project string `json:"project"`
	Kind    string `json:"kind"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	Ref     string `json:"ref,omitempty"`
	// EvidenceOK: every quote of the result was found word for word in the inputs.
	EvidenceOK bool   `json:"evidence_ok"`
	Payload    string `json:"-"`
	CreatedAt  string `json:"created_at"`
	// Owner: as WorkflowResult.Owner, for what the dry run would have proposed.
	Owner int64 `json:"-"`
}

// RecordWorkflowDryResult notes what a dry run would have created. It writes
// only for a run that is marked as a dry run.
func (s *Store) RecordWorkflowDryResult(r WorkflowDryResult) (int64, error) {
	if s.writer != nil {
		return queueValue(s, []any{r}, func(d *Store, p []any) (int64, error) { return d.RecordWorkflowDryResult(p[0].(WorkflowDryResult)) })
	}
	res, err := s.db.Exec(`INSERT INTO workflow_dry_results(run_id,project,kind,outcome,reason,ref,evidence_ok,payload,created_at,owner)
		SELECT id,?,?,?,?,?,?,?,?,? FROM workflow_runs WHERE id=? AND dry_run=1`,
		r.Project, r.Kind, r.Outcome, cutRunes(r.Reason, 100), cutRunes(r.Ref, 100), boolInt(r.EvidenceOK), r.Payload, now(), r.Owner, r.RunID)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrWorkflowRun
	}
	return res.LastInsertId()
}

// WorkflowDryResultsOf lists what a dry run would have created, in the order it came.
func (s *Store) WorkflowDryResultsOf(runID int64) ([]WorkflowDryResult, error) {
	if s.reader != nil {
		return s.reader.WorkflowDryResultsOf(runID)
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT id, run_id, project, kind, outcome, reason, ref, evidence_ok, payload, created_at, owner FROM workflow_dry_results WHERE run_id=? ORDER BY id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkflowDryResult
	for rows.Next() {
		var w WorkflowDryResult
		var ok int
		if err := rows.Scan(&w.ID, &w.RunID, &w.Project, &w.Kind, &w.Outcome, &w.Reason, &w.Ref, &ok, &w.Payload, &w.CreatedAt, &w.Owner); err != nil {
			return nil, err
		}
		w.EvidenceOK = ok == 1
		out = append(out, w)
	}
	return out, rows.Err()
}
