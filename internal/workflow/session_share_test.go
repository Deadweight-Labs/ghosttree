package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-833: the wish intake reads only sessions that are shared with the project.
// A person who switched "share my sessions" on has their new sessions read from
// the moment they arrive; the older ones follow with the backfill.
func TestSharedSessionsReachThePRInputOnlyAfterTheSettingOrBackfill(t *testing.T) {
	st := engineStore(t)
	if _, err := st.AddPerson("lena"); err != nil {
		t.Fatal(err)
	}
	code, _, err := st.CreateInvitation("person:1", 1, "", store.OrgMember, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AcceptInvitation("person:2", code); err != nil {
		t.Fatal(err)
	}
	if err := st.SetProjectRole("person:1", project, "person:2", store.RoleMember, false, store.RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	const pr = 42
	session := func(ext, text string) int64 {
		t.Helper()
		id, err := st.UpsertSession(store.Session{Harness: "claude-code", ExternalID: ext, AccountID: 2, Scope: scope.Axes{Project: project}})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.AppendChunks(id, []store.Chunk{{Seq: 1, Role: "user", Text: text, Raw: `{"type":"user"}`}}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB().Exec(`INSERT INTO session_prs(session_id,project,pr,source,recorded_at) VALUES(?,?,?,'merged','2026-12-01T00:00:00Z')`, id, project, pr); err != nil {
			t.Fatal(err)
		}
		return id
	}
	messages := func() string {
		t.Helper()
		// The run acts for the owner of the project, who reads private
		// transcripts too: only the sharing decides what the run takes.
		a := newAssembler(st, store.WorkflowRun{Project: project}, store.WorkflowEvent{SubjectKind: "pr", SubjectID: "42"}, 1, nil)
		out, _ := a.value(context.Background(), "pr.sessions.user_messages")
		return out
	}

	session("lena-old", "export soll auch als CSV gehen")
	if got := messages(); strings.Contains(got, "CSV") {
		t.Fatalf("a private session reached the run: %q", got)
	}

	if err := st.SetSessionShareDefault("person:2", project, true); err != nil {
		t.Fatal(err)
	}
	session("lena-new", "bitte auch einen Dark Mode")
	got := messages()
	if !strings.Contains(got, "Dark Mode") {
		t.Errorf("a session that arrived after switching on is missing: %q", got)
	}
	if strings.Contains(got, "CSV") {
		t.Errorf("the older private session was read without a backfill: %q", got)
	}

	if n, err := st.ShareOwnSessions("person:2", project); err != nil || n != 1 {
		t.Fatalf("backfill = %d, %v", n, err)
	}
	if got := messages(); !strings.Contains(got, "CSV") || !strings.Contains(got, "Dark Mode") {
		t.Errorf("after the backfill both sessions should be read: %q", got)
	}
}
