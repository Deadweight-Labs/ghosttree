package sessionturns

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

const project = "github.com/deadweight-labs/ghosttree"

// fixture builds the lines of a Claude Code session.
type fixture struct {
	t      *testing.T
	chunks []store.Chunk
	minute int
}

func (tr *fixture) line(role string, v map[string]any) {
	tr.t.Helper()
	tr.minute++
	v["timestamp"] = fmt.Sprintf("2026-12-14T10:%02d:00Z", tr.minute%60)
	v["cwd"] = "/home/robin/ghosttree"
	v["gitBranch"] = "feat/unrelated-999"
	raw, err := json.Marshal(v)
	if err != nil {
		tr.t.Fatal(err)
	}
	text := ""
	if m, ok := v["message"].(map[string]any); ok {
		if s, ok := m["content"].(string); ok {
			text = s
		}
	}
	tr.chunks = append(tr.chunks, store.Chunk{Seq: len(tr.chunks) + 1, Role: role, Text: text, Raw: string(raw)})
}

func (tr *fixture) typed(text string) int {
	tr.line("user", map[string]any{"type": "user", "uuid": fmt.Sprintf("u%d", len(tr.chunks)), "message": map[string]any{"role": "user", "content": text}})
	return len(tr.chunks)
}

func (tr *fixture) say(text string) {
	tr.line("assistant", map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}})
}

// call is a tool call and its result in the next line; it returns the line of the call.
func (tr *fixture) call(tool string, input map[string]any, output string) int {
	id := fmt.Sprintf("call%d", len(tr.chunks))
	tr.line("assistant", map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": id, "name": tool, "input": input}}}})
	at := len(tr.chunks)
	tr.line("tool", map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": output}}}})
	return at
}

func (tr *fixture) injected(text string, extra map[string]any) {
	v := map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}}
	for k, x := range extra {
		v[k] = x
	}
	tr.line("user", v)
}

func (tr *fixture) turns() []Turn { return Segment("claude-code", project, tr.chunks) }

func turnOf(t *testing.T, turns []Turn, message string) Turn {
	t.Helper()
	for _, x := range turns {
		if x.Message == message {
			return x
		}
	}
	t.Fatalf("no turn %q in %+v", message, turns)
	return Turn{}
}

// REQ-881, AC-881.2: a turn is a typed message and everything until the next;
// what arrives in the user's role meanwhile (a pull request notice, a task
// notification) starts no turn.
func TestSegmentCutsAtTypedMessagesOnly(t *testing.T) {
	tr := &fixture{t: t}
	tr.say("Vorspann")
	tr.typed("Bau den Export.")
	tr.say("Soll ich den Export auch als CSV anbieten? Dann brauche ich noch eine Spalte für das Datum.")
	tr.injected("Update on pull request #12 (https://github.com/deadweight-labs/ghosttree/pull/12), which T3 Code is watching for you:\n- Merged.", nil)
	tr.injected("<task-notification>\n<summary>Agent done</summary>\n</task-notification>", map[string]any{"origin": map[string]any{"kind": "task-notification"}})
	tr.typed("machen")
	turns := tr.turns()
	if len(turns) != 3 || turns[0].N != 0 || turns[1].N != 1 || turns[2].N != 2 {
		t.Fatalf("turns: %+v", turns)
	}
	if !turns[1].Contains(4) || !turns[1].Contains(5) || turns[2].Contains(5) {
		t.Errorf("the notices belong to the first turn: %+v", turns[1])
	}
	if got := turns[2].Previous; got == "" || got[:10] != "Soll ich d" {
		t.Errorf("a confirmation carries the proposal before it: %q", got)
	}
	if !turns[1].Unassigned() {
		t.Errorf("a pull request notice is no evidence: %+v", turns[1].Signals)
	}
}

// Every kind of evidence, one turn each.
func TestEveryKindOfEvidenceAssignsItsTurn(t *testing.T) {
	tr := &fixture{t: t}
	tr.typed("gh view")
	tr.call("Bash", map[string]any{"command": "gh pr view 372 --json state"}, `{"state":"MERGED"}`)
	tr.typed("gh merge")
	tr.call("Bash", map[string]any{"command": "cd /home/robin/.t3/worktrees/ghosttree/t3-1 && gh pr checks 373 && gh pr merge 374 --squash"}, "ok")
	tr.typed("gh api")
	tr.call("Bash", map[string]any{"command": "gh api repos/{owner}/{repo}/pulls/375/comments"}, "[]")
	tr.typed("create")
	tr.call("Bash", map[string]any{"command": "gh pr create --base dev --title x"}, "https://github.com/Deadweight-Labs/ghosttree/pull/376\n")
	tr.typed("delegate")
	tr.call("Agent", map[string]any{"description": "Worker", "prompt": "bau es"}, "Fertig. PR https://github.com/deadweight-labs/ghosttree/pull/377, head abc1234, checks green.")
	tr.typed("background")
	tr.injected("<task-notification>\n<summary>Agent finished</summary>\n<result>PR https://github.com/deadweight-labs/ghosttree/pull/378</result>\n</task-notification>", map[string]any{"origin": map[string]any{"kind": "task-notification"}})
	tr.typed("issue create")
	tr.call("mcp__ghosttree__request", map[string]any{"action": "create", "title": "x"}, `{"state":"open","changed":"created","request_id":856,"open_criteria":2}`)
	tr.typed("issue start")
	tr.call("mcp__ghosttree__request", map[string]any{"action": "start_work", "request_id": 881}, `{"work":{"id":537,"request_id":881}}`)
	tr.typed("criterion")
	tr.call("mcp__ghosttree__request", map[string]any{"action": "criterion_met", "request_id": "REQ-882", "criterion_id": 1}, "ok")
	tr.typed("old name")
	tr.call("mcp__ghosttree__request_start_work", map[string]any{"request_id": 883}, "ok")
	tr.typed("package")
	tr.call("mcp__ghosttree__package", map[string]any{"action": "create", "branch": "pkg/x", "requests": []any{map[string]any{"request_id": 884}}}, `{"changed":"created","package_id":183}`)
	tr.typed("bind")
	tr.call("mcp__ghosttree__package", map[string]any{"action": "set", "package_id": 183, "pr": 334}, `{"changed":"set","package_id":183,"pr":334}`)
	commit := tr.typed("commit")
	tr.call("Bash", map[string]any{"command": "git commit -m x"}, "[feat/x abc1234] x")
	turns := tr.turns()

	for _, tc := range []struct {
		message string
		kind    string
		prs     []int64
		reqs    []int64
		pkgs    []int64
	}{
		{"gh view", SignalGHCommand, []int64{372}, nil, nil},
		{"gh merge", SignalGHCommand, []int64{373, 374}, nil, nil},
		{"gh api", SignalGHCommand, []int64{375}, nil, nil},
		{"create", SignalPRURL, []int64{376}, nil, nil},
		{"delegate", SignalPRURL, []int64{377}, nil, nil},
		{"background", SignalPRURL, []int64{378}, nil, nil},
		{"issue create", SignalRequestCreated, nil, []int64{856}, nil},
		{"issue start", SignalRequestStarted, nil, []int64{881}, nil},
		{"criterion", SignalRequestWorked, nil, []int64{882}, nil},
		{"old name", SignalRequestStarted, nil, []int64{883}, nil},
		{"package", SignalPackage, nil, []int64{884}, []int64{183}},
		{"bind", SignalPackagePR, []int64{334}, nil, []int64{183}},
	} {
		got := turnOf(t, turns, tc.message)
		if !got.HasSignal(tc.kind) || !slices.Equal(got.PRs(), tc.prs) || !slices.Equal(got.Requests(), tc.reqs) || !slices.Equal(got.Packages(), tc.pkgs) {
			t.Errorf("%s: %+v (prs %v, requests %v, packages %v)", tc.message, got.Signals, got.PRs(), got.Requests(), got.Packages())
		}
	}
	// A git event of the session lands in the turn that holds its line.
	if c := turnOf(t, turns, "commit"); !c.Unassigned() {
		t.Fatalf("a commit without a git event is no evidence by itself: %+v", c.Signals)
	}
	AddGit(turns, []GitSignal{{Seq: commit + 1, PR: 380}, {Seq: 0, PR: 0}})
	if c := turnOf(t, turns, "commit"); !c.HasSignal(SignalGit) || !slices.Equal(c.PRs(), []int64{380}) {
		t.Errorf("git: %+v", c.Signals)
	}
}

// Not evidence: the pull requests of another repository, a listing of many,
// a failed command, the pr-link lines of a client, cwd and git branch.
func TestWhatIsNoEvidence(t *testing.T) {
	tr := &fixture{t: t}
	tr.typed("other repo")
	tr.call("Bash", map[string]any{"command": "gh pr view 5 -R someone/else"}, "https://github.com/someone/else/pull/5")
	tr.typed("listing")
	tr.call("Bash", map[string]any{"command": "gh pr list --json url"}, `[{"url":"https://github.com/deadweight-labs/ghosttree/pull/1"},{"url":"https://github.com/deadweight-labs/ghosttree/pull/2"},{"url":"https://github.com/deadweight-labs/ghosttree/pull/3"},{"url":"https://github.com/deadweight-labs/ghosttree/pull/4"}]`)
	tr.typed("pr-link")
	tr.line("other", map[string]any{"type": "pr-link", "prNumber": 173, "prUrl": "https://github.com/deadweight-labs/ghosttree/pull/173"})
	tr.typed("read only")
	tr.call("Read", map[string]any{"file_path": "/x/README.md"}, "see https://github.com/deadweight-labs/ghosttree/pull/9")
	tr.call("mcp__ghosttree__context_search", map[string]any{"query": "PR #231"}, "KN-1 ... https://github.com/deadweight-labs/ghosttree/pull/231")
	tr.call("mcp__ghosttree__package", map[string]any{"action": "get", "package_id": 184}, `{"package_id":184}`)
	tr.typed("chatter")
	tr.say("PR #300 ist gemergt, siehe https://github.com/deadweight-labs/ghosttree/pull/300")
	for _, x := range tr.turns() {
		if x.N > 0 && !x.Unassigned() {
			t.Errorf("%q is assigned: %+v", x.Message, x.Signals)
		}
	}
}

func TestShortenKeepsStartAndEnd(t *testing.T) {
	long := ""
	for i := 0; i < 200; i++ {
		long += "wort "
	}
	long += "Soll ich?"
	got := shorten(long, 60)
	if len([]rune(got)) > 60 || got[len(got)-9:] != "Soll ich?" {
		t.Errorf("shortened: %q", got)
	}
}

// Review of PR #377, finding 4: what looked like evidence and was none.
func TestWrongPullRequestsAreNoEvidence(t *testing.T) {
	tr := &fixture{t: t}
	tr.typed("foreign cd")
	tr.call("Bash", map[string]any{"command": "cd ~/Projects/other && gh pr view 5"}, "title: other")
	tr.typed("foreign git -C")
	tr.call("Bash", map[string]any{"command": "git -C /srv/other pull && gh api repos/{owner}/{repo}/pulls/6"}, "{}")
	tr.typed("quoted number")
	tr.call("Bash", map[string]any{"command": `gh pr merge --squash --subject "fix 3 bugs"`}, "merged")
	tr.typed("escaped quotes")
	tr.call("Bash", map[string]any{"command": `bash -lc "gh pr merge --squash --subject \"fix 4 bugs\""`}, "merged")
	tr.typed("number after flags")
	tr.call("Bash", map[string]any{"command": "gh pr checks --interval 10"}, "ok")
	tr.typed("body of a view")
	tr.call("Bash", map[string]any{"command": "gh pr view --json body"}, "https://github.com/deadweight-labs/ghosttree/pull/377\nfollows https://github.com/deadweight-labs/ghosttree/pull/375 and https://github.com/deadweight-labs/ghosttree/pull/349")
	tr.typed("numbered view")
	tr.call("Bash", map[string]any{"command": "gh pr view 380 --json body"}, "after https://github.com/deadweight-labs/ghosttree/pull/375")
	tr.typed("inputs of other tools")
	tr.call("Edit", map[string]any{"file_path": "CHANGELOG.md", "new_string": "(https://github.com/deadweight-labs/ghosttree/pull/12)"}, "ok")
	tr.call("mcp__ghosttree__context_remember", map[string]any{"body": "see https://github.com/deadweight-labs/ghosttree/pull/13"}, "ok")
	tr.call("mcp__t3-code__unwatch_pull_request", map[string]any{"url": "https://github.com/deadweight-labs/ghosttree/pull/14"}, "ok")
	tr.call("Bash", map[string]any{"command": "cat <<'EOF' > notes.md\nhttps://github.com/deadweight-labs/ghosttree/pull/15\nEOF"}, "")
	tr.typed("own worktree")
	tr.call("Bash", map[string]any{"command": "cd /home/robin/.t3/worktrees/ghosttree/t3-2 && gh pr view 381 && cd internal/store && gh pr merge #382 --squash"}, "ok")
	tr.typed("repo first")
	tr.call("Bash", map[string]any{"command": `gh pr view -R deadweight-labs/ghosttree "383" && gh pr view https://github.com/deadweight-labs/ghosttree/pull/384 && gh pr view https://github.com/other/repo/pull/7`}, "ok")
	turns := tr.turns()
	for _, tc := range []struct {
		message string
		prs     []int64
	}{
		{"foreign cd", nil},
		{"foreign git -C", nil},
		{"quoted number", nil},
		{"escaped quotes", nil},
		{"number after flags", nil},
		{"body of a view", []int64{377}},
		{"numbered view", []int64{380}},
		{"inputs of other tools", nil},
		{"own worktree", []int64{381, 382}},
		{"repo first", []int64{383, 384}},
	} {
		if got := turnOf(t, turns, tc.message); !slices.Equal(got.PRs(), tc.prs) {
			t.Errorf("%s: %v, want %v (%+v)", tc.message, got.PRs(), tc.prs, got.Signals)
		}
	}
}
