package store

import (
	"encoding/json"
	"strings"
)

// ProposedWish is the part of an earlier result that tells which wish it was
// about: the session it was said in and the quotes that carried it.
type ProposedWish struct {
	Kind    string
	Session string
	Quotes  []string
}

// WorkflowProposedWishes lists what the workflows of a project already
// proposed, applied or had accepted for the given sessions (their public
// addresses): kind, session and quotes of each result. A run that checks in
// again leaves these out, so that a wish is proposed once however many times a
// pull request is checked (REQ-833). The query is aimed at the sessions of the
// run, so it has no bound that an old wish could fall out of. Results that were
// refused or taken back do not count: they may be proposed again.
func (s *Store) WorkflowProposedWishes(project string, sessions []string) ([]ProposedWish, error) {
	if s.reader != nil {
		return s.reader.WorkflowProposedWishes(project, sessions)
	}
	var out []ProposedWish
	for _, session := range sessions {
		rows, err := s.db.QueryContext(s.ctx(), `SELECT kind, payload FROM workflow_run_results
			WHERE project=? AND state IN ('proposed','accepted','auto') AND payload<>'' AND json_valid(payload) AND json_extract(payload,'$.session')=?
			ORDER BY id DESC`, scopeNormalize(project), session)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var kind, payload string
			if err := rows.Scan(&kind, &payload); err != nil {
				rows.Close()
				return nil, err
			}
			var p struct {
				Evidence []string `json:"evidence"`
			}
			if json.Unmarshal([]byte(payload), &p) != nil {
				continue
			}
			w := ProposedWish{Kind: kind, Session: session}
			for _, q := range p.Evidence {
				if q = strings.TrimSpace(q); q != "" {
					w.Quotes = append(w.Quotes, q)
				}
			}
			if len(w.Quotes) > 0 {
				out = append(out, w)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
