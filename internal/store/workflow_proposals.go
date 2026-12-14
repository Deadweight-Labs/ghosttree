package store

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The proposals of workflows as something a person decides (REQ-847, KN-5670).
// A result that waits for acceptance is a staged note on the review page; this
// file adds what the inbox needs around it: the open proposals grouped by the
// run that made them, parking (a proposal set aside by the proposal queue, never
// deleted and always brought back by one click), bundles of proposals about the
// same object, and the counts of Insights. Nothing here accepts or applies a
// proposal: that stays the review page's and the inbox's call, by a person.

func ensureWorkflowProposals(db *sql.DB) error {
	for _, c := range [][2]string{
		{"parked_at", "TEXT NOT NULL DEFAULT ''"},
		{"park_reason", "TEXT NOT NULL DEFAULT ''"},
		{"restored_at", "TEXT NOT NULL DEFAULT ''"},
		{"bundle", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := addColumnIfMissing(db, "workflow_run_results", c[0], c[1]); err != nil {
			return err
		}
	}
	_, err := db.Exec(inboxHintSchema)
	return err
}

// Reasons the proposal queue parks a proposal.
const (
	ParkIssueClosed = "issue_closed"
	ParkPRDropped   = "pr_dropped"
	ParkFileGone    = "file_gone"
	ParkEntryGone   = "entry_gone"
	ParkOld         = "old"
)

// ProposalItem is one waiting proposal of a run.
type ProposalItem struct {
	ResultID   int64  `json:"result_id"`
	NoteID     int64  `json:"note_id"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Bundle     string `json:"bundle,omitempty"`
	ParkedAt   string `json:"parked_at,omitempty"`
	ParkReason string `json:"park_reason,omitempty"`
}

// ProposalGroup is the open proposals of one run: what the inbox shows as one
// entry, decided in a batch. Items wait; Parked are set aside.
type ProposalGroup struct {
	RunID    int64          `json:"run_id"`
	Project  string         `json:"project"`
	Workflow string         `json:"workflow"`
	At       string         `json:"at"`
	Items    []ProposalItem `json:"items"`
	Parked   []ProposalItem `json:"parked,omitempty"`
}

// proposalTitlePrefix is the mark in front of the title of a staged note that
// stands for a proposal of a workflow (internal/workflow.ResultTitlePrefix).
const proposalTitlePrefix = "[Workflow] "

// proposalGroupMax bounds one read: more waiting proposals than this are not a
// list a person decides in the inbox.
const proposalGroupMax = 500

// WorkflowProposalGroups lists the proposals that wait for the viewer, by run,
// the oldest run first. Only what the viewer may verify (and read) is listed,
// the same test as the review page's. project "" means every project the
// viewer has a role in.
func (a *ProjectAccess) WorkflowProposalGroups(project string) ([]ProposalGroup, error) {
	if a == nil || !a.valid {
		return nil, nil
	}
	projects := []string{strings.TrimSpace(project)}
	if projects[0] == "" {
		projects = slices.Sorted(slices.Values(a.Projects()))
	}
	var out []ProposalGroup
	for _, p := range projects {
		rows, err := a.st.proposalRows(p)
		if err != nil {
			return nil, err
		}
		byRun := map[int64]int{}
		for _, row := range rows {
			k, err := a.st.KnowledgeByID(row.NoteID)
			if err != nil || !a.CanSeeKnowledge(k) || a.CheckKnowledge(k, ActVerify) != nil {
				continue
			}
			i, ok := byRun[row.RunID]
			if !ok {
				i = len(out)
				byRun[row.RunID] = i
				out = append(out, ProposalGroup{RunID: row.RunID, Project: p, Workflow: row.Workflow, At: row.RunAt})
			}
			item := ProposalItem{ResultID: row.ResultID, NoteID: row.NoteID, Kind: row.Kind, Title: oneLine(strings.TrimPrefix(k.Title, proposalTitlePrefix), 200),
				Bundle: row.Bundle, ParkedAt: row.ParkedAt, ParkReason: row.ParkReason}
			if row.ParkedAt != "" {
				out[i].Parked = append(out[i].Parked, item)
			} else {
				out[i].Items = append(out[i].Items, item)
			}
		}
	}
	slices.SortStableFunc(out, func(x, y ProposalGroup) int { return strings.Compare(x.At, y.At) })
	return out, nil
}

type proposalRow struct {
	ResultID, RunID, NoteID                  int64
	Project, Workflow, Kind, RunAt           string
	Bundle, ParkedAt, ParkReason, RestoredAt string
}

// proposalRows reads the proposed results of a project with their run.
func (s *Store) proposalRows(project string) ([]proposalRow, error) {
	if s.reader != nil {
		return s.reader.proposalRows(project)
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT r.id, r.run_id, r.note_id, r.project, w.workflow, r.kind, w.created_at, r.bundle, r.parked_at, r.park_reason, r.restored_at
		FROM workflow_run_results r JOIN workflow_runs w ON w.id=r.run_id
		WHERE r.project=? AND r.state='proposed' AND r.note_id>0
		ORDER BY r.run_id, r.bundle, r.id LIMIT ?`, scopeNormalize(project), proposalGroupMax)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []proposalRow
	for rows.Next() {
		var p proposalRow
		if err := rows.Scan(&p.ResultID, &p.RunID, &p.NoteID, &p.Project, &p.Workflow, &p.Kind, &p.RunAt, &p.Bundle, &p.ParkedAt, &p.ParkReason, &p.RestoredAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// OpenWorkflowResults lists the proposed results of a project that are everybody's
// (not from somebody's private session, REQ-833), parked ones included, with
// their payload: what the proposal queue reads.
func (s *Store) OpenWorkflowResults(project string) ([]WorkflowResult, error) {
	if s.reader != nil {
		return s.reader.OpenWorkflowResults(project)
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT `+workflowResultCols+` FROM workflow_run_results WHERE project=? AND state='proposed' AND owner=0 ORDER BY id LIMIT ?`, scopeNormalize(project), proposalGroupMax*2)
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

// WorkflowRunSubject is what the event of a run was about: the kind ("pr") and
// number of its subject.
func (s *Store) WorkflowRunSubject(runID int64) (kind, id string) {
	if s.reader != nil {
		return s.reader.WorkflowRunSubject(runID)
	}
	_ = s.db.QueryRowContext(s.ctx(), `SELECT e.subject_kind, e.subject_id FROM workflow_runs r JOIN workflow_events e ON e.id=r.event_id WHERE r.id=?`, runID).Scan(&kind, &id)
	return kind, id
}

// PullRequestState is the state GitHub reported for a pull request: open,
// merged or closed; "" when the server never heard of it.
func (s *Store) PullRequestState(project string, number int64) string {
	if s.reader != nil {
		return s.reader.PullRequestState(project, number)
	}
	var state string
	_ = s.db.QueryRowContext(s.ctx(), `SELECT state FROM git_pull_requests WHERE project=? AND number=?`, scopeNormalize(project), number).Scan(&state)
	return state
}

// GhostPathGone says a file was known to the tree and is not any more: no
// description stands for it now, but its path has a history. A path the tree
// never saw is not gone, it is unknown, and the answer is false.
func (s *Store) GhostPathGone(project, path string) bool {
	if s.reader != nil {
		return s.reader.GhostPathGone(project, path)
	}
	project = scopeNormalize(project)
	var n int
	if s.db.QueryRowContext(s.ctx(), `SELECT COUNT(*) FROM ghost_files WHERE project=? AND path=?`, project, path).Scan(&n) != nil || n > 0 {
		return false
	}
	return s.db.QueryRowContext(s.ctx(), `SELECT COUNT(*) FROM ghost_path_revisions WHERE project=? AND path=?`, project, path).Scan(&n) == nil && n > 0
}

// ParkWorkflowResult sets a proposal aside with a reason code. It stays
// proposed and readable; only the inbox leaves it out. A result that is not
// waiting, is parked already or was brought back by a person is not touched.
func (s *Store) ParkWorkflowResult(id int64, reason string) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, reason}, func(d *Store, p []any) error { return d.ParkWorkflowResult(p[0].(int64), p[1].(string)) })
	}
	res, err := s.db.Exec(`UPDATE workflow_run_results SET parked_at=?, park_reason=? WHERE id=? AND state='proposed' AND parked_at='' AND restored_at=''`, now(), cutRunes(reason, 40), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrWorkflowResult
	}
	return nil
}

// RestoreWorkflowResult brings a parked proposal back to the waiting ones. The
// proposal queue does not park it again.
func (s *Store) RestoreWorkflowResult(id int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{id}, func(d *Store, p []any) error { return d.RestoreWorkflowResult(p[0].(int64)) })
	}
	res, err := s.db.Exec(`UPDATE workflow_run_results SET parked_at='', park_reason='', restored_at=? WHERE id=? AND state='proposed' AND parked_at<>''`, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrWorkflowResult
	}
	return nil
}

// SetWorkflowResultBundle names the object several proposals are about.
func (s *Store) SetWorkflowResultBundle(id int64, bundle string) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, bundle}, func(d *Store, p []any) error { return d.SetWorkflowResultBundle(p[0].(int64), p[1].(string)) })
	}
	_, err := s.db.Exec(`UPDATE workflow_run_results SET bundle=? WHERE id=? AND state='proposed'`, cutRunes(bundle, 60), id)
	return err
}

// Insights: what happened to the proposals of each workflow.

// ProposalMinJudgedRuns is how many runs of a workflow must have had a
// proposal judged (accepted or rejected by a person) before Insights shows
// numbers for it: a rate over two proposals says nothing.
const ProposalMinJudgedRuns = 5

// ProposalLowRate is the share of accepted proposals below which the queue
// suggests to pause the workflow or sharpen its instruction, once at least
// ProposalMinJudged proposals have been judged.
const (
	ProposalLowRate   = 0.3
	ProposalMinJudged = 10
)

// ProposalStat is what became of the proposals of one workflow in a period.
type ProposalStat struct {
	Workflow string `json:"workflow"`
	// Block is the block of the catalogue the workflow runs, "" when unknown.
	Block    string `json:"block,omitempty"`
	Accepted int    `json:"accepted"`
	Rejected int    `json:"rejected"`
	// Unread are the proposals still waiting, Parked those the queue set aside.
	Unread int `json:"unread"`
	Parked int `json:"parked"`
	// JudgedRuns is how many runs had a proposal judged by a person.
	JudgedRuns int     `json:"judged_runs"`
	CostUSD    float64 `json:"cost_usd"`
}

// Enough says whether the numbers of the workflow are shown.
func (p ProposalStat) Enough() bool { return p.JudgedRuns >= ProposalMinJudgedRuns }

// Judged is how many proposals a person decided.
func (p ProposalStat) Judged() int { return p.Accepted + p.Rejected }

// Rate is the share of the judged proposals that were accepted, 0 when none.
func (p ProposalStat) Rate() float64 {
	if p.Judged() == 0 {
		return 0
	}
	return float64(p.Accepted) / float64(p.Judged())
}

// CostPerAccepted is the cost of the runs of the workflow per accepted
// proposal; 0 when none was accepted (it is not defined then).
func (p ProposalStat) CostPerAccepted() float64 {
	if p.Accepted == 0 {
		return 0
	}
	return p.CostUSD / float64(p.Accepted)
}

// Low says the rate is under ProposalLowRate with enough proposals judged.
func (p ProposalStat) Low() bool {
	return p.Enough() && p.Judged() >= ProposalMinJudged && p.Rate() < ProposalLowRate
}

// WorkflowProposalStats counts the proposals of the workflows of the given
// projects, created since the time (RFC 3339; "" for all), by workflow. A
// rejection by a person is a rejected result without a reason; what the gate
// refused carries a reason and is not counted: nobody judged it. What a
// policy applied by itself is not a proposal either.
func (s *Store) WorkflowProposalStats(projects []string, since string) ([]ProposalStat, error) {
	if s.reader != nil {
		return s.reader.WorkflowProposalStats(projects, since)
	}
	if len(projects) == 0 {
		return nil, nil
	}
	in := make([]string, len(projects))
	pargs := make([]any, len(projects))
	for i, p := range projects {
		in[i], pargs[i] = "?", scopeNormalize(p)
	}
	list := strings.Join(in, ",")
	where, args := `r.project IN (`+list+`) AND r.kind<>'hint' AND r.owner=0`, slices.Clone(pargs)
	if since != "" {
		where += ` AND r.created_at>=?`
		args = append(args, since)
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT w.workflow,
		COALESCE(SUM(r.state='accepted'),0), COALESCE(SUM(r.state='rejected' AND r.reason=''),0),
		COALESCE(SUM(r.state='proposed' AND r.parked_at=''),0), COALESCE(SUM(r.state='proposed' AND r.parked_at<>''),0),
		COUNT(DISTINCT CASE WHEN r.state='accepted' OR (r.state='rejected' AND r.reason='') THEN r.run_id END)
		FROM workflow_run_results r JOIN workflow_runs w ON w.id=r.run_id WHERE `+where+` GROUP BY w.workflow ORDER BY w.workflow`, args...)
	if err != nil {
		return nil, err
	}
	var out []ProposalStat
	for rows.Next() {
		var p ProposalStat
		if err := rows.Scan(&p.Workflow, &p.Accepted, &p.Rejected, &p.Unread, &p.Parked, &p.JudgedRuns); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i := range out {
		w := out[i].Workflow
		if strings.Contains(w, "/") {
			out[i].Block = w
		} else {
			_ = s.db.QueryRowContext(s.ctx(), `SELECT uses FROM workflow_defs WHERE project IN (`+list+`) AND name=? LIMIT 1`, append(slices.Clone(pargs), w)...).Scan(&out[i].Block)
		}
		cargs := append(slices.Clone(pargs), w)
		q := `SELECT COALESCE(SUM(cost_usd),0) FROM workflow_runs WHERE project IN (` + list + `) AND workflow=? AND dry_run=0`
		if since != "" {
			q += ` AND created_at>=?`
			cargs = append(cargs, since)
		}
		_ = s.db.QueryRowContext(s.ctx(), q, cargs...).Scan(&out[i].CostUSD)
	}
	return out, nil
}

// The monthly cap.

// CapWarnShare is the share of a monthly cap at which the owner is told.
const CapWarnShare = 0.8

// CapUsage is what a monthly cap of a namespace has used this month.
type CapUsage struct {
	OrgID int64 `json:"org_id"`
	// Workflow is "" for the owner's cap of the namespace.
	Workflow string  `json:"workflow,omitempty"`
	Limit    float64 `json:"limit_usd"`
	Spent    float64 `json:"spent_usd"`
}

// Share is the part of the cap used up.
func (c CapUsage) Share() float64 {
	if c.Limit <= 0 {
		return 0
	}
	return c.Spent / c.Limit
}

// MonthKey is the month the caps count in, "2026-12".
func MonthKey() string { return aiNow().UTC().Format("2006-01") }

// WorkflowCapUsage lists the monthly caps of a namespace that apply to the AI
// runs of its workflows with what this month spent against them: the owner's
// cap (the default one where the owner set none) and the cap of each workflow
// that has one, in the settings or in its file.
func (s *Store) WorkflowCapUsage(orgID int64) []CapUsage {
	if s.reader != nil {
		return s.reader.WorkflowCapUsage(orgID)
	}
	month := aiMonthStart()
	var owner float64
	_ = s.db.QueryRow(`SELECT month_usd FROM ai_caps WHERE org_id=? AND workflow=''`, orgID).Scan(&owner)
	if owner <= 0 {
		owner = AIDefaultOwnerMonthUSD
	}
	out := []CapUsage{{OrgID: orgID, Limit: owner, Spent: aiSum(s.db, `org_id=? AND created_at>=?`, orgID, month)}}
	limits := map[string]float64{}
	collect := func(query string) {
		rows, err := s.db.Query(query, orgID)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var w string
			var v float64
			if rows.Scan(&w, &v) == nil {
				limits[w] = tighterCap(limits[w], v)
			}
		}
	}
	collect(`SELECT workflow, month_usd FROM ai_caps WHERE org_id=? AND workflow<>'' AND month_usd>0`)
	collect(`SELECT d.name, d.month_usd FROM workflow_defs d JOIN projects p ON p.remote=d.project WHERE p.org_id=? AND d.month_usd>0`)
	names := make([]string, 0, len(limits))
	for w := range limits {
		names = append(names, w)
	}
	slices.Sort(names)
	for _, w := range names {
		out = append(out, CapUsage{OrgID: orgID, Workflow: w, Limit: limits[w], Spent: aiSum(s.db, `org_id=? AND workflow=? AND created_at>=?`, orgID, w, month)})
	}
	return out
}

// Hints in the inbox (REQ-847): something to take note of, nothing to accept.

// InboxHintDays is how long a hint stays in the inbox when nobody reads it.
const InboxHintDays = 14

// InboxHintDayMax is how many notes of workflows one person is sent in a day.
const InboxHintDayMax = 20

const inboxHintSchema = `
CREATE TABLE IF NOT EXISTS inbox_hints(
  id INTEGER PRIMARY KEY,
  account INTEGER NOT NULL,
  project TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL DEFAULT '',
  code TEXT NOT NULL DEFAULT '',
  args TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL DEFAULT '',
  dedupe TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  read_at TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS inbox_hints_account ON inbox_hints(account, read_at, created_at);
CREATE UNIQUE INDEX IF NOT EXISTS inbox_hints_dedupe ON inbox_hints(account, dedupe) WHERE dedupe<>'';
`

var ErrInboxHint = fmt.Errorf("%w: a hint needs a title or a code, and somebody to tell", ErrInvalidInput)

// InboxHint is a note in somebody's inbox. Source names who wrote it (a
// workflow, "system"). A hint of the server carries a Code and Args the page
// puts in the reader's language; a hint of a workflow carries its Title and
// Body. Subject names what the hint is about (a workflow, for the link to it).
// Dedupe keeps the same hint from coming twice to one person: the second with
// the same key is not written, whether the first was read or not.
type InboxHint struct {
	ID      int64    `json:"id"`
	Account int64    `json:"account"`
	Project string   `json:"project,omitempty"`
	Source  string   `json:"source,omitempty"`
	Code    string   `json:"code,omitempty"`
	Args    []string `json:"args,omitempty"`
	Title   string   `json:"title,omitempty"`
	Body    string   `json:"body,omitempty"`
	Subject string   `json:"subject,omitempty"`
	Dedupe  string   `json:"dedupe,omitempty"`
	// DayMax, when set on a hint with a code, bounds how many hints of the same
	// Source one person is sent in a day; the hints the server writes about
	// itself (caps, acceptance rate) leave it unset.
	DayMax    int    `json:"-"`
	CreatedAt string `json:"created_at"`
	ReadAt    string `json:"read_at,omitempty"`
}

// AddInboxHint puts a hint into the inbox of each of the accounts and says how
// many it wrote (an account that has the same Dedupe already is skipped). It
// is the one way for a workflow, or the server, to say something that asks for
// no decision.
func (s *Store) AddInboxHint(h InboxHint, accounts []int64) (int, error) {
	if s.writer != nil {
		return queueValue(s, []any{h, accounts}, func(d *Store, p []any) (int, error) { return d.AddInboxHint(p[0].(InboxHint), p[1].([]int64)) })
	}
	h.Title, h.Body = oneLine(h.Title, 200), cutRunes(strings.TrimSpace(h.Body), 600)
	if (h.Title == "" && h.Code == "") || len(accounts) == 0 {
		return 0, ErrInboxHint
	}
	args := strings.Join(h.Args, "\x1f")
	n := 0
	dayAgo := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	for _, account := range accounts {
		if account <= 0 {
			continue
		}
		if h.Code == "" {
			// A note written by a workflow (it has no code): at most InboxHintDayMax a
			// day for each person, so that no workflow can fill an inbox.
			var today int
			if s.db.QueryRow(`SELECT COUNT(*) FROM inbox_hints WHERE account=? AND code='' AND created_at>=?`, account, dayAgo).Scan(&today) == nil && today >= InboxHintDayMax {
				continue
			}
		}
		if h.Code != "" && h.DayMax > 0 {
			var today int
			if s.db.QueryRow(`SELECT COUNT(*) FROM inbox_hints WHERE account=? AND source=? AND code<>'' AND created_at>=?`, account, cutRunes(h.Source, 100), dayAgo).Scan(&today) == nil && today >= h.DayMax {
				continue
			}
		}
		res, err := s.db.Exec(`INSERT OR IGNORE INTO inbox_hints(account,project,source,code,args,title,body,subject,dedupe,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			account, scopeNormalize(h.Project), cutRunes(h.Source, 100), cutRunes(h.Code, 40), args, h.Title, h.Body, cutRunes(h.Subject, 200), cutRunes(h.Dedupe, 200), now())
		if err != nil {
			return n, err
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n++
		}
	}
	// A hint is for the moment: what is long past is not kept.
	_, _ = s.db.Exec(`DELETE FROM inbox_hints WHERE created_at<?`, time.Now().UTC().AddDate(0, 0, -90).Format(time.RFC3339))
	return n, nil
}

// InboxHintsOf lists the hints of an account that nobody has read and that
// are not older than InboxHintDays, the newest first.
func (s *Store) InboxHintsOf(account int64, limit int) ([]InboxHint, error) {
	if s.reader != nil {
		return s.reader.InboxHintsOf(account, limit)
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	since := time.Now().UTC().AddDate(0, 0, -InboxHintDays).Format(time.RFC3339)
	rows, err := s.db.QueryContext(s.ctx(), `SELECT id, account, project, source, code, args, title, body, subject, dedupe, created_at FROM inbox_hints
		WHERE account=? AND read_at='' AND created_at>=? ORDER BY created_at DESC, id DESC LIMIT ?`, account, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InboxHint
	for rows.Next() {
		var h InboxHint
		var args string
		if err := rows.Scan(&h.ID, &h.Account, &h.Project, &h.Source, &h.Code, &args, &h.Title, &h.Body, &h.Subject, &h.Dedupe, &h.CreatedAt); err != nil {
			return nil, err
		}
		if args != "" {
			h.Args = strings.Split(args, "\x1f")
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ReadInboxHint marks a hint of the account as read: it leaves the inbox.
func (s *Store) ReadInboxHint(account, id int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{account, id}, func(d *Store, p []any) error { return d.ReadInboxHint(p[0].(int64), p[1].(int64)) })
	}
	res, err := s.db.Exec(`UPDATE inbox_hints SET read_at=? WHERE id=? AND account=? AND read_at=''`, now(), id, account)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// OrgOwnerAccounts are the accounts that own a namespace, people only.
func (s *Store) OrgOwnerAccounts(orgID int64) []int64 {
	if s.reader != nil {
		return s.reader.OrgOwnerAccounts(orgID)
	}
	rows, err := s.db.Query(`SELECT m.account_id FROM org_members m JOIN persons p ON p.id=m.account_id WHERE m.org_id=? AND m.role=? AND p.kind='person' ORDER BY m.account_id`, orgID, OrgOwner)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out
}

// ProposalReviewers are the accounts that decide the proposals of a project:
// the owners of its namespace and every member who may verify knowledge in it.
func (s *Store) ProposalReviewers(project string) []int64 {
	if s.reader != nil {
		return s.reader.ProposalReviewers(project)
	}
	p, ok := s.ProjectByRemote(scopeNormalize(project))
	if !ok {
		return nil
	}
	out := s.OrgOwnerAccounts(p.OrgID)
	members, err := s.ListOrgMembers(p.OrgID)
	if err != nil {
		return out
	}
	for _, m := range members {
		id, ok := accountNumericID(m.AccountID)
		if !ok || m.Kind == "service" || slices.Contains(out, id) {
			continue
		}
		if s.ProjectRole(p.Remote, m.AccountID).Has(RightKnowledgeVerify) {
			out = append(out, id)
		}
	}
	return out
}
