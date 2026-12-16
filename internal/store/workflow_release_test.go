package store

import (
	"strconv"
	"testing"
)

// REQ-881, AC-881.6: which merges count as a release promotion or a back-merge.
// The first four are the real ones from production.
func TestIsReleasePromotionByBranchAndTitle(t *testing.T) {
	for _, c := range []struct {
		head, base, title string
		want              bool
	}{
		{"release/0.1.0", "main", "chore(release): 0.1.0", true},                                        // #366
		{"release/0.1.1", "main", "Release 0.1.1", true},                                                // #373
		{"chore/main-into-dev", "dev", "Merge main into dev", true},                                     // #371
		{"chore/backmerge-0.1.1", "dev", "chore(release): merge main back into dev after v0.1.1", true}, // #374
		{"main", "dev", "Sync", true},
		{"feat/x", "dev", "chore(release): bump version", true},
		{"feat/x", "dev", "Merge main into dev", true},
		{"feat/x", "dev", "merge main back into dev", true},
		{"feat/x", "dev", "chore: back-merge of main", true},
		{"fix/back-merge-handling", "dev", "fix(web): back-merge page", false},
		{"feat/release-notes", "dev", "feat: release notes page", false},
		{"feat/a", "dev", "fix: handle a merge main into dev in the git tool", false},
		{"feat/a", "main", "feat: a", false},
		{"hotfix/1", "release/0.1", "fix: hotfix", false},
		{"", "main", "", false},
	} {
		if got := IsReleasePromotion(c.head, c.base, c.title); got != c.want {
			t.Errorf("IsReleasePromotion(%q, %q, %q) = %v, want %v", c.head, c.base, c.title, got, c.want)
		}
	}
}

// A release promotion starts only the chronicle; the other workflows are
// written as skipped with the reason, so that the run list shows them.
func TestAReleasePromotionStartsOnlyTheChronicle(t *testing.T) {
	st := prFixture(t)
	mustTrigger(t, st, WorkflowTrigger{Project: prProject, Workflow: "ghosttree/chronicle@v1", EventKind: EventPRMerged, Branch: "*"})
	mustTrigger(t, st, WorkflowTrigger{Project: prProject, Workflow: "ghosttree/echo", EventKind: EventPRMerged, Branch: "*"})
	for _, c := range []struct {
		n          int64
		head, base string
		title      string
		skipped    bool
	}{
		{1, "feat/a", "main", "feat: a", false},
		{2, "release/0.1.1", "main", "Release 0.1.1", true},
		{3, "chore/main-into-dev", "dev", "Merge main into dev", true},
		{4, "chore/backmerge-0.1.1", "dev", "chore(release): merge main back into dev after v0.1.1", true},
		{5, "feat/b", "dev", "feat: b", false},
	} {
		ch := prEvent(c.n, "closed", "merged", c.head)
		ch.Base, ch.Title = c.base, c.title
		if _, err := st.RecordPullRequest(ch); err != nil {
			t.Fatal(err)
		}
		wantQueued, wantSkipped := 2, 0
		if c.skipped {
			wantQueued, wantSkipped = 1, 1
		}
		if rep := mustDispatch(t, st); rep.Queued != wantQueued || rep.Skipped != wantSkipped {
			t.Fatalf("#%d (%s -> %s): %+v, want %d queued and %d skipped", c.n, c.head, c.base, rep, wantQueued, wantSkipped)
		}
		for _, r := range runsOf(t, st, prProject, WorkflowRunFilter{SubjectKind: "pr", SubjectID: strconv.FormatInt(c.n, 10)}) {
			isChronicle := r.Workflow == "ghosttree/chronicle@v1"
			switch {
			case isChronicle && r.State != RunQueued:
				t.Errorf("#%d: the chronicle is %s (%s)", c.n, r.State, r.Reason)
			case !isChronicle && c.skipped && (r.State != RunSkipped || r.Reason != SkipRelease):
				t.Errorf("#%d: %s is %s (%q), want skipped with %q", c.n, r.Workflow, r.State, r.Reason, SkipRelease)
			case !isChronicle && !c.skipped && r.State != RunQueued:
				t.Errorf("#%d: %s is %s (%q)", c.n, r.Workflow, r.State, r.Reason)
			}
		}
	}
}

// Skipped release runs are no started runs: they do not use up the hourly cap
// of the trigger, and a person can start the workflow by hand all the same.
func TestReleaseSkipsDoNotCountAgainstTheHourlyCap(t *testing.T) {
	old := WorkflowTriggerHourlyCap
	WorkflowTriggerHourlyCap = 2
	defer func() { WorkflowTriggerHourlyCap = old }()
	st := prFixture(t)
	mustTrigger(t, st, WorkflowTrigger{Project: prProject, Workflow: "ghosttree/echo", EventKind: EventPRMerged, Branch: "*"})
	for n := int64(1); n <= 4; n++ {
		ch := prEvent(n, "closed", "merged", "release/0."+strconv.FormatInt(n, 10))
		if _, err := st.RecordPullRequest(ch); err != nil {
			t.Fatal(err)
		}
	}
	if rep := mustDispatch(t, st); rep.Skipped != 4 || rep.Queued != 0 {
		t.Fatalf("four release merges: %+v", rep)
	}
	ch := prEvent(9, "closed", "merged", "feat/z")
	if _, err := st.RecordPullRequest(ch); err != nil {
		t.Fatal(err)
	}
	if rep := mustDispatch(t, st); rep.Queued != 1 {
		t.Fatalf("an ordinary merge after four skipped release merges: %+v", rep)
	}
}
