package store

import (
	"testing"
	"time"
)

// REQ-837 AC-6 (KN-5614): a workflow can pass the check and still fail every
// run: no connection reaches the namespace, or the alias does not exist.
func TestAliasReachNamesWhatKeepsARunFromAModel(t *testing.T) {
	st, _, _ := aiFixture(t)
	if got := st.AliasReach(aiProject, "klein", ""); got != ReachNoConnection {
		t.Fatalf("nothing set up: %q", got)
	}
	srv := aiConn(t, st, "person:1", 0, "standard", AIFormatAnthropic, "claude-haiku-5-5")
	if _, err := st.SetAIAlias("person:1", AIAlias{Level: AILevelServer, Alias: "klein", ConnectionID: srv.ID, Model: "claude-haiku-5-5"}); err != nil {
		t.Fatal(err)
	}
	// The server's connection exists and the alias points at it, but no
	// namespace may use it until the release (the state prod was in).
	if got := st.AliasReach(aiProject, "klein", ""); got != ReachNoConnection {
		t.Fatalf("server connection not released: %q", got)
	}
	if err := st.SetAIRelease("person:1", AIReleaseAll, 10); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		model string
		want  Reach
	}{
		{"klein", ReachOK},
		{"Klein", ReachOK},
		{"gruendlich", ReachNoAlias},
		{"", ReachOK},
		// What AIRouteFor accepts besides an alias: "connection/model" and a
		// model by its own name on a connection of the owner or the server.
		{"standard/claude-haiku-5-5", ReachOK},
		{"claude-haiku-5-5", ReachOK},
		{"standard/nicht-da", ReachNotUsable},
		{"nirgends/claude-haiku-5-5", ReachNotUsable},
	} {
		if got := st.AliasReach(aiProject, c.model, ""); got != c.want {
			t.Errorf("%q: %q, want %q", c.model, got, c.want)
		}
	}
	if got := st.AliasReach("github.com/nobody/nothing", "klein", ""); got != ReachNoConnection {
		t.Fatalf("unknown project: %q", got)
	}
}

// A cap of the workflow's own counts, like for a run of that workflow.
func TestAliasReachCountsTheCapsOfTheWorkflow(t *testing.T) {
	st, o, _ := aiFixture(t)
	srv := aiConn(t, st, "person:1", 0, "standard", AIFormatAnthropic, "claude-haiku-5-5")
	if _, err := st.SetAIAlias("person:1", AIAlias{Level: AILevelServer, Alias: "klein", ConnectionID: srv.ID, Model: "claude-haiku-5-5"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAIRelease("person:1", AIReleaseAll, 10); err != nil {
		t.Fatal(err)
	}
	if got := st.AliasReach(aiProject, "klein", "teuer"); got != ReachOK {
		t.Fatalf("before the cap: %q", got)
	}
	// A month cap that is spent already (settled calls of that workflow).
	if err := st.SetAICap("person:1", AICap{OrgID: o.ID, Workflow: "teuer", MonthUSD: 0.01}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO ai_calls(run_id, org_id, project, workflow, connection_id, connection, via, model, status, cost_usd, created_at) VALUES(0,?,?,?,?, 'standard','server','claude-haiku-5-5',1,1.0,?)`,
		o.ID, aiProject, "teuer", srv.ID, now()); err != nil {
		t.Fatal(err)
	}
	if got := st.AliasReach(aiProject, "klein", "teuer"); got != ReachBudget {
		t.Fatalf("a spent cap of the workflow: %q", got)
	}
	if got := st.AliasReach(aiProject, "klein", "billig"); got != ReachOK {
		t.Fatalf("another workflow is not held back: %q", got)
	}
}

// The gardener's runner falls back to the key of llm.json: the server knows
// that by the connection imported from the file.
func TestGardenFallbackIsTheConnectionFromTheFile(t *testing.T) {
	st, _, _ := aiFixture(t)
	if st.GardenFallback() {
		t.Fatal("no file connection yet")
	}
	aiConn(t, st, "person:1", 0, "handgemacht", AIFormatAnthropic, "claude-haiku-5-5")
	if st.GardenFallback() {
		t.Fatal("a connection made by hand is no fallback")
	}
	if _, err := st.ImportFileAIConnection(AIFileConnection{Name: "standard", Format: AIFormatAnthropic, BaseURL: "https://api.anthropic.com", Model: "claude-haiku-5-5", KeyLast4: "AAAA"}); err != nil {
		t.Fatal(err)
	}
	if !st.GardenFallback() {
		t.Fatal("the llm.json connection is the fallback")
	}
}

// Running needs a recorded run; work of the gardener's harness outside any
// recorded run is told apart.
func TestGardenActivitySeparatesRecordedRunsFromWorkOutsideThem(t *testing.T) {
	st, o, _ := aiFixture(t)
	since := time.Now().UTC().Add(-48 * time.Hour)
	if rec, out := st.GardenActivity(o.ID, since); rec || out != 0 {
		t.Fatalf("nothing yet: %v %d", rec, out)
	}
	ts := time.Now().UTC().Add(-3 * time.Hour).Format(time.RFC3339)
	ghost := func(path, at string) {
		t.Helper()
		if _, err := st.db.Exec(`INSERT INTO ghost_files(project,path,kind,description,harness,described_at,updated_at) VALUES(?,?,'file','x','gardener',?,?)`, aiProject, path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	ghost("a.go", ts)
	rec, out := st.GardenActivity(o.ID, since)
	if rec || out != 1 {
		t.Fatalf("a description without a run: recorded=%v outside=%d", rec, out)
	}
	start := time.Now().UTC().Add(-4 * time.Hour).Format(time.RFC3339)
	end := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	if _, err := st.db.Exec(`INSERT INTO garden_runs(org_id, project, started_at, finished_at, state) VALUES(?,?,?,?,'done')`, o.ID, aiProject, start, end); err != nil {
		t.Fatal(err)
	}
	rec, out = st.GardenActivity(o.ID, since)
	if !rec || out != 0 {
		t.Fatalf("the run covers the description: recorded=%v outside=%d", rec, out)
	}
	ghost("b.go", time.Now().UTC().Add(-10*time.Hour).Format(time.RFC3339))
	if rec, out = st.GardenActivity(o.ID, since); !rec || out != 1 {
		t.Fatalf("a description before the run is outside: recorded=%v outside=%d", rec, out)
	}
}
