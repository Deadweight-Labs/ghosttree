package store

import "testing"

// REQ-837 AC-6 (KN-5614): a workflow can pass the check and still fail every
// run: no connection reaches the namespace, or the alias does not exist.
func TestAliasReachNamesWhatKeepsARunFromAModel(t *testing.T) {
	st, _, _ := aiFixture(t)
	if got := st.AliasReach(aiProject, "klein"); got != ReachNoConnection {
		t.Fatalf("nothing set up: %q", got)
	}
	srv := aiConn(t, st, "person:1", 0, "standard", AIFormatAnthropic, "claude-haiku-5-5")
	if _, err := st.SetAIAlias("person:1", AIAlias{Level: AILevelServer, Alias: "klein", ConnectionID: srv.ID, Model: "claude-haiku-5-5"}); err != nil {
		t.Fatal(err)
	}
	// The server's connection exists and the alias points at it, but no
	// namespace may use it until the release (the state prod was in).
	if got := st.AliasReach(aiProject, "klein"); got != ReachNoConnection {
		t.Fatalf("server connection not released: %q", got)
	}
	if err := st.SetAIRelease("person:1", AIReleaseAll, 10); err != nil {
		t.Fatal(err)
	}
	if got := st.AliasReach(aiProject, "klein"); got != ReachOK {
		t.Fatalf("released: %q", got)
	}
	if got := st.AliasReach(aiProject, "Klein"); got != ReachOK {
		t.Fatalf("aliases ignore case: %q", got)
	}
	if got := st.AliasReach(aiProject, "gruendlich"); got != ReachNoAlias {
		t.Fatalf("unknown alias: %q", got)
	}
	if got := st.AliasReach(aiProject, ""); got != ReachOK {
		t.Fatalf("connections only: %q", got)
	}
	if got := st.AliasReach("github.com/nobody/nothing", "klein"); got != ReachNoConnection {
		t.Fatalf("unknown project: %q", got)
	}
}
