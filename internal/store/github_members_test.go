package store

import (
	"errors"
	"testing"
)

// memberFixture: org dw with owner robin and member anna; ben is not in the org.
// GitHub knows robin (1), anna (2), ben (3), and cleo (4, no account here).
func memberFixture(t *testing.T) (*Store, Org) {
	t.Helper()
	st, o := prefixFixture(t)
	if _, err := st.ConnectSourceWithInstallation("person:1", o.ID, "github", prefixLogin, prInstall, nil); err != nil {
		t.Fatal(err)
	}
	for acct, gh := range map[string]struct {
		login string
		id    int64
	}{"person:1": {"robin-gh", 1}, "person:2": {"anna-gh", 2}, "person:3": {"ben-gh", 3}} {
		if err := st.SetAccountGitHubVerified(acct, gh.login, gh.id); err != nil {
			t.Fatal(err)
		}
	}
	return st, o
}

func ghMembers(ids ...int64) []GitHubMember {
	names := map[int64]string{1: "robin-gh", 2: "anna-gh", 3: "ben-gh", 4: "cleo-gh", 5: "dora-gh"}
	var out []GitHubMember
	for _, id := range ids {
		out = append(out, GitHubMember{ID: id, Login: names[id]})
	}
	return out
}

func rowsOf(c MemberComparison, kind string) []string {
	var out []string
	for _, r := range c.Rows {
		if r.Kind == kind {
			out = append(out, r.Login)
		}
	}
	return out
}

func orgRoles(t *testing.T, st *Store, o Org) map[string]string {
	t.Helper()
	list, err := st.ListOrgMembers(o.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, m := range list {
		out[m.AccountID] = m.Role
	}
	return out
}

// AC-613.3: the comparison is per source, needs the owner, shows the preview
// before anything else, and never changes a member or a role.
func TestTheMemberComparisonOnlyShowsAndNeverChangesARole(t *testing.T) {
	st, o := memberFixture(t)
	before := orgRoles(t, st, o)

	// Off by default: nothing is read, nothing is shown.
	c, err := st.MemberCompare("person:1", o.ID, prefixLogin)
	if err != nil || c.Enabled || len(c.Rows) != 0 {
		t.Fatalf("off by default: %+v %v", c, err)
	}
	if err := st.ReplaceSourceMembers("person:1", o.ID, prefixLogin, ghMembers(1, 2)); err == nil {
		t.Fatal("a list cannot be loaded while the comparison is off")
	}
	if err := st.SetSourceMemberCompare("person:2", o.ID, prefixLogin, true); !errors.Is(err, ErrNotOrgOwner) {
		t.Fatalf("a member cannot switch it on: %v", err)
	}
	if err := st.SetSourceMemberCompare("person:1", o.ID, prefixLogin, true); err != nil {
		t.Fatal(err)
	}
	// Switched on, but the preview is not loaded: still no rows.
	if c, _ := st.MemberCompare("person:1", o.ID, prefixLogin); !c.Enabled || c.FetchedAt != "" || len(c.Rows) != 0 {
		t.Fatalf("on, not loaded: %+v", c)
	}
	// The webhook before the first load changes nothing: the preview comes first.
	if err := st.ApplyGitHubMemberEvent(prInstall, prefixLogin, "added", GitHubMember{ID: 3, Login: "ben-gh"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := st.MemberCompare("person:1", o.ID, prefixLogin); c.FetchedAt != "" || c.GitHub != 0 {
		t.Fatalf("an event before the first load: %+v", c)
	}

	// GitHub: robin (owner here, GitHub admin there), anna, ben (not in the org
	// here), cleo (no account here).
	if err := st.ReplaceSourceMembers("person:1", o.ID, prefixLogin, ghMembers(1, 2, 3, 4)); err != nil {
		t.Fatal(err)
	}
	c, err = st.MemberCompare("person:1", o.ID, prefixLogin)
	if err != nil {
		t.Fatal(err)
	}
	if c.GitHub != 4 || c.Matched != 2 {
		t.Fatalf("counts: %+v", c)
	}
	if got := rowsOf(c, MemberInvite); len(got) != 1 || got[0] != "ben-gh" {
		t.Fatalf("ben is linked and not in the org: %v", got)
	}
	if got := rowsOf(c, MemberUnlinked); len(got) != 1 || got[0] != "cleo-gh" {
		t.Fatalf("cleo has no linked account: %v", got)
	}
	if got := rowsOf(c, MemberLeft); len(got) != 0 {
		t.Fatalf("nobody left yet: %v", got)
	}

	// anna leaves GitHub; robin, the owner here, leaves too: both are shown, and
	// the owner is shown as an owner, not removed.
	if err := st.ApplyGitHubMemberEvent(prInstall, prefixLogin, "removed", GitHubMember{ID: 2, Login: "anna-gh"}); err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyGitHubMemberEvent(prInstall, prefixLogin, "removed", GitHubMember{ID: 1, Login: "robin-gh"}); err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyGitHubMemberEvent(prInstall, prefixLogin, "added", GitHubMember{ID: 5, Login: "dora-gh"}); err != nil {
		t.Fatal(err)
	}
	c, _ = st.MemberCompare("person:1", o.ID, prefixLogin)
	roles := map[string]string{}
	for _, r := range c.Rows {
		if r.Kind == MemberLeft {
			roles[r.Login] = r.Role
		}
	}
	if roles["anna-gh"] != "member" || roles["robin-gh"] != "owner" || len(roles) != 2 {
		t.Fatalf("who left: %v", roles)
	}
	if got := rowsOf(c, MemberUnlinked); len(got) != 2 {
		t.Fatalf("cleo and dora are unlinked: %v", got)
	}

	// The rights test: through all of this, not one role changed, nobody was
	// added or removed, and ben is not a member.
	after := orgRoles(t, st, o)
	if len(after) != len(before) {
		t.Fatalf("members: %v -> %v", before, after)
	}
	for id, role := range before {
		if after[id] != role {
			t.Fatalf("role of %s: %q -> %q", id, role, after[id])
		}
	}
	if _, in := after["person:3"]; in {
		t.Fatal("the comparison took ben into the organization")
	}
	for _, id := range []string{"person:1"} {
		if after[id] != "owner" {
			t.Fatal("the owner stays the owner")
		}
	}
}

func TestOnlyTheOwnerReadsTheComparisonAndSwitchingOffForgetsTheList(t *testing.T) {
	st, o := memberFixture(t)
	if err := st.SetSourceMemberCompare("person:1", o.ID, prefixLogin, true); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSourceMembers("person:1", o.ID, prefixLogin, ghMembers(1, 2, 3, 4)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MemberCompare("person:2", o.ID, prefixLogin); !errors.Is(err, ErrNotOrgOwner) {
		t.Fatalf("a member does not read GitHub logins: %v", err)
	}
	if _, err := st.MemberCompare("person:4", o.ID, prefixLogin); !errors.Is(err, ErrNotOrgOwner) {
		t.Fatalf("a stranger does not: %v", err)
	}
	if err := st.ReplaceSourceMembers("person:2", o.ID, prefixLogin, ghMembers(1)); !errors.Is(err, ErrNotOrgOwner) {
		t.Fatalf("a member does not load the list: %v", err)
	}
	if err := st.SetSourceMemberCompare("person:1", o.ID, prefixLogin, false); err != nil {
		t.Fatal(err)
	}
	c, _ := st.MemberCompare("person:1", o.ID, prefixLogin)
	if c.Enabled || c.FetchedAt != "" || len(c.Rows) != 0 {
		t.Fatalf("switched off, the list is gone: %+v", c)
	}
	var n int
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM github_org_members`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d members of the list stayed", n)
	}
}

// A link that nobody proved matches nobody: the comparison trusts the number
// GitHub reported to the link flow, never a typed-in number or a name.
func TestOnlyAProvenLinkMatchesAGitHubMember(t *testing.T) {
	st, o := memberFixture(t)
	// ben's number was typed in by an administrator.
	if err := st.SetAccountGitHub("person:3", "ben-gh", 3); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSourceMemberCompare("person:1", o.ID, prefixLogin, true); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSourceMembers("person:1", o.ID, prefixLogin, ghMembers(1, 2, 3)); err != nil {
		t.Fatal(err)
	}
	c, _ := st.MemberCompare("person:1", o.ID, prefixLogin)
	if got := rowsOf(c, MemberInvite); len(got) != 0 {
		t.Fatalf("an unproven link suggests nobody: %v", got)
	}
	if got := rowsOf(c, MemberUnlinked); len(got) != 1 || got[0] != "ben-gh" {
		t.Fatalf("ben counts as not linked: %v", got)
	}
}

// An event of another installation or organization touches nothing.
func TestAMemberEventIsBoundToTheInstallationAndTheOrganization(t *testing.T) {
	st, o := memberFixture(t)
	if err := st.SetSourceMemberCompare("person:1", o.ID, prefixLogin, true); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSourceMembers("person:1", o.ID, prefixLogin, ghMembers(1, 2)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		inst int64
		org  string
	}{{4242, prefixLogin}, {prInstall, "somebody-else"}} {
		if err := st.ApplyGitHubMemberEvent(c.inst, c.org, "added", GitHubMember{ID: 3, Login: "ben-gh"}); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := st.MemberCompare("person:1", o.ID, prefixLogin); got.GitHub != 2 {
		t.Fatalf("a foreign event changed the list: %+v", got)
	}
}

func TestAnEmptyListFromGitHubIsRefusedAndKeepsTheOldOne(t *testing.T) {
	st, o := memberFixture(t)
	if err := st.SetSourceMemberCompare("person:1", o.ID, prefixLogin, true); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSourceMembers("person:1", o.ID, prefixLogin, ghMembers(1, 2)); err != nil {
		t.Fatal(err)
	}
	for _, list := range [][]GitHubMember{nil, {}, {{ID: 0, Login: "x"}, {ID: 5, Login: "bad name!"}}} {
		if err := st.ReplaceSourceMembers("person:1", o.ID, prefixLogin, list); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("an empty list: %v", err)
		}
	}
	if c, _ := st.MemberCompare("person:1", o.ID, prefixLogin); c.GitHub != 2 {
		t.Fatalf("the list was blanked: %+v", c)
	}
}

// The owner learns of an account the organization does not know only that a linked
// account exists, never its name.
func TestAnUnknownLinkedAccountIsNotNamedToTheOwner(t *testing.T) {
	st, o := memberFixture(t)
	if err := st.SetSourceMemberCompare("person:1", o.ID, prefixLogin, true); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSourceMembers("person:1", o.ID, prefixLogin, ghMembers(1, 2, 3)); err != nil {
		t.Fatal(err)
	}
	c, _ := st.MemberCompare("person:1", o.ID, prefixLogin)
	found := false
	for _, r := range c.Rows {
		if r.Kind == MemberInvite {
			found = true
			if r.Name != "" || r.Account != "" || r.Login != "ben-gh" {
				t.Fatalf("an unknown account is shown by its GitHub login only: %+v", r)
			}
		}
	}
	if !found {
		t.Fatal("ben is listed")
	}
}
