package workflow

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The requests a pull request touches (REQ-838): the ones its work package
// carries, the ones its texts and commit messages name (REQ-n, AC-n.m), and the
// ones the sessions of its commits created, started or met a criterion of in
// the turns that worked on the pull request (REQ-881). The text of the pull request and its commits come from GitHub
// and may name anything, so a request counts only where the run's account may
// read it (membersReadRequest), and only the package makes its criteria
// mandatory.

// Bounds of the scope: a review judges a known amount.
const (
	maxScopeRequests = 12
	maxScopeCriteria = 60
)

var scopeRefs = regexp.MustCompile(`(?i)\b(?:REQ|AC)-(\d{1,9})\b`)

// Sources of a touched request.
const (
	scopePackage = "package"
	scopeText    = "text"
	scopeSession = "session"
	// scopeMerged: a package of a pull request merged into dev that a release carries.
	scopeMerged = "merged"
)

// reviewScope puts the criteria of the touched requests together, in the order
// package, text, session; each request once, in the source that named it first.
func (a *assembler) reviewScope() []store.ReviewItem {
	if a.loaded["review_scope"] {
		return a.data.ReviewScope
	}
	a.loaded["review_scope"] = true
	pr := a.pr()
	if pr == nil {
		return nil
	}
	if a.pa == nil {
		// Not "touches nothing": nobody may read the requests for this run.
		a.data.ScopeErr = "no account acts for the run"
		return nil
	}
	type touched struct {
		id       int64
		source   string
		required bool
	}
	var order []touched
	seen := map[int64]bool{}
	add := func(id int64, source string, required bool) {
		if id > 0 && !seen[id] {
			seen[id] = true
			order = append(order, touched{id, source, required})
		}
	}
	// A release pull request carries what it brings to main: the packages and the requests named
	// by the pull requests merged into dev that it contains, done or not (KN-5766).
	var releaseText string
	releaseMerged := false
	if isReleaseBranch(pr.Head) {
		merged, err := a.st.PullsMergedInto(a.run.Project, pr.Number)
		if err != nil {
			a.data.ScopeErr = "pull requests of the release: " + err.Error()
		}
		for _, n := range merged {
			if p, err := a.st.PackageForPR(a.run.Project, n); err == nil {
				for _, m := range p.Members {
					add(m.RequestID, scopeMerged, m.Role == requestdomain.RolePflicht)
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				a.data.ScopeErr = "work package: " + err.Error()
			}
			title, body := a.st.PullTextOf(a.run.Project, n)
			releaseText += "\n" + title + "\n" + body
		}
		if a.data.ScopeErr == "" && len(merged) > 0 && len(merged) < store.MaxPullsMergedInto {
			ok, err := a.st.ReleaseCarriesOnlyMerged(a.run.Project, pr.Number, merged)
			if err != nil {
				a.data.ScopeErr = "commits of the release: " + err.Error()
			}
			releaseMerged = ok
		}
	}
	pkg, err := a.st.PackageForPR(a.run.Project, pr.Number)
	if err != nil && pr.Head != "" {
		pkg, err = a.st.PackageForBranch(a.run.Project, pr.Head, nil)
	}
	if err == nil {
		for _, m := range pkg.Members {
			add(m.RequestID, scopePackage, m.Role == requestdomain.RolePflicht)
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		// No package is an answer; an error is none.
		a.data.ScopeErr = "work package: " + err.Error()
	}
	text := pr.Title + "\n" + pr.Body + releaseText
	for _, c := range pr.Commits {
		text += "\n" + c.Message
	}
	var named []int64
	for _, m := range scopeRefs.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			named = append(named, n)
		}
	}
	sort.Slice(named, func(i, j int) bool { return named[i] < named[j] })
	for _, id := range named {
		add(id, scopeText, false)
	}
	// What the sessions of the pull request worked on in the turns that worked on
	// it (REQ-881, AC-881.5): the issues a turn created, started or met a
	// criterion of. A session that worked on many pull requests over days brings
	// only those turns, not every issue of its days. As with every other input
	// made from sessions, only those shared with the project count.
	if len(pr.Sessions) > 0 {
		if owners, err := a.st.SessionsWithOwners(pr.Sessions); err != nil {
			a.data.ScopeErr = "sessions: " + err.Error()
		} else {
			for _, id := range pr.Sessions {
				sess, ok := owners[id]
				if !ok || sess.Scope.Project != a.run.Project || !sharedWithProject(sess) || !a.pa.CanSeeTranscript(sess) {
					continue
				}
				var worked []int64
				for _, t := range a.turnsWith(a.turnsOf(sess)) {
					worked = append(worked, t.Requests()...)
				}
				sort.Slice(worked, func(i, j int) bool { return worked[i] < worked[j] })
				for _, req := range worked {
					add(req, scopeSession, false)
				}
			}
		}
	}
	// The shortcut of the review (settled criteria only) holds for a release into the default branch
	// of the repository itself, whose scope comes from nothing but the merged pull requests.
	onlyMerged := releaseMerged && len(order) > 0 && pr.Known && pr.DefaultBranch != "" && pr.Base == pr.DefaultBranch
	for _, t := range order {
		onlyMerged = onlyMerged && t.source == scopeMerged
	}
	a.data.ReleaseCarriesOnlyMerged = onlyMerged
	var out []store.ReviewItem
	requests := 0
	for _, t := range order {
		if requests >= maxScopeRequests || len(out) >= maxScopeCriteria {
			break
		}
		if !a.membersReadRequest(t.id) {
			continue
		}
		d, err := a.st.RequestByID(t.id)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && d.Request.State == "dropped") {
			continue
		}
		if err != nil {
			a.data.ScopeErr = fmt.Sprintf("REQ-%d: %s", t.id, err.Error())
			continue
		}
		requests++
		a.scopeTitles()[t.id] = d.Request.Title
		for _, c := range d.Criteria {
			if len(out) >= maxScopeCriteria {
				break
			}
			out = append(out, store.ReviewItem{
				Ref: fmt.Sprintf("AC-%d.%d", t.id, c.Number), RequestID: t.id, Number: c.Number, Text: cut(oneLine(c.Description), 400),
				State: c.State, Required: t.required, Source: t.source,
			})
		}
	}
	a.data.ReviewScope = out
	return out
}

// scopeTitles are the titles of the touched requests, by number.
func (a *assembler) scopeTitles() map[int64]string {
	if a.data.ScopeTitles == nil {
		a.data.ScopeTitles = map[int64]string{}
	}
	return a.data.ScopeTitles
}

// reviewScopeText is the input pr.review_scope.
func (a *assembler) reviewScopeText() string {
	items := a.reviewScope()
	if len(items) == 0 {
		return "(the pull request touches no request)"
	}
	open := items
	var b strings.Builder
	last := int64(0)
	for _, i := range open {
		if i.RequestID != last {
			if last != 0 {
				b.WriteString("</request>\n")
			}
			role := "not mandatory"
			if i.Required {
				role = "mandatory"
			}
			fmt.Fprintf(&b, "<request ref=\"REQ-%d\" title=%q source=%q role=%q>\n", i.RequestID, neutralizeText(cut(oneLine(a.scopeTitles()[i.RequestID]), 200)), i.Source, role)
			last = i.RequestID
		}
		fmt.Fprintf(&b, "%s [%s] %s\n", i.Ref, i.State, neutralizeText(i.Text))
	}
	b.WriteString("</request>")
	return b.String()
}
