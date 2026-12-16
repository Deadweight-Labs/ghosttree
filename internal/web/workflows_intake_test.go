package web

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	actordomain "github.com/Deadweight-Labs/ghosttree/internal/actor"
	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	"github.com/Deadweight-Labs/ghosttree/internal/pain"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// REQ-833, the intake. The fixture testdata/intake is the anonymised excerpt of
// a real working session: eight things a person typed, and between them what no
// person typed (the text a skill expands to, task notifications, hook
// reminders, a reminder glued to a typed message, the quote link of a client).
// answer.json is a recorded answer of the model: 37 judged wishes and eleven
// judgements the block has to throw away.

type intakeTurn struct{ Kind, Text string }

func intakeFixture(t *testing.T) []intakeTurn {
	t.Helper()
	f, err := os.Open("testdata/intake/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []intakeTurn
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var turn intakeTurn
		if err := json.Unmarshal(sc.Bytes(), &turn); err != nil {
			t.Fatal(err)
		}
		out = append(out, turn)
	}
	return out
}

func intakeChunks(turns []intakeTurn) []store.Chunk {
	var chunks []store.Chunk
	for i, turn := range turns {
		role, typ := "user", "user"
		if turn.Kind == "assistant" {
			role, typ = "assistant", "assistant"
		}
		raw := jsonText(map[string]any{"type": typ, "uuid": fmt.Sprint("u", i), "timestamp": "2026-11-17T09:00:00Z", "message": map[string]any{"role": role, "content": turn.Text}})
		chunks = append(chunks, store.Chunk{Seq: i, Role: role, Text: turn.Text, Raw: raw})
	}
	return chunks
}

// intakeChunksOfPR is the fixture as a session whose turns worked on a pull
// request (REQ-881): each fixture line i is line 2i, and after every message a
// person typed the agent looks at the pull request (line 2i+1); in the first
// turn it also starts work on the issue req.
func intakeChunksOfPR(turns []intakeTurn, pr, req int64) []store.Chunk {
	var chunks []store.Chunk
	first := true
	for i, c := range intakeChunks(turns) {
		c.Seq = 2 * i
		chunks = append(chunks, c)
		if k := turns[i].Kind; !strings.HasPrefix(k, "typed") && k != "citation" {
			continue
		}
		calls := []any{map[string]any{"type": "tool_use", "id": fmt.Sprint("t", i), "name": "Bash", "input": map[string]any{"command": fmt.Sprintf("gh pr view %d", pr)}}}
		if first && req > 0 {
			calls = append(calls, map[string]any{"type": "tool_use", "id": fmt.Sprint("g", i), "name": "mcp__ghosttree__request", "input": map[string]any{"action": "start_work", "request_id": req}})
		}
		first = false
		raw := jsonText(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": calls}})
		chunks = append(chunks, store.Chunk{Seq: 2*i + 1, Role: "assistant", Raw: raw})
	}
	return chunks
}

// intakeAnswer is the recorded answer with the placeholders of the run filled in.
func intakeAnswer(t *testing.T, session string, req, ideaID, painID int64) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/intake/answer.json")
	if err != nil {
		t.Fatal(err)
	}
	return strings.NewReplacer("{SESSION}", session, "{REQ}", fmt.Sprint(req), "{IDEA}", fmt.Sprint(ideaID), "{PAIN}", fmt.Sprint(painID)).Replace(string(raw))
}

// intakeWorld is the project the recorded answer refers to: an open issue with
// two criteria, an idea and a pain that the session itself recorded, and the
// session at the commit of a merged pull request.
type intakeWorld struct {
	req, ideaID, painID int64
	session             store.Session
	sha                 string
}

func newIntakeWorld(t *testing.T, e e3Env, pr int64, turns []intakeTurn) intakeWorld {
	t.Helper()
	w := intakeWorld{sha: strings.Repeat("b2", 20)}
	d, err := e.St.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "Auswertung der Sessions erweitern", Scope: scope.Axes{Project: shellProject}, Person: "alice"},
		Criteria: []string{"Nachrichten, Verlauf und Werkzeugaufrufe werden gelesen", "Jede Anfrage wird als Idee oder Problem eingeteilt"}, AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	w.req = d.Request.ID
	sid, err := e.St.UpsertSession(store.Session{Harness: "claude-code", ExternalID: fmt.Sprint("s-intake-", pr), AccountID: 1, Scope: scope.Axes{Project: shellProject}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.St.AppendChunks(sid, intakeChunksOfPR(turns, pr, d.Request.ID)); err != nil {
		t.Fatal(err)
	}
	pa := e.St.Access(store.Principal{ID: "person:1", Label: "alice"})
	if err := e.St.SetSessionVisibility(sid, pa, store.VisProject); err != nil {
		t.Fatal(err)
	}
	// What the session recorded itself, with the author stamps the store keeps.
	i, err := pa.CreateIdea(store.CreateIdeaInput{Project: shellProject, Title: "Kennzahlen und Auswertung als Schnittstelle", Body: "Abfrage, wie viel erledigt wurde.", Actor: idea.Actor{AccountID: 1, Person: "alice"}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := pa.CreatePain(store.CreatePainInput{Project: shellProject, Title: "Profil und Agenten schwer zu finden", Actor: pain.Actor{AccountID: 1, Person: "alice"}, AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	w.ideaID, w.painID = i.ID, p.Pain.ID
	actor := actordomain.Actor{Kind: actordomain.Agent, Harness: "claude-code", SessionID: sid}
	if err := e.St.RecordActor(actordomain.Idea, w.ideaID, actor); err != nil {
		t.Fatal(err)
	}
	if err := e.St.RecordActor(actordomain.Pain, w.painID, actor); err != nil {
		t.Fatal(err)
	}
	w.session, _ = e.St.SessionByID(sid)
	e.merge(t, pr, "feat: intake", "Liest die Sessions.", store.PullCommit{SHA: w.sha, Title: "feat: intake", CommittedAt: "2026-11-17T09:10:00Z"})
	if _, err := e.St.RecordSessionGitEvents(1, "", []store.SessionGitEvent{{Harness: "claude-code", SessionExternalID: w.session.ExternalID, Seq: 8, Kind: store.GitEventCommit, Op: "commit",
		StartedAt: "2026-11-17T09:10:00Z", EndedAt: "2026-11-17T09:10:01Z", OK: true, Branch: fmt.Sprintf("feat/e3-%d", pr), SHAs: []string{w.sha}}}); err != nil {
		t.Fatal(err)
	}
	return w
}

// section cuts the text of one declared input out of the prompt.
func intakeInput(prompt, name string) string {
	open := `<input name="` + name + `">`
	i := strings.Index(prompt, open)
	if i < 0 {
		return ""
	}
	rest := prompt[i+len(open):]
	return rest[:strings.Index(rest, "</input>")]
}

func countResults(results []store.WorkflowResult, kind, state string) int {
	n := 0
	for _, r := range results {
		if r.Kind == kind && r.State == state {
			n++
		}
	}
	return n
}

// AC-833.1, .2, .4, .5 and AC-833.8: the filter, the verdicts with quotes, the
// balance, the check-in that proposes nothing twice, and the dry run.
func TestIntakeJudgesEveryTypedWishOfAnAnonymisedSession(t *testing.T) {
	e := e3Web(t)
	e.fromTemplate(t, "wuensche-im-pr") // the template points at ghosttree/intake
	turns := intakeFixture(t)
	w := newIntakeWorld(t, e, 41, turns)
	var prompt string
	e.provider.answer = func(system, user string) string {
		prompt = user
		return intakeAnswer(t, w.session.PublicID, w.req, w.ideaID, w.painID)
	}
	e.close(t, 41, "feat: intake")
	e.tick(t)

	// The model saw what the people typed, and nothing that nobody typed.
	typed := intakeInput(prompt, "pr.sessions.user_messages")
	for _, must := range []string{"Wie wärs wenn wir die Auswertung", "Melde dich selbst an, mein Zugang liegt im Passwortmanager", "Es gehen doch laut meiner CPU mehr Threads oder?", "Pflicht-Reviews von PRs"} {
		if !strings.Contains(typed, must) {
			t.Errorf("a typed wish is missing from the input: %q", must)
		}
	}
	for _, mustNot := range []string{"Base directory for this skill", "Passwortzugriff", "task-notification", "UI-Begehung", "system-reminder", "Task tools haven't",
		"Tracker komplett neu schreiben", "security review", "t3-citation", "Ich schlage vor", "tools-used-before-summary"} {
		if strings.Contains(typed, mustNot) {
			t.Errorf("text that nobody typed reached the wishes: %q", mustNot)
		}
	}
	// What the session recorded in these turns and the issue they worked on are
	// the candidates a wish is compared with (REQ-881, AC-881.4); the agent's
	// answer before a message is a separate input: context, never a wish.
	related := intakeInput(prompt, workflow.WishesRelatedInput)
	if !strings.Contains(related, fmt.Sprintf("IDEA-%d Kennzahlen", w.ideaID)) || !strings.Contains(related, fmt.Sprintf("PAIN-%d Profil", w.painID)) {
		t.Errorf("what the session recorded: %q", related)
	}
	if !strings.Contains(intakeInput(prompt, "pr.sessions.assistant"), "Ich schlage vor, den Tracker komplett neu zu schreiben") {
		t.Error("the answer of the agent before a message is missing as context")
	}
	if !strings.Contains(related, fmt.Sprintf("AC-%d.2 [open] Jede Anfrage", w.req)) {
		t.Errorf("the issue the turns worked on, with its criteria: %q", related)
	}
	if intakeInput(prompt, "requests.criteria") != "" || intakeInput(prompt, "pr.sessions.writes") != "" {
		t.Error("the intake still reads every open criterion or every write of the session")
	}

	run := e.lastRunOf(t, "wuensche-im-pr")
	if run.State != store.RunDone || !strings.Contains(run.Result, "37 wishes: 18 captured, 2 partly, 4 done, 13 new, 11 discarded") {
		t.Fatalf("run: %+v", run)
	}
	// AC-833.4: the balance is data on the run, per session.
	bal, err := e.St.WorkflowBalanceOf(run.ID)
	want := store.WorkflowBalance{Wishes: 37, Captured: 18, Partial: 2, Done: 4, NewIdea: 5, NewPain: 2, NewRequest: 4, NewCriterion: 2, Discarded: 11}
	if err != nil || len(bal) != 1 {
		t.Fatalf("balance: %+v %v", bal, err)
	}
	got := bal[0]
	got.RunID, got.Session = 0, ""
	if got != want || bal[0].Session != w.session.PublicID {
		t.Fatalf("balance = %+v, want %+v for %s", bal[0], want, w.session.PublicID)
	}
	totals, err := e.St.WorkflowBalanceTotals(shellProject, "")
	if err != nil || totals.Wishes != 37 || totals.New() != 13 {
		t.Fatalf("totals: %+v %v", totals, err)
	}
	_, page := fetchPage(t, e.Member, e.Base+"/ui/x/shell/workflows/runs/"+itoa(run.ID))
	mustContain(t, "run page", page, "Balance per session", "/ui/sessions/"+w.session.PublicID, "<span>37</span><span>18</span><span>2</span><span>4</span>")

	// AC-833.2/.3: ideas and pains are proposals with the person's own quote; thrown-away
	// judgements and the text of hooks, skills and the agent created nothing.
	results := e.resultsOf(t, run)
	for kind, n := range map[string]int{"idea": 5, "pain": 2, "issue": 4, "criterion": 4} {
		if got := countResults(results, kind, store.ResultProposed); got != n {
			t.Errorf("%s proposals = %d, want %d: %+v", kind, got, n, results)
		}
	}
	_, review := fetchPage(t, e.Owner, e.Base+"/ui/review")
	mustContain(t, "review", review, "[Workflow] Idee? Beschreibungen der Aufgaben auf Aktualität prüfen", "[Workflow] Pain? Eigenes Profil nur über Umwege erreichbar",
		"[Workflow] Issue? Referenz-Agent loggt sich bei GitHub ein", "weil ich über das Menü gehen muss", "/ui/sessions/"+w.session.PublicID)
	mustNotContain(t, "review", review, "Vom Agenten", "Aus dem Hook-Text", "Aus dem Skill-Text", "Aus der Task-Meldung")

	idea1, _ := resultWith(results, "idea", store.ResultProposed, "")
	e.approve(t, idea1.NoteID)
	if settled, _ := e.St.WorkflowResultByID(idea1.ID); !strings.HasPrefix(settled.Ref, "IDEA-") {
		t.Fatalf("accepted idea: %+v", settled)
	}

	// AC-833.7: a check-in proposes nothing a second time. The same pull request
	// is judged again by hand; every wish it proposed before now counts as captured.
	before := len(e.resultsOf(t, run))
	if _, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "wuensche-im-pr", PR: 41}); err != nil {
		t.Fatal(err)
	}
	e.tick(t)
	run2 := e.lastRunOf(t, "wuensche-im-pr")
	if run2.ID == run.ID || run2.State != store.RunDone {
		t.Fatalf("second run: %+v", run2)
	}
	for _, r := range e.resultsOf(t, run2) {
		if r.State == store.ResultProposed || r.State == store.ResultAuto {
			t.Errorf("the check-in proposed again: %+v", r)
		}
	}
	bal2, _ := e.St.WorkflowBalanceOf(run2.ID)
	if len(bal2) != 1 || bal2[0].Wishes != 37 || bal2[0].Captured != 18+15 || bal2[0].New() != 0 {
		t.Fatalf("balance of the check-in: %+v", bal2)
	}
	if before != len(e.resultsOf(t, run)) {
		t.Error("the first run's results changed")
	}

	// A dry run writes nothing into the project, but has its balance and notes.
	pa := e.St.Access(store.Principal{ID: "person:1", Label: "alice"})
	ideasBefore, _ := pa.SearchIdeas(idea.Filter{Project: shellProject, State: "all", Limit: 100})
	dry, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "wuensche-im-pr", PR: 41, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	e.tick(t)
	if rs, _ := e.St.WorkflowResultsOf(dry.ID); len(rs) != 0 {
		t.Fatalf("a dry run wrote results: %+v", rs)
	}
	if b, _ := e.St.WorkflowBalanceOf(dry.ID); len(b) != 1 {
		t.Fatalf("a dry run has its balance: %+v", b)
	}
	if ideasAfter, _ := pa.SearchIdeas(idea.Filter{Project: shellProject, State: "all", Limit: 100}); len(ideasAfter) != len(ideasBefore) {
		t.Fatal("a dry run wrote an idea")
	}
	if tt, _ := e.St.WorkflowBalanceTotals(shellProject, ""); tt.Wishes != 37*2 {
		t.Fatalf("a dry run counts in the figure: %+v", tt)
	}
}

// AC-833.3: with the owner's automatic approval an idea and a pain are applied at
// once, and one click takes each back.
func TestIntakeIdeaAndPainApplyByPolicyAndComeBack(t *testing.T) {
	e := e3Web(t)
	e.fromTemplate(t, "wuensche-im-pr")
	if err := e.St.SetWorkflowPolicy("person:1", e.org.ID, store.WorkflowPolicy{AutoKinds: []string{"idea", "pain"}}); err != nil {
		t.Fatal(err)
	}
	turns := []intakeTurn{{"typed", "Es wäre schön, wenn die Läufe als CSV exportiert werden könnten. Außerdem ist das Laden der Liste viel zu langsam."}}
	w := newIntakeWorld(t, e, 42, turns)
	e.provider.answer = func(system, user string) string {
		return jsonText(map[string]any{"wishes": []map[string]any{
			{"session": w.session.PublicID, "quote": "die Läufe als CSV exportiert werden könnten", "title": "Läufe als CSV exportieren", "verdict": "new", "kind": "idea"},
			{"session": w.session.PublicID, "quote": "das Laden der Liste viel zu langsam", "title": "Liste lädt zu langsam", "verdict": "new", "kind": "pain"},
		}})
	}
	e.close(t, 42, "feat: intake")
	e.tick(t)
	run := e.lastRunOf(t, "wuensche-im-pr")
	results := e.resultsOf(t, run)
	ideaRes, ok1 := resultWith(results, "idea", store.ResultAuto, "")
	painRes, ok2 := resultWith(results, "pain", store.ResultAuto, "")
	if !ok1 || !ok2 {
		t.Fatalf("results: %+v", results)
	}
	id, _ := idea.ParseRef(ideaRes.Ref)
	pa := e.St.Access(store.Principal{ID: "person:1", Label: "alice"})
	i, err := pa.IdeaView(id)
	if err != nil || i.Title != "Läufe als CSV exportieren" || i.State != idea.Open || !strings.Contains(i.Body, "die Läufe als CSV exportiert werden könnten") {
		t.Fatalf("idea: %+v %v", i, err)
	}
	var painID int64
	fmt.Sscan(strings.TrimPrefix(painRes.Ref, "PAIN-"), &painID)
	if d, err := pa.PainDetailView(painID); err != nil || d.Pain.State != pain.Active {
		t.Fatalf("pain: %+v %v", d, err)
	}
	for _, res := range []store.WorkflowResult{ideaRes, painRes} {
		if err := workflow.UndoAuto(e.St, res.ID, 1, "alice"); err != nil {
			t.Fatalf("undo %s: %v", res.Kind, err)
		}
	}
	if i, _ := pa.IdeaView(id); i.State != idea.Dismissed {
		t.Fatalf("idea after undo: %+v", i)
	}
	if d, _ := pa.PainDetailView(painID); d.Pain.State != pain.Obsolete {
		t.Fatalf("pain after undo: %+v", d.Pain)
	}
}

// The old name runs the intake with what it sees: an idea or a pain becomes a
// proposed issue (the definition declares no other kind), and a wish counts as
// captured only by an open issue, REQ-n, never by a criterion it cannot see.
func TestIntakeUnderTheOldNameProposesIssuesAndCapturesByIssueOnly(t *testing.T) {
	e := e3Web(t)
	text := "---\non: pr.merged\nuses: ghosttree/pr-wishes@v1\nresults:\n  issue: 5\nmodel: mittel\n---\n"
	if _, err := e.St.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: shellProject, Name: "alt", Text: text, Event: store.EventPRMerged, Uses: "ghosttree/pr-wishes@v1"}); err != nil {
		t.Fatal(err)
	}
	turns := []intakeTurn{{"typed", "Es wäre schön, die Läufe als CSV zu exportieren. Das Laden der Liste ist viel zu langsam. Die Auswertung der Sessions erweitern."}}
	w := newIntakeWorld(t, e, 43, turns)
	e.provider.answer = func(system, user string) string {
		return jsonText(map[string]any{"wishes": []map[string]any{
			{"session": w.session.PublicID, "quote": "die Läufe als CSV zu exportieren", "title": "CSV-Export", "verdict": "new", "kind": "idea"},
			{"session": w.session.PublicID, "quote": "Das Laden der Liste ist viel zu langsam", "title": "Liste langsam", "verdict": "new", "kind": "pain"},
			{"session": w.session.PublicID, "quote": "Die Auswertung der Sessions erweitern", "title": "Auswertung", "verdict": "captured", "ref": fmt.Sprintf("REQ-%d", w.req)},
			{"session": w.session.PublicID, "quote": "Die Auswertung der Sessions erweitern", "title": "Auswertung", "verdict": "captured", "ref": fmt.Sprintf("AC-%d.1", w.req)},
		}})
	}
	e.close(t, 43, "feat: intake")
	e.tick(t)
	run := e.lastRunOf(t, "alt")
	results := e.resultsOf(t, run)
	if countResults(results, "issue", store.ResultProposed) != 2 || countResults(results, "idea", store.ResultProposed)+countResults(results, "pain", store.ResultProposed) != 0 {
		t.Fatalf("results: %+v", results)
	}
	bal, _ := e.St.WorkflowBalanceOf(run.ID)
	if len(bal) != 1 || bal[0].Wishes != 3 || bal[0].NewRequest != 2 || bal[0].NewIdea+bal[0].NewPain != 0 || bal[0].Captured != 1 || bal[0].Discarded != 1 {
		t.Fatalf("balance: %+v", bal)
	}
}

// Gegenprobe: an entry that only the text of the pull request names is no
// entry the session or the open issues show, and a "done" needs a commit or a
// file of the change.
func TestIntakeChecksReferencesAgainstTheRecordsAndTheChange(t *testing.T) {
	e := e3Web(t)
	e.fromTemplate(t, "wuensche-im-pr")
	turns := []intakeTurn{{"typed", "Die Auswertung der Sessions erweitern. Das Laden der Liste ist viel zu langsam. Den Export als CSV anbieten."}}
	w := newIntakeWorld(t, e, 44, turns)
	e.provider.answer = func(system, user string) string {
		return jsonText(map[string]any{"wishes": []map[string]any{
			// AC-777.1 stands only in the title of the pull request.
			{"session": w.session.PublicID, "quote": "Die Auswertung der Sessions erweitern", "title": "a", "verdict": "captured", "ref": "AC-777.1"},
			// "intake" is a word of the commit message, no commit and no file.
			{"session": w.session.PublicID, "quote": "Das Laden der Liste ist viel zu langsam", "title": "b", "verdict": "done", "ref": "feat intake"},
			{"session": w.session.PublicID, "quote": "Den Export als CSV anbieten", "title": "c", "verdict": "done", "ref": "b2b2b2b"},
		}})
	}
	e.close(t, 44, "feat: AC-777.1 intake")
	e.tick(t)
	bal, _ := e.St.WorkflowBalanceOf(e.lastRunOf(t, "wuensche-im-pr").ID)
	if len(bal) != 1 || bal[0].Wishes != 1 || bal[0].Done != 1 || bal[0].Captured != 0 || bal[0].Discarded != 2 {
		t.Fatalf("balance: %+v", bal)
	}
}
