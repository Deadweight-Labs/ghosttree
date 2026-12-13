package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

const gateDiff = `diff --git a/internal/gate/gate.go b/internal/gate/gate.go
new file mode 100644
--- /dev/null
+++ b/internal/gate/gate.go
@@ -0,0 +1,3 @@
+func Gate() bool {
+	return true
+}
`

// REQ-838, end to end through the server's own resolver and the page: the
// review of a pull request by hand (and as a dry run, which stores nothing), the
// merge line "blocked by ghosttree" with the open criterion, the override of an
// owner with a reason, and the pending state at a new commit.
func TestThePullPageShowsTheGateAndAnOwnerOverridesItWithAReason(t *testing.T) {
	e := e3Web(t)
	e.fromTemplate(t, "pr-review")
	res := workflow.NewDefResolver(e.St)
	res.PRDiff = func(context.Context, string, int64) (string, error) { return gateDiff, nil }
	e.engine.Resolver = res

	d, err := e.St.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "Gate einbauen", Scope: scope.Axes{Project: shellProject}, Person: "alice"},
		Criteria: []string{"Das Tor liefert true", "Das Tor wird protokolliert"}, AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	req := d.Request.ID
	if _, err := e.St.CreatePackage(requestdomain.PackageInput{Project: shellProject, Branch: "feat/gate-50", Members: []requestdomain.PackageMember{{RequestID: req}}}); err != nil {
		t.Fatal(err)
	}
	head := strings.Repeat("a1", 20)
	if _, err := e.St.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: shellProject, HeadRemote: shellProject, Number: 50, Action: "opened",
		Title: "feat: gate", Head: "feat/gate-50", Base: "main", DefaultBranch: "main", HeadSHA: head, HeadAt: time.Now().UTC().Format(time.RFC3339), State: "open"}); err != nil {
		t.Fatal(err)
	}
	e.provider.answer = func(system, user string) string {
		if !strings.Contains(system, "review the state of a pull request") {
			return "{}"
		}
		return fmt.Sprintf(`{"criteria":[{"ref":"AC-%d.1","verdict":"proven","where":"x","quote":"func Gate() bool {","note":"da"},{"ref":"AC-%d.2","verdict":"open","note":"fehlt"}]}`, req, req)
	}
	pullURL := e.Base + "/ui/x/shell/pulls/50"

	// Before any review the line has no word about it.
	_, page := fetchPage(t, e.Owner, pullURL)
	mustNotContain(t, "pull page before a review", page, "Blocked by ghosttree", "Released by ghosttree", `action="/ui/pulls/override"`)

	// The workflow page offers the open pull request for a run by hand.
	_, wfPage := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/workflows/pr-review")
	mustContain(t, "run by hand", wfPage, `action="/ui/workflows/run"`, "#50 feat: gate")

	start := func(dry bool) store.WorkflowRun {
		t.Helper()
		form := url.Values{"project": {shellProject}, "name": {"pr-review"}, "pr": {"50"}}
		if dry {
			form.Set("dry_run", "1")
		}
		if r := postForm(t, e.shellEnv, e.Owner, "/ui/workflows/run", form); r.StatusCode != http.StatusSeeOther {
			t.Fatalf("start: %d", r.StatusCode)
		}
		e.tick(t)
		return e.lastRunOf(t, "pr-review")
	}
	run := start(false)
	if run.State != store.RunDone || !strings.Contains(run.Result, "2 criteria: 1 proven, 1 open, 0 contradicted; blocks the merge (1)") || !strings.Contains(run.Result, "no GitHub App") {
		t.Fatalf("run: %+v", run)
	}
	// The criteria are untouched.
	if got, _ := e.St.RequestByID(req); got.Criteria[0].State != "open" || got.Criteria[1].State != "open" {
		t.Fatalf("a review met a criterion: %+v", got.Criteria)
	}

	// The page of the run says what was found, the page of the pull request what holds the merge.
	_, runPage := fetchPage(t, e.Owner, fmt.Sprintf("%s/ui/x/shell/workflows/runs/%d", e.Base, run.ID))
	mustContain(t, "run page", runPage, "Review of the pull request", "Blocks the merge", fmt.Sprintf("AC-%d.1", req), "internal/gate/gate.go", "not shown on GitHub")
	_, page = fetchPage(t, e.Owner, pullURL)
	mustContain(t, "blocked pull page", page, "Blocked by ghosttree: 1 criterion open", fmt.Sprintf("AC-%d.2", req), "Das Tor wird protokolliert", `action="/ui/pulls/override"`, "Release anyway")
	mustNotContain(t, "blocked pull page", page, "Das Tor liefert true")
	// Only an owner is offered the override, and only an owner may use it.
	_, memberPage := fetchPage(t, e.Member, pullURL)
	mustContain(t, "member's pull page", memberPage, "Blocked by ghosttree: 1 criterion open")
	mustNotContain(t, "member's pull page", memberPage, `action="/ui/pulls/override"`)
	// The form carries what the page showed.
	mustContain(t, "override form", page, `name="head" value="`+head+`"`, `name="review" value="`)
	g0, _ := e.St.PRGateFor(shellProject, 50)
	override := func(c *http.Client, reason string) *http.Response {
		return postForm(t, e.shellEnv, c, "/ui/pulls/override", url.Values{"project": {shellProject}, "pr": {"50"}, "reason": {reason},
			"head": {head}, "review": {fmt.Sprint(g0.Review.Rev)}})
	}
	if r := override(e.Member, "Ein ausreichend langer Grund"); r.StatusCode == http.StatusSeeOther {
		t.Fatalf("a member overrode the gate: %d", r.StatusCode)
	}
	if g, _ := e.St.PRGateFor(shellProject, 50); g.State != store.GateBlocked {
		t.Fatalf("gate after a member's try: %+v", g)
	}

	// A dry run stores nothing and moves nothing.
	dry := start(true)
	if !dry.DryRun || dry.State != store.RunDone {
		t.Fatalf("dry run: %+v", dry)
	}
	if all, _ := e.St.PRReviewsOf(shellProject, 50); len(all) != 1 {
		t.Fatalf("a dry run stored a review: %+v", all)
	}

	// The override: refused without a reason, then given with one.
	if r := override(e.Owner, "kurz"); r.StatusCode != http.StatusSeeOther || !strings.Contains(r.Header.Get("Location"), "gate=refused") {
		t.Fatalf("a short reason: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	// A form of a page that was read before a push names another commit: refused.
	if r := postForm(t, e.shellEnv, e.Owner, "/ui/pulls/override", url.Values{"project": {shellProject}, "pr": {"50"}, "head": {strings.Repeat("c3", 20)},
		"review": {fmt.Sprint(g0.Review.Rev)}, "reason": {"Ein ausreichend langer Grund"}}); !strings.Contains(r.Header.Get("Location"), "gate=refused") {
		t.Fatalf("a stale form: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	if g, _ := e.St.PRGateFor(shellProject, 50); g.State != store.GateBlocked {
		t.Fatalf("a stale form released the gate: %+v", g)
	}
	if r := override(e.Owner, "Hotfix, das Kriterium kommt im naechsten PR"); r.StatusCode != http.StatusSeeOther || strings.Contains(r.Header.Get("Location"), "refused") {
		t.Fatalf("override: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	_, page = fetchPage(t, e.Owner, pullURL)
	mustContain(t, "overridden pull page", page, "Released by an owner", "Overridden by", "Hotfix, das Kriterium kommt im naechsten PR")
	mustNotContain(t, "overridden pull page", page, `action="/ui/pulls/override"`)
	_, issue := fetchPage(t, e.Owner, fmt.Sprintf("%s/ui/x/shell/issues/%d", e.Base, req))
	mustContain(t, "issue history", issue, "released a pull request that ghosttree blocked", "Hotfix, das Kriterium kommt im naechsten PR")

	// A new commit needs a new decision: the line says the review is pending again.
	if _, err := e.St.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: shellProject, HeadRemote: shellProject, Number: 50, Action: "synchronize",
		Title: "feat: gate", Head: "feat/gate-50", Base: "main", DefaultBranch: "main", HeadSHA: strings.Repeat("b2", 20), HeadAt: time.Now().Add(time.Minute).UTC().Format(time.RFC3339), State: "open"}); err != nil {
		t.Fatal(err)
	}
	_, page = fetchPage(t, e.Owner, pullURL)
	mustContain(t, "pull page at a new commit", page, "ghosttree is reviewing", `action="/ui/pulls/override"`, `name="review" value="0"`, `name="head" value="`+strings.Repeat("b2", 20)+`"`)
	mustNotContain(t, "pull page at a new commit", page, "Released by an owner")
}
