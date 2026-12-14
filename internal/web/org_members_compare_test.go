package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
)

type memberProver struct {
	fakeProver
	members []forge.OrgMember
	err     error
}

func (p *memberProver) OrgMembers(_ context.Context, installationID int64, org string) ([]forge.OrgMember, error) {
	return p.members, p.err
}

func TestTheMemberComparisonIsAnOwnersSwitchAndOnlyShows(t *testing.T) {
	prover := &memberProver{fakeProver: fakeProver{configured: true}, members: []forge.OrgMember{{Login: "alice-gh", ID: 1}, {Login: "anna-gh", ID: 2}, {Login: "cleo-gh", ID: 4}}}
	st := mustStore(t)
	for _, n := range []string{"alice", "anna", "ben"} {
		if _, err := st.AddPerson(n); err != nil {
			t.Fatal(err)
		}
	}
	org, err := st.CreateOrg("person:1", "Alpha", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AcceptInvitation("person:2", mustOrgInvite(t, st, org)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ConnectSourceWithInstallation("person:1", org.ID, "github", "alpha-gh", 77, nil); err != nil {
		t.Fatal(err)
	}
	for acct, gh := range map[string]struct {
		l  string
		id int64
	}{"person:1": {"alice-gh", 1}, "person:2": {"anna-gh", 2}, "person:3": {"ben-gh", 3}} {
		if err := st.SetAccountGitHubVerified(acct, gh.l, gh.id); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(New(st, WithSourceProver(prover)))
	defer srv.Close()
	alice, anna := loginInteractive(t, srv, st, "alice"), loginInteractive(t, srv, st, "anna")
	roles := func() string {
		l, _ := st.ListOrgMembers(org.ID)
		var b strings.Builder
		for _, m := range l {
			b.WriteString(m.AccountID + "=" + m.Role + ";")
		}
		return b.String()
	}
	before := roles()

	page := getOrgs(t, alice, srv.URL, "?org=alpha")
	if !strings.Contains(page, "Members on GitHub") || !strings.Contains(page, "Not compared") || !strings.Contains(page, `action="/ui/orgs/members/compare"`) || strings.Contains(page, `action="/ui/orgs/members/refresh"`) {
		t.Fatalf("an owner sees the comparison, off: %s", page)
	}
	if strings.Contains(getOrgs(t, anna, srv.URL, "?org=alpha"), "Members on GitHub") {
		t.Fatal("a member does not see GitHub logins")
	}
	form := url.Values{"org": {"alpha"}, "login": {"alpha-gh"}, "on": {"1"}}
	if r := postOrg(t, anna, srv.URL, "/ui/orgs/members/compare", form); r.StatusCode != http.StatusForbidden {
		t.Fatalf("a member switches it on: %d", r.StatusCode)
	}
	if r := postOrg(t, alice, srv.URL, "/ui/orgs/members/compare", form); r.StatusCode != http.StatusSeeOther || !strings.Contains(r.Header.Get("Location"), "members_on") {
		t.Fatalf("switch on: %d %q", r.StatusCode, r.Header.Get("Location"))
	}
	page = getOrgs(t, alice, srv.URL, "?org=alpha")
	if !strings.Contains(page, "Not loaded yet") || !strings.Contains(page, `action="/ui/orgs/members/refresh"`) {
		t.Fatalf("on, the preview is to be loaded first: %s", page)
	}
	if r := postOrg(t, anna, srv.URL, "/ui/orgs/members/refresh", form); r.StatusCode != http.StatusForbidden {
		t.Fatalf("a member loads the list: %d", r.StatusCode)
	}
	if r := postOrg(t, alice, srv.URL, "/ui/orgs/members/refresh", form); r.StatusCode != http.StatusSeeOther || !strings.Contains(r.Header.Get("Location"), "members_loaded") {
		t.Fatalf("load: %d %q", r.StatusCode, r.Header.Get("Location"))
	}
	page = getOrgs(t, alice, srv.URL, "?org=alpha")
	for _, want := range []string{"3 on GitHub, 2 the same here", "cleo-gh", "No account linked"} {
		if !strings.Contains(page, want) {
			t.Errorf("the comparison lacks %q: %s", want, page)
		}
	}
	// ben is linked and on GitHub only once the list says so: here he is not in it.
	prover.members = append(prover.members, forge.OrgMember{Login: "ben-gh", ID: 3})
	postOrg(t, alice, srv.URL, "/ui/orgs/members/refresh", form)
	page = getOrgs(t, alice, srv.URL, "?org=alpha")
	if !strings.Contains(page, "Linked account exists, not in this organization") || !strings.Contains(page, "ben-gh") {
		t.Fatalf("ben is shown: %s", page)
	}
	if strings.Contains(page, ">ben<") {
		t.Fatal("the name of an account the organization does not know is not shown")
	}
	if roles() != before {
		t.Fatalf("the comparison changed the members: %q -> %q", before, roles())
	}
	// A failure at GitHub is a notice and keeps the old list.
	prover.err = forge.ErrPermissionMissing
	if r := postOrg(t, alice, srv.URL, "/ui/orgs/members/refresh", form); !strings.Contains(r.Header.Get("Location"), "members_failed") {
		t.Fatalf("a failing read: %q", r.Header.Get("Location"))
	}
	if r := postOrg(t, alice, srv.URL, "/ui/orgs/members/compare", url.Values{"org": {"alpha"}, "login": {"alpha-gh"}, "on": {"0"}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("switch off: %d", r.StatusCode)
	}
	if page := getOrgs(t, alice, srv.URL, "?org=alpha"); strings.Contains(page, "cleo-gh") {
		t.Fatal("switched off, the list is gone")
	}
	if roles() != before {
		t.Fatal("roles changed")
	}
}

func TestAnEmptyMemberListFromGitHubKeepsTheComparison(t *testing.T) {
	prover := &memberProver{fakeProver: fakeProver{configured: true}, members: []forge.OrgMember{{Login: "alice-gh", ID: 1}}}
	st := mustStore(t)
	if _, err := st.AddPerson("alice"); err != nil {
		t.Fatal(err)
	}
	org, _ := st.CreateOrg("person:1", "Alpha", "alpha")
	if _, err := st.ConnectSourceWithInstallation("person:1", org.ID, "github", "alpha-gh", 77, nil); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(st, WithSourceProver(prover)))
	defer srv.Close()
	alice := loginInteractive(t, srv, st, "alice")
	form := url.Values{"org": {"alpha"}, "login": {"alpha-gh"}, "on": {"1"}}
	postOrg(t, alice, srv.URL, "/ui/orgs/members/compare", form)
	postOrg(t, alice, srv.URL, "/ui/orgs/members/refresh", form)
	prover.members = nil
	if r := postOrg(t, alice, srv.URL, "/ui/orgs/members/refresh", form); !strings.Contains(r.Header.Get("Location"), "members_failed") {
		t.Fatalf("an empty answer is a failure: %q", r.Header.Get("Location"))
	}
	if page := getOrgs(t, alice, srv.URL, "?org=alpha"); !strings.Contains(page, "1 on GitHub") {
		t.Fatalf("the list stayed: %s", page)
	}
}
