package workflow

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The review of PR #377 (REQ-881): what the turns of a session must not lose.

// prState records the state of a pull request of the project.
func prState(t *testing.T, st *store.Store, n int64, state string) {
	t.Helper()
	merged := ""
	if state == "merged" {
		merged = "2026-12-01T09:00:00Z"
	}
	if _, err := st.DB().Exec(`INSERT INTO git_pull_requests(project,number,state,head_ref,opened_at,updated_at,merged_at) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(project,number) DO UPDATE SET state=excluded.state, merged_at=excluded.merged_at`,
		project, n, state, fmt.Sprintf("feat/pr-%d", n), "2026-12-01T08:00:00Z", "2026-12-01T09:00:00Z", merged); err != nil {
		t.Fatal(err)
	}
}

// sharedSession makes a shared session of the project from its lines, active at
// lastSeen.
func (w sessionWorld) sharedSession(t *testing.T, ext, lastSeen string, chunks ...store.Chunk) (int64, string) {
	t.Helper()
	id, err := w.st.UpsertSession(store.Session{Harness: "claude-code", ExternalID: ext, AccountID: 1, Scope: scope.Axes{Project: project}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.st.AppendChunks(id, chunks); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetSessionVisibility(id, w.st.Access(store.Principal{ID: "person:1", Label: "robin"}), store.VisProject); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.DB().Exec(`UPDATE sessions SET last_seen_at=? WHERE id=?`, lastSeen, id); err != nil {
		t.Fatal(err)
	}
	sess, err := w.st.SessionByID(id)
	if err != nil {
		t.Fatal(err)
	}
	return id, sess.PublicID
}

func (w sessionWorld) daily(notBefore time.Time) *assembler {
	a := newAssembler(w.st, store.WorkflowRun{Project: project}, store.WorkflowEvent{Kind: store.EventSchedule, SubjectKind: store.CheckinUnassigned, SubjectID: "0"}, 1, nil)
	a.unassigned, a.notBefore = true, notBefore
	a.seenSeq = w.st.WorkflowSeenSeq(project, store.CheckinUnassigned, unassignedSubject)
	return a
}

// finish writes what a live run of the daily look or a merge keeps, as the
// resolver does after the gate.
func (w sessionWorld) finish(t *testing.T, a *assembler, kind, id string) {
	t.Helper()
	if len(a.data.Sessions) > 0 {
		if err := w.st.RecordWorkflowSeen(project, kind, id, seenOf(a.data.Sessions)); err != nil {
			t.Fatal(err)
		}
	}
	if err := recordUnassigned(w.st, project, a); err != nil {
		t.Fatal(err)
	}
}

// Finding 1: the same short answer to another proposal is another message. The
// run of pull request 44 reads its "ja", although the turn of 43 said "ja"
// before; a scheduled prompt typed again after the same answer counts once.
func TestRepeatedShortAnswersAreReadInTheirOwnTurns(t *testing.T) {
	w := newSessionWorld(t)
	w.sharedSession(t, "ja", "2026-12-01T14:00:00Z",
		answerLine(1, "Soll ich A bauen?"),
		typedLine(2, "2026-12-01T10:00:00Z", "ja"),
		toolLine(3, "Bash", `{"command":"gh pr merge 43 --squash"}`),
		answerLine(4, "Soll ich B bauen?"),
		typedLine(5, "2026-12-01T11:00:00Z", "ja"),
		toolLine(6, "Bash", `{"command":"gh pr merge 44 --squash"}`),
		answerLine(7, "Lauf fertig."),
		typedLine(8, "2026-12-01T12:00:00Z", "weiter"),
		answerLine(9, "Lauf fertig."),
		typedLine(10, "2026-12-01T13:00:00Z", "weiter"),
		answerLine(11, "Soll ich C bauen?"),
		typedLine(12, "2026-12-01T13:30:00Z", "ja"),
	)
	if _, err := w.st.DB().Exec(`INSERT INTO session_prs(session_id,project,pr,source,recorded_at) SELECT id,?,44,'merged','2026-12-01T00:00:00Z' FROM sessions WHERE external_id='ja'`, project); err != nil {
		t.Fatal(err)
	}
	a := w.assemblerFor(store.EventPRMerged, 44)
	got := a.sessions()
	if len(got) != 1 || !slices.Equal(got[0].Messages, []string{"ja"}) || !strings.Contains(got[0].Previous[0], "B bauen") {
		t.Fatalf("pull request 44 reads %+v", got)
	}
	prState(t, w.st, 43, "open")
	prState(t, w.st, 44, "open")
	d := w.daily(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)).sessions()
	if len(d) != 1 || !slices.Equal(d[0].Messages, []string{"weiter", "ja"}) {
		t.Fatalf("the daily look reads %+v", d)
	}
}

// Finding 2: the daily look reads every turn nothing with an intake ahead
// carries: a turn of a merged pull request no run read, a turn of a pull request
// that does not exist, an issue in no package; not the turns of an open pull
// request or package, nor one a run of its merged pull request already read.
// What it read it does not read again, also the next day.
func TestTheDailyLookReadsWhatNoIntakeAheadCarries(t *testing.T) {
	w := newSessionWorld(t)
	mkReq := func(title string) int64 {
		d, err := w.st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: title, Scope: scope.Axes{Project: project}, Person: "robin"}, Criteria: []string{"tut es"}, AuthorID: 1})
		if err != nil {
			t.Fatal(err)
		}
		return d.Request.ID
	}
	loose, packaged := mkReq("ohne Paket"), mkReq("im offenen Paket")
	if _, err := w.st.CreatePackage(requestdomain.PackageInput{Project: project, Branch: "feat/offen", Name: "Offen", Person: "robin", Members: []requestdomain.PackageMember{{RequestID: packaged, Role: "pflicht"}}}); err != nil {
		t.Fatal(err)
	}
	prState(t, w.st, 50, "open")
	prState(t, w.st, 51, "merged")
	prState(t, w.st, 52, "merged")
	_, ref := w.sharedSession(t, "daily", "2026-12-01T14:00:00Z",
		typedLine(1, "2026-12-01T10:00:00Z", "zum offenen PR"), toolLine(2, "Bash", `{"command":"gh pr view 50"}`),
		typedLine(3, "2026-12-01T10:10:00Z", "nach dem Merge"), toolLine(4, "Bash", `{"command":"gh pr view 51"}`),
		typedLine(5, "2026-12-01T10:20:00Z", "schon gelesen"), toolLine(6, "Bash", `{"command":"gh pr view 52"}`),
		typedLine(7, "2026-12-01T10:30:00Z", "Anliegen ohne Paket"), toolLine(8, "mcp__ghosttree__request", fmt.Sprintf(`{"action":"start_work","request_id":%d}`, loose)),
		typedLine(9, "2026-12-01T10:40:00Z", "Anliegen im Paket"), toolLine(10, "mcp__ghosttree__request", fmt.Sprintf(`{"action":"start_work","request_id":%d}`, packaged)),
		typedLine(11, "2026-12-01T10:50:00Z", "PR gibt es nicht"), toolLine(12, "Bash", `{"command":"gh pr view 99"}`),
		typedLine(13, "2026-12-01T11:00:00Z", "ganz ohne Beleg"),
	)
	// The merge of 52 read its turn.
	if err := w.st.RecordWorkflowSeen(project, store.CheckinPR, "52", []store.CheckinSeen{{Session: ref, Messages: 3, Seq: 5}}); err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	a := w.daily(from)
	got := messagesOf(a.sessions())
	if !slices.Equal(got, []string{"nach dem Merge", "Anliegen ohne Paket", "PR gibt es nicht", "ganz ohne Beleg"}) {
		t.Fatalf("the daily look reads %q", got)
	}
	w.finish(t, a, store.CheckinUnassigned, unassignedSubject)
	if seen := w.st.WorkflowSeenSeq(project, store.CheckinPR, "51"); seen[ref] != 3 {
		t.Errorf("the turn of the merged pull request is recorded for it: %v", seen)
	}
	if got := messagesOf(w.daily(from).sessions()); len(got) != 0 {
		t.Errorf("read again: %q", got)
	}
	// The open pull request is closed without a merge: its turn is the daily
	// look's now, once.
	prState(t, w.st, 50, "closed")
	b := w.daily(from)
	if got := messagesOf(b.sessions()); !slices.Equal(got, []string{"zum offenen PR"}) {
		t.Fatalf("after closing: %q", got)
	}
	w.finish(t, b, store.CheckinUnassigned, unassignedSubject)
	if got := messagesOf(w.daily(from).sessions()); len(got) != 0 {
		t.Errorf("read again after closing: %q", got)
	}
}

// Finding 2: what the caps of the daily look leave is owed to the next look,
// which reads it although the session was not active in its window; a session
// read whole is owed nothing.
func TestTheDailyLookOwesWhatItsCapsLeft(t *testing.T) {
	w := newSessionWorld(t)
	old := maxUnassignedSessions
	maxUnassignedSessions = 1
	t.Cleanup(func() { maxUnassignedSessions = old })
	early, _ := w.sharedSession(t, "early", "2026-12-01T12:00:00Z", typedLine(1, "2026-12-01T11:00:00Z", "früher Wunsch"))
	w.sharedSession(t, "late", "2026-12-01T14:00:00Z", typedLine(1, "2026-12-01T13:00:00Z", "später Wunsch"))
	a := w.daily(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if got := messagesOf(a.sessions()); !slices.Equal(got, []string{"später Wunsch"}) {
		t.Fatalf("first look: %q", got)
	}
	w.finish(t, a, store.CheckinUnassigned, unassignedSubject)
	pending, err := w.st.UnassignedPending(project)
	if err != nil || len(pending) != 1 || pending[early] != "2026-12-01T00:00:00Z" {
		t.Fatalf("owed: %v %v", pending, err)
	}
	// The next look's window starts after both sessions were active.
	b := w.daily(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC))
	if got := messagesOf(b.sessions()); !slices.Equal(got, []string{"früher Wunsch"}) {
		t.Fatalf("the owed session: %q", got)
	}
	w.finish(t, b, store.CheckinUnassigned, unassignedSubject)
	if pending, _ := w.st.UnassignedPending(project); len(pending) != 0 {
		t.Errorf("still owed: %v", pending)
	}

	// The cap of the characters: what did not fit is owed as well.
	maxUnassignedSessions = old
	long := strings.Repeat("lang ", maxMessageChars/5)
	var chunks []store.Chunk
	for i := 0; i < 12; i++ {
		chunks = append(chunks, typedLine(i+1, fmt.Sprintf("2026-12-04T10:%02d:00Z", i), fmt.Sprintf("%d %s", i, long)))
	}
	big, _ := w.sharedSession(t, "big", "2026-12-04T12:00:00Z", chunks...)
	c := w.daily(time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	first := len(messagesOf(c.sessions()))
	w.finish(t, c, store.CheckinUnassigned, unassignedSubject)
	if pending, _ := w.st.UnassignedPending(project); first == 0 || first >= 12 || pending[big] == "" {
		t.Fatalf("read %d of 12, owed %v", first, pending)
	}
	d := w.daily(time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC))
	if got := len(messagesOf(d.sessions())); got != 12-first {
		t.Fatalf("the rest: %d, want %d", got, 12-first)
	}
}

// Finding 2: what does not fit into a merge goes to the daily look instead of
// vanishing.
func TestWhatDoesNotFitIntoAMergeGoesToTheDailyLook(t *testing.T) {
	w := newSessionWorld(t)
	long := strings.Repeat("lang ", maxMessageChars/5)
	var chunks []store.Chunk
	for i := 0; i < 12; i++ {
		chunks = append(chunks, typedLine(2*i+1, fmt.Sprintf("2026-12-01T10:%02d:00Z", i), fmt.Sprintf("%d %s", i, long)), toolLine(2*i+2, "Bash", `{"command":"gh pr view 42"}`))
	}
	id, _ := w.sharedSession(t, "merge", "2026-12-01T11:00:00Z", chunks...)
	if _, err := w.st.DB().Exec(`INSERT INTO session_prs(session_id,project,pr,source,recorded_at) VALUES(?,?,42,'merged','2026-12-01T00:00:00Z')`, id, project); err != nil {
		t.Fatal(err)
	}
	prState(t, w.st, 42, "merged")
	m := w.assemblerFor(store.EventPRMerged, 42)
	read := len(messagesOf(m.sessions()))
	w.finish(t, m, store.CheckinPR, "42")
	pending, _ := w.st.UnassignedPending(project)
	if read == 0 || read >= 12 || pending[id] == "" {
		t.Fatalf("the merge read %d of 12, owed %v", read, pending)
	}
	// Days later, out of the window of active sessions, the daily look reads the rest.
	d := w.daily(time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC))
	if got := len(messagesOf(d.sessions())); got != 12-read {
		t.Fatalf("the daily look read %d, want %d", got, 12-read)
	}
}

// Finding 3: a session longer than the bounds is read from its newest end, so
// that the newest turns are never the ones cut; the turns are kept between the
// runs while the session has no newer line, and hold no lines.
func TestALongSessionKeepsItsNewestTurnsAndTheCacheFollowsIt(t *testing.T) {
	w := newSessionWorld(t)
	oldPage, oldMax := turnsPageSize, maxSessionChunks
	turnsPageSize, maxSessionChunks = 3, 8
	t.Cleanup(func() { turnsPageSize, maxSessionChunks = oldPage, oldMax })
	var chunks []store.Chunk
	for i := 0; i < 10; i++ {
		chunks = append(chunks, typedLine(2*i+1, fmt.Sprintf("2026-12-01T10:%02d:00Z", i), fmt.Sprintf("Wunsch %d", i)), toolLine(2*i+2, "Bash", `{"command":"gh pr view 42"}`))
	}
	id, _ := w.sharedSession(t, "huge", "2026-12-01T11:00:00Z", chunks...)
	if _, err := w.st.DB().Exec(`INSERT INTO session_prs(session_id,project,pr,source,recorded_at) VALUES(?,?,42,'merged','2026-12-01T00:00:00Z')`, id, project); err != nil {
		t.Fatal(err)
	}
	cache := NewTurnCache()
	a := w.assemblerFor(store.EventPRMerged, 42)
	a.turnCache = cache
	if got := messagesOf(a.sessions()); !slices.Equal(got, []string{"Wunsch 6", "Wunsch 7", "Wunsch 8", "Wunsch 9"}) {
		t.Fatalf("a long session reads %q", got)
	}
	e, ok := cache.get(id, 20)
	if !ok || e.first != 13 {
		t.Fatalf("cached: %+v %v", e, ok)
	}
	// The bytes bound the reading as well.
	oldBytes := maxSessionBytes
	maxSessionBytes = 1
	b := w.assemblerFor(store.EventPRMerged, 42)
	if got := messagesOf(b.sessions()); !slices.Equal(got, []string{"Wunsch 9"}) {
		t.Fatalf("bounded by bytes: %q", got)
	}
	maxSessionBytes = oldBytes
	// The next step of the merge takes the turns from the cache; a new line makes
	// it cut the session again.
	c := w.assemblerFor(store.EventPRMerged, 42)
	c.turnCache = cache
	if got := messagesOf(c.sessions()); len(got) != 4 {
		t.Fatalf("from the cache: %q", got)
	}
	if err := w.st.AppendChunks(id, []store.Chunk{typedLine(21, "2026-12-01T10:30:00Z", "Wunsch 10"), toolLine(22, "Bash", `{"command":"gh pr view 42"}`)}); err != nil {
		t.Fatal(err)
	}
	d := w.assemblerFor(store.EventPRMerged, 42)
	d.turnCache = cache
	if got := messagesOf(d.sessions()); !slices.Contains(got, "Wunsch 10") {
		t.Fatalf("after a new line: %q", got)
	}
}
