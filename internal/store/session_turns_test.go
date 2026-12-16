package store

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// REQ-881, AC-881.2: the git events of a session map to pull requests by the
// line of their call: gh pr create and merge, commits a pull request carries
// (a weak claim is no evidence), pushes to the branch of a pull request that
// was open then. Rows without a line and pushes to a branch whose pull request
// was merged before are none.
func TestSessionLinePRsMapsGitEventsByTheirLine(t *testing.T) {
	st := turnsStore(t)
	const p = "github.com/dw/turns"
	sid, err := st.UpsertSession(Session{Harness: "claude-code", ExternalID: "turns-1", Scope: scope.Axes{Project: p}})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	pr := func(n int64, head, state, opened, merged, updated string) {
		exec(`INSERT INTO git_pull_requests(project,number,title,state,head_ref,opened_at,updated_at,merged_at) VALUES(?,?,?,?,?,?,?,?)`, p, n, "t", state, head, opened, updated, merged)
	}
	pr(10, "feat/a", "merged", "2026-12-01T09:00:00Z", "2026-12-01T12:00:00Z", "2026-12-01T12:00:00Z")
	pr(11, "feat/old", "merged", "2026-11-01T09:00:00Z", "2026-11-02T12:00:00Z", "2026-11-02T12:00:00Z")
	pr(12, "feat/b", "open", "2026-12-01T09:00:00Z", "", "2026-12-01T09:00:00Z")
	full := "abcdef1234567890abcdef1234567890abcdef12"
	other := "1111111111111111111111111111111111111111"
	weak := "2222222222222222222222222222222222222222"
	exec(`INSERT INTO git_pr_commits(project,pr,sha,recorded_at) VALUES(?,?,?,?),(?,?,?,?),(?,?,?,?)`, p, 10, full, now(), p, 12, other, now(), p, 12, weak, now())
	// gh pr create on line 3, merge on line 40; an old row without a line.
	exec(`INSERT INTO session_prs(session_id,project,pr,source,chunk_seq,recorded_at) VALUES(?,?,10,'created',3,?),(?,?,10,'merged',40,?),(?,?,77,'pushed',-1,?)`, sid, p, now(), sid, p, now(), sid, p, now())
	// A short SHA on line 5 (prefix of a commit of 10), a full one on line 6, a weak claim on 7.
	exec(`INSERT INTO session_commits(session_id,project,sha,source,chunk_seq,recorded_at) VALUES(?,?,?,?,?,?),(?,?,?,?,?,?)`, sid, p, full[:9], "reported", 5, now(), sid, p, other, "observed", 6, now())
	exec(`INSERT INTO session_commits(session_id,project,sha,source,chunk_seq,recorded_at,weak) VALUES(?,?,?,?,?,?,1)`, sid, p, weak, "matched", 7, now())
	// Pushes: to feat/a before its merge (line 20), to feat/old after its merge (21),
	// a quiet push to feat/b without refs (22).
	event := func(seq int, branch, at string) {
		exec(`INSERT INTO session_git_events(session_id,project,seq,kind,started_at,ok,branch) VALUES(?,?,?,'push',?,1,?)`, sid, p, seq, at, branch)
	}
	event(20, "feat/a", "2026-12-01T10:00:00Z")
	exec(`INSERT INTO session_git_pushes(session_id,seq,n,project,branch) VALUES(?,20,0,?,'feat/a')`, sid, p)
	event(21, "feat/old", "2026-12-01T10:00:00Z")
	exec(`INSERT INTO session_git_pushes(session_id,seq,n,project,branch) VALUES(?,21,0,?,'feat/old')`, sid, p)
	event(22, "feat/b", "2026-12-01T10:00:00Z")

	got, err := st.SessionLinePRs(p, sid)
	if err != nil {
		t.Fatal(err)
	}
	want := []SessionLinePR{{3, 10, "created"}, {5, 10, "commit"}, {6, 12, "commit"}, {20, 10, "push"}, {22, 12, "push"}, {40, 10, "merged"}}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

// AC-881.9: the daily look reads the sessions active since a time.
func TestProjectSessionsSeenSince(t *testing.T) {
	st := turnsStore(t)
	const p = "github.com/dw/turns"
	a, _ := st.UpsertSession(Session{Harness: "claude-code", ExternalID: "old", Scope: scope.Axes{Project: p}})
	b, _ := st.UpsertSession(Session{Harness: "claude-code", ExternalID: "new", Scope: scope.Axes{Project: p}})
	c, _ := st.UpsertSession(Session{Harness: "claude-code", ExternalID: "elsewhere", Scope: scope.Axes{Project: "github.com/dw/other"}})
	for id, at := range map[int64]string{a: "2026-12-01T00:00:00Z", b: "2026-12-15T00:00:00Z", c: "2026-12-15T00:00:00Z"} {
		if _, err := st.db.Exec(`UPDATE sessions SET last_seen_at=? WHERE id=?`, at, id); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.ProjectSessionsSeenSince(p, "2026-12-14T00:00:00Z", 10)
	if err != nil || !slices.Equal(got, []int64{b}) {
		t.Fatalf("got %v %v", got, err)
	}
}

// The line a run read only grows; rows of the time before lines are not read
// as a line.
func TestWorkflowSeenSeqOnlyGrows(t *testing.T) {
	st := turnsStore(t)
	const p = "github.com/dw/turns"
	if err := st.RecordWorkflowCheckin(WorkflowCheckinInput{Project: p, SubjectKind: CheckinPR, SubjectID: "5", RunID: 1, Seen: []CheckinSeen{{Session: "old", Messages: 3, Seq: -1}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordWorkflowSeen(p, CheckinPR, "5", []CheckinSeen{{Session: "s", Messages: 2, Seq: 40}}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordWorkflowSeen(p, CheckinPR, "5", []CheckinSeen{{Session: "s", Messages: 1, Seq: 10}}); err != nil {
		t.Fatal(err)
	}
	got := st.WorkflowSeenSeq(p, CheckinPR, "5")
	if len(got) != 1 || got["s"] != 40 {
		t.Fatalf("seen: %v", got)
	}
}

func turnsStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "turns.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}
