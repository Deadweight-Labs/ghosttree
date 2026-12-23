package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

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
