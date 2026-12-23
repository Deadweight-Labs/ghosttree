package server

import (
	"testing"
	"time"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// A member may bind packages and settle criteria, but not complete a request of
// somebody else. A merge must not do it for them: both the binding and every
// criterion have to come from someone who could complete it (REQ-928).
func TestAMergeClosesOnlyWhatACloserConfirmed(t *testing.T) {
	for _, c := range []struct {
		name, binds, settles, want string
	}{
		{"a member does both", "mia", "mia", "open"},
		{"a member binds", "mia", "robin", "open"},
		{"a member settles the criteria", "robin", "mia", "open"},
		{"the author does both", "robin", "robin", "done"},
		{"a lead does both", "lena", "lena", "done"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := accessAPI(t, true)
			p, _ := f.st.ProjectByRemote(accProject)
			if _, err := f.st.ConnectSourceWithInstallation("person:1", p.OrgID, "github", "dw", 77, nil); err != nil {
				t.Fatal(err)
			}
			rid := f.id["r-robin"]
			var criteria []int64
			for _, d := range []string{"eins", "zwei"} {
				ac, err := f.st.AddCriterion(rid, d, "robin")
				if err != nil {
					t.Fatal(err)
				}
				criteria = append(criteria, ac.ID)
			}
			event := func(action, state string) {
				t.Helper()
				e := store.PullRequestChange{InstallationID: 77, Remote: accProject, HeadRemote: accProject, Number: 50, Action: action,
					Title: "PR", Head: "feat/of-lena", Base: "main", DefaultBranch: "main", State: state}
				if state == "merged" {
					e.MergeSHA, e.MergedAt = "0123456789012345678901234567890123456789", time.Now().Add(time.Minute).Format(time.RFC3339)
				}
				if r, err := f.st.RecordPullRequest(e); err != nil || !r.Applied {
					t.Fatalf("%+v %v", r, err)
				}
			}
			event("opened", "open")
			pkg, err := f.st.PackageForPR(accProject, 50)
			if err != nil {
				t.Fatal(err)
			}
			f.expect(t, c.binds, 200, "POST", idPath("/api/packages/%d/requests", pkg.ID), map[string]any{"requests": []map[string]any{{"request_id": rid}}})
			f.expect(t, c.settles, 200, "PATCH", idPath("/api/criteria/%d", criteria[0]), map[string]any{"state": "met", "evidence_kind": "test", "evidence_ref": "x"})
			f.expect(t, c.settles, 200, "PATCH", idPath("/api/criteria/%d", criteria[1]), map[string]any{"state": "waived", "evidence_kind": "session", "evidence_ref": "x"})
			event("closed", "merged")
			got := decode[requestdomain.Detail](t, f.expect(t, "robin", 200, "GET", idPath("/api/requests/%d", rid), nil)).Request.State
			if got != c.want {
				t.Fatalf("state %s, want %s", got, c.want)
			}
		})
	}
}

// The number of the pull request is part of the binding: a member must not point
// a package of somebody else to an older merged pull request of its branch.
func TestAPackagePointedToAnotherPullRequestByAMemberClosesNothing(t *testing.T) {
	for _, c := range []struct{ who, want string }{{"mia", "open"}, {"robin", "done"}} {
		t.Run(c.who, func(t *testing.T) {
			f := accessAPI(t, true)
			p, _ := f.st.ProjectByRemote(accProject)
			if _, err := f.st.ConnectSourceWithInstallation("person:1", p.OrgID, "github", "dw", 77, nil); err != nil {
				t.Fatal(err)
			}
			rid := f.id["r-robin"]
			ac, err := f.st.AddCriterion(rid, "eins", "robin")
			if err != nil {
				t.Fatal(err)
			}
			created := decode[requestdomain.PackageDetail](t, f.expect(t, "robin", 201, "POST", "/api/packages",
				map[string]any{"project": accProject, "branch": "feat/a", "pr": 99, "requests": []map[string]any{{"request_id": rid}}}))
			e := store.PullRequestChange{InstallationID: 77, Remote: accProject, HeadRemote: accProject, Number: 50, Action: "closed", Title: "PR",
				Head: "feat/a", Base: "main", DefaultBranch: "main", State: "merged", MergeSHA: "0123456789012345678901234567890123456789",
				MergedAt: time.Now().Add(time.Minute).Format(time.RFC3339)}
			if r, err := f.st.RecordPullRequest(e); err != nil || !r.Applied {
				t.Fatalf("%+v %v", r, err)
			}
			f.expect(t, c.who, 200, "PATCH", idPath("/api/packages/%d", created.ID), map[string]any{"pr": 50, "state": "closed"})
			f.expect(t, "robin", 200, "PATCH", idPath("/api/criteria/%d", ac.ID), map[string]any{"state": "met", "evidence_kind": "test", "evidence_ref": "x"})
			got := decode[requestdomain.Detail](t, f.expect(t, "robin", 200, "GET", idPath("/api/requests/%d", rid), nil)).Request.State
			if got != c.want {
				t.Fatalf("state %s, want %s", got, c.want)
			}
		})
	}
}
