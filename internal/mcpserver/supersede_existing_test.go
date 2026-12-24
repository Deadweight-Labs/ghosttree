package mcpserver

import (
	"fmt"
	"strings"
	"testing"
)

func TestSupersedeExistingEntryAndReadTheReasonBack(t *testing.T) {
	c, st := targetFixture(t)
	session := connect(t, targetServer(c, tgtHere))
	remember := func(title string) int64 {
		t.Helper()
		if got, failed := callTool(t, session, "context_remember", map[string]any{"type": "note", "title": title, "body": "details of " + title, "scope_hint": "project"}); failed {
			t.Fatal(got)
		}
		return knowledgeNamed(t, st, title).ID
	}
	old, fresh := remember("share location created"), remember("share location removed again")

	if got, failed := callTool(t, session, "context_supersede", map[string]any{"id": fresh, "supersedes": []int64{old}, "reason": " "}); !failed || !strings.Contains(got, "reason") {
		t.Errorf("without a reason: %v %s", failed, got)
	}
	if got, failed := callTool(t, session, "context_supersede", map[string]any{"id": fresh, "supersedes": []int64{old}, "reason": "the share was removed"}); failed || !strings.Contains(got, fmt.Sprintf("KN-%d now supersedes KN-%d", fresh, old)) {
		t.Fatalf("supersede: %v %s", failed, got)
	}
	found, _ := callTool(t, session, "context_search", map[string]any{"query": "share location", "kind": "knowledge"})
	if strings.Contains(found, "created") || !strings.Contains(found, "removed again") {
		t.Errorf("search after supersede:\n%s", found)
	}
	full, _ := callTool(t, session, "context_search", map[string]any{"knowledge_id": old})
	if want := fmt.Sprintf("superseded by KN-%d", fresh); !strings.Contains(full, want) || !strings.Contains(full, "the share was removed") {
		t.Errorf("detail of the superseded entry lacks the reason:\n%s", full)
	}

	// The answers name what went over from the old entry and what did not.
	covered := func(title, state, test string) int64 {
		id := remember(title)
		if err := st.SetRegressionCover(id, state, test); err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b := covered("port taken", "covered", "TestPort"), remember("port taken again")
	want := fmt.Sprintf("kept: regression state covered (TestPort) from KN-%d", a)
	if got, failed := callTool(t, session, "context_supersede", map[string]any{"id": b, "supersedes": []int64{a}, "reason": "r"}); failed || !strings.Contains(got, want) {
		t.Errorf("supersede: %v %s", failed, got)
	}
	open := covered("port open", "uncovered", "")
	want = fmt.Sprintf("not kept: regression state covered (TestPort) of KN-%d", b)
	if got, failed := callTool(t, session, "context_remember", map[string]any{"type": "note", "title": "port closed", "body": "b", "scope_hint": "project", "supersedes": []int64{b, open}, "supersede_reason": "r"}); failed || !strings.Contains(got, want) || !strings.Contains(got, "kept: regression state uncovered") {
		t.Errorf("remember: %v %s", failed, got)
	}

	gone := remember("temporary tunnel open")
	if got, failed := callTool(t, session, "context_retire", map[string]any{"id": gone, "reason": "the tunnel was closed"}); failed {
		t.Fatal(got)
	}
	full, _ = callTool(t, session, "context_search", map[string]any{"knowledge_id": gone})
	if !strings.Contains(full, "retired") || !strings.Contains(full, "the tunnel was closed") {
		t.Errorf("detail of the retired entry lacks the reason:\n%s", full)
	}
}
