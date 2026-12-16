package workflow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// longSession is a session of several days in miniature: a turn of pull
// request 42, a status question that no pull request carries, a proposal of the
// agent confirmed with "machen" in a turn of pull request 43, and a wish typed
// in a turn of pull request 42 again. It is linked to pull request 42 (as a
// session at one of its commits is), and shared with the project.
func (w sessionWorld) longSession(t *testing.T) (int64, string) {
	t.Helper()
	id, err := w.st.UpsertSession(store.Session{Harness: "claude-code", ExternalID: "long", AccountID: 1, Scope: scope.Axes{Project: project}})
	if err != nil {
		t.Fatal(err)
	}
	chunks := []store.Chunk{
		typedLine(1, "2026-12-01T10:00:00Z", "Der Export soll auch als CSV gehen."),
		toolLine(2, "Bash", `{"command":"gh pr view 42"}`),
		typedLine(3, "2026-12-01T11:00:00Z", "wo stehen wir"),
		answerLine(4, "Soll ich die Läufe nach Kosten sortierbar machen? Dann bekommt die Tabelle eine Spalte Kosten."),
		typedLine(5, "2026-12-01T12:00:00Z", "machen"),
		toolLine(6, "Bash", `{"command":"gh pr merge 43 --squash"}`),
		{Seq: 7, Role: "user", Text: "Update on pull request #42 (https://github.com/deadweight-labs/ghosttree/pull/42), which T3 Code is watching for you:\n- Merged.",
			Raw: `{"type":"user","message":{"role":"user","content":"Update on pull request #42 (https://github.com/deadweight-labs/ghosttree/pull/42), which T3 Code is watching for you:\n- Merged."}}`},
		typedLine(8, "2026-12-01T13:00:00Z", "Und bitte einen Dark Mode für die Läufe."),
		toolLine(9, "Bash", `{"command":"gh pr checks 42"}`),
	}
	if err := w.st.AppendChunks(id, chunks); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.DB().Exec(`INSERT INTO session_prs(session_id,project,pr,source,recorded_at) VALUES(?,?,42,'merged','2026-12-01T00:00:00Z'),(?,?,43,'merged','2026-12-01T00:00:00Z')`, id, project, id, project); err != nil {
		t.Fatal(err)
	}
	sess, err := w.st.SessionByID(id)
	if err != nil {
		t.Fatal(err)
	}
	pa := w.st.Access(store.Principal{ID: "person:1", Label: "robin"})
	if err := w.st.SetSessionVisibility(id, pa, store.VisProject); err != nil {
		t.Fatal(err)
	}
	return id, sess.PublicID
}

func (w sessionWorld) assemblerFor(kind string, pr int64) *assembler {
	return newAssembler(w.st, store.WorkflowRun{Project: project}, store.WorkflowEvent{Kind: kind, SubjectKind: "pr", SubjectID: fmt.Sprint(pr), CreatedAt: "2026-12-31T00:00:00Z"}, 1, nil)
}

func messagesOf(list []SessionText) []string {
	var out []string
	for _, s := range list {
		out = append(out, s.Messages...)
	}
	return out
}

// REQ-881, AC-881.3: a run about a pull request reads only the typed messages
// of the turns that worked on it, with the agent's answer before each; a status
// question in between and the turn of another pull request stay out.
func TestARunReadsOnlyTheTurnsOfItsPullRequest(t *testing.T) {
	w := newSessionWorld(t)
	w.longSession(t)
	a := w.assemblerFor(store.EventPRMerged, 42)
	got := messagesOf(a.sessions())
	if !slices.Equal(got, []string{"Der Export soll auch als CSV gehen.", "Und bitte einen Dark Mode für die Läufe."}) {
		t.Fatalf("pull request 42 reads %q", got)
	}
	if text, _ := a.value(context.Background(), "pr.sessions.user_messages"); !strings.Contains(text, "[1] Der Export") || !strings.Contains(text, "[4] Und bitte") || strings.Contains(text, "wo stehen") {
		t.Errorf("numbered by the session: %q", text)
	}

	b := w.assemblerFor(store.EventPRMerged, 43)
	if got := messagesOf(b.sessions()); !slices.Equal(got, []string{"machen"}) {
		t.Fatalf("pull request 43 reads %q", got)
	}
	// A confirmation carries the proposal it confirms, in the input of the agent's
	// word (foreign), never among what the person typed.
	assistant, _ := b.value(context.Background(), "pr.sessions.assistant")
	typed, _ := b.value(context.Background(), "pr.sessions.user_messages")
	if !strings.Contains(assistant, "(before [3]) Soll ich die Läufe nach Kosten sortierbar machen?") || strings.Contains(typed, "Soll ich") {
		t.Errorf("assistant %q, typed %q", assistant, typed)
	}
	if spec, _ := InputByName("pr.sessions.assistant"); !spec.Foreign {
		t.Error("the agent's answers are its word: foreign")
	}
}

// AC-881.9: the daily look of the project reads the turns no pull request,
// package or issue carries, once.
func TestTheDailyLookReadsUnassignedTurnsOnce(t *testing.T) {
	w := newSessionWorld(t)
	_, ref := w.longSession(t)
	if _, err := w.st.DB().Exec(`UPDATE sessions SET last_seen_at='2026-12-01T14:00:00Z' WHERE external_id='long'`); err != nil {
		t.Fatal(err)
	}
	// Both pull requests are open: their own runs read their turns.
	prState(t, w.st, 42, "open")
	prState(t, w.st, 43, "open")
	daily := func(seen map[string]int) *assembler {
		a := newAssembler(w.st, store.WorkflowRun{Project: project}, store.WorkflowEvent{Kind: store.EventSchedule, SubjectKind: "project", SubjectID: project}, 1, nil)
		a.unassigned, a.notBefore, a.seenSeq = true, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), seen
		return a
	}
	first := daily(nil).sessions()
	if got := messagesOf(first); !slices.Equal(got, []string{"wo stehen wir"}) {
		t.Fatalf("unassigned: %q", got)
	}
	if text, ok := daily(nil).value(context.Background(), "pr.sessions.user_messages"); !ok || !strings.Contains(text, "[2] wo stehen wir") {
		t.Errorf("the input is there without a pull request: %q %v", text, ok)
	}
	// What the look read is remembered by its line: the next look reads nothing again.
	seen := seenOf(first)
	if len(seen) != 1 || seen[0].Session != ref || seen[0].Seq != 3 {
		t.Fatalf("seen: %+v", seen)
	}
	if err := w.st.RecordWorkflowSeen(project, store.CheckinUnassigned, unassignedSubject, seen); err != nil {
		t.Fatal(err)
	}
	again := daily(w.st.WorkflowSeenSeq(project, store.CheckinUnassigned, unassignedSubject)).sessions()
	if len(again) != 0 {
		t.Errorf("read twice: %+v", again)
	}
	// A session not read before is read back to the bound only.
	late := daily(nil)
	late.notBefore = time.Date(2026, 12, 1, 11, 30, 0, 0, time.UTC)
	if got := late.sessions(); len(got) != 0 {
		t.Errorf("an old message was read: %+v", got)
	}
}

// AC-881.3: a merge after a check-in reads what came after it; with nothing new
// the intake does not call the model.
func TestTheIntakeWithoutNewMessagesCostsNothing(t *testing.T) {
	w := newSessionWorld(t)
	_, ref := w.longSession(t)
	a := w.assemblerFor(store.EventPRMerged, 42)
	a.seenSeq = map[string]int{ref: 8}
	if got := a.sessions(); len(got) != 0 {
		t.Fatalf("read after the last look: %+v", got)
	}
	out, err := Intake.Run(context.Background(), Input{Data: &a.data})
	if err != nil || out.Inputs != "" || out.Output != "" || !strings.Contains(out.Result, "no model call") {
		t.Fatalf("intake without messages: %+v %v", out, err)
	}
}

// AC-881.5: of what a session wrote, the pull request gets only what was
// written in a turn that worked on it; review scope likewise takes only the
// issues those turns worked on.
func TestKnowledgeAndReviewScopeComeOnlyFromTurnsOfThePullRequest(t *testing.T) {
	w := newSessionWorld(t)
	_, _ = w.longSession(t)
	mk := func(title, at string) int64 {
		t.Helper()
		id, err := w.st.InsertKnowledge(store.Knowledge{Type: "note", Title: title, Body: "x", Person: "robin", SessionRef: "long", Harness: "claude-code", Scope: scope.Axes{Project: project, Branch: "feat/elsewhere"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.st.DB().Exec(`UPDATE knowledge SET created_at=? WHERE id=?`, at, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	inTurn := mk("im Schritt von 42 gelernt", "2026-12-01T10:30:00Z")
	status := mk("bei der Statusfrage notiert", "2026-12-01T11:30:00Z")
	other := mk("im Schritt von 43 gelernt", "2026-12-01T12:30:00Z")
	late := mk("im letzten Schritt von 42", "2026-12-02T09:00:00Z")

	a := w.assemblerFor(store.EventPRMerged, 42)
	text, _ := a.value(context.Background(), "pr.knowledge")
	for id, want := range map[int64]bool{inTurn: true, status: false, other: false, late: true} {
		if got := strings.Contains(text, fmt.Sprintf("KN-%d ", id)); got != want {
			t.Errorf("KN-%d on pull request 42: %v, want %v (%q)", id, got, want, text)
		}
	}
	if n := len(a.data.PR.Knowledge); n != 2 {
		t.Errorf("the count of the block sees the kept entries: %d", n)
	}

	// The review: an issue whose criterion a turn of 42 met counts, one a status
	// turn started work on does not.
	mkReq := func(title string) int64 {
		d, err := w.st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: title, Scope: scope.Axes{Project: project}, Person: "robin"}, Criteria: []string{"tut es"}, AuthorID: 1})
		if err != nil {
			t.Fatal(err)
		}
		return d.Request.ID
	}
	met, started := mkReq("im Schritt erfüllt"), mkReq("bei der Statusfrage begonnen")
	sid, err := w.st.UpsertSession(store.Session{Harness: "claude-code", ExternalID: "review", AccountID: 1, Scope: scope.Axes{Project: project}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.st.AppendChunks(sid, []store.Chunk{
		typedLine(1, "2026-12-01T10:00:00Z", "prüf 42"),
		toolLine(2, "Bash", `{"command":"gh pr view 42"}`),
		toolLine(3, "mcp__ghosttree__request", fmt.Sprintf(`{"action":"criterion_met","request_id":%d,"criterion_id":1}`, met)),
		typedLine(4, "2026-12-01T11:00:00Z", "und sonst?"),
		toolLine(5, "mcp__ghosttree__request", fmt.Sprintf(`{"action":"start_work","request_id":%d}`, started)),
	}); err != nil {
		t.Fatal(err)
	}
	pa := w.st.Access(store.Principal{ID: "person:1", Label: "robin"})
	if err := w.st.SetSessionVisibility(sid, pa, store.VisProject); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.DB().Exec(`INSERT INTO session_prs(session_id,project,pr,source,recorded_at) VALUES(?,?,42,'merged','2026-12-01T00:00:00Z')`, sid, project); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.DB().Exec(`INSERT INTO request_work(request_id, session_id, role, state, started_at) VALUES(?,?,'primary','active','2026-12-01T11:00:00Z')`, started, sid); err != nil {
		t.Fatal(err)
	}
	r := w.assemblerFor(store.EventPRPushed, 42)
	var refs []int64
	for _, item := range r.reviewScope() {
		if !slices.Contains(refs, item.RequestID) {
			refs = append(refs, item.RequestID)
		}
	}
	if !slices.Contains(refs, met) || slices.Contains(refs, started) {
		t.Errorf("review scope %v: want REQ-%d and not REQ-%d (%s)", refs, met, started, r.data.ScopeErr)
	}
}

// AC-881.4: the intake compares with what the search finds for each message and
// with the issues of the package, not with every open criterion; the same
// searches are read tools of an own prompt.
func TestWishesAreComparedWithWhatTheSearchFinds(t *testing.T) {
	w := newSessionWorld(t)
	w.longSession(t)
	mkReq := func(title string, criteria ...string) int64 {
		d, err := w.st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: title, Scope: scope.Axes{Project: project}, Person: "robin"}, Criteria: criteria, AuthorID: 1})
		if err != nil {
			t.Fatal(err)
		}
		return d.Request.ID
	}
	member := mkReq("Läufe-Seite überarbeiten", "Die Seite zeigt alle Läufe")
	csv := mkReq("Export als CSV anbieten", "Der Export lädt eine CSV-Datei")
	unrelated := mkReq("Gärtner schneller machen", "Der Gärtner braucht unter einer Minute")
	if _, err := w.st.CreatePackage(requestdomain.PackageInput{Project: project, Branch: "feat/laeufe", Name: "Läufe", PR: w.pr, Person: "robin", Members: []requestdomain.PackageMember{{RequestID: member, Role: "pflicht"}}}); err != nil {
		t.Fatal(err)
	}
	a := w.assemblerFor(store.EventPRMerged, 42)
	text, ok := a.value(context.Background(), WishesRelatedInput)
	if !ok {
		t.Fatal("no candidates input")
	}
	for id, want := range map[int64]bool{member: true, csv: true, unrelated: false} {
		if got := strings.Contains(text, fmt.Sprintf("REQ-%d ", id)); got != want {
			t.Errorf("REQ-%d among the candidates: %v, want %v\n%s", id, got, want, text)
		}
	}
	if !strings.Contains(text, fmt.Sprintf("AC-%d.1", csv)) {
		t.Errorf("a candidate issue comes with its criteria: %q", text)
	}
	spec, _ := DefaultCatalog().Lookup(IntakeName)
	if slices.Contains(spec.Inputs, "requests.criteria") || slices.Contains(spec.Inputs, "pr.sessions.writes") || !slices.Contains(spec.Inputs, WishesRelatedInput) {
		t.Errorf("intake inputs: %v", spec.Inputs)
	}
	for _, name := range []string{"issue.search", "idea.search", "pain.search"} {
		if !slices.Contains(ToolNames(), name) {
			t.Errorf("no read tool %s", name)
		}
	}
	tb := &Toolbox{asm: a}
	tool, _ := ToolByName("issue.search")
	got, err := tb.call(context.Background(), tool, []byte(`{"query":"CSV Export"}`))
	if err != nil || !strings.Contains(got, fmt.Sprintf("REQ-%d ", csv)) {
		t.Errorf("issue.search: %q %v", got, err)
	}
}
