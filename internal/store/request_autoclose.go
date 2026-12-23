package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

// A request closes by itself (REQ-928). It is a fixed rule without a model:
// at least one criterion is met, none is open, and the pull request it belongs
// to is merged. Every write that can make the last of these true asks the rule
// in its own transaction: the merge, the last criterion, the end of work, and a
// package that is closed or lets go of the request.
//
// "The pull request it belongs to" is the one bound to a work package that
// carries the request as required. Whatever leaves a doubt keeps the request
// open, because a person can close it and a wrong "done" is not looked at again:
//
//   - no package with a merged pull request: a number in a title or a proof is
//     a reference, not a binding;
//   - the binding was made up afterwards: the pull request has to come from the
//     package's own branch, and the request has to have been required in it before
//     the merge. Whoever works on a request may bind packages and meet criteria,
//     but not complete another person's request; an old merge must not lend them
//     that right. The time is GitHub's, not when this server heard of it;
//   - another package of the request is open without a pull request, or its pull
//     request is open or unknown: more work is announced;
//   - a pull request of the request was closed unmerged and none after it merged;
//   - it was merged into a branch that has not landed itself (branchLandedTx);
//   - a session is working on it right now on another branch;
//   - a criterion was reopened after the merge: the merged work was looked at and
//     did not hold, so only a later merge counts.

// autoClosePerson is who closes in the history of the request; the pages show
// it as the system, not as a person.
const autoClosePerson = "ghosttree"

// autoCloseLease is how long after its last sign a session counts as working.
// A session that died never ends its work, and must not hold a request for ever.
const autoCloseLease = 2 * time.Hour

// settlingPull is the merged pull request that settles a request.
type settlingPull struct {
	number              int64
	base, sha, mergedAt string
}

// closeSettledRequestsTx asks the rule for each request and closes those it
// fits.
func closeSettledRequestsTx(tx *sql.Tx, ids []int64, ts string) error {
	for _, id := range ids {
		if err := closeSettledRequestTx(tx, id, ts); err != nil {
			return err
		}
	}
	return nil
}

func closeSettledRequestTx(tx *sql.Tx, id int64, ts string) error {
	var project, state string
	var met, waived, open int
	if err := tx.QueryRow(`SELECT r.project, r.state,
		(SELECT COUNT(*) FROM request_criteria c WHERE c.request_id=r.id AND c.state='met'),
		(SELECT COUNT(*) FROM request_criteria c WHERE c.request_id=r.id AND c.state='waived'),
		(SELECT COUNT(*) FROM request_criteria c WHERE c.request_id=r.id AND c.state='open')
		FROM requests r WHERE r.id=?`, id).Scan(&project, &state, &met, &waived, &open); err != nil {
		return err
	}
	if state != "open" || project == "" || met == 0 || open > 0 {
		return nil
	}
	pull, heads, err := settlingPullTx(tx, id, project)
	if err != nil || pull.number == 0 {
		return err
	}
	var reopened string
	if err := tx.QueryRow(`SELECT COALESCE(MAX(created_at),'') FROM request_activity WHERE request_id=? AND kind IN ('request.reopened','criterion.reopened')`, id).Scan(&reopened); err != nil {
		return err
	}
	if reopened != "" && pull.mergedAt <= reopened {
		return nil
	}
	if busy, err := workedOnElsewhereTx(tx, id, heads); err != nil || busy {
		return err
	}

	if _, err := tx.Exec(`UPDATE requests SET state='done',updated_at=?,done_at=? WHERE id=?`, ts, ts, id); err != nil {
		return err
	}
	// Who closed it before a reopening did not close it this time.
	if _, err := tx.Exec(`DELETE FROM entry_actors WHERE kind='request_done' AND entry_id=?`, id); err != nil {
		return err
	}
	if pull.sha != "" {
		if _, err := tx.Exec(`INSERT INTO request_evidence(request_id,kind,ref,person,created_at) VALUES(?,'commit',?,?,?)`,
			id, fmt.Sprintf("%s (PR #%d)", pull.sha, pull.number), autoClosePerson, ts); err != nil {
			return err
		}
	}
	reason := fmt.Sprintf("closed by rule: no criterion open (%d met, %d waived), PR #%d merged into %s", met, waived, pull.number, pull.base)
	return linkActivity(tx, id, "request.done", reason, autoClosePerson, 0, ts)
}

// settlingPullTx finds the newest merged pull request of the request's packages,
// or none (number 0) when something about them is still open or in doubt. heads
// are the branches of the merged ones.
func settlingPullTx(tx *sql.Tx, id int64, project string) (settlingPull, map[string]bool, error) {
	type row struct {
		pkgState, role, prState, head, def string
		branch, required                   string
		pull                               settlingPull
	}
	rows, err := tx.Query(`SELECT p.state, m.role, COALESCE(p.pr,0), COALESCE(g.state,''), COALESCE(g.head_ref,''),
			COALESCE(g.base_ref,''), COALESCE(g.default_branch,''), COALESCE(g.merge_sha,''), COALESCE(g.forge_merged_at,''),
			p.branch, MAX(m.added_at, COALESCE((SELECT MAX(a.created_at) FROM request_activity a WHERE a.request_id=m.request_id
				AND a.kind='package.role' AND a.data LIKE 'PKG-'||p.id||' %'),''))
		FROM work_package_requests m JOIN work_packages p ON p.id=m.package_id
		LEFT JOIN git_pull_requests g ON g.project=p.project AND g.number=p.pr
		WHERE m.request_id=? AND p.project=?`, id, project)
	if err != nil {
		return settlingPull{}, nil, err
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.pkgState, &r.role, &r.pull.number, &r.prState, &r.head, &r.pull.base, &r.def, &r.pull.sha, &r.pull.mergedAt, &r.branch, &r.required); err != nil {
			rows.Close()
			return settlingPull{}, nil, err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return settlingPull{}, nil, err
	}
	var newest settlingPull
	var lastMerged, lastClosed int64
	heads := map[string]bool{}
	for _, r := range all {
		switch {
		case r.pull.number == 0:
			if r.pkgState == requestdomain.PackageOpen {
				return settlingPull{}, nil, nil
			}
		case r.prState == "closed":
			lastClosed = max(lastClosed, r.pull.number)
		case r.prState != "merged":
			return settlingPull{}, nil, nil
		case r.role != requestdomain.RolePflicht, r.head != r.branch, r.required >= r.pull.mergedAt:
			// Carried along, or bound to it only afterwards: not promised by it.
			// A merge without a known time (empty) is never late enough.
		default:
			landed, err := branchLandedTx(tx, project, r.pull.base, r.def)
			if err != nil || !landed {
				return settlingPull{}, nil, err
			}
			heads[r.head] = true
			lastMerged = max(lastMerged, r.pull.number)
			if r.pull.mergedAt >= newest.mergedAt {
				newest = r.pull
			}
		}
	}
	if lastClosed > lastMerged {
		return settlingPull{}, nil, nil
	}
	return newest, heads, nil
}

// branchLandedTx says whether what was merged into base has arrived: base is
// the default branch or a branch that lives on. A branch with an open package or
// an open pull request of its own, or one whose pull requests were all closed
// unmerged, is work that has yet to land.
func branchLandedTx(tx *sql.Tx, project, base, defaultBranch string) (bool, error) {
	if base == defaultBranch {
		return true, nil
	}
	var packages, open, merged, all int
	if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM work_packages WHERE project=?1 AND branch=?2 AND state='open'),
		COALESCE(SUM(state='open'),0), COALESCE(SUM(state='merged'),0), COUNT(*)
		FROM git_pull_requests WHERE project=?1 AND head_ref=?2`, project, base).Scan(&packages, &open, &merged, &all); err != nil {
		return false, err
	}
	return packages == 0 && open == 0 && (all == 0 || merged > 0), nil
}

// workedOnElsewhereTx says whether a live session has active work on the request
// on a branch other than the merged ones. The branch is the one the work was
// started on (its anchor), else the one the session started on; an unknown
// branch counts as another.
func workedOnElsewhereTx(tx *sql.Tx, id int64, heads map[string]bool) (bool, error) {
	rows, err := tx.Query(`SELECT COALESCE((SELECT g.branch FROM request_activity a JOIN git_anchors g ON g.id=a.anchor_id
			WHERE a.request_id=w.request_id AND a.session_id=w.session_id AND a.kind IN ('work.started','work.resumed') ORDER BY a.id DESC LIMIT 1), s.branch)
		FROM request_work w JOIN sessions s ON s.id=w.session_id
		WHERE w.request_id=? AND w.state='active' AND s.last_seen_at >= ?`,
		id, time.Now().UTC().Add(-autoCloseLease).Format(time.RFC3339))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var branch string
		if err := rows.Scan(&branch); err != nil {
			return false, err
		}
		if !heads[strings.TrimSpace(branch)] {
			return true, nil
		}
	}
	return false, rows.Err()
}

// requestsOfPullTx are the requests a merge can settle: those in the package of
// the pull request, and those whose own pull request went into its head branch
// before and lands with it now.
func requestsOfPullTx(tx *sql.Tx, project string, number int64, head string) ([]int64, error) {
	return requestIDsTx(tx, `SELECT DISTINCT m.request_id FROM work_package_requests m JOIN work_packages p ON p.id=m.package_id
		LEFT JOIN git_pull_requests g ON g.project=p.project AND g.number=p.pr
		WHERE p.project=? AND (p.pr=? OR (g.state='merged' AND g.base_ref=?)) ORDER BY m.request_id`, project, number, head)
}

func requestsOfPackageTx(tx *sql.Tx, packageID int64) ([]int64, error) {
	return requestIDsTx(tx, `SELECT request_id FROM work_package_requests WHERE package_id=? ORDER BY request_id`, packageID)
}

func requestIDsTx(tx *sql.Tx, query string, args ...any) ([]int64, error) {
	rows, err := tx.Query(query, args...)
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
