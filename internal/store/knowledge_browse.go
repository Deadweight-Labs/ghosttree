package store

import "strings"

// BrowseKnowledge liefert die lebenden Einträge (aktiv oder veraltet, nicht
// abgelöst, nicht verworfen), neueste zuerst, höchstens limit. project, typ und
// confidence engen ein, wenn sie gesetzt sind. Die feine Prüfung je Eintrag
// bleibt beim Aufrufer.
func (s *Store) BrowseKnowledge(project, typ, confidence string, limit int, viewer ...SessionViewer) ([]Knowledge, error) {
	if s.reader != nil {
		return s.reader.BrowseKnowledge(project, typ, confidence, limit, viewer...)
	}
	return s.browseKnowledge(project, typ, confidence, false, limit, viewer)
}

// BrowseKnowledgeIn is BrowseKnowledge for the two halves of the list (REQ-842):
// closed false reads the living entries, closed true the ones that left
// circulation (retired, superseded or archived), again newest first.
func (s *Store) BrowseKnowledgeIn(project, typ, confidence string, closed bool, limit int, viewer ...SessionViewer) ([]Knowledge, error) {
	if s.reader != nil {
		return s.reader.BrowseKnowledgeIn(project, typ, confidence, closed, limit, viewer...)
	}
	return s.browseKnowledge(project, typ, confidence, closed, limit, viewer)
}

func (s *Store) browseKnowledge(project, typ, confidence string, closed bool, limit int, viewer []SessionViewer) ([]Knowledge, error) {
	if limit <= 0 || limit > 400 {
		limit = 400
	}
	where := []string{`status IN ('active','stale')`}
	if closed {
		where = []string{`status IN ('deprecated','superseded','archived')`}
	}
	var args []any
	for _, f := range []struct{ col, val string }{{"project", project}, {"type", typ}, {"confidence", confidence}} {
		if f.val != "" {
			where = append(where, f.col+`=?`)
			args = append(args, f.val)
		}
	}
	cond, args := withGlobalScope(strings.Join(where, ` AND `), args, "", viewer)
	args = append(args, limit)
	rows, err := s.db.Query(`SELECT `+knowledgeCols+` FROM knowledge WHERE `+cond+
		` ORDER BY created_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	return s.scanKnowledge(rows)
}
