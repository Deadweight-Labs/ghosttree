package store

import (
	"fmt"
	"regexp"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

// maxRequestMentions is how many entries a request names; the rest is a count.
const maxRequestMentions = 10

// RequestMentions are the knowledge entries of the request's project that name
// it as REQ-n in title or text, newest first, and how many more there are
// (REQ-928). It holds what an agent of this viewer may be given: active,
// confirmed entries that the viewer may read and that may be delivered. The
// rest is not counted either.
func (a *ProjectAccess) RequestMentions(d requestdomain.Detail) ([]requestdomain.KnowledgeRef, int) {
	project := d.Request.Scope.Project
	if project == "" {
		return nil, 0
	}
	found, err := a.st.knowledgeNaming(project, d.Request.ID)
	if err != nil {
		return nil, 0
	}
	a.WarmKnowledgeAuthors(found)
	var out []requestdomain.KnowledgeRef
	more := 0
	for _, k := range found {
		if !a.CanSeeKnowledge(k) || !a.CanDeliverKnowledge(k) {
			continue
		}
		if len(out) == maxRequestMentions {
			more++
			continue
		}
		out = append(out, requestdomain.KnowledgeRef{ID: k.ID, Type: k.Type, Title: k.Title})
	}
	return out, more
}

// knowledgeNaming reads the active, confirmed entries of a project that name the
// request, without any check of rights.
func (s *Store) knowledgeNaming(project string, requestID int64) ([]Knowledge, error) {
	if s.reader != nil {
		return s.reader.knowledgeNaming(project, requestID)
	}
	key := fmt.Sprintf("REQ-%d", requestID)
	rows, err := s.db.QueryContext(s.ctx(), `SELECT `+knowledgeCols+` FROM knowledge
		WHERE project=? AND status='active' AND confidence IN ('trusted','verified')
		AND (title LIKE '%'||?||'%' OR body LIKE '%'||?||'%') ORDER BY id DESC`, project, key, key)
	if err != nil {
		return nil, err
	}
	all, err := s.scanKnowledge(rows)
	if err != nil {
		return nil, err
	}
	// LIKE finds REQ-12 in REQ-123 as well.
	exact := regexp.MustCompile(`(?i)(^|[^\pL\pN_-])` + key + `($|[^\pN])`)
	out := all[:0]
	for _, k := range all {
		if exact.MatchString(k.Title) || exact.MatchString(k.Body) {
			out = append(out, k)
		}
	}
	return out, nil
}
