package store

import (
	"database/sql"
	"regexp"
	"sort"
	"strconv"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// PullLink is a pull request tied to a set of requests: through the work package
// the request is a member of, or because the title or text of the pull request
// names it ("REQ-12"). Nothing is written to GitHub for it; it only reads what
// GitHub reported.
type PullLink struct {
	Number int64  `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Head   string `json:"head"`
	// ViaPackage says the pull request is the one of a package the request is in;
	// otherwise it only names the request.
	ViaPackage bool `json:"via_package"`
}

// maxPullLinks bounds the answer of PullsLinkedTo.
const maxPullLinks = 12

// mentionScanLimit bounds the pull requests read per request when looking for a
// mention.
const mentionScanLimit = 100

func mentionPattern(id int64) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\bREQ-` + strconv.FormatInt(id, 10) + `\b`)
}

// pullsMentioning lists the pull requests of the project whose title or text
// names one of the requests.
func (s *Store) pullsMentioning(project string, id int64) ([]PullLink, error) {
	if s.reader != nil {
		return s.reader.pullsMentioning(project, id)
	}
	like := "%REQ-" + strconv.FormatInt(id, 10) + "%"
	rows, err := s.db.Query(`SELECT number,title,state,head_ref,body FROM git_pull_requests
		WHERE project=? AND (title LIKE ? OR body LIKE ?) ORDER BY number DESC LIMIT ?`, project, like, like, mentionScanLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	re := mentionPattern(id)
	var out []PullLink
	for rows.Next() {
		var l PullLink
		var body string
		if err := rows.Scan(&l.Number, &l.Title, &l.State, &l.Head, &body); err != nil {
			return nil, err
		}
		if re.MatchString(l.Title) || re.MatchString(body) {
			out = append(out, l)
		}
	}
	return out, rows.Err()
}

// PullsLinkedTo gives the pull requests of a project that belong to the requests:
// the pull request bound to a work package the request is a member of, and the
// pull requests that name the request in their title or text. A request the
// viewer may not read adds nothing, and neither does a package of another
// project. Open ones come first, then by number, the newest first.
func (a *ProjectAccess) PullsLinkedTo(project string, requestIDs []int64) ([]PullLink, error) {
	project = scope.NormalizeRemote(project)
	if project == "" {
		return nil, nil
	}
	if err := a.Check(project, ResProject, ActRead, Object{}); err != nil {
		return nil, sql.ErrNoRows
	}
	seen := map[int64]*PullLink{}
	add := func(l PullLink) {
		if cur, ok := seen[l.Number]; ok {
			cur.ViaPackage = cur.ViaPackage || l.ViaPackage
			return
		}
		seen[l.Number] = &l
	}
	for _, id := range requestIDs {
		ref, err := a.st.RequestRef(RefRequest, id)
		if err != nil || ref.Project != project || !requestReadable(a, ref) {
			continue
		}
		pkgs, err := a.st.packagesOfRequest(id)
		if err != nil {
			return nil, err
		}
		for _, p := range pkgs {
			if p.Project != project || p.PR <= 0 {
				continue
			}
			info, err := a.st.PullRequestOf(project, p.PR)
			if err != nil {
				continue
			}
			add(PullLink{Number: info.Number, Title: info.Title, State: info.State, Head: info.Head, ViaPackage: true})
		}
		found, err := a.st.pullsMentioning(project, id)
		if err != nil {
			return nil, err
		}
		for _, l := range found {
			add(l)
		}
	}
	out := make([]PullLink, 0, len(seen))
	for _, l := range seen {
		out = append(out, *l)
	}
	sort.Slice(out, func(i, j int) bool {
		if oi, oj := out[i].State == PullOpen, out[j].State == PullOpen; oi != oj {
			return oi
		}
		return out[i].Number > out[j].Number
	})
	if len(out) > maxPullLinks {
		out = out[:maxPullLinks]
	}
	return out, nil
}
