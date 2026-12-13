package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// InsightsGetInput is the insights_get tool (context_get with action=insights).
type InsightsGetInput struct {
	Project string `json:"project,omitempty" jsonschema:"the project; default: the current one"`
	From    string `json:"from,omitempty" jsonschema:"first day, YYYY-MM-DD; default: twelve buckets back"`
	To      string `json:"to,omitempty" jsonschema:"last day, YYYY-MM-DD; default: today"`
	Bucket  string `json:"bucket,omitempty" jsonschema:"week (default) or month"`
	Branch  string `json:"branch,omitempty" jsonschema:"only objects on this branch"`
	Package int64  `json:"package,omitempty" jsonschema:"only requests of this work package (PKG-n as a number)"`
	Feature int64  `json:"feature,omitempty" jsonschema:"only objects that touch this feature (FEAT-n as a number)"`
	Label   string `json:"label,omitempty" jsonschema:"only objects with this label"`
}

func (s *Server) handleInsightsGet(_ context.Context, _ *mcp.CallToolRequest, in InsightsGetInput) (*mcp.CallToolResult, store.Insights, error) {
	project, err := s.readProject(in.Project)
	if err != nil {
		return nil, store.Insights{}, err
	}
	out, err := s.client.Insights(project, client.InsightsParams{
		From: in.From, To: in.To, Bucket: in.Bucket, Branch: in.Branch, Label: in.Label, Package: in.Package, Feature: in.Feature,
	})
	if err != nil {
		return nil, store.Insights{}, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s, %s to %s per %s\n", out.Project, out.From, out.To, out.Bucket)
	for _, p := range out.Pulse {
		fmt.Fprintf(&b, "last %d days: %d done, %d new, %d open packages, %d merged PRs, %d active agents\n",
			p.Days, p.Done.N, p.New.N, p.OpenPackages.N, p.MergedPRs.N, p.Agents.N)
	}
	for _, k := range store.InsightKinds {
		fmt.Fprintf(&b, "%s: created %d, done %d, dropped %d\n", k, out.Total.Created[k].N, out.Total.Done[k].N, out.Total.Dropped[k].N)
	}
	lt := out.Total.LeadTime
	fmt.Fprintf(&b, "lead time: median %.1f h, p90 %.1f h over %d requests; open now %d; criteria met %d; workflow runs %d, $%.2f\n",
		lt.MedianHours, lt.P90Hours, lt.N, out.Total.Open.N, out.Total.Criteria["met"].N, out.Total.Workflow.Runs.N, out.Total.Workflow.CostUSD)
	return textResult(b.String()), out, nil
}
