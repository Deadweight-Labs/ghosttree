package store

import (
	"database/sql"
	"sort"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

// What the daily intake needs of the open packages of a project (REQ-833,
// AC-833.8): which are open, and which sessions belong to one.

// maxPackageSessions bounds the sessions one package contributes to a run.
const maxPackageSessions = 50

// OpenWorkPackages lists the open packages of a project, oldest first.
func (s *Store) OpenWorkPackages(project string) ([]requestdomain.Package, error) {
	if s.reader != nil {
		return s.reader.OpenWorkPackages(project)
	}
	list, err := s.packageRowsOfProject(scopeNormalize(project), requestdomain.PackageOpen)
	if err != nil {
		return nil, err
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list, nil
}

// WorkPackageOfPR is the package a pull request is bound to.
func (s *Store) WorkPackageOfPR(project string, pr int64) (requestdomain.Package, bool) {
	if s.reader != nil {
		return s.reader.WorkPackageOfPR(project, pr)
	}
	var p requestdomain.Package
	err := scanPackage(s.db.QueryRowContext(s.ctx(), `SELECT `+packageCols+` FROM work_packages WHERE project=? AND pr=?`, scopeNormalize(project), pr), &p)
	return p, err == nil
}

// PackageRequestSessionIDs are the sessions that worked on the issues of a
// package without touching its commits: those that started work on one
// (request_work), and those that created one or set one of its criteria
// (the author stamps). A wish is typed to the session that then files the
// issue, and that is often no session that wrote a commit: an orchestrator
// starts workers, and the workers commit (REQ-833, KN-5665).
func (s *Store) PackageRequestSessionIDs(packageID int64) []int64 {
	if s.reader != nil {
		return s.reader.PackageRequestSessionIDs(packageID)
	}
	var out []int64
	seen := map[int64]bool{}
	for _, q := range []string{
		`SELECT DISTINCT w.session_id FROM request_work w JOIN work_package_requests m ON m.request_id=w.request_id WHERE m.package_id=? ORDER BY w.session_id`,
		`SELECT DISTINCT a.session_id FROM entry_actors a JOIN work_package_requests m ON m.request_id=a.entry_id
			WHERE m.package_id=? AND a.kind='request' AND a.session_id IS NOT NULL ORDER BY a.session_id`,
		`SELECT DISTINCT a.session_id FROM entry_actors a JOIN request_criteria c ON c.id=a.entry_id JOIN work_package_requests m ON m.request_id=c.request_id
			WHERE m.package_id=? AND a.kind='criterion' AND a.session_id IS NOT NULL ORDER BY a.session_id`,
	} {
		rows, err := s.db.QueryContext(s.ctx(), q, packageID)
		if err != nil {
			continue
		}
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil && !seen[id] && len(out) < maxPackageSessions {
				seen[id] = true
				out = append(out, id)
			}
		}
		rows.Close()
	}
	return out
}

// PackageSessionIDs are the sessions of an open package: those linked to its
// pull request, those that committed or pushed on its branch, and those that
// worked on its issues (PackageRequestSessionIDs).
func (s *Store) PackageSessionIDs(project string, p requestdomain.Package) []int64 {
	if s.reader != nil {
		return s.reader.PackageSessionIDs(project, p)
	}
	project = scopeNormalize(project)
	seen := map[int64]bool{}
	var out []int64
	add := func(id int64) {
		if !seen[id] && len(out) < maxPackageSessions {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, id := range s.PackageRequestSessionIDs(p.ID) {
		add(id)
	}
	if p.PR > 0 {
		if links, err := s.SessionsForPull(project, p.PR); err == nil {
			for _, l := range links {
				if !l.Weak {
					add(l.SessionID)
				}
			}
		}
	}
	for _, q := range []string{
		`SELECT DISTINCT session_id FROM session_git_pushes WHERE project=? AND branch=? ORDER BY session_id`,
		`SELECT DISTINCT session_id FROM session_git_events WHERE project=? AND branch=? AND kind='commit' AND ok=1 ORDER BY session_id`,
	} {
		rows, err := s.db.QueryContext(s.ctx(), q, project, p.Branch)
		if err != nil {
			continue
		}
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				add(id)
			}
		}
		rows.Close()
	}
	return out
}

// PackageEarliest is the earliest time something happened for a package: its
// creation, the creation of one of its issues, or the first work started on
// one. The wishes behind a package are typed before it exists.
func (s *Store) PackageEarliest(packageID int64, created string) string {
	if s.reader != nil {
		return s.reader.PackageEarliest(packageID, created)
	}
	best := created
	for _, q := range []string{
		`SELECT MIN(r.created_at) FROM requests r JOIN work_package_requests m ON m.request_id=r.id WHERE m.package_id=?`,
		`SELECT MIN(w.started_at) FROM request_work w JOIN work_package_requests m ON m.request_id=w.request_id WHERE m.package_id=?`,
	} {
		var at sql.NullString
		if s.db.QueryRowContext(s.ctx(), q, packageID).Scan(&at) == nil && at.Valid && at.String != "" && (best == "" || at.String < best) {
			best = at.String
		}
	}
	return best
}
