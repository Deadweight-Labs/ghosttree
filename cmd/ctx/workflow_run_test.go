package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/config"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-832: ctx workflow run starts a run by hand over the API, as a dry run on
// request, and prints the run with the address of its page, or as JSON.
func TestWorkflowRunStartsARunByHandOverTheAPI(t *testing.T) {
	e := newWTEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if err := config.Save(config.Config{ServerURL: e.url, Token: e.token, Machine: "m"}); err != nil {
		t.Fatal(err)
	}
	orgs, err := e.st.ListOrgs("person:1")
	if err != nil || len(orgs) == 0 {
		t.Fatalf("orgs: %v %v", orgs, err)
	}
	if _, err := e.st.ConnectSourceWithInstallation("person:1", orgs[0].ID, "github", "alpha", 77, nil); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"open", "merged"} {
		if res, err := e.st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: wtProject, HeadRemote: wtProject, Number: 8, Action: "sync",
			Title: "feat: z", Head: "feat/z", Base: "main", DefaultBranch: "main", State: state}); err != nil || !res.Applied {
			t.Fatalf("record PR: %+v %v", res, err)
		}
	}
	if res, err := e.c.SaveWorkflow(wtProject, "abgleich", "---\non: pr.merged\nuses: ghosttree/echo\n---\n", "v1", 0); err != nil || res.Saved == nil {
		t.Fatalf("seed: %+v %v", res, err)
	}
	run := func(args ...string) (int, string) {
		var out bytes.Buffer
		code := cmdWorkflow(append([]string{"run"}, args...), &out)
		return code, out.String()
	}

	code, out := run("abgleich", "--project", wtProject, "--pr", "8", "--dry-run")
	if code != 0 || !strings.Contains(out, "dry run 1 of abgleich queued (PR #8)") || !strings.Contains(out, "/workflows/runs/1") {
		t.Fatalf("dry run: %d %s", code, out)
	}
	code, out = run("--project", wtProject, "--pr", "8", "--json", "abgleich")
	var js struct {
		ID     int64  `json:"id"`
		DryRun bool   `json:"dry_run"`
		State  string `json:"state"`
		URL    string `json:"url"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &js) != nil || js.ID != 2 || js.DryRun || js.State != store.RunQueued || !strings.Contains(js.URL, "/workflows/runs/2") {
		t.Fatalf("json: %d %s", code, out)
	}
	runs, err := e.st.WorkflowRunsIn(wtProject, store.WorkflowRunFilter{})
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs: %+v %v", runs, err)
	}
	for _, r := range runs {
		if r.StartedBy != "person:1" || r.SubjectID != "8" || r.DryRun != (r.ID == 1) {
			t.Fatalf("run %d: %+v", r.ID, r)
		}
	}
	if code, out = run("abgleich", "--project", wtProject, "--pr", "99"); code != 1 || !strings.Contains(out, "not a merged pull request") {
		t.Fatalf("unknown PR: %d %s", code, out)
	}
	if code, out = run("abgleich", "--project", wtProject, "--pr", "-2"); code != 1 || !strings.Contains(out, "positive") {
		t.Fatalf("negative PR: %d %s", code, out)
	}
	if err := e.st.SetWorkflowDefEnabled("person:1", wtProject, "abgleich", false); err != nil {
		t.Fatal(err)
	}
	if code, out = run("abgleich", "--project", wtProject, "--pr", "8"); code != 1 || !strings.Contains(out, "switched off") {
		t.Fatalf("switched off: %d %s", code, out)
	}
	if code, out = run("--project", wtProject, "--pr", "8"); code != 2 || !strings.Contains(out, "usage: ctx workflow run") {
		t.Fatalf("no name: %d %s", code, out)
	}
	if code, out = run("abgleich", "zwei", "--pr", "8"); code != 2 {
		t.Fatalf("two names: %d %s", code, out)
	}
}
