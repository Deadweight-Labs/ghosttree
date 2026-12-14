package web

import (
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func TestOnlyAKeywordMentionMakesAPullPillAndNumbersMatchExactly(t *testing.T) {
	for text, want := range map[string][]int64{
		"Closes REQ-8":                       {8},
		"fixes REQ-8, REQ-9 and REQ-10":      {8, 9, 10},
		"Lastenheft REQ-80":                  {80},
		"see REQ-8 for background":           nil,
		"it is related to (REQ-8)":           nil,
		"Refs: REQ-5\nsome text about REQ-6": {5},
	} {
		got := store.MentionedRequests(text)
		if len(got) != len(want) {
			t.Errorf("%q: got %v, want %v", text, got, want)
			continue
		}
		for _, id := range want {
			if !got[id] {
				t.Errorf("%q: got %v, want %v", text, got, want)
			}
		}
	}
}

func TestPassingMentionGivesNoPillAndThePageRegressionsAreBack(t *testing.T) {
	e, _ := pullsEnv(t)
	req := rqMake(t, e.St, rqSpec{Title: "Mentioned issue", Criteria: []string{"one", "two"}})
	id := strconv.FormatInt(req.Request.ID, 10)
	record := func(n int64, title, head string) {
		t.Helper()
		if res, err := e.St.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: shellProject, HeadRemote: shellProject, Number: n, Action: "opened",
			Title: title, Head: head, Base: "main", State: "open", Author: "alice-gh"}); err != nil || !res.Applied {
			t.Fatalf("record: %+v %v", res, err)
		}
	}
	record(40, "chore: unrelated, but see REQ-"+id, "feat/passing")
	if _, err := e.St.CreatePackage(requestdomain.PackageInput{Project: shellProject, Branch: "feat/m", Name: "Mentioned", PR: 41, Person: "alice",
		Members: []requestdomain.PackageMember{{RequestID: req.Request.ID, Role: requestdomain.RolePflicht}}}); err != nil {
		t.Fatal(err)
	}
	record(41, "feat: package pull request", "feat/m")
	_, page := fetchPage(t, e.Member, e.Base+"/ui/x/shell/issues/"+id)
	aside := asideOf(t, page)
	dev := sideGroupOf(aside, "development")
	mustContain(t, "development", dev, "/pulls/41")
	mustNotContain(t, "development", dev, "/pulls/40")
	// The package comes with its progress bar.
	mustContain(t, "package group", sideGroupOf(aside, "package"), `class="prog"`, "0/2")

	// The package page links its own entry and names the pull request on GitHub; the pull
	// request page shows no author under Assignees.
	pk, err := e.St.PackageForPR(shellProject, 41)
	if err != nil {
		t.Fatal(err)
	}
	pid := strconv.FormatInt(pk.ID, 10)
	_, pkg := fetchPage(t, e.Member, e.Base+"/ui/x/shell/packages/"+pid)
	pg := asideOf(t, pkg)
	mustContain(t, "package group", sideGroupOf(pg, "package"), `href="/ui/x/shell/packages/`+pid+`"`)
	mustContain(t, "development", sideGroupOf(pg, "development"), `href="https://github.com/x/shell/pull/41"`, "On GitHub")
	_, pr := fetchPage(t, e.Member, e.Base+"/ui/x/shell/pulls/41")
	if g := sideGroupOf(asideOf(t, pr), "assignees"); strings.Contains(g, "alice-gh") {
		t.Errorf("the author stands under Assignees: %q", g)
	}
	// A guest does not get a line about checks the page cannot tell.
	_, guest := fetchPage(t, e.Guest, e.Base+"/ui/x/shell/pulls/12")
	mustNotContain(t, "guest pull page", guest, `class="pstat"`)
}

func TestTheSideOfAPainLeavesOutFeaturesOfRequestsTheViewerMayNotRead(t *testing.T) {
	e, _ := pullsEnv(t)
	hidden := rqMake(t, e.St, rqSpec{Title: "Secret request", Project: shellHiddenProject, Criteria: []string{"one"}})
	pa := e.St.Access(store.Principal{ID: "person:1", Label: "alice", TokenKind: store.WebSessionKind})
	name, sum := "Secret feature", "s"
	f, err := pa.CreateFeature(store.CreateFeatureInput{Project: shellProject, Content: feature.Patch{Name: &name, Summary: &sum}, Actor: feature.Actor{AccountID: 1, Person: "alice"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.St.DB().Exec(`INSERT INTO feature_links(feature_id,kind,ref_id,rel,added_at) VALUES(?,?,?,?,?)`, f.ID, "request", hidden.Request.ID, "affects", "2026-12-13T10:00:00Z"); err != nil {
		t.Fatal(err)
	}
	a := &app{store: e.St}
	member := e.St.Access(store.Principal{ID: "person:2", Label: "anna", TokenKind: store.WebSessionKind})
	if a.requestReadable(member, hidden.Request.ID) {
		t.Skip("the member reads the request in this fixture")
	}
	_, feats, _ := a.requestsSide(nil, langEN, member, shellProject, "/ui/x/shell", []int64{hidden.Request.ID}, nil)
	if len(feats) != 0 {
		t.Errorf("the features of a request the member cannot read show: %+v", feats)
	}
}
