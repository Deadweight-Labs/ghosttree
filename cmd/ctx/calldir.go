package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/collector"
	"github.com/Deadweight-Labs/ghosttree/internal/gitanchor"
	"github.com/Deadweight-Labs/ghosttree/internal/mcpserver"
	"github.com/Deadweight-Labs/ghosttree/internal/privatefile"
)

// The git anchor of a write comes from the directory of the agent that made the
// call (REQ-928). Claude Code runs one ctx mcp for a session and its subagents,
// and a subagent with a worktree of its own shares it. What the process cannot
// see, the PreToolUse hook can: it gets the directory of the calling agent and
// the id of the call, and the call carries the same id. The hook leaves the
// directory under that id; ctx mcp takes it from there.

// callDir is what the hook leaves for one call.
type callDir struct {
	CWD string `json:"cwd"`
	// Subagent: the call was made inside a subagent (agent_id is set).
	Subagent bool `json:"subagent,omitempty"`
}

// callDirKeep is how long a record nobody took is kept: the call was denied.
const callDirKeep = 24 * time.Hour

var toolUseID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func callDirPath() (string, error) {
	root := os.Getenv("XDG_STATE_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(root, "ghosttree", "call-dirs"), nil
}

// noteCallDir records the directory of a ghosttree tool call from the
// PreToolUse payload. A failure costs the anchor of that call, nothing else.
func noteCallDir(raw []byte) {
	var in struct {
		ToolName  string `json:"tool_name"`
		ToolUseID string `json:"tool_use_id"`
		AgentID   string `json:"agent_id"`
		CWD       string `json:"cwd"`
	}
	if json.Unmarshal(raw, &in) != nil || !strings.HasPrefix(in.ToolName, "mcp__") || !strings.Contains(in.ToolName, "ghosttree") ||
		!toolUseID.MatchString(in.ToolUseID) || !filepath.IsAbs(in.CWD) {
		return
	}
	dir, err := callDirPath()
	if err != nil || os.MkdirAll(dir, 0o700) != nil {
		return
	}
	if rec, err := json.Marshal(callDir{CWD: in.CWD, Subagent: in.AgentID != ""}); err == nil {
		_ = privatefile.Write(filepath.Join(dir, in.ToolUseID), rec)
	}
}

// takeCallDir reads the record of a call and removes it.
func takeCallDir(id string) (callDir, bool) {
	dir, err := callDirPath()
	if err != nil || !toolUseID.MatchString(id) {
		return callDir{}, false
	}
	path := filepath.Join(dir, id)
	raw, err := os.ReadFile(path)
	if err != nil {
		return callDir{}, false
	}
	_ = os.Remove(path)
	var rec callDir
	return rec, json.Unmarshal(raw, &rec) == nil && rec.CWD != ""
}

// sweepCallDirs removes the records of calls that never arrived.
func sweepCallDirs() {
	dir, err := callDirPath()
	if err != nil {
		return
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > callDirKeep {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// mcpCallDir is the directory the call with this id was made in, "" when that is
// not certain. Only Claude Code shares the process with subagents: other
// harnesses send no id and get the directory of the process. Under Claude Code a
// call without a record could be a subagent's, so it gets none.
//
// Limit: the hook reports the directory the harness keeps for the agent. A
// subagent started in the main checkout that changes into a worktree with cd in
// Bash keeps the main checkout there, so its writes are anchored to that one.
// Neither the hook nor the call says more.
func mcpCallDir(id string) string {
	own, err := os.Getwd()
	if err != nil {
		own = ""
	}
	if id == "" && currentSessionHarness() != "claude-code" {
		return own
	}
	rec, ok := takeCallDir(id)
	switch {
	case !ok:
		return ""
	case collector.SameRepository(rec.CWD, own):
		return rec.CWD
	case rec.Subagent:
		return ""
	}
	// The main agent stepped out of its repository; what it writes is still about
	// the one the session belongs to.
	return own
}

// anchorByCall gives every write the git state of the directory its call was
// made in. The state is read per write, because the agent moves HEAD between
// two; without git the anchor is empty and the write goes without it.
func anchorByCall(c *client.Client, srv *mcpserver.Server) {
	sweepCallDirs()
	srv.SetCallDir(mcpCallDir)
	c.SetAnchorSource(func() gitanchor.Anchor { return collector.ResolveAnchor(srv.CallDir()) })
}
