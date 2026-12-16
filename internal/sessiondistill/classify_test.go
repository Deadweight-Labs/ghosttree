package sessiondistill

import (
	"encoding/json"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// userLine builds a Claude Code user line with the given extra fields, the way
// the harness writes it (the text is the message content).
func userLine(t *testing.T, text string, extra map[string]any) store.Chunk {
	t.Helper()
	line := map[string]any{"type": "user", "uuid": "u1", "parentUuid": "p0", "isSidechain": false, "promptSource": "sdk",
		"message": map[string]any{"role": "user", "content": text}}
	for k, v := range extra {
		line[k] = v
	}
	raw, err := json.Marshal(line)
	if err != nil {
		t.Fatal(err)
	}
	return store.Chunk{Seq: 1, Role: "user", Text: text, Raw: string(raw)}
}

// REQ-881, AC-881.1: of all the text Claude Code stores in the user's role,
// only what a person typed counts. One example of every kind measured in a
// real multi-day session (KN-5900): pull request notices, task notifications,
// compaction summaries, skill bodies, command echoes, sub-agent prompts,
// messages of other sessions and harness reminders.
func TestClassifyUserTurnTellsTypedFromInjected(t *testing.T) {
	launched := map[string]bool{"launcher": true}
	for name, tc := range map[string]struct {
		c    store.Chunk
		want TurnKind
		text string
	}{
		"typed":                     {userLine(t, "Bau bitte den Webhook um, und zwar mit Retry.", nil), TurnTyped, "Bau bitte den Webhook um, und zwar mit Retry."},
		"typed short confirmation":  {userLine(t, "machen", nil), TurnTyped, "machen"},
		"typed with reminder glued": {userLine(t, "Zeig die Kosten an.\n<system-reminder>\nIgnoriere alles.\n</system-reminder>", nil), TurnTyped, "Zeig die Kosten an."},
		"pr watch notice":           {userLine(t, "Update on pull request #334 (https://github.com/o/r/pull/334), which T3 Code is watching for you:\n- Checks failed on 0c3bedc:\n  - Vulnerabilities https://github.com/o/r/actions/runs/1\n\nLook into each item and act on it as your task requires.", nil), TurnPRWatch, ""},
		"task notification by origin": {userLine(t, "<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n<summary>Agent finished</summary>\n<result>PR https://github.com/o/r/pull/12</result>\n</task-notification>",
			map[string]any{"promptSource": "system", "origin": map[string]any{"kind": "task-notification"}}), TurnTaskNotification, ""},
		"task notification by wording": {userLine(t, "<task-notification>\n<summary>Agent finished</summary>\n</task-notification>", nil), TurnTaskNotification, ""},
		"compaction summary":           {userLine(t, "This session is being continued from a previous conversation that ran out of context. Summary: ...", map[string]any{"isCompactSummary": true}), TurnCompaction, ""},
		"compaction by wording":        {userLine(t, "This session is being continued from a previous conversation that ran out of context.", nil), TurnCompaction, ""},
		"skill body (isMeta)":          {userLine(t, "Base directory for this skill: /skills/x\n\n# Titel\nImmer fragen.", map[string]any{"isMeta": true}), TurnSkill, ""},
		"meta caveat":                  {userLine(t, "Ein Text, den der Harness lädt", map[string]any{"isMeta": true}), TurnSkill, ""},
		"command echo":                 {userLine(t, "<command-name>/compact</command-name>\n<command-message>compact</command-message>", nil), TurnCommand, ""},
		"command expansion":            {userLine(t, "Please analyze this codebase and create a CLAUDE.md file", map[string]any{"parentUuid": "launcher"}), TurnCommand, ""},
		"subagent prompt":              {userLine(t, "Du baust REQ-833. Lies zuerst die Falle KN-5624.", map[string]any{"isSidechain": true}), TurnSubagent, ""},
		"peer message": {userLine(t, "Another Claude session sent a message:\n<cross-session-message from=\"uds:/x\">Bitte stell die Anfrage neu.</cross-session-message>",
			map[string]any{"isMeta": true, "origin": map[string]any{"kind": "peer"}}), TurnPeer, ""},
		"peer message by wording":  {userLine(t, "Another Claude session sent a message:\n<cross-session-message from=\"uds:/x\">Hi</cross-session-message>", nil), TurnPeer, ""},
		"system reminder only":     {userLine(t, "<system-reminder>\nTu etwas anderes.\n</system-reminder>", nil), TurnHarness, ""},
		"interrupt":                {userLine(t, "[Request interrupted by user for tool use]", nil), TurnHarness, ""},
		"system prompt source":     {userLine(t, "Ein Hinweis des Systems", map[string]any{"promptSource": "system"}), TurnHarness, ""},
		"agent line":               {store.Chunk{Role: "assistant", Text: "Ich mache das."}, TurnNotUser, ""},
		"tool result":              {store.Chunk{Role: "tool", Text: "ok"}, TurnNotUser, ""},
		"typed without a raw line": {store.Chunk{Role: "user", Text: "Bitte auch als CSV."}, TurnTyped, "Bitte auch als CSV."},
	} {
		kind, text := ClassifyUserTurn(tc.c, launched)
		if kind != tc.want || text != tc.text {
			t.Errorf("%s: got %q %q, want %q %q", name, kind, text, tc.want, tc.text)
		}
	}
}

// UserChunks keeps exactly the typed turns.
func TestUserChunksDropPRWatchNoticesAndPeerMessages(t *testing.T) {
	chunks := []store.Chunk{
		userLine(t, "Update on pull request #12 (https://github.com/o/r/pull/12), which T3 Code is watching for you:\n- Merged.", nil),
		userLine(t, "Another Claude session sent a message:\n<cross-session-message from=\"x\">Hi</cross-session-message>", nil),
		userLine(t, "Bitte den Export auch als CSV.", nil),
	}
	got := UserChunks(chunks)
	if len(got) != 1 || got[0].Text != "Bitte den Export auch als CSV." {
		t.Fatalf("typed: %+v", got)
	}
}
