package store

import "slices"

// What the store knows about the turns of a session (REQ-881): which line of
// the transcript did a git thing that belongs to which pull request. The turns
// themselves are cut from the transcript (internal/sessionturns); this is the
// part only the server can add, because only it holds the pull requests and
// their commits.

// SessionLinePR is a line of a session's transcript and the pull request a git
// event on it belongs to.
type SessionLinePR struct {
	Seq int
	PR  int64
	// Via is how: created or merged (gh pr create/merge), commit (a commit of
	// the session that the pull request carries), push (a push to its branch).
	Via string
}

// maxSessionLinePRs bounds what one session contributes.
const maxSessionLinePRs = 2000

// SessionLinePRs lists the git events of a session that map to pull requests
// of its project, by the line of their call:
//   - gh pr create and gh pr merge (session_prs with a line);
//   - commits of the session that a pull request carries; a weak claim (one the
//     author check could not prove, KN-4499) is no evidence;
//   - pushes to the head branch of a pull request that was open at that time
//     (not merged or closed before the push).
//
// Rows recorded before lines were kept (chunk_seq -1) carry no line and are
// left out.
func (s *Store) SessionLinePRs(project string, sessionID int64) ([]SessionLinePR, error) {
	if s.reader != nil {
		return s.reader.SessionLinePRs(project, sessionID)
	}
	project = scopeNormalize(project)
	var out []SessionLinePR
	seen := map[SessionLinePR]bool{}
	read := func(query string, args ...any) error {
		rows, err := s.db.QueryContext(s.ctx(), query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var l SessionLinePR
			if err := rows.Scan(&l.Seq, &l.PR, &l.Via); err != nil {
				return err
			}
			if !seen[l] && len(out) < maxSessionLinePRs {
				seen[l] = true
				out = append(out, l)
			}
		}
		return rows.Err()
	}
	if err := read(`SELECT chunk_seq, pr, source FROM session_prs WHERE session_id=? AND project=? AND chunk_seq>=0 AND source IN ('created','merged')`, sessionID, project); err != nil {
		return nil, err
	}
	// A full SHA matches exactly; a short one (at least 7 characters) as a prefix,
	// read as a range so that the index of git_pr_commits serves it.
	if err := read(`SELECT c.chunk_seq, g.pr, 'commit' FROM session_commits c
		JOIN git_pr_commits g ON g.project=c.project AND g.sha=c.sha AND g.in_pr=1
		WHERE c.session_id=? AND c.project=? AND c.chunk_seq>=0 AND c.weak=0`, sessionID, project); err != nil {
		return nil, err
	}
	if err := read(`SELECT c.chunk_seq, g.pr, 'commit' FROM session_commits c
		JOIN git_pr_commits g ON g.project=c.project AND g.sha>c.sha AND g.sha<c.sha||'g' AND g.in_pr=1
		WHERE c.session_id=? AND c.project=? AND c.chunk_seq>=0 AND c.weak=0 AND length(c.sha)<40`, sessionID, project); err != nil {
		return nil, err
	}
	// A push names the branch on the other side: each changed ref of it, or the
	// branch of the event when the push printed nothing (git push -q).
	const openAtPush = `(r.state='open' OR (r.merged_at<>'' AND r.merged_at>=e.started_at) OR (r.state='closed' AND r.merged_at='' AND r.updated_at>=e.started_at))`
	if err := read(`SELECT p.seq, r.number, 'push' FROM session_git_pushes p
		JOIN session_git_events e ON e.session_id=p.session_id AND e.seq=p.seq AND e.kind='push' AND e.ok=1
		JOIN git_pull_requests r ON r.project=p.project AND r.head_ref=p.branch
		WHERE p.session_id=? AND p.project=? AND `+openAtPush, sessionID, project); err != nil {
		return nil, err
	}
	if err := read(`SELECT e.seq, r.number, 'push' FROM session_git_events e
		JOIN git_pull_requests r ON r.project=e.project AND r.head_ref=e.branch
		WHERE e.session_id=? AND e.project=? AND e.kind='push' AND e.ok=1 AND e.branch<>''
		AND NOT EXISTS (SELECT 1 FROM session_git_pushes p WHERE p.session_id=e.session_id AND p.seq=e.seq)
		AND `+openAtPush, sessionID, project); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b SessionLinePR) int { return a.Seq - b.Seq })
	return out, nil
}

// ProjectSessionsSeenSince lists the sessions of a project that were active
// since a time (RFC 3339), most recent first, at most limit: what the daily look
// at the turns no pull request carries reads (REQ-881, AC-881.9).
func (s *Store) ProjectSessionsSeenSince(project, since string, limit int) ([]int64, error) {
	if s.reader != nil {
		return s.reader.ProjectSessionsSeenSince(project, since, limit)
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT id FROM sessions WHERE project=? AND last_seen_at>=? ORDER BY last_seen_at DESC, id DESC LIMIT ?`, scopeNormalize(project), since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
