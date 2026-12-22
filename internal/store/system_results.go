package store

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// What the system workflows leave behind (REQ-837). The gardener and the
// distiller run outside the engine, each in its own job; what they file are
// staged entries on the review page, and a person's decision there is the
// decision on the result. workflow_run_results holds one row per entry a run
// filed, with the entry as note_id, so the run page lists them like the results
// of any workflow and the settling of the entry settles the row.

// Prefixes of the session reference of the gardener's proposals; the web layer
// names the same strings for the jobs behind them.
const (
	GardenGhostRefPrefix     = "gardener:ghost:"
	GardenCriterionRefPrefix = "gardener:criterion:"
)

// DistillBlock is the distiller of finished sessions among the system
// workflows: the block of the catalogue, so its runs have one name everywhere.
const DistillBlock = "ghosttree/distill-sessions"

const distillSettingsSchema = `
CREATE TABLE IF NOT EXISTS distill_settings(
  org_id INTEGER PRIMARY KEY REFERENCES orgs(id) ON DELETE RESTRICT,
  enabled INTEGER NOT NULL DEFAULT 0 CHECK(enabled IN (0,1)),
  updated_by INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL DEFAULT '');
`

// A result stands for an entry on the review page. Whatever ends the entry
// (the review page, the API, ctx, a retire, a supersede, a newer distillation
// that archives it) ends the result with it, so no result waits for an entry
// that is gone (REQ-837). A result of a run outside the engine is also
// accepted when the entry is confirmed by another way than the review page;
// a result of the engine is not, because accepting it applies it.
//
// A result that is accepted this way is everybody's: the owner mark of a result
// from a private session goes with the acceptance (REQ-833); the trigger is
// replaced on a database that has the first form.
const workflowResultNoteTriggers = `
DROP TRIGGER IF EXISTS workflow_result_note_confirmed;
CREATE TRIGGER IF NOT EXISTS workflow_result_note_ended AFTER UPDATE OF status ON knowledge
  WHEN OLD.status='active' AND NEW.status<>'active'
  BEGIN UPDATE workflow_run_results SET state='rejected' WHERE note_id=NEW.id AND state='proposed'; END;
CREATE TRIGGER IF NOT EXISTS workflow_result_note_confirmed AFTER UPDATE OF confidence ON knowledge
  WHEN NEW.status='active' AND NEW.confidence NOT IN ('staged','quarantined') AND OLD.confidence IN ('staged','quarantined')
  BEGIN UPDATE workflow_run_results SET state='accepted', owner=0 WHERE note_id=NEW.id AND state='proposed'
    AND run_id IN (SELECT id FROM workflow_runs WHERE trigger_id<0); END;
`

// systemResultKind is the kind a filed entry counts as in the run's results.
func systemResultKind(ref string) string {
	switch {
	case strings.HasPrefix(ref, GardenGhostRefPrefix):
		return "description"
	case strings.HasPrefix(ref, GardenCriterionRefPrefix):
		return "criterion_met"
	}
	return "knowledge"
}

// recordSystemResultsTx writes the rows of the results of one finished run of a
// system workflow: every entry filed in the project since the run began by the
// given origin (a harness or an origin column), still waiting or already
// approved by a rule. An entry another run has recorded is not recorded twice.
func recordSystemResultsTx(tx *sql.Tx, runID int64, project, since, column, value string) (int, error) {
	// The entries a workflow run proposes carry the origin "distilled" as well;
	// the distiller's own are the ones that name a session.
	own := ``
	if column == "origin" {
		own = ` AND k.harness NOT IN ('workflow','gardener') AND k.session_ref LIKE 'session:%'`
	}
	rows, err := tx.Query(`SELECT k.id, k.session_ref, k.confidence, k.status FROM knowledge k
		WHERE k.project=? AND k.`+column+`=? AND k.created_at>=?`+own+`
		AND NOT EXISTS (SELECT 1 FROM workflow_run_results r WHERE r.note_id=k.id)
		ORDER BY k.id LIMIT 500`, project, value, since)
	if err != nil {
		return 0, err
	}
	type filed struct {
		id                  int64
		ref, confid, status string
	}
	var list []filed
	for rows.Next() {
		var f filed
		if err := rows.Scan(&f.id, &f.ref, &f.confid, &f.status); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, f)
	}
	rows.Close()
	ts := now()
	for _, f := range list {
		state, ref, reason, by := ResultProposed, knowledgeRef(f.id), "", int64(0)
		switch {
		case f.status != "active" && f.status != "stale":
			// Ended before the run was recorded (archived, deprecated, superseded).
			state = ResultRejected
			if tx.QueryRow(`SELECT enabled_by FROM garden_auto_log WHERE note_id=? AND target_kind=? AND undone_at=''`, f.id, GardenAutoClosed).Scan(&by) == nil {
				reason = ApplyOutdated
			}
		case f.status == "active" && f.confid != "quarantined" && f.confid != "staged":
			// Approved already (by a rule, or by a person before the run ended).
			state = ResultAuto
			var undone string
			if tx.QueryRow(`SELECT undone_at FROM garden_auto_log WHERE note_id=?`, f.id).Scan(&undone) != nil {
				state = ResultAccepted
			} else if undone != "" {
				state = ResultUndone
			}
		}
		if _, err := tx.Exec(`INSERT INTO workflow_run_results(run_id,project,kind,state,reason,ref,note_id,decided_by,created_at,owner) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			runID, project, systemResultKind(f.ref), state, reason, ref, f.id, by, ts, privateSessionOwnerTx(tx, f.ref)); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

// privateSessionOwnerTx is the account whose private session a distilled entry
// came from (its session reference names the session), 0 for an entry of a
// shared session or of no session, and -1, read by nobody, for a session that
// cannot be found: what the distiller took from a private session is its owner's
// until it is accepted (REQ-833), like the entry itself (heldaccess.go).
func privateSessionOwnerTx(tx *sql.Tx, ref string) int64 {
	m := originSessionPattern.FindStringSubmatch(ref)
	if m == nil {
		return 0
	}
	var account int64
	var shared int
	var vis string
	if err := tx.QueryRow(`SELECT account_id, shared, visibility FROM sessions WHERE id=?`, m[1]).Scan(&account, &shared, &vis); err != nil {
		return -1
	}
	if shared != 0 || (vis != "" && vis != VisPrivate) {
		return 0
	}
	if owner := effectiveOwner(account, instanceOwnerID(tx)); owner > 0 {
		return owner
	}
	return -1
}

func knowledgeRef(id int64) string { return "KN-" + strconv.FormatInt(id, 10) }

// SettleSystemResultOfNote moves the result a filed entry stands for on, when a
// person or a rule decided the entry: proposed to accepted, auto or rejected,
// auto to undone. Only results of runs that ran outside the engine are touched;
// an entry with no such result passes unchanged.
func (s *Store) SettleSystemResultOfNote(noteID int64, from, to string, by int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{noteID, from, to, by}, func(d *Store, p []any) error {
			return d.SettleSystemResultOfNote(p[0].(int64), p[1].(string), p[2].(string), p[3].(int64))
		})
	}
	q := `UPDATE workflow_run_results SET state=?, decided_by=?, owner=CASE WHEN ?='accepted' THEN 0 ELSE owner END WHERE note_id=? AND state=?
		AND run_id IN (SELECT id FROM workflow_runs WHERE trigger_id<0)`
	args := []any{to, by, to, noteID, from}
	if to == ResultUndone {
		q = `UPDATE workflow_run_results SET state=?, undone_by=?, undone_at=? WHERE note_id=? AND state=?
			AND run_id IN (SELECT id FROM workflow_runs WHERE trigger_id<0)`
		args = []any{to, by, now(), noteID, from}
	}
	_, err := s.db.Exec(q, args...)
	return err
}

// SystemResultAuto is the automatic approval behind a result of a system
// workflow, when there is one: the log line the undo of the gardener's rules
// works from.
func (s *Store) SystemResultAuto(res WorkflowResult) (GardenAuto, bool) {
	if s.reader != nil {
		return s.reader.SystemResultAuto(res)
	}
	if res.NoteID <= 0 {
		return GardenAuto{}, false
	}
	g, err := scanGardenAuto(s.db.QueryRow(`SELECT `+gardenAutoCols+` FROM garden_auto_log WHERE note_id=?`, res.NoteID))
	return g, err == nil
}

// --------------------------------------------------------------- distiller

// DistillSettingsOn says whether the distiller works for a namespace.
func distillOnTx(q rowQuerier, orgID int64) bool {
	var on int
	return q.QueryRow(`SELECT enabled FROM distill_settings WHERE org_id=?`, orgID).Scan(&on) == nil && on == 1
}

// DistillProjects are the projects of the namespaces whose owners switched the
// distiller on, in order. Without a switch nothing is listed: it runs for
// nobody by default.
func (s *Store) DistillProjects() ([]string, error) {
	if s.reader != nil {
		return s.reader.DistillProjects()
	}
	rows, err := s.db.Query(`SELECT p.remote FROM projects p JOIN distill_settings d ON d.org_id=p.org_id WHERE d.enabled=1 ORDER BY p.remote`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DistillRun is what one pass of the distiller did in one project.
type DistillRun struct {
	Project   string
	StartedAt time.Time
	// State is done, failed or budget.
	State string
	// Submitted counts the sessions handed to a batch (nothing is billed
	// before it is collected); Sessions and Items count what was distilled.
	Submitted, Sessions, Items int
	// Skipped counts the findings left out because an open proposal of the
	// merge distiller (or an entry) says the same.
	Skipped int
	CostUSD float64
	Reason  string
}

// RecordDistillRun records a finished pass of the distiller as a run of its
// block in the list of the project's runs, with its cost, and lists the
// entries it filed as the run's results. It returns the number of the run.
func (s *Store) RecordDistillRun(in DistillRun) (int64, error) {
	if s.writer != nil {
		return queueValue(s, []any{in}, func(d *Store, p []any) (int64, error) { return d.RecordDistillRun(p[0].(DistillRun)) })
	}
	if !slicesContains([]string{RunDone, RunFailed, RunBudget}, in.State) || in.CostUSD < 0 || in.CostUSD > 1000 || in.CostUSD != in.CostUSD {
		return 0, ErrGardenSettings
	}
	var orgID int64
	if s.db.QueryRow(`SELECT org_id FROM projects WHERE remote=?`, in.Project).Scan(&orgID) != nil {
		return 0, ErrProjectNotFound
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	ts := now()
	started := in.StartedAt.UTC().Format(time.RFC3339)
	if in.StartedAt.IsZero() {
		started = ts
	}
	key := fmt.Sprintf("distill-run:%s:%d", in.Project, time.Now().UnixNano())
	ev, err := tx.Exec(`INSERT INTO workflow_events(kind,project,org_id,subject_kind,subject_id,data,origin_kind,origin_person,chain_depth,dedupe_key,created_at,dispatched_at)
		VALUES('schedule',?,?,'distill',?,'{}','system','distiller',0,?,?,?)`, in.Project, orgID, in.Project, key, ts, ts)
	if err != nil {
		return 0, err
	}
	evID, _ := ev.LastInsertId()
	reason := ""
	if in.State != RunDone {
		reason = cutRunes(in.Reason, 200)
	}
	result := fmt.Sprintf("%d sessions, %d items", in.Sessions, in.Items)
	if in.Submitted > 0 {
		result = fmt.Sprintf("%d sessions submitted", in.Submitted)
		if in.Sessions > 0 {
			result += fmt.Sprintf(", %d sessions, %d items", in.Sessions, in.Items)
		}
	}
	if in.Skipped > 0 {
		result += fmt.Sprintf(", %d already proposed", in.Skipped)
	}
	wr, err := tx.Exec(`INSERT INTO workflow_runs(org_id,project,workflow,workflow_version,trigger_id,event_id,chain_depth,state,reason,cost_usd,result,created_at,started_at,finished_at)
		VALUES(?,?,?,?,-1,?,1,?,?,?,?,?,?,?)`, orgID, in.Project, DistillBlock, "builtin", evID, in.State, reason, in.CostUSD, result, started, started, ts)
	if err != nil {
		return 0, err
	}
	runID, _ := wr.LastInsertId()
	if _, err := recordSystemResultsTx(tx, runID, in.Project, started, "origin", "distilled"); err != nil {
		return 0, err
	}
	return runID, tx.Commit()
}

func slicesContains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// DuplicateOfOpenProposal says whether an open proposal of the project (an
// entry waiting on the review page that a workflow or the gardener filed)
// already says what a finding says, by its title: the same words in any order,
// or one title holding nearly all the words of the other. The merge distiller
// ("knowledge after a merge") proposes first; the session distiller adds
// nothing to what it proposed.
func (s *Store) DuplicateOfOpenProposal(project, title string) bool {
	if s.reader != nil {
		return s.reader.DuplicateOfOpenProposal(project, title)
	}
	return duplicateOfOpenProposalTx(s.db, project, title)
}

func duplicateOfOpenProposalTx(q execQueryer, project, title string) bool {
	want := proposalWords(title)
	if len(want) == 0 {
		return false
	}
	rows, err := q.Query(`SELECT title FROM knowledge WHERE project=? AND status='active' AND confidence IN ('staged','quarantined') AND harness IN ('workflow','gardener') ORDER BY id DESC LIMIT 500`, project)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		if rows.Scan(&t) != nil {
			continue
		}
		t = strings.TrimPrefix(t, "[Workflow] ")
		if similarWords(want, proposalWords(t)) {
			return true
		}
	}
	return false
}

// proposalWords are the distinct lower-case words of a title that carry meaning
// (three letters or more).
func proposalWords(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r > 127)
	}) {
		if len([]rune(w)) >= 3 {
			out[w] = true
		}
	}
	return out
}

// similarWords: the shared words are at least 70 percent of the shorter title
// and at least 60 percent of the longer (Jaccard-like, so a one-word overlap in
// long titles never counts).
func similarWords(a, b map[string]bool) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	shared := 0
	for w := range a {
		if b[w] {
			shared++
		}
	}
	short, long := len(a), len(b)
	if short > long {
		short, long = long, short
	}
	return shared*10 >= short*7 && shared*10 >= long*6
}
