package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestRequestGetNamesTheKnowledgeThatMentionsIt(t *testing.T) {
	c, st := newTestClient(t)
	s := &Server{client: c, ctxAxes: scope.Axes{Project: "github.com/x/y"}}
	_, created, err := s.handleRequestCreate(context.Background(), nil, RequestCreateInput{Type: "change", Title: "Auftrag", Criteria: []string{"eins"}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := st.InsertKnowledge(store.Knowledge{Type: "decision", Title: "So gebaut", Body: fmt.Sprintf("REQ-%d", created.RequestID),
		Scope: s.ctxAxes, Person: "alice", Confidence: "trusted"})
	if err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"", "detailed"} {
		res, _, err := s.handleRequestGet(context.Background(), nil, RequestGetInput{RequestID: created.RequestID, ResponseFormat: format})
		if err != nil {
			t.Fatal(err)
		}
		if got := text(t, res); !strings.Contains(got, fmt.Sprintf("Mentioned by\n- KN-%d [decision] So gebaut\n", id)) {
			t.Fatalf("format %q:\n%s", format, got)
		}
	}
}

func TestWritesOfTwoDirectoriesTakeTurns(t *testing.T) {
	s := &Server{}
	if s.CallDir() != "" {
		t.Fatal("a directory without a call")
	}
	leaveA := s.calls.enter("/a")
	leaveA2 := s.calls.enter("/a")
	if s.CallDir() != "/a" {
		t.Fatalf("dir = %q", s.CallDir())
	}
	entered := make(chan func())
	go func() { entered <- s.calls.enter("/b") }()
	leaveA()
	select {
	case <-entered:
		t.Fatal("/b ran beside /a")
	case <-time.After(50 * time.Millisecond):
	}
	if s.CallDir() != "/a" {
		t.Fatalf("dir while /b waits = %q", s.CallDir())
	}
	leaveA2()
	leaveB := <-entered
	if s.CallDir() != "/b" {
		t.Fatalf("dir = %q, want /b", s.CallDir())
	}
	leaveB()
	if s.CallDir() != "" {
		t.Fatalf("dir after all left = %q", s.CallDir())
	}
}

// Who waited too long runs beside the other, and then neither gets a directory:
// no anchor rather than the one of the other call.
func TestTwoDirectoriesAtOnceGetNoAnchor(t *testing.T) {
	s := &Server{}
	leaveA := s.calls.enter("/a")
	leaveB := s.calls.enter("/b")
	if s.CallDir() != "" {
		t.Fatalf("two directories at once gave %q", s.CallDir())
	}
	leaveA()
	if s.CallDir() != "/b" {
		t.Fatalf("dir = %q, want /b", s.CallDir())
	}
	leaveB()
}

func TestTheDirectoryIsAskedByTheIdOfTheCall(t *testing.T) {
	s := &Server{}
	s.SetCallDir(func(id string) string { return "/dir/" + id })
	call := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Meta: mcp.Meta{"claudecode/toolUseId": "toolu_1"}}}
	if got := s.calls.of(call); got != "/dir/toolu_1" {
		t.Fatalf("of = %q", got)
	}
}

// The answer to the last criterion says that the request can be completed now,
// and neither it nor the merge changes the state of the request.
func TestTheLastCriterionSaysReadyToComplete(t *testing.T) {
	c, st := newTestClient(t)
	const project = "github.com/x/y"
	org, err := st.CreateOrg("person:1", "X", "x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimProject("person:1", project, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ConnectSourceWithInstallation("person:1", org.ID, "github", "x", 77, nil); err != nil {
		t.Fatal(err)
	}
	s := &Server{client: c, ctxAxes: scope.Axes{Project: project}}
	_, created, err := s.handleRequestCreate(context.Background(), nil, RequestCreateInput{Type: "change", Title: "Auftrag", Criteria: []string{"eins"}})
	if err != nil {
		t.Fatal(err)
	}
	id := created.RequestID
	if _, err := st.CreatePackage(requestdomain.PackageInput{Project: project, Branch: "feat/a", PR: 7, Members: []requestdomain.PackageMember{{RequestID: id}}}); err != nil {
		t.Fatal(err)
	}
	if r, err := st.RecordPullRequest(store.PullRequestChange{InstallationID: 77, Remote: project, HeadRemote: project, Number: 7, Action: "closed",
		Title: "PR", Head: "feat/a", Base: "main", DefaultBranch: "main", State: "merged"}); err != nil || !r.Applied {
		t.Fatalf("%+v %v", r, err)
	}
	d, err := st.RequestByID(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, ext := range []string{"s-1", "s-2"} {
		sess, err := st.UpsertSession(store.Session{Harness: "claude-code", ExternalID: ext, AccountID: 1, Scope: s.ctxAxes})
		if err != nil {
			t.Fatal(err)
		}
		w, _, err := st.StartRequestWork(id, sess, "primary", "alice")
		if err != nil {
			t.Fatal(err)
		}
		if ext == "s-2" {
			if _, err := st.FinishRequestWork(w.ID, "completed", "fertig", "alice"); err != nil {
				t.Fatal(err)
			}
		}
	}
	const ready = "state: open | next: ready to complete: no criterion open, PR #7 merged; finish the running work first | with: agent"
	res, _, err := s.handleRequestProgress(context.Background(), nil, RequestProgressInput{RequestID: id, Action: "criterion_met", CriterionID: d.Criteria[0].ID, EvidenceKind: "test", EvidenceRef: "TestX"})
	if err != nil {
		t.Fatal(err)
	}
	if got := allText(res); !strings.Contains(got, ready) {
		t.Fatalf("answer to the last criterion:\n%s", got)
	}
	// The short form lists only the newest work, which is finished.
	res, _, err = s.handleRequestGet(context.Background(), nil, RequestGetInput{RequestID: id})
	if err != nil {
		t.Fatal(err)
	}
	if got := allText(res); !strings.Contains(got, ready) {
		t.Fatalf("request get:\n%s", got)
	}
}
