package store

import (
	"strconv"
	"testing"
)

// putRuleGhost writes a description that a rule of account by applied from a note,
// as the review page writes and logs it.
func putRuleGhost(t *testing.T, st *Store, path, person string, note int64, log bool, by int64) GhostFile {
	t.Helper()
	if _, err := st.PutGhostFile(GhostFile{Project: roleProject, Path: path, Kind: "file", Description: "d", Person: person,
		Harness: GardenerHarness, SessionRef: gardenGhostNoteRef + strconv.FormatInt(note, 10)}); err != nil {
		t.Fatal(err)
	}
	if log {
		org, err := st.OrgByRef("alpha")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.RecordGardenAuto(GardenAuto{OrgID: org.ID, Rule: GardenRuleAll, NoteID: note, Project: roleProject, TargetKind: "ghost", TargetID: path, EnabledBy: by}); err != nil {
			t.Fatal(err)
		}
	}
	g, err := st.GhostFileByPath(roleProject, path)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// A description a rule applied is delivered on the account that switched the rule
// on, as long as that account may write, whatever it is called today.
func TestRuleAppliedDescriptionsBelongToTheAccountOfTheRule(t *testing.T) {
	st := enforcedFixture(t)
	delivered := func(g GhostFile) bool {
		return st.Access(Principal{ID: "person:3", Label: "mia"}).CanDeliverGhost(g)
	}
	g := putRuleGhost(t, st, "a.go", RuleAuthor("lena"), 900, true, 2)
	if !delivered(g) || g.Person != "lena (Regel, automatisch)" {
		t.Fatalf("not delivered, or its origin is gone: %+v", g)
	}
	rename(t, st, "person:2", "Lena Berg")
	if !delivered(g) {
		t.Error("not delivered after the account renamed")
	}
	if err := st.MoveGhostFile(roleProject, "a.go", "b.go"); err != nil {
		t.Fatal(err)
	}
	moved, _ := st.GhostFileByPath(roleProject, "b.go")
	if !delivered(moved) {
		t.Error("not delivered after the file moved")
	}
	if err := st.SetProjectRole("person:1", roleProject, "person:2", RoleGuest, false, RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	if delivered(g) {
		t.Error("delivered although the account may no longer write")
	}
}

// The mark in the name earns nothing: what counts is the log and the reference
// only the server writes.
func TestTheMarkOfARuleInANameEarnsNoTrust(t *testing.T) {
	st := enforcedFixture(t)
	delivered := func(g GhostFile) bool {
		return st.Access(Principal{ID: "person:3", Label: "mia"}).CanDeliverGhost(g)
	}
	// gus takes the name as a member and is a guest again; robin is the owner.
	for _, role := range []string{RoleMember, RoleGuest} {
		if err := st.SetProjectRole("person:1", roleProject, "person:5", role, false, RoleViaAPI); err != nil {
			t.Fatal(err)
		}
		if role == RoleMember {
			rename(t, st, "person:5", RuleAuthor("robin"))
		}
	}
	if g := putRuleGhost(t, st, "unlogged.go", RuleAuthor("robin"), 901, false, 0); delivered(g) {
		t.Error("the name alone was trusted")
	}
	logged := putRuleGhost(t, st, "logged.go", RuleAuthor("robin"), 902, true, 1)
	if !delivered(logged) {
		t.Error("a guest who takes the name keeps the owner's descriptions from being delivered")
	}
	for name, change := range map[string]func(*GhostFile){
		"another harness":     func(g *GhostFile) { g.Harness = "mcp" },
		"another reference":   func(g *GhostFile) { g.SessionRef = "s-1" },
		"another note":        func(g *GhostFile) { g.SessionRef = gardenGhostNoteRef + "999" },
		"another person":      func(g *GhostFile) { g.Person = RuleAuthor("mia") },
		"the machine's check": func(g *GhostFile) { g.Person = GardenerCheckBy },
	} {
		g := logged
		change(&g)
		if delivered(g) {
			t.Errorf("%s: delivered", name)
		}
	}
}
