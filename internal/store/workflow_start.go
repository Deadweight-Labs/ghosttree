package store

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// A run started by hand (REQ-832), the counterpart of workflow_dispatch at
// GitHub: a person picks a merged pull request or an idea and the workflow
// runs against it at once, as it would for a real event. The run carries the
// person who started it (WorkflowRun.StartedBy) and, when asked, the mark of a
// dry run: the model is called and the results are checked, but nothing is
// written (WorkflowDryResult).

// ManualEventKey is the data key that marks the event of a run started by hand.
const ManualEventKey = "manual"

var (
	// ErrWorkflowStart: the run cannot be started (no such workflow, no
	// trigger for that kind of subject, no such pull request or idea).
	ErrWorkflowStart = fmt.Errorf("%w: the run cannot be started", ErrInvalidInput)
	// ErrWorkflowStartRate: the trigger already started WorkflowTriggerHourlyCap
	// runs in the last hour; a run by hand counts like any other.
	// ErrWorkflowStartOff: the workflow's trigger is switched off; a run by hand
	// would only end skipped and still count against the cap.
	ErrWorkflowStartOff  = errors.New("this workflow is switched off")
	ErrWorkflowStartRate = fmt.Errorf("%w: the hourly cap of this workflow is reached", ErrInvalidInput)
)

// WorkflowStartInput says what to run: one subject, a pull request or an idea,
// or none for a workflow on a schedule. Event picks the trigger when the
// workflow has several that fit the subject (an idea may be created or its
// discussion closed).
type WorkflowStartInput struct {
	Project  string
	Workflow string
	PR       int64
	Idea     int64
	Event    string
	DryRun   bool
	// Chapter asks the chronicle block for a chapter as well (REQ-836): the stand-in
	// for a release tag, which is no event of its own yet.
	Chapter bool
}

var manualSeq atomic.Int64

// manualEventKey is the dedupe key of an event started by hand. It never
// equals the key of a real event (pr.merged:<remote>#<n> and the like).
func manualEventKey(project, workflow string) string {
	return fmt.Sprintf("manual:%s:%s:%d:%d", project, workflow, time.Now().UnixNano(), manualSeq.Add(1))
}

// StartWorkflowRun queues a run of a workflow for a subject on behalf of a
// person who may change the project's workflows. The event is written as
// dispatched, so that the dispatcher starts nothing else from it. The trigger's
// hourly cap applies.
func (s *Store) StartWorkflowRun(actorPrincipal string, in WorkflowStartInput) (WorkflowRun, error) {
	if s.writer != nil {
		return queueValue(s, []any{actorPrincipal, in}, func(d *Store, p []any) (WorkflowRun, error) {
			return d.StartWorkflowRun(p[0].(string), p[1].(WorkflowStartInput))
		})
	}
	actor, err := parsePersonPrincipalID(actorPrincipal)
	if err != nil {
		return WorkflowRun{}, err
	}
	name, ok := cleanWorkflowName(in.Workflow)
	if !ok || strings.TrimSpace(in.Project) == "" {
		return WorkflowRun{}, fmt.Errorf("%w: unknown workflow", ErrWorkflowStart)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return WorkflowRun{}, err
	}
	defer tx.Rollback()
	if !canTx(tx, in.Project, actor, RightWorkflowEdit) {
		return WorkflowRun{}, ErrAccessForbidden
	}
	kinds, subjectKind, subjectID, data, err := manualSubjectTx(tx, in)
	if err != nil {
		return WorkflowRun{}, err
	}
	triggers, err := workflowTriggersTx(tx, `project=? AND workflow=? ORDER BY enabled DESC, id`, in.Project, name)
	if err != nil {
		return WorkflowRun{}, err
	}
	var trig *WorkflowTrigger
	for i := range triggers {
		if slices.Contains(kinds, triggers[i].EventKind) && (in.Event == "" || in.Event == triggers[i].EventKind) {
			trig = &triggers[i]
			break
		}
	}
	if trig == nil {
		return WorkflowRun{}, fmt.Errorf("%w: %s does not run on this kind of subject", ErrWorkflowStart, name)
	}
	if !trig.Enabled {
		return WorkflowRun{}, fmt.Errorf("%w: switch %s on first", ErrWorkflowStartOff, name)
	}
	if trig.EventKind == EventSchedule {
		subjectID = strconv.FormatInt(trig.ID, 10)
		data["slot"] = time.Now().UTC().Format(time.RFC3339)
	}
	var started int
	hourAgo := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	if err := tx.QueryRow(`SELECT COUNT(*) FROM workflow_runs WHERE trigger_id=? AND created_at>? AND reason NOT IN (?,?,?,?)`,
		trig.ID, hourAgo, SkipChain, SkipChainDepth, SkipRate, SkipRelease).Scan(&started); err != nil {
		return WorkflowRun{}, err
	}
	if started >= WorkflowTriggerHourlyCap {
		return WorkflowRun{}, fmt.Errorf("%w (%d runs in the last hour)", ErrWorkflowStartRate, WorkflowTriggerHourlyCap)
	}
	data[ManualEventKey] = "1"
	if in.Chapter {
		data["chapter"] = "1"
	}
	ev, _, err := recordWorkflowEventTx(tx, WorkflowEventInput{Kind: trig.EventKind, Project: in.Project, SubjectKind: subjectKind, SubjectID: subjectID,
		Data: data, Origin: EventOrigin{Kind: OriginHuman, Person: actorPrincipal}, DedupeKey: manualEventKey(in.Project, name)})
	if err != nil {
		return WorkflowRun{}, err
	}
	ts := now()
	if _, err := tx.Exec(`UPDATE workflow_events SET dispatched_at=? WHERE id=?`, ts, ev.ID); err != nil {
		return WorkflowRun{}, err
	}
	res, err := tx.Exec(`INSERT INTO workflow_runs(org_id,project,workflow,trigger_id,event_id,chain_depth,state,created_at,dry_run,started_by) VALUES(?,?,?,?,?,1,?,?,?,?)`,
		ev.OrgID, in.Project, name, trig.ID, ev.ID, RunQueued, ts, boolInt(in.DryRun), actorPrincipal)
	if err != nil {
		return WorkflowRun{}, err
	}
	runID, _ := res.LastInsertId()
	run, err := scanWorkflowRun(tx.QueryRow(`SELECT `+workflowRunCols+workflowRunFrom+` WHERE r.id=?`, runID))
	if err != nil {
		return WorkflowRun{}, err
	}
	return run, tx.Commit()
}

// manualSubjectTx resolves what a run by hand is about: the kinds of event a
// trigger may have for it, the subject and the event data a real event of that
// kind would carry.
func manualSubjectTx(tx *sql.Tx, in WorkflowStartInput) (kinds []string, subjectKind, subjectID string, data map[string]string, err error) {
	data = map[string]string{}
	switch {
	case in.PR < 0 || in.Idea < 0:
		return nil, "", "", nil, fmt.Errorf("%w: a pull request or idea number is positive", ErrWorkflowStart)
	case in.PR > 0 && in.Idea > 0:
		return nil, "", "", nil, fmt.Errorf("%w: name a pull request or an idea, not both", ErrWorkflowStart)
	case in.PR > 0:
		var title, state, head, base, def, sha, headSHA string
		err := tx.QueryRow(`SELECT title, state, head_ref, base_ref, default_branch, merge_sha, head_sha FROM git_pull_requests WHERE project=? AND number=?`, in.Project, in.PR).
			Scan(&title, &state, &head, &base, &def, &sha, &headSHA)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && state != "merged" && state != "open") {
			return nil, "", "", nil, fmt.Errorf("%w: PR #%d is not a merged pull request of this project", ErrWorkflowStart, in.PR)
		}
		if err != nil {
			return nil, "", "", nil, err
		}
		data = map[string]string{"pr": strconv.FormatInt(in.PR, 10), "base": base, "head": head, "title": title, "merge_sha": sha}
		if def != "" && base == def {
			data["default_branch"] = "1"
		}
		if state == "open" {
			// A pull request that is still open: a check-in on it by hand (REQ-833).
			delete(data, "merge_sha")
			if headSHA != "" {
				data["head_sha"] = headSHA
			}
			return []string{EventPRPushed, EventPROpened}, "pr", strconv.FormatInt(in.PR, 10), data, nil
		}
		return []string{EventPRMerged}, "pr", strconv.FormatInt(in.PR, 10), data, nil
	case in.Idea > 0:
		var title string
		err := tx.QueryRow(`SELECT title FROM ideas WHERE id=? AND project=? AND state<>'dismissed'`, in.Idea, in.Project).Scan(&title)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", "", nil, fmt.Errorf("%w: IDEA-%d is not an idea of this project", ErrWorkflowStart, in.Idea)
		}
		if err != nil {
			return nil, "", "", nil, err
		}
		data["title"] = title
		return []string{EventIdeaCreated, EventIdeaDiscussionClosed}, "idea", strconv.FormatInt(in.Idea, 10), data, nil
	}
	return []string{EventSchedule}, "schedule", "", data, nil
}

// MergedPullRequest is a merged pull request a run by hand can be aimed at.
type MergedPullRequest struct {
	Number   int64  `json:"number"`
	Title    string `json:"title"`
	MergedAt string `json:"merged_at"`
}

// MergedPullRequestsIn lists the merged pull requests of a project, newest
// first.
func (s *Store) MergedPullRequestsIn(project string, limit int) ([]MergedPullRequest, error) {
	if s.reader != nil {
		return s.reader.MergedPullRequestsIn(project, limit)
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT number, title, merged_at FROM git_pull_requests WHERE project=? AND state='merged'
		ORDER BY merged_at DESC, number DESC LIMIT ?`, project, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MergedPullRequest
	for rows.Next() {
		var p MergedPullRequest
		if err := rows.Scan(&p.Number, &p.Title, &p.MergedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// StartWorkflowRun starts a run by hand; who may change the project's
// workflows may (leads and owners).
func (a *ProjectAccess) StartWorkflowRun(in WorkflowStartInput) (WorkflowRun, error) {
	if err := a.Check(in.Project, ResWorkflow, ActEdit, Object{}); err != nil {
		return WorkflowRun{}, err
	}
	return a.st.StartWorkflowRun(a.principal.ID, in)
}

// MergedPullRequests lists the merged pull requests a viewer who sees the
// workflows may aim a run at.
func (a *ProjectAccess) MergedPullRequests(project string, limit int) ([]MergedPullRequest, error) {
	if err := a.Check(project, ResWorkflow, ActRead, Object{}); err != nil {
		return nil, err
	}
	return a.st.MergedPullRequestsIn(project, limit)
}
