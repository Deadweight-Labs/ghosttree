package workflow

import (
	"context"
	"fmt"
	"strings"
	"testing"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/sessiondistill"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// sessionWorld is a project with two members and a pull request whose
// sessions the tests fill: person 2 (lena) is a member.
type sessionWorld struct {
	st *store.Store
	pr int64
}

func newSessionWorld(t *testing.T) sessionWorld {
	t.Helper()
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
	return sessionWorld{st: st, pr: 42}
}

// session makes a session of an account at the pull request, with typed turns
// (and any further raw lines), at the given project.
func (w sessionWorld) session(t *testing.T, account int64, ext, proj string, turns ...string) int64 {
	t.Helper()
	id, err := w.st.UpsertSession(store.Session{Harness: "claude-code", ExternalID: ext, AccountID: account, Scope: scope.Axes{Project: proj}})
	if err != nil {
		t.Fatal(err)
	}
	var chunks []store.Chunk
	for i, text := range turns {
		raw := fmt.Sprintf(`{"type":"user","uuid":"u%d","timestamp":"2026-12-01T10:%02d:00Z","message":{"role":"user","content":%q}}`, i, i, text)
		chunks = append(chunks, store.Chunk{Seq: i + 1, Role: "user", Text: text, Raw: raw})
	}
	if err := w.st.AppendChunks(id, chunks); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.DB().Exec(`INSERT INTO session_prs(session_id,project,pr,source,recorded_at) VALUES(?,?,?,'merged','2026-12-01T00:00:00Z')`, id, proj, w.pr); err != nil {
		t.Fatal(err)
	}
	return id
}

func (w sessionWorld) assembler(kind string) *assembler {
	// The run acts for the owner of the project, who reads private transcripts
	// too: what a session is decides only how its content is marked.
	return newAssembler(w.st, store.WorkflowRun{Project: project}, store.WorkflowEvent{Kind: kind, SubjectKind: "pr", SubjectID: fmt.Sprint(w.pr), CreatedAt: "2026-12-31T00:00:00Z"}, 1, nil)
}

func refsOf(list []SessionText) map[string]SessionText {
	out := map[string]SessionText{}
	for _, s := range list {
		out[s.Person] = s
	}
	return out
}

// REQ-833, AC-833.10 (KN-5650): workflows read every session of the project,
// shared or not, and mark what is not shared with its owner; sessions of other
// projects are left out. A person who shares them takes the mark away.
func TestWorkflowsReadPrivateSessionsAndMarkTheirOwner(t *testing.T) {
	w := newSessionWorld(t)
	w.session(t, 2, "lena-old", project, "export soll auch als CSV gehen")
	w.session(t, 1, "robin-1", project, "bitte auch einen Dark Mode")
	w.session(t, 2, "lena-else", "github.com/other/repo", "gehört in ein anderes Projekt")

	got := refsOf(w.assembler(store.EventPRMerged).sessions())
	lena, robin := got["lena"], got["robin"]
	if !strings.Contains(strings.Join(lena.Messages, ""), "CSV") || !lena.Private || lena.Owner != 2 {
		t.Fatalf("the private session of lena is read and marked with her: %+v", lena)
	}
	// Robin's session is private too (nobody shared it); it is his.
	if len(robin.Messages) != 1 || !robin.Private || robin.Owner != 1 {
		t.Fatalf("robin's session: %+v", robin)
	}
	for _, s := range got {
		if strings.Contains(strings.Join(s.Messages, ""), "anderes Projekt") {
			t.Fatal("a session of another project was read")
		}
	}

	if err := w.st.SetSessionShareDefault("person:2", project, true); err != nil {
		t.Fatal(err)
	}
	w.session(t, 2, "lena-new", project, "und noch eine Sortierung")
	if n, err := w.st.ShareOwnSessions("person:2", project); err != nil || n != 1 {
		t.Fatalf("backfill = %d, %v", n, err)
	}
	for _, s := range w.assembler(store.EventPRMerged).sessions() {
		if s.Owner == 2 && s.Private {
			t.Errorf("a shared session of lena is still marked private: %+v", s)
		}
		if s.Owner == 1 && !s.Private {
			t.Errorf("robin's private session lost its mark: %+v", s)
		}
	}
}

// AC-833.7: a look after a push reads what came after the last one, numbered on.
func TestACheckinReadsOnlyWhatCameAfterTheLastLook(t *testing.T) {
	w := newSessionWorld(t)
	w.session(t, 1, "robin-1", project, "erster Wunsch", "zweiter Wunsch", "dritter Wunsch")
	first := w.assembler(store.EventPRPushed).sessions()
	if len(first) != 1 || len(first[0].Messages) != 3 || first[0].First != 0 {
		t.Fatalf("first look: %+v", first)
	}
	a := w.assembler(store.EventPRPushed)
	a.seen = map[string]int{first[0].Ref: 2}
	got := a.sessions()
	if len(got) != 1 || len(got[0].Messages) != 1 || got[0].First != 2 || !strings.Contains(got[0].Messages[0], "dritter") {
		t.Fatalf("second look: %+v", got)
	}
	if text, _ := a.value(context.Background(), "pr.sessions.user_messages"); !strings.Contains(text, "[3] dritter Wunsch") || strings.Contains(text, "erster") {
		t.Errorf("the numbering goes on: %q", text)
	}
	// Nothing new: the session is not read at all.
	a = w.assembler(store.EventPRPushed)
	a.seen = map[string]int{first[0].Ref: 3}
	if got := a.sessions(); len(got) != 0 {
		t.Errorf("a session with nothing new is read: %+v", got)
	}
}

// KN-5665: the wishes of a person stand in the session they typed in, which
// often wrote no commit of the pull request: an orchestrator files the issues
// and starts the workers. Such a session joins through the issues of the
// package, and only what it typed between the start of the package and the
// merge counts.
func TestSessionsThatFiledTheIssuesOfThePackageJoinInsideAWindow(t *testing.T) {
	w := newSessionWorld(t)
	d, err := w.st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "Wunsch-Eingang", Scope: scope.Axes{Project: project}, Person: "robin"}, AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := w.st.CreatePackage(requestdomain.PackageInput{Project: project, Branch: "feat/x", Name: "Paket", PR: w.pr, Person: "robin", Members: []requestdomain.PackageMember{{RequestID: d.Request.ID, Role: "pflicht"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.DB().Exec(`UPDATE work_packages SET created_at='2026-12-01T10:01:30Z' WHERE id=?`, pkg.Package.ID); err != nil {
		t.Fatal(err)
	}
	// The orchestrator typed three turns (10:00, 10:01, 10:02); it filed the issue. No commit of its own.
	orch, err := w.st.UpsertSession(store.Session{Harness: "claude-code", ExternalID: "orchestrator", AccountID: 1, Scope: scope.Axes{Project: project}})
	if err != nil {
		t.Fatal(err)
	}
	var chunks []store.Chunk
	for i, text := range []string{"vor dem Paket", "mitten im Paket", "nach dem Merge"} {
		ts := fmt.Sprintf("2026-12-01T10:%02d:00Z", i)
		if i == 1 {
			ts = "2026-12-01T10:02:00Z"
		}
		if i == 2 {
			ts = "2026-12-02T10:00:00Z"
		}
		raw := fmt.Sprintf(`{"type":"user","uuid":"o%d","timestamp":%q,"message":{"role":"user","content":%q}}`, i, ts, text)
		chunks = append(chunks, store.Chunk{Seq: i + 1, Role: "user", Text: text, Raw: raw})
	}
	if err := w.st.AppendChunks(orch, chunks); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.DB().Exec(`INSERT INTO entry_actors(kind, entry_id, actor, account_id, session_id, at) VALUES('request', ?, 'agent', 1, ?, '2026-12-01T10:03:00Z')`, d.Request.ID, orch); err != nil {
		t.Fatal(err)
	}
	// A worker with a commit of the pull request: its turns are read whole.
	w.session(t, 1, "worker", project, "Aufgabe vom Orchestrator")

	a := newAssembler(w.st, store.WorkflowRun{Project: project}, store.WorkflowEvent{Kind: store.EventPRMerged, SubjectKind: "pr", SubjectID: fmt.Sprint(w.pr), CreatedAt: "2026-12-01T12:00:00Z"}, 1, nil)
	var orchText string
	var seen int
	for _, s := range a.sessions() {
		seen++
		if strings.Contains(strings.Join(s.Messages, ""), "mitten im Paket") {
			orchText = strings.Join(s.Messages, "|")
		}
	}
	if seen != 2 {
		t.Fatalf("sessions read: %d, want the worker and the orchestrator", seen)
	}
	if orchText != "mitten im Paket" {
		t.Errorf("the orchestrator is read inside the window of the package, got %q", orchText)
	}
}

// AC-833.8: the files an agent edited and the commands it ran are evidence of
// work no commit shows; what sub-agents reported is context. Neither is a
// wish, and neither makes a trusted text.
func TestFileAndShellChangesAndSubAgentReportsAreForeignContext(t *testing.T) {
	edit := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Edit","input":{"file_path":"/work/internal/intake.go","old_string":"a","new_string":"b"}},{"type":"tool_use","id":"t2","name":"Write","input":{"file_path":"/work/docs/new.md","content":"x"}},{"type":"tool_use","id":"t3","name":"Bash","input":{"command":"go test ./internal/workflow/","description":"run"}},{"type":"tool_use","id":"t4","name":"Read","input":{"file_path":"/work/readme.md"}}]}}`
	note := "<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n<summary>Agent \"UI-Abgleich\" completed</summary>\n<result>Die Profilseite ist doppelt vorhanden.</result>\n</task-notification>"
	chunks := []store.Chunk{
		{Seq: 1, Role: "assistant", Raw: edit},
		{Seq: 2, Role: "user", Text: note, Raw: `{"type":"user","message":{"role":"user","content":"x"}}`},
	}
	got := sessionChanges("claude-code", chunks)
	want := []string{"edit /work/internal/intake.go", "edit /work/docs/new.md", "run go test ./internal/workflow/"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("changes = %q, want %q", got, want)
	}
	reports := subAgentReports(chunks)
	if len(reports) != 1 || !strings.Contains(reports[0], "UI-Abgleich") || !strings.Contains(reports[0], "Profilseite ist doppelt") {
		t.Fatalf("reports: %q", reports)
	}
	if len(changedFiles(got)) != 2 {
		t.Errorf("changed files: %q", changedFiles(got))
	}
	// A task notification is no wish: what a person typed stays free of it.
	if _, ok := sessiondistill.HumanText(note); ok {
		t.Error("a task notification counted as typed words")
	}
	// A file the agent edited anchors a "done" verdict, a file it only read does not.
	data := &Data{Sessions: []SessionText{{Changes: got}}}
	_, paths := changeAnchors(data, nil)
	if !deliveredBy("internal/intake.go", nil, paths) || deliveredBy("readme.md", nil, paths) {
		t.Errorf("anchors: %q", paths)
	}
	// Both inputs are the agents' word: marked foreign, so they never lead to an automatic approval.
	for _, name := range []string{"pr.sessions.changes", "pr.sessions.agents", "pr.sessions.writes"} {
		spec, ok := InputByName(name)
		if !ok || !spec.Foreign || !spec.Assembled {
			t.Errorf("%s: %+v", name, spec)
		}
	}
	if spec, _ := InputByName("pr.sessions.user_messages"); spec.Foreign {
		t.Error("what people typed is not foreign")
	}
}
