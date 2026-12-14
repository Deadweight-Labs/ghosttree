package store

import (
	"database/sql"
	"sort"

	"github.com/Deadweight-Labs/ghosttree/internal/knowdup"
)

// DuplicateReport is the measurement REQ-88 asks for before anything more is
// built: how much of a project's knowledge and of its ledger is the same
// finding said twice, how many sessions stand behind each entry, and how long
// the title list is that every distillation prompt carries.
type DuplicateReport struct {
	Project   string         `json:"project"`
	Knowledge knowdup.Report `json:"knowledge"`
	Requests  knowdup.Report `json:"requests"`
	// Examples are the strongest pairs of knowledge, for a person to judge by
	// eye whether the filter looks at the right thing.
	Examples []DuplicateExample `json:"examples,omitempty"`
	// Recurrence is how many active distilled entries rest on 0, 1, 2 and 3 or
	// more different accounts. If every entry sits on one, the duplicate lock is
	// hiding repetition instead of counting it, or only one person speaks.
	Recurrence [4]int `json:"recurrence"`
	// PromptTitles and PromptBytes are what KnowledgeTitlesForPrompt hands the
	// model for this project today; PromptTokens is the usual estimate of four
	// bytes to a token. The list grows with the stock, one line per entry.
	PromptTitles int `json:"prompt_titles"`
	PromptBytes  int `json:"prompt_bytes"`
	PromptTokens int `json:"prompt_tokens"`
	// CandidateLines, CandidateBytes and CandidateTokens are what the prompt
	// carries instead since REQ-88: the existing entries most like the session,
	// DefaultPromptCandidates of them at most, each with the start of its text.
	// Which ones depends on the session, so this is the ceiling: the longest
	// lines the project has, as many as a prompt shows. PromptTokens above is the
	// size of the old list, kept for the comparison.
	CandidateLines  int `json:"candidate_lines"`
	CandidateBytes  int `json:"candidate_bytes"`
	CandidateTokens int `json:"candidate_tokens"`
}

// accountsBehind counts the different accounts whose sessions carry an entry
// (with ? for the account of old sessions without one, the owner of the
// instance). Sessions of one account are one voice, however many there are.
const accountsBehind = `(SELECT COUNT(DISTINCT CASE WHEN se.account_id=0 THEN ? ELSE se.account_id END)
	FROM knowledge_evidence e JOIN sessions se ON se.id=e.session_id WHERE e.knowledge_id=k.id)`

// DuplicateExample is one pair with both titles.
type DuplicateExample struct {
	A, B           int64
	TitleA, TitleB string
	Score          float64
}

const maxDuplicateExamples = 5

// DuplicateReports measures every project (or only project, when it is not
// empty) that has active knowledge. It reads and writes nothing, and it can run
// on a copy of the database.
func (s *Store) DuplicateReports(project string) ([]DuplicateReport, error) {
	if s.reader != nil {
		return s.reader.DuplicateReports(project)
	}
	q := `SELECT id, project, title, body FROM knowledge WHERE status='active' AND project<>''`
	var args []any
	if project != "" {
		q += ` AND project=?`
		args = append(args, project)
	}
	rows, err := s.db.Query(q+` ORDER BY project, id`, args...)
	if err != nil {
		return nil, err
	}
	byProject := map[string][]knowdup.Item{}
	titles := map[int64]string{}
	for rows.Next() {
		var it knowdup.Item
		var p string
		if err := rows.Scan(&it.ID, &p, &it.Title, &it.Body); err != nil {
			rows.Close()
			return nil, err
		}
		byProject[p] = append(byProject[p], it)
		titles[it.ID] = it.Title
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	reqRows, err := s.db.Query(`SELECT id, project, title, description FROM requests WHERE project<>'' ORDER BY project, id`)
	if err != nil {
		return nil, err
	}
	reqByProject := map[string][]knowdup.Item{}
	for reqRows.Next() {
		var it knowdup.Item
		var p string
		if err := reqRows.Scan(&it.ID, &p, &it.Title, &it.Body); err != nil {
			reqRows.Close()
			return nil, err
		}
		if project == "" || p == project {
			reqByProject[p] = append(reqByProject[p], it)
		}
	}
	if err := reqRows.Err(); err != nil {
		reqRows.Close()
		return nil, err
	}
	reqRows.Close()

	names := make([]string, 0, len(byProject))
	for p := range byProject {
		names = append(names, p)
	}
	sort.Strings(names)
	var out []DuplicateReport
	for _, p := range names {
		items := byProject[p]
		rep := DuplicateReport{Project: p, Knowledge: knowdup.Measure(items), Requests: knowdup.Measure(reqByProject[p])}
		for i, pr := range knowdup.Pairs(items) {
			if i == maxDuplicateExamples {
				break
			}
			rep.Examples = append(rep.Examples, DuplicateExample{A: pr.A, B: pr.B, TitleA: titles[pr.A], TitleB: titles[pr.B], Score: pr.Score})
		}
		lines, err := s.KnowledgeTitlesForPrompt(p, nil)
		if err != nil {
			return nil, err
		}
		rep.PromptTitles = len(lines)
		for _, l := range lines {
			rep.PromptBytes += len(l) + len("\n- ")
		}
		rep.PromptTokens = rep.PromptBytes / 4
		visible, err := s.KnowledgeVisibleToDistillation(p, nil, DistillViewer{})
		if err != nil {
			return nil, err
		}
		rep.CandidateLines, rep.CandidateBytes = candidateCeiling(visible)
		rep.CandidateTokens = rep.CandidateBytes / 4
		rec, err := s.recurrenceHistogram(p)
		if err != nil {
			return nil, err
		}
		rep.Recurrence = rec
		out = append(out, rep)
	}
	return out, nil
}

func (s *Store) recurrenceHistogram(project string) ([4]int, error) {
	var h [4]int
	rows, err := s.db.Query(`SELECT `+accountsBehind+`
		FROM knowledge k WHERE k.project=? AND k.status='active' AND k.origin='distilled'`, instanceOwnerID(s.db), project)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return h, err
		}
		h[min(n, 3)]++
	}
	return h, rows.Err()
}

// KnowledgeMeasure is everything the command "ctx db knowledge-stats" prints:
// the share of repeated findings (REQ-88), what the release rule would do and
// how the delivery counts are spread (REQ-95). It is a measurement: it reads,
// writes nothing, and runs on a copy of the database or on the live file opened
// read only.
type KnowledgeMeasure struct {
	Dupes []DuplicateReport `json:"dupes"`
	// Release is the dry run of the release rule, per project.
	Release map[string]ReleaseTally `json:"release"`
	Usage   UsageSpread             `json:"usage"`
	// Quarantined is how many active distilled entries wait for a decision, in
	// all projects, and BySessions how many of them rest on 0, 1, 2 and 3 or more
	// different accounts.
	Quarantined int    `json:"quarantined"`
	BySessions  [4]int `json:"by_sessions"`
}

// MeasureKnowledgeAt opens the database file read only (mode=ro) and measures
// it. It creates no table and migrates nothing, so it may run on the live file
// beside the server, or on a copy.
func MeasureKnowledgeAt(path, project string) (KnowledgeMeasure, error) {
	abs, err := databaseFilePath(path)
	if err != nil {
		return KnowledgeMeasure{}, err
	}
	// Always mode=ro: with query_only a read write connection still may create the
	// -shm file or checkpoint the log, and a measurement must leave the file as
	// it is.
	db, err := sql.Open("sqlite", fileURI(abs, "mode=ro&_pragma=busy_timeout(5000)"))
	if err != nil {
		return KnowledgeMeasure{}, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		return KnowledgeMeasure{}, err
	}
	return (&Store{db: db}).MeasureKnowledge(project)
}

// MeasureKnowledge runs the measurement for one project, or for all when
// project is empty.
func (s *Store) MeasureKnowledge(project string) (KnowledgeMeasure, error) {
	if s.reader != nil {
		return s.reader.MeasureKnowledge(project)
	}
	m := KnowledgeMeasure{Release: map[string]ReleaseTally{}}
	var err error
	if m.Dupes, err = s.DuplicateReports(project); err != nil {
		return m, err
	}
	for _, d := range m.Dupes {
		t, err := s.planRelease(d.Project, DistilledKnowledgeRule, true)
		if err != nil {
			return m, err
		}
		m.Release[d.Project] = t
	}
	if m.Usage, err = s.KnowledgeUsageSpread(); err != nil {
		return m, err
	}
	rows, err := s.db.Query(`SELECT `+accountsBehind+`
		FROM knowledge k WHERE k.status='active' AND k.confidence='quarantined' AND k.origin='distilled'`, instanceOwnerID(s.db))
	if err != nil {
		return m, err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return m, err
		}
		m.Quarantined++
		m.BySessions[min(n, 3)]++
	}
	return m, rows.Err()
}

// candidateCeiling is the size of the longest candidate lines a prompt could
// carry for these entries: the DefaultPromptCandidates longest, as they stand in
// the prompt.
func candidateCeiling(visible []PromptKnowledge) (lines, bytes int) {
	sizes := make([]int, len(visible))
	for i, k := range visible {
		sizes[i] = len(k.Line()) + len("\n- ")
	}
	sort.Sort(sort.Reverse(sort.IntSlice(sizes)))
	for _, n := range sizes[:min(len(sizes), DefaultPromptCandidates)] {
		lines++
		bytes += n
	}
	return lines, bytes
}
