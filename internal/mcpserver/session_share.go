package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// SessionShareInput is the session_share tool.
type SessionShareInput struct {
	Project string `json:"project,omitempty" jsonschema:"remote like github.com/owner/repo; omit for all your projects"`
}

// handleSessionShare only reads. Sharing a person's private transcripts with a
// project is that person's decision: it is switched on in the web page of the
// profile or by ctx in a terminal, never by an agent (REQ-833).
func (s *Server) handleSessionShare(_ context.Context, _ *mcp.CallToolRequest, in SessionShareInput) (*mcp.CallToolResult, any, error) {
	rows, err := s.client.SessionShareSettings()
	if err != nil {
		return nil, nil, err
	}
	project := strings.TrimSpace(in.Project)
	var b strings.Builder
	for _, r := range rows {
		if project != "" && r.Project != project {
			continue
		}
		fmt.Fprintf(&b, "%s | new sessions shared: %t | %d sessions, %d private\n", r.Project, r.Default, r.Mine, r.Private)
	}
	if b.Len() == 0 {
		return textResult("no session of yours in " + orAll(project)), nil, nil
	}
	b.WriteString("Only the person can change this: ")
	if base := s.client.ServerURL(); base != "" {
		b.WriteString(base + "/ui/settings#sessions or ")
	}
	b.WriteString("`ctx session share --default on|off --project <remote>` / `--backfill` in a terminal.\n")
	return textResult(b.String()), nil, nil
}

func orAll(project string) string {
	if project == "" {
		return "any project"
	}
	return project
}

func (s *Server) registerSessionShareTool(srv *mcp.Server) {
	closed := false
	mcp.AddTool(srv, &mcp.Tool{Name: "session_share", Description: "Read whether your sessions in a project are shared with its members (setting for new sessions, how many are private). Read only: the person switches it on in the web profile or with ctx in a terminal.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &closed}}, s.handleSessionShare)
}
