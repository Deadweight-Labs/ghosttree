package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-832: the tool workflow_run starts a run by hand, as a dry run on request,
// and answers with the link of its page; a pull request that is not merged is
// refused with the reason.
func TestWorkflowRunToolStartsADryRunAgainstAMergedPullRequest(t *testing.T) {
	ctx := context.Background()
	c, st := newTestClient(t)
	org, err := st.CreateOrg("person:1", "X", "x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimProject("person:1", pkgProject, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ConnectSourceWithInstallation("person:1", org.ID, "github", "x", 77, nil); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"open", "merged"} {
		if res, err := st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: pkgProject, HeadRemote: pkgProject, Number: 6, Action: "sync",
			Title: "feat: y", Head: "feat/y", Base: "main", DefaultBranch: "main", State: state}); err != nil || !res.Applied {
			t.Fatalf("record PR: %+v %v", res, err)
		}
	}
	s := &Server{client: c, ctxAxes: scope.Axes{Project: pkgProject, Branch: "main", Machine: "workstation-a"}}
	if _, _, err := s.handleWorkflowWrite(ctx, nil, WorkflowWriteInput{Name: "melden", Text: wfText}); err != nil {
		t.Fatal(err)
	}
	res, out, err := s.handleWorkflowRun(ctx, nil, WorkflowRunInput{Name: "melden", PR: 6, DryRun: true})
	if err != nil || !out.Run.DryRun || out.Run.SubjectID != "6" || out.Run.StartedBy != "person:1" || out.Run.State != store.RunQueued ||
		!strings.Contains(text(t, res), "dry run") || !strings.Contains(out.Link, "/workflows/runs/") {
		t.Fatalf("run: %+v %v", out, err)
	}
	if _, _, err := s.handleWorkflowRun(ctx, nil, WorkflowRunInput{Name: "melden", PR: 77}); err == nil || !strings.Contains(err.Error(), "not a merged pull request") {
		t.Fatalf("unknown PR: %v", err)
	}
}
