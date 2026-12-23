package store

import "database/sql"

// An open request is ready to complete (REQ-928) when a criterion is met, none is
// open, a pull request of one of its packages is merged, no open package of it
// has an open pull request and no human task of it waits. This is computed on
// reading and is only a hint: the one way to complete a request stays
// CompleteRequest, behind the right for it.
const readySQL = `SELECT r.id, MAX(g.number) FROM requests r
	JOIN work_package_requests m ON m.request_id=r.id
	JOIN work_packages p ON p.id=m.package_id AND p.project=r.project
	JOIN git_pull_requests g ON g.project=p.project AND g.number=p.pr AND g.state='merged'
	WHERE r.state='open'
	AND EXISTS (SELECT 1 FROM request_criteria c WHERE c.request_id=r.id AND c.state='met')
	AND NOT EXISTS (SELECT 1 FROM request_criteria c WHERE c.request_id=r.id AND c.state='open')
	AND NOT EXISTS (SELECT 1 FROM human_tasks t WHERE t.request_id=r.id AND t.state IN ('open','done'))
	AND NOT EXISTS (SELECT 1 FROM work_package_requests om JOIN work_packages op ON op.id=om.package_id
		JOIN git_pull_requests og ON og.project=op.project AND og.number=op.pr
		WHERE om.request_id=r.id AND op.state='open' AND og.state='open')`

// readyPR is the merged pull request that makes the request ready, 0 when it is
// not ready.
func (s *Store) readyPR(id int64) (int64, error) {
	var pr int64
	err := s.db.QueryRow(readySQL+` AND r.id=? GROUP BY r.id`, id).Scan(&id, &pr)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return pr, err
}

// readyScan is how many ready requests of a project ReadyToComplete looks at.
const readyScan = 50

// ReadyToComplete are the newest requests of the project that are ready and that
// the viewer could complete, at most limit. Requests a session has worked on
// since activeSince are left out.
func (a *ProjectAccess) ReadyToComplete(project, activeSince string, limit int) ([]int64, error) {
	ids, err := a.st.readyRequests(project, activeSince)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, id := range ids {
		if len(out) == limit {
			break
		}
		if a.mayComplete(id) {
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *Store) readyRequests(project, activeSince string) ([]int64, error) {
	if s.reader != nil {
		return s.reader.readyRequests(project, activeSince)
	}
	rows, err := s.db.QueryContext(s.ctx(), readySQL+` AND r.project=?
		AND NOT EXISTS (SELECT 1 FROM request_work w JOIN sessions se ON se.id=w.session_id
			WHERE w.request_id=r.id AND w.state='active' AND se.last_seen_at>=?)
		GROUP BY r.id ORDER BY r.id DESC LIMIT ?`, project, activeSince, readyScan)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id, pr int64
		if err := rows.Scan(&id, &pr); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// mayComplete says whether POST /api/requests/{id}/complete would let the viewer
// through. It only asks: nothing is logged as a denied access.
func (a *ProjectAccess) mayComplete(id int64) bool {
	ref, err := a.st.RequestRef(RefRequest, id)
	if err != nil {
		return false
	}
	obj, visible := a.RequestObject(ref)
	if !visible {
		return false
	}
	d := a.Decide(ref.Project, ResRequest, ActEdit, obj)
	return d.Allowed || (!d.Strict && !a.st.AccessEnforced())
}
