package web

import (
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/actor"
	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	"github.com/Deadweight-Labs/ghosttree/internal/pain"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// asideOf is the column of facts of a page.
func asideOf(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, `<aside class="side"`)
	if i < 0 {
		t.Fatal("the page has no column of facts")
	}
	j := strings.Index(page[i:], `</aside>`)
	if j < 0 {
		t.Fatal("the column of facts is not closed")
	}
	return page[i : i+j]
}

// sideGroupOf is the text of one group of the column ("" when the group is not there).
func sideGroupOf(aside, key string) string {
	marker := `id="side-` + key + `"`
	if key == "labels" && !strings.Contains(aside, marker) {
		marker = `id="labels"`
	}
	i := strings.Index(aside, marker)
	if i < 0 {
		return ""
	}
	rest := aside[i:]
	if j := strings.Index(rest[len(marker):], `class="sblk`); j >= 0 {
		rest = rest[:len(marker)+j]
	}
	return rest
}

var factKeys = []string{"assignees", "labels", "package", "features", "development"}

// mustFollowTheOrder says the five groups stand in the fixed order and the group of
// the subscription is not there (nothing is subscribed yet).
func mustFollowTheOrder(t *testing.T, what, page string) string {
	t.Helper()
	aside := asideOf(t, page)
	last := -1
	for _, k := range factKeys {
		g := sideGroupOf(aside, k)
		if g == "" {
			t.Errorf("%s: the group %q is missing", what, k)
			continue
		}
		at := strings.Index(aside, g)
		if at < last {
			t.Errorf("%s: the group %q stands out of order", what, k)
		}
		last = at
	}
	// The subscription is the switch, last: it says "Not subscribed" until somebody subscribes (REQ-836).
	if g := sideGroupOf(aside, "watch"); g != "" && (!strings.Contains(g, "Not subscribed") || strings.Index(aside, g) < last) {
		t.Errorf("%s: the subscription is not the last group or not off: %q", what, g)
	}
	return aside
}

func TestEveryDetailPageShowsTheSameGroupsInTheSameOrderWithAnEmptyWord(t *testing.T) {
	e, pa := pullsEnv(t)
	req := rqMake(t, e.St, rqSpec{Title: "Alone", Criteria: []string{"one"}})
	if _, err := pa.CreateIdea(store.CreateIdeaInput{Project: shellProject, Title: "Lonely idea", Body: "text", Actor: idea.Actor{AccountID: 1, Person: "alice"}}); err != nil {
		t.Fatal(err)
	}
	pd, err := pa.CreatePain(store.CreatePainInput{Project: shellProject, Title: "Lonely pain", Actor: pain.Actor{AccountID: 1, Person: "alice"}})
	if err != nil {
		t.Fatal(err)
	}
	pk, err := e.St.CreatePackage(requestdomain.PackageInput{Project: shellProject, Branch: "feat/empty", Name: "Empty package", Person: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	empty := map[string][]string{
		"issue":   {"package", "features", "development"},
		"idea":    {"package", "features", "development"},
		"pain":    {"labels", "package", "features", "development"},
		"package": {"labels", "features"},
		"pull":    {"labels", "package", "features"},
	}
	pages := map[string]string{
		"issue":   "/ui/x/shell/issues/" + strconv.FormatInt(req.Request.ID, 10),
		"idea":    "/ui/x/shell/ideas/1",
		"pain":    "/ui/x/shell/pains/" + strconv.FormatInt(pd.Pain.ID, 10),
		"package": "/ui/x/shell/packages/" + strconv.FormatInt(pk.ID, 10),
		"pull":    "/ui/x/shell/pulls/13",
	}
	for kind, path := range pages {
		code, page := fetchPage(t, e.Member, e.Base+path)
		if code != 200 {
			t.Fatalf("%s page = %d", kind, code)
		}
		aside := mustFollowTheOrder(t, kind, page)
		for _, k := range empty[kind] {
			// A member can label an issue, an idea and a pain, so their label group is the editor.
			if g := sideGroupOf(aside, k); !strings.Contains(g, `class="none">None</span>`) {
				t.Errorf("%s: the empty group %q does not say None: %q", kind, k, g)
			}
		}
	}
}

func TestTheIssueNamesItsPackagePullRequestsAndBranchesWithTheirState(t *testing.T) {
	e, pa := pullsEnv(t)
	req := rqMake(t, e.St, rqSpec{Title: "Developed issue", Criteria: []string{"one"}})
	id := strconv.FormatInt(req.Request.ID, 10)
	body := "Closes REQ-" + id + " in the end."
	record := func(project string, n int64, title, head, state string, text *string) {
		t.Helper()
		res, err := e.St.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: n, Action: "opened", Title: title, Head: head, Base: "main", State: state, Author: "alice-gh", Body: text})
		if err != nil || !res.Applied {
			t.Fatalf("record pull %d: %+v %v", n, res, err)
		}
	}
	// The package comes first, as an agent makes it at the start of the branch.
	if _, err := e.St.CreatePackage(requestdomain.PackageInput{Project: shellProject, Branch: "feat/dev", Name: "Developed", PR: 17, Person: "alice",
		Members: []requestdomain.PackageMember{{RequestID: req.Request.ID, Role: requestdomain.RolePflicht}}}); err != nil {
		t.Fatal(err)
	}
	record(shellProject, 17, "feat: the package pull request", "feat/dev", "open", nil)
	record(shellProject, 18, "fix: closes REQ-"+id, "feat/merged", "merged", nil)
	record(shellProject, 19, "chore: a text that names it", "feat/closed", "closed", &body)
	record(shellProject, 20, "chore: closes REQ-"+id+"0, another issue", "feat/other", "open", nil)
	record(shellProject, 22, "x <img src=x onerror=alert(1)> closes REQ-"+id, "feat/xss", "open", nil)
	// A pull request of a project the viewer cannot read never shows, whatever it names.
	record(shellHiddenProject, 21, "SECRET-DEV REQ-"+id, "feat/secret", "open", nil)

	_, page := fetchPage(t, e.Member, e.Base+"/ui/x/shell/issues/"+id)
	dev := sideGroupOf(asideOf(t, page), "development")
	mustContain(t, "development group", dev,
		`class="devp open" href="/ui/x/shell/pulls/17"`, ">#17<", ">Open<",
		`class="devp merged" href="/ui/x/shell/pulls/18"`, ">Merged<",
		`class="devp closed" href="/ui/x/shell/pulls/19"`, ">Closed<")
	mustNotContain(t, "development group", dev, "/pulls/20", "SECRET-DEV", "/pulls/21", "None", "<img")
	mustContain(t, "development group", dev, "&lt;img src=x onerror=alert(1)&gt;")
	mustContain(t, "package group", sideGroupOf(asideOf(t, page), "package"), `href="/ui/x/shell/packages/`, "Developed")

	// A guest reads the pull requests (they are public in the project) but not the
	// name of a branch they may not see, and never the other project's pull request.
	if _, err := e.St.DB().Exec(`UPDATE requests SET branch='feat/dev' WHERE id=?`, req.Request.ID); err != nil {
		t.Fatal(err)
	}
	_, guest := fetchPage(t, e.Guest, e.Base+"/ui/x/shell/issues/"+id)
	gdev := sideGroupOf(asideOf(t, guest), "development")
	mustContain(t, "guest development", gdev, `href="/ui/x/shell/pulls/17"`)
	mustNotContain(t, "guest development", gdev, "feat/dev", "SECRET-DEV", "/pulls/21")
	_ = pa
}

func TestTheLabelGroupKeepsTheEditorForWhoMayLabel(t *testing.T) {
	e, _ := pullsEnv(t)
	req := rqMake(t, e.St, rqSpec{Title: "Label me", Criteria: []string{"one"}})
	path := e.Base + "/ui/x/shell/issues/" + strconv.FormatInt(req.Request.ID, 10)
	_, owner := fetchPage(t, e.Owner, path)
	if g := sideGroupOf(asideOf(t, owner), "labels"); !strings.Contains(g, "Labels") {
		t.Errorf("the owner has no label group: %q", g)
	}
	_, guest := fetchPage(t, e.Guest, path)
	if g := sideGroupOf(asideOf(t, guest), "labels"); !strings.Contains(g, "None") || strings.Contains(g, "<form") {
		t.Errorf("the guest gets %q, want the word None and no form", g)
	}
}

func TestPullStatusLineAndChecksTab(t *testing.T) {
	e, _ := pullsEnv(t)
	base := e.Base + "/ui/x/shell/pulls/12"

	// No state is known for the latest commit yet.
	_, page := fetchPage(t, e.Owner, base)
	line := page[strings.Index(page, `class="pstat"`):]
	line = line[:strings.Index(line, `class="cmt`)]
	mustContain(t, "status line", line, "No checks reported", "1 required criterion still open", `href="https://github.com/x/shell/pull/12"`, "Merge on GitHub", `rel="noopener noreferrer"`)
	if strings.Contains(line, "<button") || strings.Contains(line, "<form") {
		t.Error("the status line carries something that acts on GitHub")
	}
	_, tab := fetchPage(t, e.Owner, base+"?tab=checks")
	mustContain(t, "checks tab", tab, `data-tab="checks"`, "No checks reported for the latest commit.", "bbbbbbb")

	for state, want := range map[string]string{store.CommitCIFailure: "Checks failed", store.CommitCIPending: "Checks are running", store.CommitCISuccess: "All checks passed"} {
		if ok, err := e.St.RecordCommitDetails(store.CommitDetailsChange{InstallationID: 77, Remote: shellProject, SHA: pullShaB, HaveCI: true, CI: state}); err != nil || !ok {
			t.Fatalf("record checks: %v %v", ok, err)
		}
		_, page = fetchPage(t, e.Owner, base)
		mustContain(t, "status line "+state, page[strings.Index(page, `class="pstat"`):], want)
		_, tab = fetchPage(t, e.Owner, base+"?tab=checks")
		mustContain(t, "checks tab "+state, tab, want)
		mustNotContain(t, "checks tab "+state, tab, "No checks reported for the latest commit.")
	}

	// A pull request without commits has nothing to ask; a merged one has nothing to merge.
	_, none := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/pulls/13?tab=checks")
	mustContain(t, "checks tab without commits", none, "No commit known yet.")
	_, merged := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/pulls/13")
	line = merged[strings.Index(merged, `class="pstat"`):]
	line = line[:strings.Index(line, "</div>")]
	mustContain(t, "status line of a merged pull request", line, "Merged")
	mustNotContain(t, "status line of a merged pull request", line, "Merge on GitHub")
}

func TestBotCommentWithHTMLShowsAsMarkdownAndNeverWithItsTags(t *testing.T) {
	e, pa := pullsEnv(t)
	req := rqMake(t, e.St, rqSpec{Title: "Bot talk", Criteria: []string{"one"}})
	id := strconv.FormatInt(req.Request.ID, 10)
	text := "<!-- marker:abc -->\n<b>Summary</b><br>Build <a href=\"https://ci.example/run/1\">run 1</a> passed.\n" +
		"<details>\n<summary>Details</summary>\n\n<table><tr><td>one</td><td>two</td></tr></table>\n\n</details>\n" +
		"<script>alert(1)</script>\n`Vec<T>` stays.\n```\n<div>code stays</div>\n```\n"
	if _, err := pa.AddComment(store.CommentOnRequest, req.Request.ID, text, store.CommentActor{Person: "release-bot[bot]"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pa.AddComment(store.CommentOnRequest, req.Request.ID, "A person writes <b>this</b> as typed.", store.CommentActor{Person: "alice"}); err != nil {
		t.Fatal(err)
	}
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/issues/"+id)
	i := strings.Index(page, "release-bot[bot]")
	if i < 0 {
		t.Fatal("the bot comment is not on the page")
	}
	bot := page[i:]
	if j := strings.Index(bot, "A person writes"); j >= 0 {
		bot = bot[:j]
	}
	// The source for the script (data-md) keeps the <details> lines the script turns into a
	// section; the text a reader sees without it has none.
	kb := strings.Index(bot, `class="kn-body`)
	read := bot[kb+strings.Index(bot[kb:], `"><p>`):]
	for _, tag := range []string{"marker:abc", "&lt;b&gt;", "&lt;br", "&lt;a href", "&lt;table", "&lt;td&gt;", "&lt;script", "&lt;summary", "&lt;details"} {
		if strings.Contains(read, tag) {
			t.Errorf("the bot comment shows %q: %s", tag, read)
		}
	}
	for _, tag := range []string{"marker:abc", "&lt;b&gt;", "&lt;br", "&lt;a href", "&lt;table", "&lt;td&gt;", "&lt;script"} {
		if strings.Contains(bot, tag) {
			t.Errorf("the bot comment shows %q: %s", tag, bot)
		}
	}
	mustContain(t, "bot comment", bot, "Summary", "[run 1](https://ci.example/run/1)", "Vec&lt;T&gt;", "&lt;div&gt;code stays&lt;/div&gt;")
	if strings.Contains(page, "<script>alert(1)") {
		t.Error("a script tag of a comment reaches the page as markup")
	}
	// What a person typed stays as typed.
	mustContain(t, "person comment", page, "A person writes &lt;b&gt;this&lt;/b&gt; as typed.")
}

func TestForeignMarkdownTurnsTagsIntoMarkdownOrDropsThem(t *testing.T) {
	cases := map[string]string{
		"<!-- hidden -->text":                               "text",
		"a<br>b<br/>c":                                      "a\nb\nc",
		`<a href="https://x.dev/p">link</a>`:                "[link](https://x.dev/p)",
		`<a href="javascript:alert(1)">bad</a>`:             "bad",
		`<img src="x.png" alt="logo">`:                      "logo",
		"<b>bold</b> and <i>it</i> and <code>c</code>":      "**bold** and _it_ and `c`",
		"x &lt;b&gt; y &amp; z":                             "x <b> y & z",
		"<https://auto.link/x> List<String>":                "<https://auto.link/x> List<String>",
		"`a<b>c`":                                           "`a<b>c`",
		"<details>\n<summary>S</summary>\nbody\n</details>": "<details>\n<summary>S</summary>\nbody\n</details>",
		"```\n<br>\n```":                                    "```\n<br>\n```",
		"<span onclick=\"x()\">t</span>":                    "t",
	}
	for in, want := range cases {
		if got := foreignMarkdown(in); got != want {
			t.Errorf("foreignMarkdown(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPullBodyFromGitHubShowsWithoutItsTags(t *testing.T) {
	e, _ := pullsEnv(t)
	body := "<!-- template: keep -->\n## Summary\nFixes <b>the thing</b><br>twice.\n"
	if res, err := e.St.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: shellProject, HeadRemote: shellProject, Number: 30, Action: "opened", Title: "chore: tagged text", Head: "feat/tag", Base: "main", State: "open", Author: "dependabot[bot]", Body: &body}); err != nil || !res.Applied {
		t.Fatalf("record: %+v %v", res, err)
	}
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/pulls/30")
	mustContain(t, "pull body", page, "Fixes **the thing**")
	mustNotContain(t, "pull body", page, "template: keep", "&lt;b&gt;", "&lt;br")
	_ = actor.Human
}

// The status row says that the issue only waits to be completed (REQ-928).
func TestTheStatusRowSaysReadyToCompleteAfterTheMerge(t *testing.T) {
	e, _ := pullsEnv(t)
	req := rqMake(t, e.St, rqSpec{Title: "Finished issue", Criteria: []string{"one"}})
	if err := e.St.SetCriterionState(req.Criteria[0].ID, "met", requestdomain.Evidence{Kind: "test", Ref: "TestX", Person: "alice"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.St.CreatePackage(requestdomain.PackageInput{Project: shellProject, Branch: "feat/done", PR: 17, Person: "alice",
		Members: []requestdomain.PackageMember{{RequestID: req.Request.ID}}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ state, note string }{{"open", ""}, {"merged", `<span class="cx-note">Ready to complete: PR #17 is merged</span>`}} {
		res, err := e.St.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: shellProject, HeadRemote: shellProject, Number: 17, Action: "synchronize",
			Title: "Work", Head: "feat/done", Base: "main", State: c.state})
		if err != nil || !res.Applied {
			t.Fatalf("%+v %v", res, err)
		}
		_, page := fetchPage(t, e.Owner, e.Base+rqPath(req.Request.ID, ""))
		if strings.Contains(page, "cx-note") != (c.note != "") || !strings.Contains(page, c.note) {
			t.Fatalf("pull request %s: want the note %q", c.state, c.note)
		}
	}
}
