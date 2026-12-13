package store

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// ErrNotWhereExpected: the entry is not on the branch the caller expected, so
// nothing is moved. It keeps a stale proposal (or an undo) from moving an entry
// somebody has put elsewhere in the meantime.
var ErrNotWhereExpected = errors.New("the entry is no longer on the expected branch")

// BranchKnowledge lists the entries of a project that apply to exactly one
// branch (not to a descendant of it, and never one bound to a machine), oldest
// first. It leaves the question of who may read an entry to the caller.
func (s *Store) BranchKnowledge(project, branch string) ([]Knowledge, error) {
	if s.reader != nil {
		return s.reader.BranchKnowledge(project, branch)
	}
	project = scope.NormalizeRemote(project)
	if project == "" || strings.TrimSpace(branch) == "" {
		return []Knowledge{}, nil
	}
	rows, err := s.db.Query(`SELECT `+knowledgeCols+` FROM knowledge WHERE project = ? AND branch = ? AND machine = '' ORDER BY id`, project, branch)
	if err != nil {
		return nil, err
	}
	return s.scanKnowledge(rows)
}

// RescopeBranchKnowledge moves an entry of a project from one branch scope to
// another ("" is the project itself) and writes it into the move log of the
// entry. Only the scope changes, never a word of the text. The entry has to be
// on fromBranch now, in the project and bound to no machine; otherwise
// ErrNotWhereExpected. The right to do it is the caller's to check.
func (s *Store) RescopeBranchKnowledge(id int64, project, fromBranch, toBranch, person string) error {
	project = scope.NormalizeRemote(project)
	if s.writer != nil {
		return queueWrite(s, []any{id, project, fromBranch, toBranch, person}, func(d *Store, p []any) error {
			return d.RescopeBranchKnowledge(p[0].(int64), p[1].(string), p[2].(string), p[3].(string), p[4].(string))
		})
	}
	if fromBranch == toBranch {
		return ErrNothingToMove
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var cur scope.Axes
	if err := tx.QueryRow(`SELECT project, branch, machine FROM knowledge WHERE id=?`, id).Scan(&cur.Project, &cur.Branch, &cur.Machine); err != nil {
		return err
	}
	if cur.Project != project || cur.Branch != fromBranch || cur.Machine != "" {
		return fmt.Errorf("%w: %s", ErrNotWhereExpected, cur.Label())
	}
	ts := now()
	if _, err := tx.Exec(`UPDATE knowledge SET branch=?, updated_at=?, last_modified_by=? WHERE id=?`, toBranch, ts, person, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE search_documents SET branch=? WHERE kind='knowledge' AND domain_id=?`, toBranch, id); err != nil {
		return err
	}
	to := scope.Axes{Project: project, Branch: toBranch}
	if _, err := tx.Exec(`INSERT INTO knowledge_moves(knowledge_id, from_scope, to_scope, moved_by, moved_at) VALUES(?,?,?,?,?)`,
		id, cur.Label(), to.Label(), person, ts); err != nil {
		return err
	}
	return tx.Commit()
}

// WorkflowWaitingKnowledgeIDs are the entries a proposal of a workflow
// (knowledge_retire or knowledge_promote) is waiting on in the project: a
// second run must not propose the same entry again while a person has not yet
// decided.
func (s *Store) WorkflowWaitingKnowledgeIDs(project string) (map[int64]bool, error) {
	if s.reader != nil {
		return s.reader.WorkflowWaitingKnowledgeIDs(project)
	}
	rows, err := s.db.Query(`SELECT CAST(json_extract(payload,'$.knowledge_id') AS INTEGER) FROM workflow_run_results
		WHERE project=? AND state='proposed' AND kind IN ('knowledge_retire','knowledge_promote')`, scope.NormalizeRemote(project))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id > 0 {
			out[id] = true
		}
	}
	return out, rows.Err()
}
