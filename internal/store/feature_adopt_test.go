package store

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
)

// AC-934.3: a person with write access takes over the text of the version they saw.
func TestAdoptingAFeature(t *testing.T) {
	const project = "github.com/x/adopt"
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	st.SetAccessMode(AccessMode{Enforce: true})
	for i, n := range []string{"anna", "ben", "gone", "gina", "root"} {
		if _, err := st.AddAccount(n, "", i == 0 || n == "root"); err != nil {
			t.Fatal(err)
		}
	}
	org, err := st.CreateOrg("person:1", "Alpha", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimProject("person:1", project, "alpha"); err != nil {
		t.Fatal(err)
	}
	role := func(account, r string) {
		t.Helper()
		if err := st.SetProjectRole("person:1", project, account, r, false, RoleViaCLI); err != nil {
			t.Fatal(err)
		}
	}
	for account, r := range map[string]string{"person:2": RoleMember, "person:3": RoleMember, "person:4": RoleGuest} {
		code, _, _ := st.CreateInvitation("person:1", org.ID, "", OrgMember, 0)
		if _, err := st.AcceptInvitation(account, code); err != nil {
			t.Fatal(err)
		}
		role(account, r)
	}
	as := func(id, label, kind string) *ProjectAccess {
		return st.Access(Principal{ID: id, Label: label, TokenKind: kind})
	}
	ben := func() *ProjectAccess { return as("person:2", "ben", WebSessionKind) }
	name, text := "Inbox", "first"
	f, err := as("person:3", "gone", "").CreateFeature(CreateFeatureInput{Project: project, Content: feature.Patch{Name: &name, Behavior: &text}, Actor: feature.Actor{AccountID: 3, Person: "gone"}})
	if err != nil {
		t.Fatal(err)
	}
	write := func(account int64, person, behavior string) {
		t.Helper()
		if _, _, err := ben().UpdateFeature(f.ID, UpdateFeatureInput{Patch: feature.Patch{Behavior: &behavior}, Actor: feature.Actor{AccountID: account, Person: person}}); err != nil {
			t.Fatal(err)
		}
	}
	delivered := func() bool {
		t.Helper()
		pa := as("person:1", "anna", "")
		x, err := pa.FeatureView(f.ID)
		if err != nil {
			t.Fatal(err)
		}
		return pa.CanDeliverFeature(x)
	}
	// Nothing to take over while everybody may write: no record of it.
	if err := ben().AdoptFeature(f.ID, 1); err != nil {
		t.Fatal(err)
	}
	if list, _ := ben().FeatureAdoptions(f.ID); len(list) != 0 {
		t.Fatalf("a delivered feature was taken over: %+v", list)
	}
	role("person:3", RoleGuest)
	write(2, "ben", "second, all new")
	if delivered() {
		t.Fatal("delivered before anybody took it over")
	}

	for who, c := range map[string]struct {
		pa   *ProjectAccess
		base int
	}{
		"an agent's token":        {as("person:2", "ben", ""), 2},
		"a guest":                 {as("person:4", "gina", WebSessionKind), 2},
		"an admin without a role": {as("person:5", "root", WebSessionKind), 2},
		"an older version":        {ben(), 1},
		"no version":              {ben(), 0},
	} {
		if err := c.pa.AdoptFeature(f.ID, c.base); err == nil || delivered() {
			t.Errorf("%s took the feature over (%v)", who, err)
		}
	}
	// Without enforcement somebody of the organization may act without a role in the
	// project, but only a writer answers for a text: the record would count once
	// enforcement is on.
	code, _, _ := st.CreateInvitation("person:1", org.ID, "", OrgMember, 0)
	if _, err := st.AcceptInvitation("person:5", code); err != nil {
		t.Fatal(err)
	}
	st.SetAccessMode(AccessMode{})
	err = as("person:5", "root", WebSessionKind).AdoptFeature(f.ID, 2)
	st.SetAccessMode(AccessMode{Enforce: true})
	if list, _ := ben().FeatureAdoptions(f.ID); err == nil || len(list) != 0 {
		t.Errorf("taken over without a role: %+v, %v", list, err)
	}
	if x, _ := ben().FeatureView(f.ID); !ben().MayAdoptFeature(x) || as("person:2", "ben", "").MayAdoptFeature(x) {
		t.Error("the page offers it to the wrong one")
	}
	if err := ben().AdoptFeature(f.ID, 2); err != nil || !delivered() {
		t.Fatalf("taken over, delivered = %v, %v", delivered(), err)
	}
	// The second of two clicks at the same moment finds the first one's record: both
	// passed the check above before either wrote.
	if err := st.commitFeatureAdoption(f.ID, 2, 2, "ben"); err != nil {
		t.Errorf("the same take-over twice: %v", err)
	}
	if err := st.commitFeatureAdoption(f.ID, 1, 2, "ben"); err == nil {
		t.Error("an older version was taken over")
	}
	// Where it came from stays readable.
	vs, _ := ben().FeatureVersions(f.ID, true)
	list, _ := ben().FeatureAdoptions(f.ID)
	if len(vs) != 2 || vs[0].Person != "gone" || vs[0].Behavior != "first" || len(list) != 1 || list[0].Person != "ben" || list[0].Revision != 2 {
		t.Errorf("versions %+v, adoptions %+v", vs, list)
	}
	if _, err := st.db.Exec(`DELETE FROM feature_adoptions`); err == nil {
		t.Error("the record can be deleted")
	}
	// It covers that version and what writers add, not what a non-writer adds later.
	write(2, "ben", "third")
	if !delivered() {
		t.Error("a later version of a member is held back")
	}
	write(3, "gone", "fourth")
	if delivered() {
		t.Error("a later version of a non-writer is delivered")
	}
	// The form of a version that is not the current one any more, sent again.
	if err := st.commitFeatureAdoption(f.ID, 2, 2, "ben"); err == nil || delivered() {
		t.Errorf("an outdated take-over reports success (%v)", err)
	}
	if err := ben().AdoptFeature(f.ID, 4); err != nil || !delivered() {
		t.Errorf("taken over again: %v", err)
	}
	// It holds as long as whoever answers for it may write.
	role("person:2", RoleGuest)
	if delivered() {
		t.Error("the take-over outlives the write access of its author")
	}
	if err := as("person:1", "anna", WebSessionKind).AdoptFeature(f.ID, 4); err != nil || !delivered() {
		t.Errorf("the owner takes it over: %v", err)
	}
}
