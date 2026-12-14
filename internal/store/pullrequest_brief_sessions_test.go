package store

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// REQ-601 AC-13: das Wissen eines PRs umfasst auch das, was die Sessions des PRs
// abgelegt haben, auch ein Sub-Agent in eigenem Worktree unter anderem Branchnamen.
func TestPullBriefHoldsTheKnowledgeOfTheSessionsOfThePullRequest(t *testing.T) {
	st := prFixture(t)
	if _, err := st.RecordPullRequest(prEvent(7, "opened", "open", "feat/a")); err != nil {
		t.Fatal(err)
	}
	// Eine Session in einem Worktree mit eigenem Branchnamen hat einen Commit des PRs.
	sid, err := st.UpsertSession(Session{Harness: "claude-code", ExternalID: "sub-1", Scope: scope.Axes{Project: prProject, Branch: "worktree-agent-x"}})
	if err != nil {
		t.Fatal(err)
	}
	const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := st.db.Exec(`INSERT INTO git_pr_commits(project,pr,sha,recorded_at) VALUES(?,?,?,?)`, prProject, 7, sha, now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO session_commits(session_id,project,sha,source,recorded_at) VALUES(?,?,?,?,?)`, sid, prProject, sha, "observed", now()); err != nil {
		t.Fatal(err)
	}
	mk := func(project, branch, ref, title string) int64 {
		t.Helper()
		id, err := st.InsertKnowledge(Knowledge{Type: "note", Title: title, Body: "x", Person: "robin", SessionRef: ref, Harness: "claude-code",
			Scope: scope.Axes{Project: project, Branch: branch}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Eine Session, die nur über ein Zeitfenster (weak) am PR hängt, trägt kein Wissen ein.
	wid, err := st.UpsertSession(Session{Harness: "claude-code", ExternalID: "weak-1", Scope: scope.Axes{Project: prProject, Branch: "elsewhere"}})
	if err != nil {
		t.Fatal(err)
	}
	const sha2 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if _, err := st.db.Exec(`INSERT INTO git_pr_commits(project,pr,sha,recorded_at) VALUES(?,?,?,?)`, prProject, 7, sha2, now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO session_commits(session_id,project,sha,source,recorded_at,weak) VALUES(?,?,?,?,?,1)`, wid, prProject, sha2, "matched", now()); err != nil {
		t.Fatal(err)
	}
	mk(prProject, "elsewhere", "weak-1", "von der schwachen Session")
	viaSession := mk(prProject, "worktree-agent-x", "sub-1", "vom Sub-Agenten")
	onBranch := mk(prProject, "feat/a", "", "auf dem Branch")
	mk(prProject, "worktree-agent-y", "other-session", "fremde Session")
	mk("github.com/deadweight-labs/other", "worktree-agent-x", "sub-1", "anderes Projekt")

	b, err := st.PullRequestBriefOf(prProject, 7)
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, k := range b.Knowledge {
		got = append(got, k.ID)
	}
	if len(got) != 2 || got[0] != viaSession || got[1] != onBranch {
		t.Fatalf("knowledge of the PR: %v, want [%d %d]", got, viaSession, onBranch)
	}
	// Ein zweiter PR mit demselben Branchnamen erbt das Wissen des Branches nicht.
	if _, err := st.RecordPullRequest(prEvent(8, "opened", "open", "feat/a")); err != nil {
		t.Fatal(err)
	}
	b8, _ := st.PullRequestBriefOf(prProject, 8)
	if len(b8.Knowledge) != 0 {
		t.Fatalf("a reused branch name carried knowledge over: %+v", b8.Knowledge)
	}
}
