package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/config"
	"github.com/Deadweight-Labs/ghosttree/internal/mcpserver"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/server"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// callHarness plays Claude Code: one ctx mcp for the session, its hook before
// every call, the id of the call in both.
type callHarness struct {
	t       *testing.T
	session *mcp.ClientSession
	st      *store.Store
	req     requestdomain.Detail
	n       int
	calls   int
}

func newCallHarness(t *testing.T, cwd string, criteria int) *callHarness {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("GHOSTTREE_HOOKS", "")
	t.Setenv(agentIDEnv, "")
	for _, k := range []string{"CODEX_SESSION_ID", "CODEX_THREAD_ID", "OPENCODE_SESSION_ID"} {
		t.Setenv(k, "")
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "main-session")
	t.Chdir(cwd)
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	token, err := st.AddPerson("alice")
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(server.New(st))
	t.Cleanup(web.Close)
	c := client.New(config.Config{ServerURL: web.URL, Token: token, Machine: "box"})
	ax := scope.Axes{Project: "github.com/x/y", Machine: "box"}
	h := &callHarness{t: t, st: st}
	var texts []string
	for i := range criteria {
		texts = append(texts, fmt.Sprintf("Kriterium %d", i))
	}
	if h.req, err = st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "change", Title: "Auftrag", Scope: scope.Axes{Project: ax.Project}, Person: "alice"}, Criteria: texts}); err != nil {
		t.Fatal(err)
	}
	srv := mcpserver.NewServer(c, ax)
	anchorByCall(c, srv)
	serverT, clientT := mcp.NewInMemoryTransports()
	if _, err := srv.NewMCP("test").Connect(context.Background(), serverT, nil); err != nil {
		t.Fatal(err)
	}
	h.session, err = mcp.NewClient(&mcp.Implementation{Name: "claude", Version: "test"}, nil).Connect(context.Background(), clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.session.Close() })
	return h
}

// hook runs `ctx hook pause-gate` the way Claude Code does and returns the id.
func (h *callHarness) hook(cwd, agent string) string {
	h.t.Helper()
	h.calls++
	id := fmt.Sprintf("toolu_%d", h.calls)
	in := map[string]string{"session_id": "main-session", "tool_name": "mcp__ghosttree__request", "tool_use_id": id, "cwd": cwd}
	if agent != "" {
		in["agent_id"] = agent
	}
	raw, _ := json.Marshal(in)
	var out bytes.Buffer
	if code := cmdHookWith(bytes.NewReader(raw), []string{"pause-gate", "--harness", "claude"}, &out); code != 0 || out.Len() != 0 {
		h.t.Fatalf("hook: %d %q", code, out.String())
	}
	return id
}

// met meets the next criterion with the call id and returns the anchor of its
// proof as branch@commit, "" without one.
func (h *callHarness) met(id string) string {
	h.t.Helper()
	i := h.n
	h.n++
	if err := h.meet(i, id); err != nil {
		h.t.Fatal(err)
	}
	return h.anchor(i)
}

func (h *callHarness) meet(i int, id string) error {
	p := &mcp.CallToolParams{Name: "request", Arguments: map[string]any{"action": "criterion_met", "request_id": h.req.Request.ID,
		"criterion_id": h.req.Criteria[i].ID, "evidence_kind": "test", "evidence_ref": "TestX"}}
	if id != "" {
		p.Meta = mcp.Meta{"claudecode/toolUseId": id}
	}
	res, err := h.session.CallTool(context.Background(), p)
	if err != nil {
		return err
	}
	if res.IsError {
		return fmt.Errorf("tool error: %+v", res.Content[0])
	}
	return nil
}

func (h *callHarness) anchor(i int) string {
	h.t.Helper()
	d, err := h.st.RequestByID(h.req.Request.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	a := d.Criteria[i].Evidence[0].GitAnchor
	if a == nil {
		return ""
	}
	return a.Branch + "@" + a.Commit
}

// callRepo is a repository on main with a worktree under .claude/worktrees on a
// branch and a commit of its own.
func callRepo(t *testing.T) (repo, worktree, mainAnchor, subAnchor string) {
	t.Helper()
	repo = gitRepo(t)
	gitIn(t, repo, "checkout", "-q", "-b", "main")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "one")
	worktree = filepath.Join(repo, ".claude", "worktrees", "agent-1")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "worktree-agent-1", worktree)
	gitIn(t, worktree, "commit", "-q", "--allow-empty", "-m", "two")
	return repo, worktree, "main@" + headOf(t, repo), "worktree-agent-1@" + headOf(t, worktree)
}

func headOf(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestAProofFromASubagentCarriesTheCommitOfItsWorktree(t *testing.T) {
	repo, worktree, mainAnchor, subAnchor := callRepo(t)
	h := newCallHarness(t, repo, 8)
	if got := h.met(h.hook(worktree, "agent-1")); got != subAnchor {
		t.Errorf("subagent: %q, want %q", got, subAnchor)
	}
	if got := h.met(h.hook(repo, "")); got != mainAnchor {
		t.Errorf("main agent: %q, want %q", got, mainAnchor)
	}
	// What cannot be told stays empty, never the commit of the main session.
	if got := h.met("toolu_without_hook"); got != "" {
		t.Errorf("no record: %q", got)
	}
	if got := h.met(""); got != "" {
		t.Errorf("no id: %q", got)
	}
	other := gitRepo(t)
	gitIn(t, other, "commit", "-q", "--allow-empty", "-m", "elsewhere")
	if got := h.met(h.hook(other, "agent-2")); got != "" {
		t.Errorf("subagent in another repository: %q", got)
	}
	if got := h.met(h.hook(other, "")); got != mainAnchor {
		t.Errorf("main agent that stepped out: %q, want %q", got, mainAnchor)
	}
	id := h.hook(worktree, "agent-1")
	if got := h.met(id); got != subAnchor {
		t.Errorf("subagent again: %q", got)
	}
	if got := h.met(id); got != "" {
		t.Errorf("a record was used twice: %q", got)
	}
}

// Calls of several agents run at once; none takes the commit of another.
func TestProofsWrittenAtOnceKeepTheirOwnCommit(t *testing.T) {
	repo, worktree, mainAnchor, subAnchor := callRepo(t)
	const n = 12
	h := newCallHarness(t, repo, n)
	want := make([]string, n)
	errs := make(chan error, n)
	for i := range n {
		id := ""
		if i%2 == 0 {
			id, want[i] = h.hook(worktree, "agent-1"), subAnchor
		} else {
			id, want[i] = h.hook(repo, ""), mainAnchor
		}
		go func() { errs <- h.meet(i, id) }()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	for i := range n {
		if got := h.anchor(i); got != want[i] {
			t.Errorf("proof %d: %q, want %q", i, got, want[i])
		}
	}
}

// A session started inside a worktree has a ctx mcp of its own there.
func TestAServerOfItsOwnInAWorktreeKeepsAnchoringThere(t *testing.T) {
	_, worktree, _, subAnchor := callRepo(t)
	h := newCallHarness(t, worktree, 2)
	if got := h.met(h.hook(worktree, "")); got != subAnchor {
		t.Errorf("own server: %q, want %q", got, subAnchor)
	}
	// Codex sends no id and has no such hook: the directory of the process.
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Setenv("CODEX_THREAD_ID", "codex-session")
	if got := h.met(""); got != subAnchor {
		t.Errorf("codex: %q, want %q", got, subAnchor)
	}
}

func TestOnlyGhosttreeCallsLeaveARecordAndOldOnesGo(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	dir := filepath.Join(state, "ghosttree", "call-dirs")
	for _, in := range []string{
		`{"tool_name":"Bash","tool_use_id":"toolu_1","cwd":"/x"}`,
		`{"tool_name":"mcp__browser__click","tool_use_id":"toolu_2","cwd":"/x"}`,
		`{"tool_name":"mcp__ghosttree__pain","tool_use_id":"../toolu_3","cwd":"/x"}`,
		`{"tool_name":"mcp__ghosttree__pain","tool_use_id":"toolu_4","cwd":""}`,
	} {
		noteCallDir([]byte(in))
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("records: %v", entries)
	}
	for _, id := range []string{"toolu_old", "toolu_new"} {
		noteCallDir([]byte(`{"tool_name":"mcp__plugin_x_ghosttree__pain","tool_use_id":"` + id + `","cwd":"/x"}`))
	}
	past := time.Now().Add(-2 * callDirKeep)
	if err := os.Chtimes(filepath.Join(dir, "toolu_old"), past, past); err != nil {
		t.Fatal(err)
	}
	sweepCallDirs()
	if _, ok := takeCallDir("toolu_old"); ok {
		t.Error("the old record is still there")
	}
	if rec, ok := takeCallDir("toolu_new"); !ok || rec.CWD != "/x" || rec.Subagent {
		t.Errorf("record = %+v, %v", rec, ok)
	}
}
