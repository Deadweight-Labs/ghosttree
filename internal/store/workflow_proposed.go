package store

import (
	"encoding/json"
	"strings"
)

// ProposedWish is the part of an earlier result that tells which wish it was
// about: its kind and the quotes that carried it.
type ProposedWish struct {
	Kind   string
	Quotes []string
}

// maxProposedScan bounds how many earlier results a check-in compares with.
const maxProposedScan = 2000

// WorkflowProposedWishes lists what the workflows of a project already
// proposed, applied or had accepted, newest first: kind and quotes of each
// result. A run that checks in again leaves these out, so that a wish is
// proposed once however many times a pull request is checked (REQ-833).
// Results that were refused or taken back do not count: they may be proposed
// again.
func (s *Store) WorkflowProposedWishes(project string) ([]ProposedWish, error) {
	if s.reader != nil {
		return s.reader.WorkflowProposedWishes(project)
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT kind, payload FROM workflow_run_results
		WHERE project=? AND state IN ('proposed','accepted','auto') AND payload<>'' ORDER BY id DESC LIMIT ?`, scopeNormalize(project), maxProposedScan)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProposedWish
	for rows.Next() {
		var kind, payload string
		if err := rows.Scan(&kind, &payload); err != nil {
			return nil, err
		}
		var p struct {
			Evidence []string `json:"evidence"`
		}
		if json.Unmarshal([]byte(payload), &p) != nil || len(p.Evidence) == 0 {
			continue
		}
		w := ProposedWish{Kind: kind}
		for _, q := range p.Evidence {
			if q = strings.TrimSpace(q); q != "" {
				w.Quotes = append(w.Quotes, q)
			}
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
