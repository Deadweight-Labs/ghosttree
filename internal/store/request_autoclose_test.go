package store

import (
	"strings"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/gitanchor"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// REQ-928: a request closes by itself once its criteria are settled and its
// pull request is merged, and stays open whenever there is a doubt.

type closeFixture struct {
	t   *testing.T
	st  *Store
	req int64
	acs []int64
	// mergedAt is GitHub's time of the merges; empty puts them after everything.
	mergedAt string
}

func newCloseFixture(t *testing.T, criteria ...string) *closeFixture {
	t.Helper()
	st := prFixture(t)
	if len(criteria) == 0 {
		criteria = []string{"eins", "zwei"}
	}
	f := &closeFixture{t: t, st: st}
	d, err := st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "change", Title: "Auftrag",
		Scope: scope.Axes{Project: prProject}, Person: "robin"}, Criteria: criteria})
	if err != nil {
		t.Fatal(err)
	}
	f.req = d.Request.ID
	for _, c := range d.Criteria {
		f.acs = append(f.acs, c.ID)
	}
	return f
}

func (f *closeFixture) pkg(branch, role string) int64 {
	f.t.Helper()
	d, err := f.st.CreatePackage(requestdomain.PackageInput{Project: prProject, Branch: branch, Members: []requestdomain.PackageMember{{RequestID: f.req, Role: role}}})
	if err != nil {
		f.t.Fatal(err)
	}
	return d.ID
}

func (f *closeFixture) set(i int, state string) {
	f.t.Helper()
	if err := f.st.SetCriterionState(f.acs[i], state, requestdomain.Evidence{Kind: "test", Ref: "TestX", Person: "robin"}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *closeFixture) settle() {
	f.t.Helper()
	for i := range f.acs {
		f.set(i, "met")
	}
}

func (f *closeFixture) event(n int64, action, state, head, base string) {
	f.t.Helper()
	e := prEvent(n, action, state, head)
	e.Base = base
	if state == "merged" {
		e.MergeSHA = commitB
		e.MergedAt = f.mergedAt
		if e.MergedAt == "" {
			e.MergedAt = time.Now().Add(time.Hour).Format(time.RFC3339)
		}
	}
	if res, err := f.st.RecordPullRequest(e); err != nil || !res.Applied {
		f.t.Fatalf("event: %+v %v", res, err)
	}
}

func (f *closeFixture) open(n int64, head string)  { f.event(n, "opened", "open", head, "main") }
func (f *closeFixture) merge(n int64, head string) { f.event(n, "closed", "merged", head, "main") }

func (f *closeFixture) want(state, why string) {
	f.t.Helper()
	d, err := f.st.RequestByID(f.req)
	if err != nil {
		f.t.Fatal(err)
	}
	if d.Request.State != state {
		f.t.Fatalf("%s: state %s, want %s", why, d.Request.State, state)
	}
}

func (f *closeFixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.st.db.Exec(q, args...); err != nil {
		f.t.Fatal(err)
	}
}

func TestRequestClosesWhenTheMergeComesLast(t *testing.T) {
	f := newCloseFixture(t)
	f.pkg("feat/a", "")
	f.open(7, "feat/a")
	f.set(0, "met")
	f.set(1, "waived")
	f.want("open", "not merged yet")
	f.merge(7, "feat/a")
	f.want("done", "criteria first, then the merge")

	d, _ := f.st.RequestByID(f.req)
	if d.Request.DoneAt == "" {
		t.Fatal("no done_at")
	}
	last := d.Activity[0]
	for _, a := range d.Activity {
		if a.Kind == "request.done" {
			last = a
		}
	}
	if last.Kind != "request.done" || last.Person != autoClosePerson || !strings.Contains(last.Data, "1 met, 1 waived") || !strings.Contains(last.Data, "PR #7 merged into main") {
		t.Fatalf("activity: %+v", last)
	}
	// The same merge delivered again changes nothing.
	f.merge(7, "feat/a")
	n := 0
	for _, k := range activityKinds(t, f.st, f.req) {
		if strings.HasPrefix(k, "request.done") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("closed %d times", n)
	}
}

func TestRequestClosesWhenTheLastCriterionComesAfterTheMerge(t *testing.T) {
	f := newCloseFixture(t)
	f.pkg("feat/a", "")
	f.open(7, "feat/a")
	f.set(0, "met")
	f.merge(7, "feat/a")
	f.want("open", "one criterion still open")
	f.set(1, "met")
	f.want("done", "merge first, then the criterion")
	// A repeat after a timeout is still answered as saved (REQ-690).
	f.set(1, "met")
	if err := f.st.SetCriterionState(f.acs[1], "met", requestdomain.Evidence{Kind: "test", Ref: "other", Person: "robin"}); err == nil {
		t.Fatal("another proof on a closed request was taken")
	}
}

func TestRequestStaysOpenWithoutAMetCriterion(t *testing.T) {
	f := newCloseFixture(t)
	f.pkg("feat/a", "")
	f.open(7, "feat/a")
	f.set(0, "waived")
	f.set(1, "waived")
	f.merge(7, "feat/a")
	f.want("open", "only waived")
}

func TestRequestStaysOpenWithoutItsPullRequest(t *testing.T) {
	f := newCloseFixture(t)
	f.settle()
	f.open(7, "feat/other")
	f.merge(7, "feat/other")
	f.want("open", "a request without a package")

	o := newCloseFixture(t)
	o.pkg("feat/a", requestdomain.RoleOptional)
	o.settle()
	o.open(7, "feat/a")
	o.merge(7, "feat/a")
	o.want("open", "only carried along")
}

func TestRequestWithSeveralPullRequestsWaitsForAllOfThem(t *testing.T) {
	f := newCloseFixture(t)
	f.pkg("feat/a", "")
	f.pkg("feat/b", "")
	f.settle()
	f.open(7, "feat/a")
	f.merge(7, "feat/a")
	f.want("open", "a second package has no pull request yet")
	f.open(8, "feat/b")
	f.want("open", "the second pull request is open")
	f.merge(8, "feat/b")
	f.want("done", "both merged")
}

func TestAClosedPullRequestHoldsUntilALaterOneMerges(t *testing.T) {
	f := newCloseFixture(t)
	f.pkg("feat/a", "")
	f.pkg("feat/b", "")
	f.open(7, "feat/a")
	f.open(8, "feat/b")
	f.settle()
	f.merge(7, "feat/a")
	f.event(8, "closed", "closed", "feat/b", "main")
	f.recheck()
	f.want("open", "part of the work was thrown away")
	f.pkg("feat/c", "")
	f.open(9, "feat/c")
	f.merge(9, "feat/c")
	f.want("done", "the later attempt merged")
}

// recheck asks the rule again without changing anything about the request.
func (f *closeFixture) recheck() {
	t := f.t
	t.Helper()
	tx, err := f.st.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := closeSettledRequestTx(tx, f.req, now()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestAPackageThatIsClosedOrLetsGoNoLongerHolds(t *testing.T) {
	for _, how := range []string{"close", "remove"} {
		f := newCloseFixture(t)
		umbrella := f.pkg("pkg/all", "")
		f.pkg("feat/a", "")
		f.open(7, "feat/a")
		f.settle()
		f.merge(7, "feat/a")
		f.want("open", "the umbrella package is open")
		if how == "close" {
			closed := requestdomain.PackageClosed
			if _, err := f.st.UpdatePackage(umbrella, requestdomain.PackagePatch{State: &closed}); err != nil {
				t.Fatal(err)
			}
		} else if _, err := f.st.RemovePackageRequest(umbrella, f.req, "erledigt", "robin"); err != nil {
			t.Fatal(err)
		}
		f.want("done", how)
	}
}

func TestAMergeIntoAWorkBranchCountsOnlyWhenThatBranchLands(t *testing.T) {
	f := newCloseFixture(t)
	f.pkg("feat/a", "")
	f.open(20, "pkg/all")
	f.event(7, "opened", "open", "feat/a", "pkg/all")
	f.settle()
	f.event(7, "closed", "merged", "feat/a", "pkg/all")
	f.want("open", "merged into a branch with an open pull request")
	f.merge(20, "pkg/all")
	f.want("done", "the branch landed")

	// A branch that lives on, without a pull request of its own, is a landing.
	g := newCloseFixture(t)
	g.pkg("feat/a", "")
	g.settle()
	g.event(7, "opened", "open", "feat/a", "dev")
	g.event(7, "closed", "merged", "feat/a", "dev")
	g.want("done", "merged into dev")
}

func TestLiveWorkOnAnotherBranchHoldsTheRequest(t *testing.T) {
	start := func(f *closeFixture, branch, anchorBranch string) int64 {
		sess := autoSession(f.t, f.st, "s-"+branch, prProject, branch)
		var a *gitanchor.Anchor
		if anchorBranch != "" {
			a = anchorAt(commitA, anchorBranch)
		}
		w, _, err := f.st.StartRequestWork(f.req, sess, "primary", "robin", a)
		if err != nil {
			f.t.Fatal(err)
		}
		return w.ID
	}
	f := newCloseFixture(t)
	f.pkg("feat/a", "")
	work := start(f, "feat/b", "")
	f.open(7, "feat/a")
	f.settle()
	f.merge(7, "feat/a")
	f.want("open", "a session works on feat/b")
	if _, err := f.st.FinishRequestWork(work, "completed", "fertig", "robin"); err != nil {
		t.Fatal(err)
	}
	f.want("done", "the work ended")

	// Work left active on the merged branch, by its anchor, holds nothing.
	g := newCloseFixture(t)
	g.pkg("feat/a", "")
	start(g, "start-branch", "feat/a")
	g.open(7, "feat/a")
	g.settle()
	g.merge(7, "feat/a")
	g.want("done", "work on the merged branch")

	// A session that went silent does not hold it for ever.
	h := newCloseFixture(t)
	h.pkg("feat/a", "")
	start(h, "feat/b", "")
	h.exec(`UPDATE sessions SET last_seen_at='2026-01-01T00:00:00Z'`)
	h.open(7, "feat/a")
	h.settle()
	h.merge(7, "feat/a")
	h.want("done", "the session is gone")
}

func TestAReopenedRequestWaitsForALaterMerge(t *testing.T) {
	f := newCloseFixture(t)
	f.pkg("feat/a", "")
	f.open(7, "feat/a")
	f.settle()
	f.merge(7, "feat/a")
	f.want("done", "closed by the rule")
	f.exec(`UPDATE git_pull_requests SET forge_merged_at='2025-12-31T00:00:00Z'`)
	if err := f.st.ReopenCriterion(f.acs[1], "hält nicht", "robin", nil); err != nil {
		t.Fatal(err)
	}
	f.want("open", "reopened")
	f.set(1, "met")
	f.want("open", "met again, but only the old merge is there")
	f.pkg("fix/a", "")
	f.open(8, "fix/a")
	f.exec(`UPDATE request_activity SET created_at='2026-01-01T00:00:00Z' WHERE kind LIKE '%.reopened'`)
	f.merge(8, "fix/a")
	f.want("done", "a later merge")
}

func TestCatchingUpOnAnOldMergeClosesNothing(t *testing.T) {
	f := newCloseFixture(t)
	f.pkg("feat/a", "")
	f.open(7, "feat/a")
	f.settle()
	f.event(7, "sync", "merged", "feat/a", "main")
	f.want("open", "history starts nothing")
}

// A member may bind packages and meet criteria, but not complete a request of
// somebody else: an old merge must not become the way around that.
func TestAMergeBoundAfterwardsClosesNothing(t *testing.T) {
	bind := func(f *closeFixture, id int64, pr int64) {
		f.t.Helper()
		if _, err := f.st.UpdatePackage(id, requestdomain.PackagePatch{PR: &pr}); err != nil {
			f.t.Fatal(err)
		}
	}
	past := func(f *closeFixture) { f.exec(`UPDATE git_pull_requests SET forge_merged_at='2026-01-01T00:00:00Z'`) }

	f := newCloseFixture(t)
	f.open(7, "feat/old")
	f.merge(7, "feat/old")
	past(f)
	f.exec(`UPDATE work_packages SET pr=NULL`)
	id := f.pkg("feat/old", "")
	bind(f, id, 7)
	f.settle()
	f.want("open", "added after the merge")

	g := newCloseFixture(t)
	g.open(7, "feat/old")
	g.merge(7, "feat/old")
	g.exec(`UPDATE work_packages SET pr=NULL`)
	id = g.pkg("feat/mine", "")
	g.exec(`UPDATE work_package_requests SET added_at='2025-01-01T00:00:00Z'`)
	bind(g, id, 7)
	g.settle()
	g.want("open", "the pull request of another branch")

	h := newCloseFixture(t)
	id = h.pkg("feat/a", requestdomain.RoleOptional)
	h.open(7, "feat/a")
	h.merge(7, "feat/a")
	past(h)
	h.exec(`UPDATE work_package_requests SET added_at='2025-01-01T00:00:00Z'`)
	h.exec(`UPDATE work_packages SET state='open'`)
	if _, err := h.st.AddPackageRequests(id, []requestdomain.PackageMember{{RequestID: h.req, Role: requestdomain.RolePflicht}}, "", "robin"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.want("open", "made required after the merge")
}

// A merge the server hears of late is as old as GitHub says it is.
func TestAnOldMergeCaughtUpOnAfterTheBindingClosesNothing(t *testing.T) {
	for _, at := range []string{"2026-01-01T00:00:00Z", "unknown"} {
		f := newCloseFixture(t)
		f.pkg("feat/old", "")
		f.set(0, "met")
		f.mergedAt = at
		f.event(7, "sync", "merged", "feat/old", "main")
		f.set(1, "met")
		f.want("open", "merged "+at)
		var bound int
		if err := f.st.db.QueryRow(`SELECT COUNT(*) FROM work_packages WHERE pr=7`).Scan(&bound); err != nil || bound != 1 {
			t.Fatalf("the package is not bound to the old merge: %d %v", bound, err)
		}
	}
	f := newCloseFixture(t)
	f.pkg("feat/a", "")
	f.set(0, "met")
	f.event(7, "sync", "merged", "feat/a", "main")
	f.set(1, "met")
	f.want("done", "a merge after the binding, heard of late")
}
