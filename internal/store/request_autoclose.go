package store

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

// A request closes by itself (REQ-928), by a fixed rule without a model. It says
// three things, and every write that can make the last of them true asks it in
// its own transaction:
//
//   - The criteria are settled: at least one is met, none is open, and each was
//     settled by someone who could complete the request (by_closer). A member may
//     settle criteria of another person's request, but not complete it.
//   - The pull request is merged: it is bound to a work package that required the
//     request before the merge, by GitHub's time, and comes from the branch of
//     that package. The binding was made by the server or by someone who could
//     complete the request; whoever changes the number of the pull request binds
//     anew. Any other binding is a doubt.
//   - Everything has landed: the merge, and every branch the request was worked on
//     (branchLandedTx).
//
// Whatever leaves a doubt keeps the request open, because a person can close it
// and a wrong "done" is not looked at again. So it also stays open while another
// package of it has no pull request or an open or unknown one, when the merged
// branch goes on in another open pull request, when a pull request
// was closed unmerged and none after it merged, and when something was reopened
// after the merge: only a later merge counts then.

// autoClosePerson is who closes in the history of the request; the pages show
// it as the system, not as a person.
const autoClosePerson = "ghosttree"

// DevelopmentBranches are the names of the branch a repository collects its work
// in beside the default branch. GitHub reports only the default branch; the other
// one is known by its name alone.
var DevelopmentBranches = []string{"dev", "develop", "development"}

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
	var met, waived, open, unconfirmed int
	if err := tx.QueryRow(`SELECT r.project, r.state,
		(SELECT COUNT(*) FROM request_criteria c WHERE c.request_id=r.id AND c.state='met'),
		(SELECT COUNT(*) FROM request_criteria c WHERE c.request_id=r.id AND c.state='waived'),
		(SELECT COUNT(*) FROM request_criteria c WHERE c.request_id=r.id AND c.state='open'),
		(SELECT COUNT(*) FROM request_criteria c WHERE c.request_id=r.id AND c.by_closer=0)
		FROM requests r WHERE r.id=?`, id).Scan(&project, &state, &met, &waived, &open, &unconfirmed); err != nil {
		return err
	}
	if state != "open" || project == "" || met == 0 || open > 0 || unconfirmed > 0 {
		return nil
	}
	pull, err := settlingPullTx(tx, id, project)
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
	if landed, err := workLandedTx(tx, id, project); err != nil || !landed {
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
// or none (number 0) when something about them is still open or in doubt.
func settlingPullTx(tx *sql.Tx, id int64, project string) (settlingPull, error) {
	type row struct {
		pkgState, role, prState, head string
		branch, required              string
		byCloser                      bool
		goesOn                        bool // its branch has an open pull request
		pull                          settlingPull
	}
	rows, err := tx.Query(`SELECT p.state, m.role, COALESCE(p.pr,0), COALESCE(g.state,''), COALESCE(g.head_ref,''),
			COALESCE(g.base_ref,''), COALESCE(g.merge_sha,''), COALESCE(g.forge_merged_at,''),
			p.branch, MAX(m.added_at, COALESCE((SELECT MAX(a.created_at) FROM request_activity a WHERE a.request_id=m.request_id
				AND a.kind='package.role' AND a.data LIKE 'PKG-'||p.id||' %'),'')), m.by_closer,
			EXISTS(SELECT 1 FROM git_pull_requests o WHERE o.project=p.project AND o.head_ref=g.head_ref AND o.state='open')
		FROM work_package_requests m JOIN work_packages p ON p.id=m.package_id
		LEFT JOIN git_pull_requests g ON g.project=p.project AND g.number=p.pr
		WHERE m.request_id=? AND p.project=?`, id, project)
	if err != nil {
		return settlingPull{}, err
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.pkgState, &r.role, &r.pull.number, &r.prState, &r.head, &r.pull.base, &r.pull.sha, &r.pull.mergedAt, &r.branch, &r.required, &r.byCloser, &r.goesOn); err != nil {
			rows.Close()
			return settlingPull{}, err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return settlingPull{}, err
	}
	var newest settlingPull
	var lastMerged, lastClosed int64
	for _, r := range all {
		switch {
		case !r.byCloser:
			// Bound or moved by someone who could not complete the request: what
			// it stands for is not known.
			return settlingPull{}, nil
		case r.pull.number == 0:
			if r.pkgState == requestdomain.PackageOpen {
				return settlingPull{}, nil
			}
		case r.prState == "closed":
			lastClosed = max(lastClosed, r.pull.number)
		case r.prState != "merged":
			return settlingPull{}, nil
		case r.role != requestdomain.RolePflicht, r.head != r.branch, r.required >= r.pull.mergedAt:
			// Carried along, or bound only afterwards: not promised by it.
			// A merge without a known time (empty) is never late enough.
		default:
			if r.goesOn {
				return settlingPull{}, nil
			}
			landed, err := branchLandedTx(tx, project, r.pull.base, r.pull.mergedAt, 0)
			if err != nil || !landed {
				return settlingPull{}, err
			}
			lastMerged = max(lastMerged, r.pull.number)
			if r.pull.mergedAt >= newest.mergedAt {
				newest = r.pull
			}
		}
	}
	if lastClosed > lastMerged {
		return settlingPull{}, nil
	}
	return newest, nil
}

// branchLandedTx says whether what was on branch at the time since has arrived.
// The default branch, as GitHub reported it last, and a development branch are
// where work arrives. Any other branch has arrived when its newest merge came
// after since and its target has arrived in turn, and nothing more is announced
// on it by an open pull request or package. What is not known has not arrived.
func branchLandedTx(tx *sql.Tx, project, branch, since string, depth int) (bool, error) {
	if branch == "" || depth > maxLineageDepth {
		return false, nil
	}
	var def string
	err := tx.QueryRow(`SELECT default_branch FROM git_pull_requests WHERE project=? AND default_branch<>'' ORDER BY updated_at DESC, number DESC LIMIT 1`, project).Scan(&def)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if branch == def || slices.Contains(DevelopmentBranches, branch) {
		return true, nil
	}
	var base, mergedAt string
	err = tx.QueryRow(`SELECT base_ref, forge_merged_at FROM git_pull_requests WHERE project=?1 AND head_ref=?2 AND state='merged'
		AND NOT EXISTS (SELECT 1 FROM git_pull_requests WHERE project=?1 AND head_ref=?2 AND state='open')
		AND NOT EXISTS (SELECT 1 FROM work_packages WHERE project=?1 AND branch=?2 AND state='open')
		ORDER BY forge_merged_at DESC, number DESC LIMIT 1`, project, branch).Scan(&base, &mergedAt)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil || mergedAt == "" || mergedAt < since {
		return false, err
	}
	return branchLandedTx(tx, project, base, mergedAt, depth+1)
}

// workLandedTx says whether every branch the request was worked on has landed,
// whether that work goes on, was paused or is finished. The branch is the one
// the work was started, taken up again or finished on (its anchor), for a start
// without an anchor the one of the session. What was merged before the work
// began does not cover it.
func workLandedTx(tx *sql.Tx, id int64, project string) (bool, error) {
	rows, err := tx.Query(`SELECT DISTINCT COALESCE(g.branch, s.branch, ''), CASE WHEN a.kind='work.finished' THEN '' ELSE COALESCE(a.created_at, w.started_at) END
		FROM request_work w LEFT JOIN sessions s ON s.id=w.session_id
		LEFT JOIN request_activity a ON a.request_id=w.request_id AND a.session_id=w.session_id
			AND (a.kind IN ('work.started','work.resumed') OR (a.kind='work.finished' AND a.anchor_id IS NOT NULL))
		LEFT JOIN git_anchors g ON g.id=a.anchor_id
		WHERE w.request_id=?`, id)
	if err != nil {
		return false, err
	}
	type stretch struct{ branch, since string }
	var all []stretch
	for rows.Next() {
		var w stretch
		if err := rows.Scan(&w.branch, &w.since); err != nil {
			rows.Close()
			return false, err
		}
		all = append(all, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, w := range all {
		if landed, err := branchLandedTx(tx, project, strings.TrimSpace(w.branch), w.since, 0); err != nil || !landed {
			return false, err
		}
	}
	return true, nil
}

// mergedRequestsTx are the open requests of the project a merge can settle: all
// with a merged pull request. Any of them may have waited for the branch that
// has just landed.
func mergedRequestsTx(tx *sql.Tx, project string) ([]int64, error) {
	return requestIDsTx(tx, `SELECT DISTINCT m.request_id FROM work_package_requests m JOIN work_packages p ON p.id=m.package_id
		JOIN git_pull_requests g ON g.project=p.project AND g.number=p.pr AND g.state='merged'
		JOIN requests r ON r.id=m.request_id
		WHERE p.project=? AND r.project=p.project AND r.state='open' ORDER BY m.request_id`, project)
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
