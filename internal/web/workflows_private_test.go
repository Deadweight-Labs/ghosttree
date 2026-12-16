package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-833, AC-833.10, AC-833.7, AC-833.8: workflows read every session of the
// project, what comes out of a private session is its owner's until it is
// accepted, a check-in reads only what is new and carries one note forward,
// and the daily look needs an open package.

// wishSession makes a session of an account at a pull request's commit, with
// typed turns, and records the commit event for it.
func wishSession(t *testing.T, e e3Env, account int64, ext, sha string, pr int64, shared bool, turns ...string) store.Session {
	t.Helper()
	id, err := e.St.UpsertSession(store.Session{Harness: "claude-code", ExternalID: ext, AccountID: account, Scope: scope.Axes{Project: shellProject}})
	if err != nil {
		t.Fatal(err)
	}
	appendTurns(t, e, id, pr, 0, turns...)
	if shared {
		pa := e.St.Access(store.Principal{ID: fmt.Sprintf("person:%d", account), Label: "x"})
		if err := e.St.SetSessionVisibility(id, pa, store.VisProject); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.St.RecordSessionGitEvents(account, "", []store.SessionGitEvent{{Harness: "claude-code", SessionExternalID: ext, Seq: 4, Kind: store.GitEventCommit, Op: "commit",
		StartedAt: "2026-11-17T09:10:00Z", EndedAt: "2026-11-17T09:10:01Z", OK: true, Branch: fmt.Sprintf("feat/e3-%d", pr), SHAs: []string{sha}}}); err != nil {
		t.Fatal(err)
	}
	s, _ := e.St.SessionByID(id)
	return s
}

// appendTurns adds typed turns after the first from ones; in each the agent
// looks at the pull request, so that it is a turn of it (REQ-881). Turn k is
// line 2k+1, its look line 2k+2.
func appendTurns(t *testing.T, e e3Env, id, pr int64, from int, turns ...string) {
	t.Helper()
	var chunks []store.Chunk
	for i, text := range turns {
		seq := 2*(from+i) + 1
		raw := jsonText(map[string]any{"type": "user", "uuid": fmt.Sprint("w", id, "-", seq), "timestamp": "2026-11-17T09:00:00Z", "message": map[string]any{"role": "user", "content": text}})
		chunks = append(chunks, store.Chunk{Seq: seq, Role: "user", Text: text, Raw: raw})
		look := jsonText(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []map[string]any{{"type": "tool_use", "id": fmt.Sprint("t", seq), "name": "Bash", "input": map[string]any{"command": fmt.Sprintf("gh pr view %d", pr)}}}}})
		chunks = append(chunks, store.Chunk{Seq: seq + 1, Role: "assistant", Raw: look})
	}
	if err := e.St.AppendChunks(id, chunks); err != nil {
		t.Fatal(err)
	}
}

func newIdeaWish(session, quote, title string) map[string]any {
	return map[string]any{"session": session, "quote": quote, "title": title, "verdict": "new", "kind": "idea"}
}

func TestAWishFromAPrivateSessionIsTheOwnersAloneUntilItIsAccepted(t *testing.T) {
	e := e3Web(t)
	e.fromTemplate(t, "wuensche-im-pr")
	sha := strings.Repeat("c3", 20)
	e.merge(t, 51, "feat: reiter", "Baut den Reiter.", store.PullCommit{SHA: sha, Title: "feat: reiter", CommittedAt: "2026-11-17T09:10:00Z"})
	annas := wishSession(t, e, 2, "anna-private", sha, 51, false, "Ich wünsche mir die Gehaltsliste im Reiter.")
	alices := wishSession(t, e, 1, "alice-shared", sha, 51, true, "Bitte auch einen CSV-Export der Läufe.")
	var prompt string
	e.provider.answer = func(system, user string) string {
		prompt = user
		return jsonText(map[string]any{"wishes": []map[string]any{
			newIdeaWish(annas.PublicID, "die Gehaltsliste im Reiter", "Gehaltsliste im Reiter"),
			newIdeaWish(alices.PublicID, "einen CSV-Export der Läufe", "CSV-Export der Läufe"),
		}})
	}
	e.close(t, 51, "feat: reiter")
	e.tick(t)

	// The run read the private session as well.
	if !strings.Contains(prompt, "Gehaltsliste") || !strings.Contains(prompt, "CSV-Export") {
		t.Fatalf("the run did not read both sessions: %s", prompt)
	}
	run := e.lastRunOf(t, "wuensche-im-pr")
	results := e.resultsOf(t, run)
	if len(results) != 2 {
		t.Fatalf("results: %+v", results)
	}
	var private, public store.WorkflowResult
	for _, r := range results {
		if r.NoteID == results[0].NoteID {
			private = r
		} else {
			public = r
		}
	}
	// The run read a private session, so every result with free text is that
	// owner's, also the one that names the shared session: the model may quote
	// one session and write from another.
	if private.ID == 0 || public.ID == 0 || public.Owner != 2 || private.Owner != 2 {
		t.Fatalf("owners: %+v", results)
	}
	// Nothing was applied by itself, though a proposal is the default anyway.
	if private.State != store.ResultProposed {
		t.Fatalf("private result: %+v", private)
	}

	// The run page of another member: the shared wish, not the private one; the
	// text of the run, which quotes it, is held back.
	runPage := e.Base + "/ui/x/shell/workflows/runs/" + itoa(run.ID)
	_, other := fetchPage(t, e.Owner, runPage)
	mustNotContain(t, "run page of another member", other, "Gehaltsliste", annas.PublicID, "anna-private")
	mustContain(t, "run page of another member", other, "Only their owners read it", alices.PublicID)
	if !strings.Contains(other, `<span>1</span><span>`) {
		t.Errorf("the balance of the shared session is missing: %s", other)
	}
	// The owner sees all of it: the text, her session, her result.
	_, mine := fetchPage(t, e.Member, runPage)
	mustContain(t, "run page of the owner", mine, "Gehaltsliste", annas.PublicID)
	mustNotContain(t, "run page of the owner", mine, "Only their owners read it")

	// The review queue.
	for name, c := range map[string]*http.Client{"owner of the project": e.Owner, "lead": e.Lead, "reviewer": e.Reviewer} {
		_, review := fetchPage(t, c, e.Base+"/ui/review")
		mustNotContain(t, "review of the "+name, review, "Gehaltsliste")
	}
	_, ownerReview := fetchPage(t, e.Owner, e.Base+"/ui/review")
	mustNotContain(t, "review of the owner of the project", ownerReview, "CSV-Export der Läufe")
	_, annaReview := fetchPage(t, e.Member, e.Base+"/ui/review")
	mustContain(t, "review of the session's owner", annaReview, "Gehaltsliste im Reiter")

	// The store says the same to every reader: notes, search and counts.
	note, err := e.St.KnowledgeByID(private.NoteID)
	if err != nil {
		t.Fatal(err)
	}
	for who, want := range map[string]bool{"person:1": false, "person:4": false, "person:5": false, "person:2": true} {
		if got := e.St.Access(store.Principal{ID: who}).CanSeeKnowledge(note); got != want {
			t.Errorf("%s reads the private proposal: %v, want %v", who, got, want)
		}
	}
	if n := e.St.WorkflowProposalsWaitingFor(shellProject, 1); n != 0 {
		t.Errorf("proposals waiting for the owner of the project: %d, want 0", n)
	}
	if n := e.St.WorkflowProposalsWaitingFor(shellProject, 2); n != 2 {
		t.Errorf("proposals waiting for the session's owner: %d, want 2", n)
	}
	if e.St.HeldFromMembers(store.HeldKnowledge, private.NoteID) == false {
		t.Error("a later run would read a proposal from a private session as members' text")
	}

	// Somebody else cannot accept it, not even by the API of the store.
	if r := postForm(t, e.shellEnv, e.Owner, "/ui/review/"+itoa(private.NoteID)+"/approve", url.Values{}); r.StatusCode != http.StatusNotFound {
		t.Errorf("approving a proposal one cannot see: %d", r.StatusCode)
	}

	// The owner (a plain member) hands it to the reviewers; the proposal is now everybody's.
	if r := postForm(t, e.shellEnv, e.Member, "/ui/review/"+itoa(private.NoteID)+"/approve", url.Values{}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("release by the owner: %d", r.StatusCode)
	}
	released, _ := e.St.WorkflowResultByID(private.ID)
	if released.Owner != 0 || released.State != store.ResultProposed {
		t.Fatalf("after the release: %+v", released)
	}
	_, after := fetchPage(t, e.Reviewer, e.Base+"/ui/review")
	mustContain(t, "review after the release", after, "Gehaltsliste im Reiter")
	// A reviewer accepts it: the idea exists.
	if r := postForm(t, e.shellEnv, e.Reviewer, "/ui/review/"+itoa(private.NoteID)+"/approve", url.Values{}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("accept by a reviewer: %d", r.StatusCode)
	}
	if done, _ := e.St.WorkflowResultByID(private.ID); done.State != store.ResultAccepted || !strings.HasPrefix(done.Ref, "IDEA-") {
		t.Fatalf("accepted: %+v", done)
	}
	// What was accepted is normal now: a page of the run shows it to the others.
	_, again := fetchPage(t, e.Lead, runPage)
	mustContain(t, "run page after the acceptance", again, "Only their owners read it") // the text of the run still quotes anna's session
}

// AC-833.7: a push on an open pull request reads what is new since the last
// look, carries one note forward ("recorded x, open y") and proposes nothing
// twice. Nothing is written to GitHub.
func TestACheckinReadsOnlyNewMessagesCarriesOneNoteAndProposesNothingTwice(t *testing.T) {
	e := e3Web(t)
	e.fromTemplate(t, "wunsch-checkin")
	sha := strings.Repeat("d4", 20)
	e.merge(t, 52, "feat: export", "Baut den Export.", store.PullCommit{SHA: sha, Title: "feat: export", CommittedAt: "2026-11-17T09:10:00Z"})
	s := wishSession(t, e, 1, "alice-checkin", sha, 52, true, "Bitte einen CSV-Export der Läufe.", "Und eine Suche im Reiter.")
	var prompts []string
	e.provider.answer = func(system, user string) string {
		prompts = append(prompts, user)
		return jsonText(map[string]any{"wishes": []map[string]any{
			newIdeaWish(s.PublicID, "einen CSV-Export der Läufe", "CSV-Export der Läufe"),
			newIdeaWish(s.PublicID, "eine Suche im Reiter", "Suche im Reiter"),
			newIdeaWish(s.PublicID, "Sortierung nach Datum im Reiter", "Sortierung"),
		}})
	}
	start := func() store.WorkflowRun {
		run, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "wunsch-checkin", PR: 52})
		if err != nil {
			t.Fatal(err)
		}
		e.tick(t)
		return run
	}
	first := start()
	if got := e.resultsOf(t, first); countResults(got, "idea", store.ResultProposed) != 2 {
		t.Fatalf("first check-in: %+v", got)
	}
	// Two new typed turns arrive; the next push is a check-in on them alone.
	appendTurns(t, e, s.ID, 52, 2, "Dazu eine Sortierung nach Datum im Reiter.")
	second := start()
	if len(prompts) != 2 {
		t.Fatalf("model calls: %d", len(prompts))
	}
	typed := intakeInput(prompts[1], "pr.sessions.user_messages")
	if !strings.Contains(typed, "[3] Dazu eine Sortierung") || strings.Contains(typed, "CSV-Export") || strings.Contains(typed, "Suche im Reiter") {
		t.Fatalf("the second look read more than what is new: %q", typed)
	}
	results := e.resultsOf(t, second)
	if countResults(results, "idea", store.ResultProposed) != 1 {
		t.Fatalf("second check-in proposals: %+v", results)
	}
	// The same wish never became a second proposal over the two check-ins.
	proposed := 0
	for _, run := range []store.WorkflowRun{first, second} {
		proposed += countResults(e.resultsOf(t, run), "idea", store.ResultProposed)
	}
	if proposed != 3 {
		t.Errorf("proposals over both check-ins: %d, want 3", proposed)
	}
	c, ok := e.St.WorkflowCheckinOf(shellProject, store.CheckinPR, "52", 1)
	if !ok || c.Checkins != 2 || c.Open != 3 || c.LastRun != second.ID {
		t.Fatalf("the note: %+v %v", c, ok)
	}
	// One note on the pull request, with a link to the last run.
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/pulls/52?tab=checks")
	mustContain(t, "the Checks tab", page, "recorded 0, open 3 (check-in 2)", "/ui/x/shell/workflows/runs/"+itoa(second.ID))
	if strings.Count(page, "recorded ") != 1 {
		t.Errorf("more than one note: %s", page)
	}
}

// AC-833.8, AC-881.9: the daily look reads what is new in each open package and
// in the turns no pull request carries, and calls no model when there is nothing.
func TestTheDailyLookNeedsAnOpenPackage(t *testing.T) {
	e := e3Web(t)
	e.fromTemplate(t, "wunsch-taeglich")
	calls := 0
	s := store.Session{}
	e.provider.answer = func(system, user string) string {
		calls++
		return jsonText(map[string]any{"wishes": []map[string]any{newIdeaWish(s.PublicID, "eine Suche im Reiter", "Suche im Reiter")}})
	}
	daily := func() store.WorkflowRun {
		run, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "wunsch-taeglich"})
		if err != nil {
			t.Fatal(err)
		}
		e.tick(t)
		got, _, err := e.St.WorkflowRunByID(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if run := daily(); run.State != store.RunSkipped || run.Reason != "no_open_package" || calls != 0 {
		t.Fatalf("without an open package: %+v, %d calls", run, calls)
	}

	sha := strings.Repeat("e5", 20)
	e.merge(t, 53, "feat: suche", "Baut die Suche.", store.PullCommit{SHA: sha, Title: "feat: suche", CommittedAt: "2026-11-17T09:10:00Z"})
	s = wishSession(t, e, 1, "alice-daily", sha, 53, true, "Ich hätte gern eine Suche im Reiter.")
	// Opening the pull request made its package (the server binds one to every pull request).
	if open, err := e.St.OpenWorkPackages(shellProject); err != nil || len(open) != 1 || open[0].PR != 53 {
		t.Fatalf("open packages: %+v %v", open, err)
	}
	run := daily()
	if run.State != store.RunDone || calls != 1 {
		t.Fatalf("with an open package: %+v, %d calls", run, calls)
	}
	if got := e.resultsOf(t, run); countResults(got, "idea", store.ResultProposed) != 1 {
		t.Fatalf("results: %+v", got)
	}
	// Nothing new the next day: no call.
	if run := daily(); run.State != store.RunDone || calls != 1 {
		t.Fatalf("a day without news: %+v, %d calls", run, calls)
	}
	if c, ok := e.St.WorkflowCheckinOf(shellProject, store.CheckinPR, "53", 1); !ok || c.Checkins != 1 || c.New != 1 {
		t.Fatalf("the note of the package's pull request: %+v %v", c, ok)
	}
}

// AC-881.9: a message typed in a turn that no pull request, package or issue
// carries is judged by the project's daily look, exactly once; turns of a pull
// request are left to its own runs.
func TestTheDailyLookJudgesUnassignedMessagesExactlyOnce(t *testing.T) {
	e := e3Web(t)
	e.fromTemplate(t, "wunsch-taeglich")
	id, err := e.St.UpsertSession(store.Session{Harness: "claude-code", ExternalID: "alice-loose", AccountID: 1, Scope: scope.Axes{Project: shellProject}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	typed := func(seq int, at time.Time, text string) store.Chunk {
		return store.Chunk{Seq: seq, Role: "user", Text: text, Raw: jsonText(map[string]any{"type": "user", "uuid": fmt.Sprint("l", seq), "timestamp": at.Format(time.RFC3339), "message": map[string]any{"role": "user", "content": text}})}
	}
	look := store.Chunk{Seq: 2, Role: "assistant", Raw: jsonText(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []map[string]any{{"type": "tool_use", "id": "t2", "name": "Bash", "input": map[string]any{"command": "gh pr view 99"}}}}})}
	if err := e.St.AppendChunks(id, []store.Chunk{
		typed(1, now.Add(-2*time.Hour), "Im PR bitte noch die Tests ergänzen."), look,
		typed(3, now.Add(-time.Hour), "Eigentlich hätte ich gern eine Suche über alle Läufe."),
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.St.SetSessionVisibility(id, e.St.Access(store.Principal{ID: "person:1", Label: "alice"}), store.VisProject); err != nil {
		t.Fatal(err)
	}
	// Pull request 99 is open: its own runs read its turn.
	if _, err := e.St.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: shellProject, HeadRemote: shellProject, Number: 99, Action: "opened",
		Title: "offen", Head: "feat/offen", Base: "main", DefaultBranch: "main", State: "open"}); err != nil {
		t.Fatal(err)
	}
	s, _ := e.St.SessionByID(id)
	var prompts []string
	e.provider.answer = func(system, user string) string {
		prompts = append(prompts, user)
		return jsonText(map[string]any{"wishes": []map[string]any{newIdeaWish(s.PublicID, "eine Suche über alle Läufe", "Suche über alle Läufe")}})
	}
	daily := func() store.WorkflowRun {
		run, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "wunsch-taeglich"})
		if err != nil {
			t.Fatal(err)
		}
		e.tick(t)
		got, _, err := e.St.WorkflowRunByID(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	run := daily()
	part := e.lastRunOf(t, "wunsch-taeglich")
	if run.State != store.RunDone || part.ID == run.ID || part.SubjectKind != store.CheckinUnassigned || part.State != store.RunDone || len(prompts) != 1 {
		t.Fatalf("first daily look: %+v, its run of the shared sessions %+v, %d calls", run, part, len(prompts))
	}
	got := intakeInput(prompts[0], "pr.sessions.user_messages")
	if !strings.Contains(got, "[2] Eigentlich hätte ich gern eine Suche") || strings.Contains(got, "Tests ergänzen") {
		t.Fatalf("the daily look read: %q", got)
	}
	if res := e.resultsOf(t, part); countResults(res, "idea", store.ResultProposed) != 1 {
		t.Fatalf("results: %+v", res)
	}
	daily()
	if part := e.lastRunOf(t, "wunsch-taeglich"); len(prompts) != 1 || part.State != store.RunSkipped {
		t.Fatalf("the message was judged twice: %+v, %d calls", part, len(prompts))
	}
}

// Review of PR #377, finding 5: the daily look reads the unassigned turns of each
// owner's private sessions in a run of its own. A private session hides its
// owner's run only, never the packages of the day or the shared sessions.
func TestThePrivateSessionsOfTheDailyLookHideOnlyTheirOwnersRun(t *testing.T) {
	e := e3Web(t)
	e.fromTemplate(t, "wunsch-taeglich")
	now := time.Now().UTC()
	loose := func(ext string, account int64, shared bool, text string) store.Session {
		id, err := e.St.UpsertSession(store.Session{Harness: "claude-code", ExternalID: ext, AccountID: account, Scope: scope.Axes{Project: shellProject}})
		if err != nil {
			t.Fatal(err)
		}
		raw := jsonText(map[string]any{"type": "user", "uuid": ext, "timestamp": now.Add(-time.Hour).Format(time.RFC3339), "message": map[string]any{"role": "user", "content": text}})
		if err := e.St.AppendChunks(id, []store.Chunk{{Seq: 1, Role: "user", Text: text, Raw: raw}}); err != nil {
			t.Fatal(err)
		}
		if shared {
			if err := e.St.SetSessionVisibility(id, e.St.Access(store.Principal{ID: fmt.Sprintf("person:%d", account), Label: "x"}), store.VisProject); err != nil {
				t.Fatal(err)
			}
		}
		s, _ := e.St.SessionByID(id)
		return s
	}
	shared := loose("alice-shared", 1, true, "Ich hätte gern eine Suche über alle Läufe.")
	private := loose("anna-private", 2, false, "Ich hätte gern einen Dark Mode.")
	e.provider.answer = func(system, user string) string {
		ref, quote := shared.PublicID, "eine Suche über alle Läufe"
		if strings.Contains(user, private.PublicID) {
			ref, quote = private.PublicID, "einen Dark Mode"
		}
		return jsonText(map[string]any{"wishes": []map[string]any{newIdeaWish(ref, quote, quote)}})
	}
	parent, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: "wunsch-taeglich"})
	if err != nil {
		t.Fatal(err)
	}
	e.tick(t)
	runs, err := e.St.WorkflowRunsIn(shellProject, store.WorkflowRunFilter{Workflow: "wunsch-taeglich", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]store.WorkflowRun{}
	for _, r := range runs {
		if r.ID != parent.ID {
			parts[r.SubjectKind+":"+r.SubjectID] = r
		}
	}
	if len(parts) != 2 || parts["unassigned:0"].ID == 0 || parts["unassigned:2"].ID == 0 {
		t.Fatalf("runs of the daily look: %+v", runs)
	}
	if owners := e.St.WorkflowRunPrivateOwners(parent.ID); len(owners) != 0 {
		t.Errorf("the daily run is private: %v", owners)
	}
	if owners := e.St.WorkflowRunPrivateOwners(parts["unassigned:0"].ID); len(owners) != 0 {
		t.Errorf("the run of the shared sessions is private: %v", owners)
	}
	if owners := e.St.WorkflowRunPrivateOwners(parts["unassigned:2"].ID); len(owners) != 1 || owners[0] != 2 {
		t.Errorf("the run of anna's private session: %v", owners)
	}
	if res := e.resultsOf(t, parts["unassigned:0"]); countResults(res, "idea", store.ResultProposed) != 1 {
		t.Errorf("results of the shared run: %+v", res)
	}
}

// AC-833.10: the setting of the organization is on its settings page, for its
// owner only; it asks for the number it shares and acts on the sessions there are.
func TestTheOrganizationSettingForSharingSessionsIsTheOwnersAndNamesTheNumber(t *testing.T) {
	e := e3Web(t)
	sess := func(ext string, account int64) int64 {
		id, err := e.St.UpsertSession(store.Session{Harness: "claude-code", ExternalID: ext, AccountID: account, Scope: scope.Axes{Project: shellProject}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	annas, alices := sess("anna-org", 2), sess("alice-org", 1)
	visibility := func(id int64) string {
		s, err := e.St.SessionByID(id)
		if err != nil {
			t.Fatal(err)
		}
		return s.Visibility
	}
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/orgs?org=alpha")
	mustContain(t, "settings of the owner", page, `action="/ui/orgs/session-sharing"`, "Share sessions", "Switch on and share 2 private sessions", "makes 2 private sessions")
	_, member := fetchPage(t, e.Member, e.Base+"/ui/orgs?org=alpha")
	mustNotContain(t, "settings of a member", member, "/ui/orgs/session-sharing")

	// Without the number the owner read, nothing happens; a member cannot do it at all.
	if status, _ := e.aiPost(t, e.Owner, "alpha", "/ui/orgs/session-sharing", url.Values{"on": {"1"}, "confirm": {"1"}}); status != http.StatusConflict {
		t.Errorf("a wrong number: %d", status)
	}
	if status, _ := e.aiPost(t, e.Member, "alpha", "/ui/orgs/session-sharing", url.Values{"on": {"1"}, "confirm": {"2"}}); status == http.StatusSeeOther {
		t.Errorf("a member switched the organization's setting: %d", status)
	}
	if visibility(annas) != store.VisPrivate || visibility(alices) != store.VisPrivate {
		t.Fatal("a refused request shared a session")
	}
	if status, _ := e.aiPost(t, e.Owner, "alpha", "/ui/orgs/session-sharing", url.Values{"on": {"1"}, "confirm": {"2"}}); status != http.StatusSeeOther {
		t.Fatalf("the owner switches on: %d", status)
	}
	if visibility(annas) != store.VisProject || visibility(alices) != store.VisProject {
		t.Errorf("sessions after switching on: %q %q", visibility(annas), visibility(alices))
	}
	_, on := fetchPage(t, e.Owner, e.Base+"/ui/orgs?org=alpha")
	mustContain(t, "settings after switching on", on, "Shared with members", "Switch off (shared sessions stay shared)")
}

// AC-833.10: the reasons and proofs of the verdicts of a merge close are model
// text from the inputs; on the page of a run that read private sessions of
// others they are not shown, the criteria they are about stay.
func TestVerdictTextOfARunThatReadPrivateSessionsIsHiddenFromOthers(t *testing.T) {
	e := e3Web(t)
	req, err := e.St.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: "Auswertung", Scope: scope.Axes{Project: shellProject}, Person: "alice"},
		Criteria: []string{"Etwas ist messbar"}, AuthorID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.St.SetWorkflowTriggerAsOperator(store.WorkflowTrigger{Project: shellProject, Workflow: "ghosttree/echo", EventKind: store.EventIdeaCreated, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.St.RecordWorkflowEvent(store.WorkflowEventInput{Kind: store.EventIdeaCreated, Project: shellProject, SubjectKind: "idea", SubjectID: "1",
		Origin: store.EventOrigin{Kind: store.OriginHuman, Person: "alice"}, DedupeKey: "idea.created:verdicts"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.St.DispatchWorkflowEvents(10); err != nil {
		t.Fatal(err)
	}
	run, _, ok, err := e.St.ClaimWorkflowRun()
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if err := e.St.FinishWorkflowRun(run.ID, store.WorkflowRunOutcome{State: store.RunDone, Result: "ok", Inputs: "x", Output: "y"}); err != nil {
		t.Fatal(err)
	}
	if err := e.St.SetWorkflowVerdicts(run.ID, []store.WorkflowVerdict{{RunID: run.ID, RequestID: req.Request.ID, Number: 1, Role: "pflicht", Verdict: store.VerdictMet,
		Proof: "commit:abcdef123456", Reason: "Die Gehaltsliste wird gezeigt, sagte Anna privat"}}); err != nil {
		t.Fatal(err)
	}
	page := e.Base + "/ui/x/shell/workflows/runs/" + itoa(run.ID)
	_, before := fetchPage(t, e.Owner, page)
	mustContain(t, "verdicts of a run without private sessions", before, "Gehaltsliste wird gezeigt", "abcdef123456")
	if err := e.St.SetWorkflowRunPrivate(run.ID, []int64{2}); err != nil {
		t.Fatal(err)
	}
	_, other := fetchPage(t, e.Owner, page)
	mustContain(t, "verdicts for another member", other, "AC-"+itoa(req.Request.ID)+".1")
	mustNotContain(t, "verdicts for another member", other, "Gehaltsliste wird gezeigt", "abcdef123456")
	_, mine := fetchPage(t, e.Member, page)
	mustContain(t, "verdicts for the owner of the private session", mine, "Gehaltsliste wird gezeigt", "abcdef123456")
}

// Review of PR #377, finding 6: a dry run keeps no line, so the next live run
// reads the same messages; a merge started by hand reads every assigned
// message again, a real merge only what came after the check-ins; the stored
// line never goes back.
func TestDryAndManualRunsAndTheStoredLine(t *testing.T) {
	e := e3Web(t)
	e.fromTemplate(t, "wunsch-checkin")
	e.fromTemplate(t, "wuensche-im-pr")
	sha := strings.Repeat("f6", 20)
	e.merge(t, 54, "feat: export", "Baut den Export.", store.PullCommit{SHA: sha, Title: "feat: export", CommittedAt: "2026-11-17T09:10:00Z"})
	s := wishSession(t, e, 1, "alice-lines", sha, 54, true, "Bitte einen CSV-Export der Läufe.", "Und eine Suche im Reiter.")
	var prompts []string
	e.provider.answer = func(system, user string) string {
		prompts = append(prompts, user)
		return jsonText(map[string]any{"wishes": []map[string]any{newIdeaWish(s.PublicID, "einen CSV-Export der Läufe", "CSV-Export der Läufe")}})
	}
	start := func(workflow string, dry bool) {
		t.Helper()
		if _, err := e.St.StartWorkflowRun("person:1", store.WorkflowStartInput{Project: shellProject, Workflow: workflow, PR: 54, DryRun: dry}); err != nil {
			t.Fatal(err)
		}
		e.tick(t)
	}
	line := func() int { return e.St.WorkflowSeenSeq(shellProject, store.CheckinPR, "54")[s.PublicID] }
	start("wunsch-checkin", true)
	if len(prompts) != 1 || line() != 0 {
		t.Fatalf("dry check-in: %d calls, line %d", len(prompts), line())
	}
	start("wunsch-checkin", false)
	if len(prompts) != 2 || !strings.Contains(intakeInput(prompts[1], "pr.sessions.user_messages"), "CSV-Export") || line() != 3 {
		t.Fatalf("live check-in after a dry one: %d calls, line %d", len(prompts), line())
	}
	// The real merge reads after the check-in: nothing new, no call.
	e.close(t, 54, "feat: export")
	e.tick(t)
	if merge := e.lastRunOf(t, "wuensche-im-pr"); len(prompts) != 2 || merge.Manual() || !strings.Contains(merge.Result, "no model call") {
		t.Fatalf("the real merge read again: %d calls, %+v", len(prompts), merge)
	}
	// A merge started by hand, dry or not, reads every assigned message again;
	// the line stays.
	start("wuensche-im-pr", true)
	start("wuensche-im-pr", false)
	if len(prompts) != 4 || !strings.Contains(intakeInput(prompts[3], "pr.sessions.user_messages"), "[1] Bitte einen CSV-Export") || line() != 3 {
		t.Fatalf("merges by hand: %d calls, line %d", len(prompts), line())
	}
}
