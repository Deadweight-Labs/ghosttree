package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/config"
)

const workflowRunUsage = `usage: ctx workflow run <name> [--project <remote>] [--pr N | --idea N] [--event <kind>]
         [--dry-run] [--json]

Starts a run of a workflow by hand (REQ-832), against a merged pull request
(--pr), an idea (--idea) or, for a workflow on a schedule, with neither. The
server queues the run and the engine takes it at its next round; the answer
names the run and its page. --dry-run calls the model and checks the results
but writes nothing: no proposal, no note, no automatic approval. --event picks
the trigger when an idea workflow has two (idea.created or
idea.discussion_closed). Only leads and owners of the project may; the hourly
cap of the workflow applies. It runs on the server, never on a database
directly.`

// workflowRun is ctx workflow run (REQ-832).
func workflowRun(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("workflow run", flag.ContinueOnError)
	fs.SetOutput(stdout)
	project := fs.String("project", "", "project (default: the project of this directory)")
	pr := fs.Int64("pr", 0, "number of a merged pull request")
	idea := fs.Int64("idea", 0, "number of an idea")
	event := fs.String("event", "", "kind of event, when the workflow has several for the subject")
	dry := fs.Bool("dry-run", false, "call the model and check the results, write nothing")
	asJSON := fs.Bool("json", false, "print the run as JSON")
	var name string
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		name, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if name == "" && fs.NArg() == 1 {
		name = fs.Arg(0)
	} else if fs.NArg() > 0 {
		name = ""
	}
	if name == "" {
		fmt.Fprintln(stdout, workflowRunUsage)
		return 2
	}
	cfg, err := config.Load()
	if err != nil || cfg.ServerURL == "" {
		fmt.Fprintf(stdout, "no server configured (%s); run 'ctx setup'\n", config.Path())
		return 1
	}
	p := *project
	if p == "" {
		p = currentAxes(cfg.Machine).Project
	}
	if p == "" {
		fmt.Fprintln(stdout, "no project: name one with --project")
		return 2
	}
	c := client.New(cfg)
	run, err := c.RunWorkflow(p, name, client.WorkflowRunSpec{PR: *pr, Idea: *idea, Event: *event, DryRun: *dry})
	if err != nil {
		fmt.Fprintf(stdout, "workflow run: %v\n", err)
		return 1
	}
	link := clientBuilder(c, p).WorkflowRun(run.ID)
	if *asJSON {
		out, _ := json.MarshalIndent(struct {
			ID       int64  `json:"id"`
			Workflow string `json:"workflow"`
			State    string `json:"state"`
			DryRun   bool   `json:"dry_run"`
			Subject  string `json:"subject,omitempty"`
			URL      string `json:"url,omitempty"`
		}{run.ID, run.Workflow, run.State, run.DryRun, run.SubjectKind + ":" + run.SubjectID, link}, "", "  ")
		fmt.Fprintln(stdout, string(out))
		return 0
	}
	kind := "run"
	if run.DryRun {
		kind = "dry run"
	}
	fmt.Fprintf(stdout, "%s %d of %s %s (%s)\n", kind, run.ID, run.Workflow, run.State, subjectText(run.SubjectKind, run.SubjectID))
	if link != "" {
		fmt.Fprintln(stdout, link)
	}
	return 0
}

func subjectText(kind, id string) string {
	switch kind {
	case "pr":
		return "PR #" + id
	case "idea":
		return "IDEA-" + id
	}
	return "no subject"
}
