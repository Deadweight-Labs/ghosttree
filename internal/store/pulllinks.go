package store

import (
	"database/sql"
	"regexp"
	"sort"
	"strconv"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// PullLink is a pull request tied to a set of requests: through the work package
// the request is a member of, or because its title or text names the request with
// a keyword ("Closes REQ-12", "Refs REQ-12", "Lastenheft REQ-12"). A passing
// mention does not count, as on GitHub. Nothing is written to GitHub for it; it
// only reads what GitHub reported.
type PullLink struct {
	Number int64  `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Head   string `json:"head"`
	// ViaPackage says the pull request is the one of a package the request is in;
	// otherwise it names the request with a keyword.
	ViaPackage bool `json:"via_package"`
}

// maxPullLinks bounds the answer of PullsLinkedTo.
const maxPullLinks = 12

// mentionKeyword is what makes a mention a link: a closing or referring word in
// front of one or more request numbers.
var mentionKeyword = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?|refs?|references?|part of|lastenheft|implements?|addresses)\b[:\s]*((?:\(?REQ-\d+\)?[,\s]*(?:and\s+)?)+)`)
var requestNumber = regexp.MustCompile(`(?i)\bREQ-(\d+)\b`)

// mentionedRequests lists the numbers a text names with a keyword.
func mentionedRequests(text string) map[int64]bool {
	out := map[int64]bool{}
	for _, m := range mentionKeyword.FindAllStringSubmatch(text, -1) {
		for _, n := range requestNumber.FindAllStringSubmatch(m[1], -1) {
			if id, err := strconv.ParseInt(n[1], 10, 64); err == nil {
				out[id] = true
			}
		}
	}
	return out
}

// pullMentions reads the pull requests of the project whose title or text names a
// request: one query for all of them, filtered by the keyword and the exact number
// after loading.
func (s *Store) pullMentions(project string, ids map[int64]bool) (map[int64][]PullLink, error) {
	if s.reader != nil {
		return s.reader.pullMentions(project, ids)
	}
	rows, err := s.db.Query(`SELECT number,title,state,head_ref,body FROM git_pull_requests
		WHERE project=? AND (title LIKE '%REQ-%' OR body LIKE '%REQ-%') ORDER BY number DESC`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]PullLink{}
	for rows.Next() {
		var l PullLink
		var body string
		if err := rows.Scan(&l.Number, &l.Title, &l.State, &l.Head, &body); err != nil {
			return nil, err
		}
		for id := range mentionedRequests(l.Title + "\n" + body) {
			if ids[id] {
				out[id] = append(out[id], l)
			}
		}
	}
	return out, rows.Err()
}

// PullsLinkedTo gives the pull requests of a project that belong to the requests:
// the pull request bound to a work package the request is a member of, and the
// pull requests that name the request with a keyword in their title or text. A
// request the viewer may not read adds nothing, and neither does a package of
// another project. Open ones come first, then by number, the newest first.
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
	readable := map[int64]bool{}
	for _, id := range requestIDs {
		ref, err := a.st.RequestRef(RefRequest, id)
		if err != nil || ref.Project != project || !requestReadable(a, ref) {
			continue
		}
		readable[id] = true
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
	}
	if len(readable) > 0 {
		found, err := a.st.pullMentions(project, readable)
		if err != nil {
			return nil, err
		}
		for _, list := range found {
			for _, l := range list {
				add(l)
			}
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

// MentionedRequests lists the request numbers a text names with a keyword.
func MentionedRequests(text string) map[int64]bool { return mentionedRequests(text) }
