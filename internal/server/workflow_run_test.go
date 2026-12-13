package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-832: POST /api/workflows/{name}/run starts a run by hand for leads and
// owners only; a member, a guest and a run's own token are refused; the run
// names its starter and carries the dry-run mark; the hourly cap answers 429.
func TestRunningAWorkflowByHandOverTheAPIIsForLeadsAndOwners(t *testing.T) {
	old := store.WorkflowTriggerHourlyCap
	store.WorkflowTriggerHourlyCap = 2
	defer func() { store.WorkflowTriggerHourlyCap = old }()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	st.SetAccessMode(store.AccessMode{Enforce: true})
	ownerToken, err := st.AddPerson("robin")
	if err != nil {
		t.Fatal(err)
	}
	memberToken, err := st.AddPerson("Mia")
	if err != nil {
		t.Fatal(err)
	}
	const project = "github.com/alpha/app"
	org, err := st.CreateOrg("person:1", "Alpha", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimProject("person:1", project, "alpha"); err != nil {
		t.Fatal(err)
	}
	code, _, err := st.CreateInvitation("person:1", org.ID, "", store.OrgMember, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AcceptInvitation("person:2", code); err != nil {
		t.Fatal(err)
	}
	if err := st.SetProjectRole("person:1", project, "person:2", store.RoleMember, false, store.RoleViaCLI); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ConnectSourceWithInstallation("person:1", org.ID, "github", "alpha", 77, nil); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"open", "merged"} {
		if res, err := st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: 4, Action: "sync",
			Title: "feat: x", Head: "feat/x", Base: "main", DefaultBranch: "main", State: state}); err != nil || !res.Applied {
			t.Fatalf("record PR: %+v %v", res, err)
		}
	}
	if _, err := st.SaveWorkflowDef("person:1", store.WorkflowDefSave{Project: project, Name: "melden", Text: "---\non: pr.merged\nuses: ghosttree/echo\n---\n",
		Event: store.EventPRMerged, Uses: "ghosttree/echo"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(st))
	t.Cleanup(srv.Close)
	post := func(token string, body map[string]any) (int, []byte) {
		resp := req(t, "POST", srv.URL+"/api/workflows/melden/run", token, body)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp.StatusCode, raw
	}

	if code, raw := post(memberToken, map[string]any{"project": project, "pr": 4}); code != http.StatusForbidden {
		t.Fatalf("member: %d %s", code, raw)
	}
	if runs, _ := st.WorkflowRunsIn(project, store.WorkflowRunFilter{}); len(runs) != 0 {
		t.Fatalf("a refused request queued a run: %+v", runs)
	}
	code1, raw := post(ownerToken, map[string]any{"project": project, "pr": 4, "dry_run": true})
	var run store.WorkflowRun
	if code1 != http.StatusOK || json.Unmarshal(raw, &run) != nil || !run.DryRun || run.StartedBy != "person:1" || run.SubjectID != "4" || run.State != store.RunQueued || run.Workflow != "melden" {
		t.Fatalf("owner: %d %s", code1, raw)
	}
	if code, raw := post(ownerToken, map[string]any{"project": project, "pr": 99}); code != http.StatusBadRequest {
		t.Fatalf("unknown PR: %d %s", code, raw)
	}
	if code, raw := post(ownerToken, map[string]any{"project": project, "pr": 4}); code != http.StatusOK {
		t.Fatalf("second run: %d %s", code, raw)
	}
	if code, raw := post(ownerToken, map[string]any{"project": project, "pr": 4}); code != http.StatusTooManyRequests {
		t.Fatalf("third run in the hour: %d %s", code, raw)
	}

	// A run's own token never starts a run.
	claimed, _, ok, err := st.ClaimWorkflowRun()
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if err := st.MarkWorkflowRunVersion(claimed.ID, "1"); err != nil {
		t.Fatal(err)
	}
	token, err := st.IssueAIRunToken(claimed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if code, raw := post(token, map[string]any{"project": project, "pr": 4}); code != http.StatusForbidden {
		t.Fatalf("run token: %d %s", code, raw)
	}
}
