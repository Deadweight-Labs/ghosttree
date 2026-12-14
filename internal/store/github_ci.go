package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

// CI results as a suggestion of evidence (REQ-613 AC-2). The webhook of the
// GitHub App reports finished check runs and check suites; this file keeps the
// latest result per check name at a commit and offers the successful ones to the
// open criteria of the pull request's package, in the requirements list of the
// reviewer. A green run never meets a criterion: it is a line that tells the
// reviewer what to name as the evidence (kind test, the run as the reference),
// and only a person's criterion_met makes it one.
//
// Everything here is foreign text. The check name is cleaned to a short line of
// plain characters before it is kept, the installation must belong to the source
// that owns the repository, and a result counts only for the commit the pull
// request has as its head.

const githubExtrasSchema = `
CREATE TABLE IF NOT EXISTS github_org_members(
  source_id INTEGER NOT NULL REFERENCES git_sources(id) ON DELETE CASCADE,
  github_id INTEGER NOT NULL, login TEXT NOT NULL, seen_at TEXT NOT NULL,
  PRIMARY KEY(source_id, github_id));
CREATE TABLE IF NOT EXISTS github_ci_results(
  project TEXT NOT NULL, head_sha TEXT NOT NULL, name TEXT NOT NULL,
  conclusion TEXT NOT NULL, external_id INTEGER NOT NULL, kind TEXT NOT NULL,
  recorded_at TEXT NOT NULL, app_id INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(project, head_sha, name));
CREATE INDEX IF NOT EXISTS github_ci_results_recorded ON github_ci_results(recorded_at);
`

// ensureGitHubExtras adds what the member comparison and the CI results need:
// the switch and the load time on the source, and the two tables.
func ensureGitHubExtras(db *sql.DB) error {
	for _, c := range [][2]string{
		{"member_compare", "INTEGER NOT NULL DEFAULT 0"},
		{"members_fetched_at", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := addColumnIfMissing(db, "git_sources", c[0], c[1]); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	if _, err := db.Exec(githubExtrasSchema); err != nil {
		return err
	}
	// The App that wrote the check (a table from before has no such column).
	if err := addColumnIfMissing(db, "github_ci_results", "app_id", "INTEGER NOT NULL DEFAULT 0"); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		return err
	}
	return nil
}

const (
	maxCIName        = 80
	maxCIPerCommit   = 60
	maxCIRowsProject = 3000
	ciKeepDays       = 21
	maxCISuggestions = 3
)

// CIResult is the latest result of one check at one commit.
type CIResult struct {
	Project, HeadSHA, Name, Conclusion, Kind string
	ExternalID                               int64
	// AppID is the GitHub App that wrote the check, as GitHub reported it: any
	// App with the right to write checks can name a check as it likes, so the
	// reviewer is told whose it is.
	AppID int64
}

// cleanCIName reduces a check name from GitHub to one short line of letters,
// digits and a few separators. Anything else (control characters, markup,
// quotes, backticks, line breaks) becomes an underscore, so that the name can
// stand in a line of a prompt as data without carrying an instruction format.
func cleanCIName(raw string) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(raw) {
		if n >= maxCIName {
			break
		}
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case strings.ContainsRune(" ._/:()#,+-@", r):
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
		n++
	}
	return strings.TrimSpace(b.String())
}

// RecordCIResult keeps a finished check run or suite for the repository the
// installation belongs to. It reports whether anything was kept: an installation
// that is not a connected source of the organization of the project, a
// repository that is no project, a name that cleans to nothing and a commit that
// is not a hash are not an error and keep nothing, so a stranger's event is
// indistinguishable from an unknown one.
func (s *Store) RecordCIResult(installationID int64, remote string, r CIResult) (bool, error) {
	if s.writer != nil {
		return queueValue(s, []any{installationID, remote, r}, func(d *Store, p []any) (bool, error) {
			return d.RecordCIResult(p[0].(int64), p[1].(string), p[2].(CIResult))
		})
	}
	project, err := normalizeRemote(remote)
	name := cleanCIName(r.Name)
	sha := strings.ToLower(strings.TrimSpace(r.HeadSHA))
	if err != nil || installationID <= 0 || name == "" || r.ExternalID <= 0 || !(len(sha) == 40 || len(sha) == 64) || !isHex(sha) {
		return false, nil
	}
	conclusion := strings.ToLower(strings.TrimSpace(r.Conclusion))
	switch conclusion {
	case "success", "failure", "neutral", "cancelled", "timed_out", "action_required", "skipped", "stale":
	default:
		return false, nil
	}
	kind := "check_run"
	if r.Kind == "check_suite" {
		kind = "check_suite"
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// An installation number should belong to one source, but nothing but a
	// convention says so: every source that names it is checked, and the event
	// counts if one of them owns the repository and its organization owns the
	// project.
	rows, err := tx.Query(`SELECT org_id, kind, login FROM git_sources WHERE installation_id=?`, installationID)
	if err != nil {
		return false, err
	}
	bound := false
	for rows.Next() {
		var srcOrg int64
		var srcKind, login string
		if err := rows.Scan(&srcOrg, &srcKind, &login); err != nil {
			rows.Close()
			return false, err
		}
		host, _ := sourceHost(srcKind)
		if !strings.HasPrefix(project, host+"/"+login+"/") {
			continue
		}
		if proj, known := projectTx(tx, project); known && proj.OrgID == srcOrg {
			bound = true
		}
	}
	rows.Close()
	if !bound {
		return false, nil
	}
	ts := now()
	// A rerun has a higher number: only the newest result of a name stays.
	res, err := tx.Exec(`INSERT INTO github_ci_results(project,head_sha,name,conclusion,external_id,kind,recorded_at,app_id) VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(project,head_sha,name) DO UPDATE SET conclusion=excluded.conclusion, external_id=excluded.external_id, kind=excluded.kind, recorded_at=excluded.recorded_at, app_id=excluded.app_id
		WHERE excluded.external_id>=github_ci_results.external_id`, project, sha, name, conclusion, r.ExternalID, kind, ts, r.AppID)
	if err != nil {
		return false, err
	}
	changed, _ := res.RowsAffected()
	// Bounds: names per commit, rows per project, age.
	if _, err := tx.Exec(`DELETE FROM github_ci_results WHERE project=? AND head_sha=? AND rowid NOT IN (
		SELECT rowid FROM github_ci_results WHERE project=? AND head_sha=? ORDER BY recorded_at DESC, rowid DESC LIMIT ?)`, project, sha, project, sha, maxCIPerCommit); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM github_ci_results WHERE project=? AND rowid NOT IN (
		SELECT rowid FROM github_ci_results WHERE project=? ORDER BY recorded_at DESC, rowid DESC LIMIT ?)`, project, project, maxCIRowsProject); err != nil {
		return false, err
	}
	old := time.Now().UTC().AddDate(0, 0, -ciKeepDays).Format(time.RFC3339)
	if _, err := tx.Exec(`DELETE FROM github_ci_results WHERE recorded_at<?`, old); err != nil {
		return false, err
	}
	return changed > 0, tx.Commit()
}

func isHex(s string) bool {
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return s != ""
}

// CIResultsAt lists the results kept for a commit, by name.
func (s *Store) CIResultsAt(project, headSHA string) ([]CIResult, error) {
	if s.reader != nil {
		return s.reader.CIResultsAt(project, headSHA)
	}
	rows, err := s.db.Query(`SELECT project, head_sha, name, conclusion, external_id, kind, app_id FROM github_ci_results WHERE project=? AND head_sha=? ORDER BY name`,
		scopeNormalize(project), strings.ToLower(headSHA))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CIResult
	for rows.Next() {
		var r CIResult
		if err := rows.Scan(&r.Project, &r.HeadSHA, &r.Name, &r.Conclusion, &r.ExternalID, &r.Kind, &r.AppID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ciStop are words that say nothing about what a check covers.
var ciStop = map[string]bool{
	"ci": true, "check": true, "checks": true, "run": true, "runs": true, "job": true, "jobs": true,
	"workflow": true, "github": true, "actions": true, "the": true, "and": true, "for": true,
	"with": true, "grün": true, "gruen": true, "green": true, "passed": true, "pass": true,
}

func ciWords(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len(w) >= 2 && !ciStop[w] {
			out[w] = true
		}
	}
	return out
}

// CIMatches says whether a check name and the text of a criterion share a
// word: "go-test" and "go test ./... grün" share "go" and "test". It is a
// hint for the reviewer, nothing more; a wrong hint costs one look.
func CIMatches(checkName, criterion string) bool {
	crit := ciWords(criterion)
	for w := range ciWords(checkName) {
		if crit[w] && (len(w) >= 3 || len(ciWords(checkName)) == 1) {
			return true
		}
	}
	return false
}

// ciSuggestions fills the open criteria of the members with the successful
// results at the head commit of the pull request. Called by PackageView for the
// review view of a package with a pull request.
func (a *ProjectAccess) ciSuggestions(project string, pr int64, members []requestdomain.PackageMemberView) {
	if pr <= 0 {
		return
	}
	var head string
	if err := a.st.db.QueryRow(`SELECT head_sha FROM git_pull_requests WHERE project=? AND number=?`, scopeNormalize(project), pr).Scan(&head); err != nil || head == "" {
		return
	}
	results, err := a.st.CIResultsAt(project, head)
	if err != nil || len(results) == 0 {
		return
	}
	for mi := range members {
		for ci := range members[mi].Criteria {
			c := &members[mi].Criteria[ci]
			if c.State != "open" {
				continue
			}
			var list []requestdomain.CISuggestion
			for _, r := range results {
				if r.Conclusion != "success" || strings.HasPrefix(strings.ToLower(r.Name), "ghosttree") || !CIMatches(r.Name, c.Description) {
					continue
				}
				list = append(list, requestdomain.CISuggestion{
					Name: r.Name, RunID: r.ExternalID, Kind: r.Kind, SHA: head, AppID: r.AppID,
					EvidenceKind: "test",
					EvidenceRef:  fmt.Sprintf("CI %s: %s, success at %s (%s %d)", "GitHub", r.Name, head[:12], r.Kind, r.ExternalID),
				})
				if len(list) >= maxCISuggestions {
					break
				}
			}
			c.CISuggestions = list
		}
	}
}
