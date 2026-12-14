package workflow

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-848: the workflows between the merges.

type betweenEnv struct {
	st    *store.Store
	e     *Engine
	model *chronicleModel
}

func betweenWorld(t *testing.T) *betweenEnv {
	t.Helper()
	st := engineStore(t)
	model := &chronicleModel{}
	srv := model.server(t)
	return &betweenEnv{st: st, model: model, e: &Engine{Store: st, Resolver: NewDefResolver(st), AIBaseURL: srv.URL}}
}

func (w *betweenEnv) save(t *testing.T, template string) {
	t.Helper()
	tpl, ok := TemplateByName(template)
	if !ok {
		t.Fatalf("no template %s", template)
	}
	d, rep := Check(tpl.Text, Env{Catalog: DefaultCatalog(), Alias: func(string) bool { return true }})
	if !rep.OK() {
		t.Fatalf("%s: %v", template, rep.Errors)
	}
	if _, err := w.st.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: project, Name: template, Text: tpl.Text, Event: d.On, EveryMinutes: d.Every, Uses: d.Uses}); err != nil {
		t.Fatal(err)
	}
}

func (w *betweenEnv) sql(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := w.st.DB().Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// work starts an agent of person 1 in the project room, with an uploaded
// session and an issue it works on (two open criteria).
func (w *betweenEnv) work(t *testing.T, agent, session string, shared bool) (request int64) {
	t.Helper()
	if _, err := w.st.RegisterCoordAgent(store.CoordAgent{ExternalID: agent, Provider: "claude", RoomKey: store.RoomKeyForProject(project), DisplayName: agent,
		PrincipalID: "person:1", Role: "member", SessionID: session, HookActivity: true, HookEvent: store.HookTurnStart}); err != nil {
		t.Fatal(err)
	}
	sid, err := w.st.UpsertSession(store.Session{Harness: "claude", ExternalID: session, AccountID: 1, Scope: scope.Axes{Project: project}})
	if err != nil {
		t.Fatal(err)
	}
	if shared {
		w.sql(t, `UPDATE sessions SET shared=1 WHERE id=?`, sid)
	}
	d, err := w.st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "Übergabe testen " + session, Scope: scope.Axes{Project: project}, Person: "robin"},
		Criteria: []string{"erstes", "zweites"}, AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.st.StartRequestWork(d.Request.ID, sid, "primary", "robin"); err != nil {
		t.Fatal(err)
	}
	return d.Request.ID
}

func (w *betweenEnv) hook(t *testing.T, agent, session, event string) {
	t.Helper()
	if _, err := w.st.RegisterCoordAgent(store.CoordAgent{ExternalID: agent, Provider: "claude", RoomKey: store.RoomKeyForProject(project), DisplayName: agent,
		PrincipalID: "person:1", Role: "member", SessionID: session, HookActivity: true, HookEvent: event}); err != nil {
		t.Fatal(err)
	}
}

func (w *betweenEnv) workOf(t *testing.T, request int64) (state, summary string) {
	t.Helper()
	if err := w.st.DB().QueryRow(`SELECT state, summary FROM request_work WHERE request_id=?`, request).Scan(&state, &summary); err != nil {
		t.Fatal(err)
	}
	return
}

func (w *betweenEnv) hints(t *testing.T, account int64) []store.InboxHint {
	t.Helper()
	h, err := w.st.InboxHintsOf(account, 50)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func (w *betweenEnv) runs(t *testing.T, kind string) []store.WorkflowRun {
	t.Helper()
	all, err := w.st.WorkflowRunsIn(project, store.WorkflowRunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var out []store.WorkflowRun
	for _, r := range all {
		if r.EventKind == kind {
			out = append(out, r)
		}
	}
	return out
}

// AC-848.1 and AC-848.3: the end of a session is an event, a workflow on it
// starts, and a session that ended with open work and no handover gets one:
// the work is paused (never completed), the text is marked as derived and
// states the facts.
func TestAnEndedSessionWithOpenWorkGetsADerivedHandover(t *testing.T) {
	w := betweenWorld(t)
	w.save(t, "uebergabe-bei-session-ende")
	req := w.work(t, "claude:a", "sess-a", false)
	w.hook(t, "claude:a", "sess-a", store.HookSessionEnd)
	if _, err := w.e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	runs := w.runs(t, store.EventSessionEnded)
	if len(runs) != 1 || runs[0].State != store.RunDone || !strings.Contains(runs[0].Result, "1 handovers") {
		t.Fatalf("runs: %+v", runs)
	}
	state, summary := w.workOf(t, req)
	if state != "paused" {
		t.Fatalf("the work is %s: a workflow pauses, it never completes", state)
	}
	for _, want := range []string{derivedMarker, "Still open: AC-1.1, AC-1.2."} {
		if !strings.Contains(summary, want) {
			t.Fatalf("the handover lacks %q:\n%s", want, summary)
		}
	}
	// The run is marked as the owner's: its page is read by the owner only.
	if owners := w.st.WorkflowRunPrivateOwners(runs[0].ID); len(owners) != 1 || owners[0] != 1 {
		t.Fatalf("owners of the run: %v", owners)
	}
	// The session is private: no model was asked, and no sentence of one stands there.
	if w.model.calls != 0 || strings.Contains(summary, "small model") {
		t.Fatalf("a private session reached the model: %d calls\n%s", w.model.calls, summary)
	}
	// The same end again changes nothing.
	w.hook(t, "claude:a", "sess-a", store.HookSessionEnd)
	if _, err := w.e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st, _ := w.workOf(t, req); st != "paused" {
		t.Fatalf("work after a second end: %s", st)
	}
}

// A shared session gets one sentence of the small model, marked as derived;
// the facts come from the ledger alone.
func TestTheHandoverOfASharedSessionHasOneSentenceMarkedAsDerived(t *testing.T) {
	w := betweenWorld(t)
	w.save(t, "uebergabe-bei-session-ende")
	w.model.answer = "Die Session prüfte die Übergabe; beide Kriterien blieben offen."
	req := w.work(t, "claude:b", "sess-b", true)
	w.hook(t, "claude:b", "sess-b", store.HookSessionEnd)
	if _, err := w.e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, summary := w.workOf(t, req)
	if w.model.calls != 1 || !strings.Contains(summary, "Summary (small model, derived, may be wrong): Die Session prüfte") {
		t.Fatalf("%d calls\n%s", w.model.calls, summary)
	}
	if strings.Contains(w.model.prompt, "claude:b") {
		t.Fatalf("the model saw more than the title and the facts: %s", w.model.prompt)
	}
}

// Work the agent finished itself has a handover already: nothing is written.
func TestASessionThatFinishedItsWorkNeedsNoHandover(t *testing.T) {
	w := betweenWorld(t)
	w.save(t, "uebergabe-bei-session-ende")
	req := w.work(t, "claude:c", "sess-c", true)
	var id int64
	if err := w.st.DB().QueryRow(`SELECT id FROM request_work WHERE request_id=?`, req).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.FinishRequestWork(id, "paused", "Eigene Übergabe des Agenten", "robin"); err != nil {
		t.Fatal(err)
	}
	w.hook(t, "claude:c", "sess-c", store.HookSessionEnd)
	if _, err := w.e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, summary := w.workOf(t, req); summary != "Eigene Übergabe des Agenten" {
		t.Fatalf("the agent's handover was replaced: %s", summary)
	}
	if runs := w.runs(t, store.EventSessionEnded); len(runs) != 1 || !strings.Contains(runs[0].Result, "0 handovers") {
		t.Fatalf("runs: %+v", runs)
	}
}

// Nobody waits for the event in a project without a workflow on it: none is written.
func TestNoEventOfASessionWithoutAWorkflowOnIt(t *testing.T) {
	w := betweenWorld(t)
	w.work(t, "claude:d", "sess-d", true)
	w.hook(t, "claude:d", "sess-d", store.HookSessionEnd)
	var n int
	if err := w.st.DB().QueryRow(`SELECT COUNT(*) FROM workflow_events WHERE kind='session.ended'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("events: %d %v", n, err)
	}
}

// AC-848.1: session.idle comes once per quiet period and threshold, only for an
// agent that is alive, and starts the workflow that waits for it.
func TestAQuietSessionIsIdleOncePerQuietPeriod(t *testing.T) {
	w := betweenWorld(t)
	w.save(t, "festhaenger-waechter") // every: 120 minutes of silence
	w.work(t, "claude:e", "sess-e", true)
	quiet := func(ago time.Duration) {
		t.Helper()
		w.sql(t, `UPDATE coord_agents SET last_hook_at=? WHERE external_id='claude:e'`, time.Now().UTC().Add(-ago).Format(time.RFC3339))
	}
	idleEvents := func() int {
		var n int
		if err := w.st.DB().QueryRow(`SELECT COUNT(*) FROM workflow_events WHERE kind='session.idle'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// An hour of silence is under the threshold.
	quiet(time.Hour)
	if _, err := w.e.Tick(context.Background()); err != nil || idleEvents() != 0 {
		t.Fatalf("an hour: %d events, %v", idleEvents(), err)
	}
	// Three hours: one event, however often the clock ticks.
	quiet(3 * time.Hour)
	for i := 0; i < 3; i++ {
		if _, err := w.e.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if idleEvents() != 1 {
		t.Fatalf("events after three ticks: %d", idleEvents())
	}
	if runs := w.runs(t, store.EventSessionIdle); len(runs) != 1 || runs[0].State != store.RunDone {
		t.Fatalf("runs: %+v", runs)
	}
	// A new sign of life and a new silence is a new period.
	quiet(4 * time.Hour)
	if _, err := w.e.Tick(context.Background()); err != nil || idleEvents() != 2 {
		t.Fatalf("a second period: %d %v", idleEvents(), err)
	}
	// A session that is over is not idle.
	w.hook(t, "claude:e", "sess-e", store.HookSessionEnd)
	w.sql(t, `UPDATE coord_agents SET last_hook_at=? WHERE external_id='claude:e'`, time.Now().UTC().Add(-5*time.Hour).Format(time.RFC3339))
	if _, err := w.e.Tick(context.Background()); err != nil || idleEvents() != 2 {
		t.Fatalf("an ended session: %d %v", idleEvents(), err)
	}
}

// The threshold is the trigger's own: another workflow with another threshold gets its own event.
func TestTheIdleThresholdBelongsToTheTrigger(t *testing.T) {
	w := betweenWorld(t)
	w.save(t, "festhaenger-waechter")
	tpl, _ := TemplateByName("festhaenger-waechter")
	text := strings.Replace(tpl.Text, "every: 120", "every: 30", 1)
	if _, rep := Check(text, Env{}); !rep.OK() {
		t.Fatal(rep.Errors)
	}
	if _, err := w.st.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: project, Name: "frueh", Text: text, Event: store.EventSessionIdle, EveryMinutes: 30, Uses: WatchdogName + "@v1"}); err != nil {
		t.Fatal(err)
	}
	w.work(t, "claude:f", "sess-f", true)
	w.sql(t, `UPDATE coord_agents SET last_hook_at=? WHERE external_id='claude:f'`, time.Now().UTC().Add(-45*time.Minute).Format(time.RFC3339))
	if _, err := w.e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	runs := w.runs(t, store.EventSessionIdle)
	if len(runs) != 1 || runs[0].Workflow != "frueh" {
		t.Fatalf("only the 30-minute workflow runs after 45 minutes: %+v", runs)
	}
	if _, rep := Check(strings.Replace(tpl.Text, "every: 120", "every: 3", 1), Env{}); rep.OK() {
		t.Fatal("a threshold of three minutes is accepted")
	}
}

func (w *betweenEnv) ask(t *testing.T, agent string, to string, ago time.Duration) {
	t.Helper()
	at := time.Now().UTC().Add(-ago).Format(time.RFC3339)
	var seq int
	_ = w.st.DB().QueryRow(`SELECT COALESCE(MAX(sequence),0)+1 FROM coord_messages`).Scan(&seq)
	res, err := w.st.DB().Exec(`INSERT INTO coord_messages(destination_kind,destination_id,sequence,sender_external_id,author_kind,client_id,intent,body,created_at)
		VALUES('room',?,?,?,'agent',?,'question','Darf ich das löschen?',?)`, store.RoomKeyForProject(project), seq, agent, fmt.Sprintf("c%d", seq), at)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	w.sql(t, `INSERT INTO coord_attention(recipient_principal_id,message_id,reason,state,created_at) VALUES(?,?,'question','open',?)`, to, id, at)
}

// AC-848.2: the watchdog tells a person once for each case where running work
// waits for them; a second look tells nothing again, and a person who cannot
// read the project is told nothing.
func TestTheWatchdogTellsOncePerCaseAndOnlyThoseWhoCanAct(t *testing.T) {
	w := betweenWorld(t)
	req := w.work(t, "claude:g", "sess-g", true)
	now := time.Now().UTC()
	ctx := context.Background()

	// Nothing waits yet.
	if got := Watch(ctx, w.st, project, "festhaenger-waechter", now, true); got != (WatchTally{}) {
		t.Fatalf("quiet project: %+v", got)
	}

	// A question to person 1, unanswered for two hours, and one to a stranger.
	w.ask(t, "claude:g", "person:1", 2*time.Hour)
	if _, err := w.st.AddPerson("fremd"); err != nil {
		t.Fatal(err)
	}
	w.ask(t, "claude:g", "person:2", 2*time.Hour)
	// A task for person 1 on which the work hangs.
	w.sql(t, `INSERT INTO human_tasks(project,request_id,kind,title,state,assignee_account,created_by_account,created_at,updated_at) VALUES(?,?,'action','Schlüssel besorgen','open',1,1,?,?)`,
		project, req, now.Add(-3*time.Hour).Format(time.RFC3339), now.Format(time.RFC3339))
	// An agent in the middle of a turn that has been silent for an hour.
	w.sql(t, `UPDATE coord_agents SET turn_open=1, turn_tracked=1, last_hook_at=? WHERE external_id='claude:g'`, now.Add(-time.Hour).Format(time.RFC3339))

	got := Watch(ctx, w.st, project, "festhaenger-waechter", now, false)
	if got.Questions != 2 || got.Tasks != 1 || got.Stuck != 1 {
		t.Fatalf("a dry count: %+v", got)
	}
	if h := w.hints(t, 1); len(h) != 0 {
		t.Fatalf("a dry count wrote hints: %+v", h)
	}
	got = Watch(ctx, w.st, project, "festhaenger-waechter", now, true)
	if got.Questions != 1 || got.Tasks != 1 || got.Stuck != 1 {
		t.Fatalf("what the watchdog told: %+v (the stranger gets nothing)", got)
	}
	codes := map[string]store.InboxHint{}
	for _, h := range w.hints(t, 1) {
		codes[h.Code] = h
	}
	if len(codes) != 3 || codes["watch_question"].Args[0] != "claude:g" || codes["watch_task"].Args[0] != "Schlüssel besorgen" || codes["watch_stuck"].Subject != reqRef(req) {
		t.Fatalf("hints: %+v", codes)
	}
	if h := w.hints(t, 2); len(h) != 0 {
		t.Fatalf("a person without access was told: %+v", h)
	}
	// Once per case: the second look tells nothing.
	if again := Watch(ctx, w.st, project, "festhaenger-waechter", now, true); again != (WatchTally{}) {
		t.Fatalf("a second look: %+v", again)
	}
	// An answered question stays quiet, and so does a question of an agent that is over.
	w.sql(t, `UPDATE coord_attention SET state='resolved'`)
	w.ask(t, "claude:g", "person:1", 3*time.Hour)
	w.hook(t, "claude:g", "sess-g", store.HookSessionEnd)
	if got := Watch(ctx, w.st, project, "festhaenger-waechter", now, true); got.Questions != 0 {
		t.Fatalf("a question of an agent that ended: %+v", got)
	}
}

// AC-848.2: the work of a session the hooks proved over is paused by the
// watchdog after a grace period, so that no issue shows "Working" for it
// (PAIN-87); work of a session that runs on, or ended a moment ago, stays.
func TestTheWatchdogPausesTheWorkOfEndedSessionsOnly(t *testing.T) {
	w := betweenWorld(t)
	ended := w.work(t, "claude:h", "sess-h", true)
	alive := w.work(t, "claude:i", "sess-i", true)
	fresh := w.work(t, "claude:j", "sess-j", true)
	w.hook(t, "claude:h", "sess-h", store.HookSessionEnd)
	w.hook(t, "claude:j", "sess-j", store.HookSessionEnd)
	w.sql(t, `UPDATE coord_agents SET ended_at=? WHERE external_id='claude:h'`, time.Now().UTC().Add(-time.Hour).Format(time.RFC3339))

	got := Watch(context.Background(), w.st, project, "festhaenger-waechter", time.Now().UTC(), true)
	if got.Paused != 1 {
		t.Fatalf("tally: %+v", got)
	}
	for req, want := range map[int64]string{ended: "paused", alive: "active", fresh: "active"} {
		if state, _ := w.workOf(t, req); state != want {
			t.Errorf("REQ-%d: work is %s, want %s", req, state, want)
		}
	}
	// A request is not closed by it: whether it is done is for a person.
	var state string
	if err := w.st.DB().QueryRow(`SELECT state FROM requests WHERE id=?`, ended).Scan(&state); err != nil || state != "open" {
		t.Fatalf("the issue is %s", state)
	}
}

// AC-848.4: the tidier suggests to close a package whose pull request was
// closed, or merged and left it open, tells who asked for a task that was
// marked done and never confirmed, and empties old status lines. It closes and
// confirms nothing itself, and tells each case once.
func TestTheTidierSuggestsAndOnlyEmptiesStatusLines(t *testing.T) {
	w := betweenWorld(t)
	req := w.work(t, "claude:k", "sess-k", true)
	now := time.Now().UTC()
	pr := func(number int, state, head, merged string) {
		t.Helper()
		w.sql(t, `INSERT INTO git_pull_requests(project,number,title,state,head_ref,base_ref,default_branch,merge_sha,opened_at,updated_at,merged_at) VALUES(?,?,?,?,?,'dev','dev','',?,?,?)`,
			project, number, "PR", state, head, now.Add(-72*time.Hour).Format(time.RFC3339), now.Format(time.RFC3339), merged)
	}
	pkg := func(branch string, number int64) int64 {
		t.Helper()
		p, err := w.st.CreatePackage(requestdomain.PackageInput{Project: project, Branch: branch, Name: "Paket " + branch, PR: number, Members: []requestdomain.PackageMember{{RequestID: req, Role: "pflicht"}}, Person: "robin"})
		if err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	// A package for each: dropped, merged two days ago, merged a minute ago, and a pull request that is open.
	pr(11, "closed", "feat/a", "")
	pr(12, "merged", "feat/b", now.Add(-48*time.Hour).Format(time.RFC3339))
	pr(13, "merged", "feat/c", now.Add(-time.Minute).Format(time.RFC3339))
	pr(14, "open", "feat/d", "")
	dropped := pkg("feat/a", 11)
	pkg("feat/b", 12)
	pkg("feat/c", 13)
	pkg("feat/d", 14)
	// A task marked done two days ago, never confirmed.
	w.sql(t, `INSERT INTO human_tasks(project,request_id,kind,title,state,assignee_account,created_by_account,done_at,created_at,updated_at) VALUES(?,?,'action','Token anlegen','done',2,1,?,?,?)`,
		project, req, now.Add(-48*time.Hour).Format(time.RFC3339), now.Add(-72*time.Hour).Format(time.RFC3339), now.Format(time.RFC3339))
	// Status lines: one old, one fresh.
	if _, err := w.st.SetCoordWorkNote("claude:k", "person:1", "baue den Wächter"); err != nil {
		t.Fatal(err)
	}
	w.sql(t, `UPDATE coord_agents SET work_note_at=?, last_hook_at=? WHERE external_id='claude:k'`, now.Add(-72*time.Hour).Format(time.RFC3339), now.Add(-72*time.Hour).Format(time.RFC3339))

	ctx := context.Background()
	dry, err := TidyUp(ctx, w.st, project, "aufraeumer", now, false)
	if err != nil || dry != (TidyTally{Packages: 2, Tasks: 1, Notes: 1}) {
		t.Fatalf("a dry count: %+v %v", dry, err)
	}
	if len(w.hints(t, 1)) != 0 {
		t.Fatal("a dry count wrote hints")
	}
	got, err := TidyUp(ctx, w.st, project, "aufraeumer", now, true)
	if err != nil || got != (TidyTally{Packages: 2, Tasks: 1, Notes: 1}) {
		t.Fatalf("tally: %+v %v", got, err)
	}
	codes := map[string]int{}
	for _, h := range w.hints(t, 1) {
		codes[h.Code]++
	}
	if codes["tidy_package_dropped"] != 1 || codes["tidy_package_merged"] != 1 || codes["tidy_task"] != 1 {
		t.Fatalf("hints: %v", codes)
	}
	// Nothing was closed, confirmed or finished by it.
	var state string
	if err := w.st.DB().QueryRow(`SELECT state FROM work_packages WHERE id=?`, dropped).Scan(&state); err != nil || state != "open" {
		t.Fatalf("the package is %s: the tidier only suggests", state)
	}
	if err := w.st.DB().QueryRow(`SELECT state FROM human_tasks`).Scan(&state); err != nil || state != "done" {
		t.Fatalf("the task is %s", state)
	}
	var note string
	if err := w.st.DB().QueryRow(`SELECT work_note FROM coord_agents WHERE external_id='claude:k'`).Scan(&note); err != nil || note != "" {
		t.Fatalf("the old status line stays: %q", note)
	}
	// Each case once.
	again, err := TidyUp(ctx, w.st, project, "aufraeumer", now, true)
	if err != nil || again.Packages != 0 || again.Tasks != 0 || again.Notes != 0 {
		t.Fatalf("a second run: %+v %v", again, err)
	}
}

func (w *betweenEnv) defer_(t *testing.T, question, trigger, at string) int64 {
	t.Helper()
	res, err := w.st.DB().Exec(`INSERT INTO open_decisions(project,subject_kind,subject_id,question,way,state,trigger_text,decided_at,created_at,updated_at)
		VALUES(?,'request',1,?,'human','deferred',?,?,?,?)`, project, question, trigger, at, at, at)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// AC-848.5: a deferred decision whose date has come is suggested for reopening,
// once; one whose date is ahead is not; and nothing is reopened by it.
func TestAResubmissionByDateSuggestsOnceAndReopensNothing(t *testing.T) {
	w := betweenWorld(t)
	due := w.defer_(t, "Webhooks oder Polling?", "nach dem 2026-12-01 neu bewerten", "2026-11-20T10:00:00Z")
	w.defer_(t, "Mandanten?", "ab 2999-01-01", "2026-11-20T10:00:00Z")
	now := time.Now().UTC()
	got, err := Resubmit(context.Background(), w.st, project, "wiedervorlage", now, true, nil)
	if err != nil || got.Dated != 1 || got.Words != 0 {
		t.Fatalf("tally: %+v %v", got, err)
	}
	hints := w.hints(t, 1)
	if len(hints) != 1 || hints[0].Code != "resurface_date" || hints[0].Args[0] != fmt.Sprintf("DEC-%d", due) || hints[0].Args[2] != "2026-12-01" {
		t.Fatalf("hints: %+v", hints)
	}
	if again, _ := Resubmit(context.Background(), w.st, project, "wiedervorlage", now, true, nil); again.Dated != 0 {
		t.Fatalf("told twice: %+v", again)
	}
	var state string
	if err := w.st.DB().QueryRow(`SELECT state FROM open_decisions WHERE id=?`, due).Scan(&state); err != nil || state != "deferred" {
		t.Fatalf("the decision is %s: reopening is for a person", state)
	}
}

// AC-848.5: a trigger in words is checked by the small model against what is
// new since the deferral, and reported only with a quote that stands in the
// text word for word.
func TestAResubmissionByWordsNeedsAQuoteFromANewText(t *testing.T) {
	w := betweenWorld(t)
	id := w.defer_(t, "Webhooks oder Polling?", "wenn wir die GitHub-Synchronisation bauen", "2020-01-01T10:00:00Z")
	d, err := w.st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "GitHub-Synchronisation für Issues bauen",
		Description: "Issues sollen in beide Richtungen mit GitHub abgeglichen werden.", Scope: scope.Axes{Project: project}, Person: "robin"}, AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	ref := fmt.Sprintf("REQ-%d", d.Request.ID)
	ask := func(answer string) func(context.Context, string, string) (string, error) {
		return func(_ context.Context, _, user string) (string, error) {
			if !strings.Contains(user, "GitHub-Synchronisation") {
				t.Errorf("the model did not get the new issue:\n%s", user)
			}
			return answer, nil
		}
	}
	now := time.Now().UTC()
	// An invented quote is thrown away.
	bad := fmt.Sprintf(`{"hits":[{"decision":"DEC-%d","ref":%q,"quote":"Wir bauen jetzt den kompletten Webhook-Empfänger"}]}`, id, ref)
	got, err := Resubmit(context.Background(), w.st, project, "wiedervorlage", now, true, ask(bad))
	if err != nil || got.Words != 0 || got.Checked != 1 || len(w.hints(t, 1)) != 0 {
		t.Fatalf("an invented quote: %+v %v", got, err)
	}
	// A quote of the text is reported, with the quote.
	good := fmt.Sprintf(`{"hits":[{"decision":"DEC-%d","ref":%q,"quote":"GitHub-Synchronisation für Issues bauen"}]}`, id, ref)
	got, err = Resubmit(context.Background(), w.st, project, "wiedervorlage", now, true, ask(good))
	if err != nil || got.Words != 1 {
		t.Fatalf("a real quote: %+v %v", got, err)
	}
	hints := w.hints(t, 1)
	if len(hints) != 1 || hints[0].Code != "resurface_words" || hints[0].Args[2] != ref || !strings.Contains(hints[0].Args[3], "GitHub-Synchronisation für Issues bauen") {
		t.Fatalf("hints: %+v", hints)
	}
	if again, _ := Resubmit(context.Background(), w.st, project, "wiedervorlage", now, true, ask(good)); again.Words != 0 {
		t.Fatalf("told twice: %+v", again)
	}
	// A text from before the deferral does not count.
	w.sql(t, `UPDATE open_decisions SET decided_at='2999-01-01T00:00:00Z'`)
	if got, _ := Resubmit(context.Background(), w.st, project, "wiedervorlage", now, true, ask(good)); got.Words != 0 || got.Checked != 0 {
		t.Fatalf("an old text: %+v", got)
	}
}

// The whole path of the resubmission: the block runs on its schedule, with the small
// model of the run, and writes the hint with the quote.
func TestTheResubmissionRunsAsAWorkflowWithTheSmallModel(t *testing.T) {
	w := betweenWorld(t)
	w.save(t, "wiedervorlage")
	id := w.defer_(t, "Webhooks oder Polling?", "wenn wir die GitHub-Synchronisation bauen", "2020-01-01T10:00:00Z")
	d, err := w.st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "GitHub-Synchronisation für Issues bauen", Scope: scope.Axes{Project: project}, Person: "robin"}, AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	w.model.answer = fmt.Sprintf(`{"hits":[{"decision":"DEC-%d","ref":"REQ-%d","quote":"GitHub-Synchronisation für Issues bauen"}]}`, id, d.Request.ID)
	trig, err := w.st.WorkflowTriggersOf(project)
	if err != nil || len(trig) == 0 {
		t.Fatalf("triggers: %v %v", trig, err)
	}
	if _, err := w.st.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: project, Workflow: "wiedervorlage"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	runs := w.runs(t, store.EventSchedule)
	if len(runs) != 1 || runs[0].State != store.RunDone || !strings.Contains(runs[0].Result, "1 by words") {
		t.Fatalf("runs: %+v", runs)
	}
	if h := w.hints(t, 1); len(h) != 1 || h[0].Code != "resurface_words" {
		t.Fatalf("hints: %+v", h)
	}
}

// What the four blocks say about themselves: they take the events they are for,
// and the old definitions that name other events still check.
func TestTheBlocksOfTheWorkflowsBetweenMergesTakeTheirEventsOnly(t *testing.T) {
	for _, bad := range []struct{ on, uses string }{
		{"pr.merged", WatchdogName}, {"session.idle", HandoverName}, {"session.ended", TidyName}, {"session.idle", ResurfaceName},
	} {
		text := fmt.Sprintf("---\non: %s\nuses: %s\nmodel: klein\n---\n", bad.on, bad.uses)
		if _, rep := Check(text, Env{}); rep.OK() {
			t.Errorf("%s on %s is accepted", bad.uses, bad.on)
		}
	}
	for _, in := range []string{"session.id"} {
		if _, ok := InputByName(in); !ok {
			t.Errorf("no input %s", in)
		}
	}
}

// What a run of one project does and reads stays in that project: its tidier
// empties no status line of another project's agents, and its watchdog names
// no issue of another project.
func TestTheTidierAndTheWatchdogStayInTheirProject(t *testing.T) {
	w := betweenWorld(t)
	const other = "github.com/alpha/other"
	if _, err := w.st.ClaimProject("person:1", other, "alpha"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := now.Add(-72 * time.Hour).Format(time.RFC3339)
	for _, a := range []struct{ id, room string }{{"claude:mine", project}, {"claude:theirs", other}} {
		if _, err := w.st.RegisterCoordAgent(store.CoordAgent{ExternalID: a.id, Provider: "claude", RoomKey: store.RoomKeyForProject(a.room), DisplayName: a.id,
			PrincipalID: "person:1", Role: "member"}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.st.SetCoordWorkNote(a.id, "person:1", "arbeite"); err != nil {
			t.Fatal(err)
		}
		w.sql(t, `UPDATE coord_agents SET work_note_at=?, last_hook_at=? WHERE external_id=?`, old, old, a.id)
	}
	got, err := TidyUp(context.Background(), w.st, project, "aufraeumer", now, true)
	if err != nil || got.Notes != 1 {
		t.Fatalf("tally: %+v %v", got, err)
	}
	notes := map[string]string{}
	rows, err := w.st.DB().Query(`SELECT external_id, work_note FROM coord_agents`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, n string
		_ = rows.Scan(&id, &n)
		notes[id] = n
	}
	rows.Close()
	if notes["claude:mine"] != "" || notes["claude:theirs"] != "arbeite" {
		t.Fatalf("status lines: %v", notes)
	}
	// A question in this project from a session that works on an issue of the other one names no issue.
	d, err := w.st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "Fremd", Scope: scope.Axes{Project: other}, Person: "robin"}, AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	sid, err := w.st.UpsertSession(store.Session{Harness: "claude", ExternalID: "sess-x", AccountID: 1, Scope: scope.Axes{Project: project}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.st.StartRequestWork(d.Request.ID, sid, "primary", "robin"); err != nil {
		t.Fatal(err)
	}
	w.sql(t, `UPDATE coord_agents SET session_id='sess-x' WHERE external_id='claude:mine'`)
	w.ask(t, "claude:mine", "person:1", 2*time.Hour)
	if n := Watch(context.Background(), w.st, project, "festhaenger-waechter", now, true).Questions; n != 1 {
		t.Fatalf("questions: %d", n)
	}
	for _, h := range w.hints(t, 1) {
		if h.Code == "watch_question" && h.Subject != "" {
			t.Fatalf("the hint names an issue of another project: %+v", h)
		}
	}
}

// A client cannot raise session.ended in a project through a session that is
// not its own: an agent in its own machine room that names another account's
// session id causes no event; its own session does, and a hook that fires in a
// loop causes one event a minute at most.
func TestSessionEndedNeedsTheAgentsOwnSessionAndIsRateLimited(t *testing.T) {
	w := betweenWorld(t)
	w.save(t, "uebergabe-bei-session-ende")
	if _, err := w.st.AddPerson("fremd"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.UpsertSession(store.Session{Harness: "claude", ExternalID: "sess-own", AccountID: 1, Scope: scope.Axes{Project: project}}); err != nil {
		t.Fatal(err)
	}
	end := func(agent, principal, session, at string) {
		t.Helper()
		if _, err := w.st.RegisterCoordAgent(store.CoordAgent{ExternalID: agent, Provider: "claude", RoomKey: store.RoomKeyForMachine("laptop"), DisplayName: agent,
			PrincipalID: principal, Role: "member", SessionID: session, HookActivity: true, HookEvent: store.HookSessionEnd, RegisteredAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	events := func() int {
		var n int
		if err := w.st.DB().QueryRow(`SELECT COUNT(*) FROM workflow_events WHERE kind='session.ended'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	end("claude:evil", "person:2", "sess-own", "2026-12-14T10:00:00Z")
	if events() != 0 {
		t.Fatal("a foreign session id raised an event in the project")
	}
	end("claude:own", "person:1", "sess-own", "2026-12-14T10:00:01Z")
	if events() != 1 {
		t.Fatalf("the agent's own session raised %d events", events())
	}
	end("claude:own", "person:1", "sess-own", "2026-12-14T10:00:02Z")
	if events() != 1 {
		t.Fatalf("a second end within a minute raised an event: %d", events())
	}
}

// Status lines are emptied only for agents that are over or silent as long as
// the line is old: an agent that works on keeps its line.
func TestOldStatusLinesOfAliveAgentsStay(t *testing.T) {
	w := betweenWorld(t)
	now := time.Now().UTC()
	old := now.Add(-72 * time.Hour).Format(time.RFC3339)
	for _, id := range []string{"claude:alive", "claude:over", "claude:silent"} {
		if _, err := w.st.RegisterCoordAgent(store.CoordAgent{ExternalID: id, Provider: "claude", RoomKey: store.RoomKeyForProject(project), DisplayName: id, PrincipalID: "person:1", Role: "member"}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.st.SetCoordWorkNote(id, "person:1", "arbeite"); err != nil {
			t.Fatal(err)
		}
		w.sql(t, `UPDATE coord_agents SET work_note_at=? WHERE external_id=?`, old, id)
	}
	w.sql(t, `UPDATE coord_agents SET last_hook_at=? WHERE external_id='claude:alive'`, now.Add(-time.Minute).Format(time.RFC3339))
	w.sql(t, `UPDATE coord_agents SET last_hook_at=?, ended_at=? WHERE external_id='claude:over'`, old, old)
	w.sql(t, `UPDATE coord_agents SET last_hook_at=? WHERE external_id='claude:silent'`, old)
	got, err := TidyUp(context.Background(), w.st, project, "aufraeumer", now, true)
	if err != nil || got.Notes != 2 {
		t.Fatalf("tally: %+v %v", got, err)
	}
	var note string
	if err := w.st.DB().QueryRow(`SELECT work_note FROM coord_agents WHERE external_id='claude:alive'`).Scan(&note); err != nil || note != "arbeite" {
		t.Fatalf("the line of a working agent: %q", note)
	}
}

// A run tells one person ten cases at most, the newest first; the rest follow
// with the next run, and a case already told is not told again.
func TestARunTellsAtMostTenCasesToOnePersonNewestFirst(t *testing.T) {
	w := betweenWorld(t)
	req := w.work(t, "claude:cap", "sess-cap", true)
	now := time.Now().UTC()
	for i := 1; i <= 12; i++ {
		w.sql(t, `INSERT INTO human_tasks(project,request_id,kind,title,state,assignee_account,created_by_account,done_at,created_at,updated_at) VALUES(?,?,'action',?,'done',2,1,?,?,?)`,
			project, req, fmt.Sprintf("Aufgabe %d", i), now.Add(-48*time.Hour).Format(time.RFC3339), now.Add(-72*time.Hour).Format(time.RFC3339), now.Format(time.RFC3339))
	}
	first, err := TidyUp(context.Background(), w.st, project, "aufraeumer", now, true)
	if err != nil || first.Tasks != RunHintMax {
		t.Fatalf("first run: %+v %v", first, err)
	}
	for _, h := range w.hints(t, 1) {
		if h.Args[1] == "Aufgabe 1" || h.Args[1] == "Aufgabe 2" {
			t.Fatalf("an older case came before the newer ones: %+v", h)
		}
	}
	second, err := TidyUp(context.Background(), w.st, project, "aufraeumer", now, true)
	if err != nil || second.Tasks != 2 {
		t.Fatalf("second run: %+v %v", second, err)
	}
}

// A decision from a session that is not shared goes neither to the model nor
// into a hint; one from a shared session does. The same holds for pains
// (HeldFromMembers).
func TestTheResubmissionLeavesOutWhatCameFromPrivateSessions(t *testing.T) {
	w := betweenWorld(t)
	for _, s := range []struct {
		id     string
		shared bool
	}{{"sess-priv", false}, {"sess-open", true}} {
		sid, err := w.st.UpsertSession(store.Session{Harness: "claude", ExternalID: s.id, AccountID: 1, Scope: scope.Axes{Project: project}})
		if err != nil {
			t.Fatal(err)
		}
		if s.shared {
			w.sql(t, `UPDATE sessions SET shared=1 WHERE id=?`, sid)
		}
	}
	priv := w.defer_(t, "Privat?", "ab 2020-01-01", "2019-01-01T00:00:00Z")
	open := w.defer_(t, "Offen?", "ab 2020-01-01", "2019-01-01T00:00:00Z")
	w.sql(t, `UPDATE open_decisions SET session_ref='sess-priv' WHERE id=?`, priv)
	w.sql(t, `UPDATE open_decisions SET session_ref='sess-open' WHERE id=?`, open)
	got, err := Resubmit(context.Background(), w.st, project, "wiedervorlage", time.Now().UTC(), true, nil)
	if err != nil || got.Dated != 1 {
		t.Fatalf("tally: %+v %v", got, err)
	}
	if h := w.hints(t, 1); len(h) != 1 || h[0].Args[0] != fmt.Sprintf("DEC-%d", open) {
		t.Fatalf("hints: %+v", h)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	for _, ref := range []string{"sess-priv", "sess-open", ""} {
		w.sql(t, `INSERT INTO pains(project,title,body,state,session_ref,created_at,updated_at) VALUES(?,?,'','active',?,?,?)`, project, "Pain "+ref, ref, now, now)
	}
	held := map[string]bool{}
	for i, ref := range []string{"sess-priv", "sess-open", ""} {
		held[ref] = w.st.HeldFromMembers(store.HeldPain, int64(i+1))
	}
	if !held["sess-priv"] || held["sess-open"] || held[""] {
		t.Fatalf("held pains: %v", held)
	}
}

// Session ids are chosen by clients: a shared session that another account
// uploads under the id of a private one does not open the private one.
func TestASharedSessionOfAnotherAccountDoesNotOpenAPrivateOne(t *testing.T) {
	w := betweenWorld(t)
	if _, err := w.st.AddPerson("fremd"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.UpsertSession(store.Session{Harness: "claude", ExternalID: "sess-clash", AccountID: 1, Scope: scope.Axes{Project: project}}); err != nil {
		t.Fatal(err)
	}
	if !w.st.SessionRefPrivate("sess-clash") {
		t.Fatal("a private session counts as open")
	}
	sid, err := w.st.UpsertSession(store.Session{Harness: "codex", ExternalID: "sess-clash", AccountID: 2, Scope: scope.Axes{Project: project}})
	if err != nil {
		t.Fatal(err)
	}
	w.sql(t, `UPDATE sessions SET shared=1 WHERE id=?`, sid)
	if !w.st.SessionRefPrivate("sess-clash") {
		t.Fatal("a shared session of another account opened the private one")
	}
}
