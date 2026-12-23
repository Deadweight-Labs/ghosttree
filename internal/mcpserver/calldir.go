package mcpserver

import (
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// toolUseMeta is where Claude Code puts the id of the tool call into the _meta
// of tools/call. Its PreToolUse hook gets the same id (measured with 2.1.355).
const toolUseMeta = "claudecode/toolUseId"

// callDirWait is how long a write waits for writes made in another directory.
const callDirWait = 3 * time.Second

// callDirs knows the directory the running writes were made in. One process
// serves a session and all its subagents, and those work in worktrees of their
// own, so the directory of the process says nothing about a call (REQ-928).
//
// The client asks for the git state without knowing which call it writes for.
// Therefore writes of different directories take turns; one that waited too long
// runs anyway, and while two directories are active neither gets an answer: no
// anchor rather than the wrong one.
type callDirs struct {
	dirOf func(toolUseID string) string

	mu     sync.Mutex
	active map[string]int
	left   chan struct{}
}

// SetCallDir sets how the directory of a tool call is found from its id, which is
// empty when the harness sends none. The function answers "" when it does not
// know, and is asked once per call.
func (s *Server) SetCallDir(f func(toolUseID string) string) { s.calls.dirOf = f }

// CallDir is the directory of the write that runs now, "" when it is unknown or
// not the same for all running writes.
func (s *Server) CallDir() string {
	s.calls.mu.Lock()
	defer s.calls.mu.Unlock()
	if len(s.calls.active) != 1 {
		return ""
	}
	for dir := range s.calls.active {
		return dir
	}
	return ""
}

func (c *callDirs) of(call *mcp.CallToolRequest) string {
	if c.dirOf == nil {
		return ""
	}
	id, _ := call.Params.Meta[toolUseMeta].(string)
	return c.dirOf(id)
}

func (c *callDirs) enter(dir string) func() {
	deadline := time.NewTimer(callDirWait)
	defer deadline.Stop()
	c.mu.Lock()
	for late := false; !late && len(c.active) > 0 && c.active[dir] == 0; {
		left := c.left
		c.mu.Unlock()
		select {
		case <-left:
		case <-deadline.C:
			late = true
		}
		c.mu.Lock()
	}
	if c.active == nil {
		c.active = map[string]int{}
	}
	if c.left == nil {
		c.left = make(chan struct{})
	}
	c.active[dir]++
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.active[dir]--; c.active[dir] == 0 {
			delete(c.active, dir)
			close(c.left)
			c.left = make(chan struct{})
		}
	}
}
