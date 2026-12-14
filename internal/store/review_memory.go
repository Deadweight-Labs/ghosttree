package store

// What the review of a pull request knows about a project without asking a model
// (REQ-849): the entries that name a test as their cover, and the pitfalls and
// decisions that were written while someone worked on the files a change touches.
// Who may read an entry is for the caller to decide (the review asks the run's
// account); these queries only narrow by project, kind and trust.

// maxMemoryPaths bounds the files one query looks at.
const maxMemoryPaths = 400

// CoveredKnowledge lists the active entries of a project that name a test as the
// cover of their fix (regression_state "covered"), the ones a change must not
// silently take the test away from.
func (s *Store) CoveredKnowledge(project string, limit int) ([]Knowledge, error) {
	if s.reader != nil {
		return s.reader.CoveredKnowledge(project, limit)
	}
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	rows, err := s.db.Query(`SELECT `+knowledgeCols+` FROM knowledge
		WHERE project=? AND branch='' AND machine='' AND status='active' AND regression_state='covered' AND regression_test<>''
		  AND confidence IN ('trusted','verified') ORDER BY id DESC LIMIT ?`, scopeNormalize(project), limit)
	if err != nil {
		return nil, err
	}
	return s.scanKnowledge(rows)
}

// KnowledgeAnchoredTo lists pitfalls and decisions of the project that were
// written while the writer worked on one of the paths (the paths the writing
// session wrote to or named, from the origin of the entry), the most trusted
// first and, among equally trusted ones, those with the most work on the paths.
// Only active, project-wide entries that are trusted or verified come back.
func (s *Store) KnowledgeAnchoredTo(project string, paths []string, limit int) ([]Knowledge, error) {
	if s.reader != nil {
		return s.reader.KnowledgeAnchoredTo(project, paths, limit)
	}
	if len(paths) > maxMemoryPaths {
		paths = paths[:maxMemoryPaths]
	}
	if len(paths) == 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	args := []any{scopeNormalize(project)}
	for _, p := range paths {
		args = append(args, p)
	}
	args = append(args, limit)
	rows, err := s.db.Query(`SELECT `+prefix(knowledgeCols, "k.")+` FROM knowledge k
		JOIN origin_paths p ON p.origin_id=k.origin_id
		WHERE k.project=? AND k.branch='' AND k.machine='' AND k.status='active' AND k.type IN ('pitfall','decision')
		  AND k.confidence IN ('trusted','verified') AND p.kind IN ('write','named') AND p.path IN (`+placeholders(len(paths))+`)
		GROUP BY k.id
		ORDER BY CASE k.confidence WHEN 'verified' THEN 0 ELSE 1 END, SUM(p.weight) DESC, k.id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	return s.scanKnowledge(rows)
}

// PainCloseProposed says whether a proposal to mitigate the pain waits for a
// person: a second merge does not pile up a second one.
func (s *Store) PainCloseProposed(project string, painID int64) bool {
	if s.reader != nil {
		return s.reader.PainCloseProposed(project, painID)
	}
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM workflow_run_results WHERE project=? AND kind='pain_close' AND state='proposed'
		AND CASE WHEN json_valid(payload) THEN json_extract(payload,'$.pain_id') END = ?`, project, painID).Scan(&n)
	return err == nil && n > 0
}
