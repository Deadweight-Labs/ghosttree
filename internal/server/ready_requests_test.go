package server

import (
	"fmt"
	"strings"
	"testing"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

type readyFixture struct {
	*accessAPIFixture
	t *testing.T
}

func newReadyFixture(t *testing.T) readyFixture {
	f := readyFixture{accessAPI(t, true), t}
	p, _ := f.st.ProjectByRemote(accProject)
	if _, err := f.st.ConnectSourceWithInstallation("person:1", p.OrgID, "github", "dw", 77, nil); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f readyFixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// request makes a request of person with one criterion per state.
func (f readyFixture) request(person string, states ...string) int64 {
	f.t.Helper()
	d, err := f.st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "change", Title: "Auftrag", Scope: scope.Axes{Project: accProject}, Person: person},
		Criteria: states})
	f.must(err)
	for i, c := range d.Criteria {
		if states[i] != "open" {
			f.must(f.st.SetCriterionState(c.ID, states[i], requestdomain.Evidence{Kind: "test", Ref: "TestX", Person: person}))
		}
	}
	return d.Request.ID
}

func (f readyFixture) pull(n int64, branch, state string) {
	f.t.Helper()
	e := store.PullRequestChange{InstallationID: 77, Remote: accProject, HeadRemote: accProject, Number: n, Action: "opened", Title: "PR",
		Head: branch, Base: "main", DefaultBranch: "main", State: state}
	r, err := f.st.RecordPullRequest(e)
	if f.must(err); !r.Applied {
		f.t.Fatalf("%+v", r)
	}
}

func (f readyFixture) pack(branch string, pr int64, requests ...int64) {
	f.t.Helper()
	in := requestdomain.PackageInput{Project: accProject, Branch: branch, PR: pr}
	for _, id := range requests {
		in.Members = append(in.Members, requestdomain.PackageMember{RequestID: id})
	}
	_, err := f.st.CreatePackage(in)
	f.must(err)
}

func (f readyFixture) briefing(who string) string {
	f.t.Helper()
	return f.expect(f.t, who, 200, "GET", "/api/context/bootstrap?project="+accProject, nil)
}

func TestReadyToCompleteIsReadFromCriteriaAndPullRequests(t *testing.T) {
	for _, c := range []struct {
		name   string
		states []string
		setup  func(f readyFixture, id int64)
		want   int64
	}{
		{"merged and settled", []string{"met", "waived"}, func(f readyFixture, id int64) {
			f.pull(50, "feat/a", "merged")
			f.pack("feat/a", 50, id)
		}, 50},
		{"a criterion is open", []string{"met", "open"}, func(f readyFixture, id int64) {
			f.pull(50, "feat/a", "merged")
			f.pack("feat/a", 50, id)
		}, 0},
		{"only waived", []string{"waived"}, func(f readyFixture, id int64) {
			f.pull(50, "feat/a", "merged")
			f.pack("feat/a", 50, id)
		}, 0},
		{"no pull request", []string{"met"}, func(f readyFixture, id int64) { f.pack("feat/a", 0, id) }, 0},
		{"another package has an open pull request", []string{"met"}, func(f readyFixture, id int64) {
			f.pull(50, "feat/a", "merged")
			f.pack("feat/a", 50, id)
			f.pack("feat/b", 51, id)
			f.pull(51, "feat/b", "open")
		}, 0},
		{"a human task waits", []string{"met"}, func(f readyFixture, id int64) {
			f.pull(50, "feat/a", "merged")
			f.pack("feat/a", 50, id)
			f.expect(f.t, "robin", 201, "POST", "/api/tasks", map[string]any{"project": accProject, "request_id": id, "kind": "action", "title": "Prüfen"})
		}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newReadyFixture(t)
			id := f.request("robin", c.states...)
			c.setup(f, id)
			d := decode[requestdomain.Detail](t, f.expect(t, "robin", 200, "GET", idPath("/api/requests/%d", id), nil))
			if d.ReadyPR != c.want || d.Request.State != "open" {
				t.Fatalf("ready_pr %d, state %s; want %d, open", d.ReadyPR, d.Request.State, c.want)
			}
			if named := strings.Contains(f.briefing("robin"), fmt.Sprintf("Ready to complete (no criterion open, pull request merged): REQ-%d.", id)); named != (c.want > 0) {
				t.Fatalf("named in the briefing: %v", named)
			}
		})
	}
}

func TestTheBriefingNamesReadyRequestsOnlyToWhoMayCompleteThem(t *testing.T) {
	f := newReadyFixture(t)
	var ids []int64
	for range maxReadyRequests + 1 {
		ids = append(ids, f.request("robin", "met"))
	}
	mias := f.request("mia", "met")
	f.pull(50, "feat/a", "merged")
	f.pack("feat/a", 50, append(ids, mias)...)

	if out := f.briefing("mia"); !strings.Contains(out, fmt.Sprintf("merged): REQ-%d. If", mias)) {
		t.Fatalf("a member gets their own only:\n%s", out)
	}
	if out := f.briefing("rex"); strings.Contains(out, "Ready to complete") {
		t.Fatalf("rex may complete none of them:\n%s", out)
	}
	line := f.briefing("lena")
	line = line[strings.Index(line, "Ready to complete"):]
	line, _, _ = strings.Cut(line, "\n")
	if n := strings.Count(line, "REQ-"); n != maxReadyRequests {
		t.Fatalf("%d numbers, want %d: %s", n, maxReadyRequests, line)
	}

	// A session is at work on it: not in the briefing.
	sess, err := f.st.UpsertSession(store.Session{Harness: "claude-code", ExternalID: "s-now", AccountID: 3, Scope: scope.Axes{Project: accProject},
		LastSeenAt: time.Now().UTC().Format(time.RFC3339)})
	f.must(err)
	_, _, err = f.st.StartRequestWork(mias, sess, "primary", "mia")
	f.must(err)
	if out := f.briefing("mia"); strings.Contains(out, "Ready to complete") {
		t.Fatalf("named while a session works on it:\n%s", out)
	}
}
