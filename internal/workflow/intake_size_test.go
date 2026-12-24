package workflow

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/chunktext"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/transcript"
)

// intakeInputs are the inputs the intake reads besides the pull request itself.
var intakeSessionInputs = []string{"pr.sessions.user_messages", "pr.sessions.assistant", WishesRelatedInput, "pr.sessions.changes"}

// typedBefore is what the intake read as typed messages before REQ-881: every
// user line of the session whose text a harness does not mark (a pull request
// notice, a peer message and a scheduled prompt passed), up to the old bound,
// from the first 5000 lines.
func typedBefore(chunks []store.Chunk) int {
	total := 0
	for i, c := range chunks {
		if i == 5000 {
			break
		}
		if c.Role != "user" || !transcript.TypedPrompt(transcript.ClassifyPrompt(c.Text)) {
			continue
		}
		n := min(len(strings.TrimSpace(c.Text)), maxMessageChars)
		if total+n > maxMessagesChars {
			break
		}
		total += n
	}
	return total
}

// REQ-881, AC-881.3: on a long session in miniature (sixty typed messages over
// days, a few turns on the pull request, pull request notices, task
// notifications and compaction summaries in the user's role, 120 open issues
// in the project), the intake reads the messages of the pull request's turns
// and a few candidates, not the whole session and every open criterion.
func TestIntakeInputsOnALongSessionAreAFractionOfBefore(t *testing.T) {
	w := newSessionWorld(t)
	for i := 0; i < 120; i++ {
		if _, err := w.st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: fmt.Sprintf("Offenes Thema %d der Plattform", i), Scope: scope.Axes{Project: project}, Person: "robin"},
			Criteria: []string{strings.Repeat("Ein Kriterium mit etwas Text, ", 6), strings.Repeat("Noch ein Kriterium, ", 8), "Drittes Kriterium", "Viertes Kriterium"}, AuthorID: 1}); err != nil {
			t.Fatal(err)
		}
	}
	id, err := w.st.UpsertSession(store.Session{Harness: "claude-code", ExternalID: "days", AccountID: 1, Scope: scope.Axes{Project: project}})
	if err != nil {
		t.Fatal(err)
	}
	var chunks []store.Chunk
	seq := 0
	next := func() int { seq++; return seq }
	user := func(text string) {
		chunks = append(chunks, typedLine(next(), fmt.Sprintf("2026-12-%02dT%02d:%02d:00Z", 13+seq/2000, (seq/60)%24, seq%60), text))
	}
	injected := func(text string, extra string) {
		n := next()
		chunks = append(chunks, store.Chunk{Seq: n, Role: "user", Text: text, Raw: fmt.Sprintf(`{"type":"user"%s,"message":{"role":"user","content":%q}}`, extra, text)})
	}
	for i := 0; i < 60; i++ {
		user(fmt.Sprintf("Nachricht %d: %s", i, strings.Repeat("ich hätte gern, dass die Läufe schneller laden und besser aussehen, ", 4)))
		chunks = append(chunks, answerLine(next(), strings.Repeat("Ich habe mir das angesehen und schlage Folgendes vor. ", 15)))
		switch {
		case i%10 == 3:
			chunks = append(chunks, toolLine(next(), "Bash", `{"command":"gh pr view 42"}`))
		case i%10 == 7:
			chunks = append(chunks, toolLine(next(), "Bash", `{"command":"gh pr merge 43 --squash"}`))
		}
		for k := 0; k < 3; k++ {
			injected(fmt.Sprintf("Update on pull request #%d (https://github.com/alpha/app/pull/%d), which T3 Code is watching for you:\n- Checks failed.\n\n%s", 40+k, 40+k, strings.Repeat("Look into each item and act on it. ", 10)), "")
		}
		injected("<task-notification>\n<summary>Agent finished</summary>\n<result>"+strings.Repeat("Bericht des Agenten. ", 100)+"</result>\n</task-notification>", `,"origin":{"kind":"task-notification"}`)
		if i%20 == 19 {
			injected("This session is being continued from a previous conversation that ran out of context. "+strings.Repeat("Zusammenfassung. ", 400), `,"isCompactSummary":true`)
		}
	}
	if err := w.st.AppendChunks(id, chunks); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.DB().Exec(`INSERT INTO session_prs(session_id,project,pr,source,recorded_at) VALUES(?,?,42,'merged','2026-12-01T00:00:00Z')`, id, project); err != nil {
		t.Fatal(err)
	}

	a := w.assemblerFor(store.EventPRMerged, 42)
	ctx := context.Background()
	after := 0
	sizes := map[string]int{}
	for _, name := range intakeSessionInputs {
		v, _ := a.value(ctx, name)
		sizes[name] = len(v)
		after += len(v)
	}
	criteria, _ := a.value(ctx, "requests.criteria")
	before := typedBefore(chunks) + len(criteria)
	t.Logf("before: typed %d + all open criteria %d = %d characters (without the whole session's writes, answers, changes, agents)", typedBefore(chunks), len(criteria), before)
	t.Logf("after: %v = %d characters (%.1f %%)", sizes, after, 100*float64(after)/float64(before))
	if got := messagesOf(a.sessions()); len(got) != 6 {
		t.Fatalf("messages of the turns of pull request 42: %d, want 6", len(got))
	}
	if after*5 > before {
		t.Errorf("the intake reads %d characters, more than a fifth of %d", after, before)
	}
}

// A measurement on a real transcript, run by hand (REQ-881, AC-881.3):
//
//	GHOSTTREE_INTAKE_TRANSCRIPT=~/.claude/projects/<dir>/<session>.jsonl \
//	GHOSTTREE_INTAKE_REPO=deadweight-labs/ghosttree GHOSTTREE_INTAKE_PRS=372,374 \
//	go test -run TestMeasureIntakeOnARealTranscript -v ./internal/workflow/
//
// The transcript goes into a throwaway store as a session of the test project
// (addresses of the repository are rewritten to it). Only the evidence inside
// the transcript assigns turns here: the server's git events and the issues of
// packages are not in a local file, so a prod run assigns at least as many.
func TestMeasureIntakeOnARealTranscript(t *testing.T) {
	path, repo := os.Getenv("GHOSTTREE_INTAKE_TRANSCRIPT"), os.Getenv("GHOSTTREE_INTAKE_REPO")
	if path == "" || repo == "" {
		t.Skip("set GHOSTTREE_INTAKE_TRANSCRIPT, GHOSTTREE_INTAKE_REPO and GHOSTTREE_INTAKE_PRS")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rewrite := regexp.MustCompile(`(?i)github\.com/` + regexp.QuoteMeta(repo) + `\b`)
	var chunks []store.Chunk
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		line := rewrite.ReplaceAllString(sc.Text(), "github.com/alpha/app")
		p := chunktext.ParseClaudeLine([]byte(line))
		role := p.Role
		if role == "" {
			role = "other"
		}
		chunks = append(chunks, store.Chunk{Seq: len(chunks), Role: role, Text: p.Text, Raw: line})
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	w := newSessionWorld(t)
	id, err := w.st.UpsertSession(store.Session{Harness: "claude-code", ExternalID: "real", AccountID: 1, Scope: scope.Axes{Project: project}})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(chunks); i += 2000 {
		if err := w.st.AppendChunks(id, chunks[i:min(i+2000, len(chunks))]); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("before (whole session as typed messages, old filter, first 5000 lines, cut at %d): %d characters", maxMessagesChars, typedBefore(chunks))
	for _, s := range strings.Split(os.Getenv("GHOSTTREE_INTAKE_PRS"), ",") {
		pr, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		if err != nil {
			continue
		}
		if _, err := w.st.DB().Exec(`INSERT OR IGNORE INTO session_prs(session_id,project,pr,source,recorded_at) VALUES(?,?,?,'merged','2026-12-01T00:00:00Z')`, id, project, pr); err != nil {
			t.Fatal(err)
		}
		a := w.assemblerFor(store.EventPRMerged, pr)
		sizes, total := map[string]int{}, 0
		for _, name := range intakeSessionInputs {
			v, _ := a.value(context.Background(), name)
			sizes[name] = len(v)
			total += len(v)
		}
		t.Logf("PR #%d: %d typed messages; %v = %d characters", pr, len(messagesOf(a.sessions())), sizes, total)
		for _, m := range messagesOf(a.sessions()) {
			t.Logf("  %s", strings.ReplaceAll(cut(m, 100), "\n", " "))
		}
	}
}
