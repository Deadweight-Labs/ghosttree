package store

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// authorTexts is one text of every kind an agent is handed, by one author.
type authorTexts struct {
	st        *Store
	knowledge Knowledge
	ghost     GhostFile
	feature   feature.Feature
}

// writeTexts stores an entry, a description and a feature the way the server
// does: the name of the moment, and the account number where the table has one.
func writeTexts(t *testing.T, st *Store, id int64, name, key string) authorTexts {
	t.Helper()
	kid, err := st.InsertKnowledge(Knowledge{Type: "pitfall", Title: "t " + key, Body: "b", Person: name, AuthorID: id, Scope: scope.Axes{Project: roleProject}})
	if err != nil {
		t.Fatal(err)
	}
	k, err := st.KnowledgeByID(kid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutGhostFile(GhostFile{Project: roleProject, Path: key + ".go", Kind: "file", Description: "d", Person: name}); err != nil {
		t.Fatal(err)
	}
	g, err := st.GhostFileByPath(roleProject, key+".go")
	if err != nil {
		t.Fatal(err)
	}
	fid, err := st.commitFeatureCreate(featureWrite{Project: roleProject, Content: feature.Content{Name: "f " + key, Summary: "s"}, Actor: feature.Actor{AccountID: id, Person: name}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := st.featureByID(fid)
	if err != nil {
		t.Fatal(err)
	}
	return authorTexts{st, k, g, f}
}

// expect asks as lena, the lead of the project, with a fresh access per call.
func (x authorTexts) expect(t *testing.T, why string, want bool) {
	t.Helper()
	pa := x.st.Access(Principal{ID: "person:2", Label: "lena"})
	if got := pa.CanDeliverKnowledge(x.knowledge); got != want {
		t.Errorf("%s: knowledge delivered = %v, want %v", why, got, want)
	}
	if got := pa.CanDeliverGhost(x.ghost); got != want {
		t.Errorf("%s: description delivered = %v, want %v", why, got, want)
	}
	if got := pa.CanDeliverFeature(x.feature); got != want {
		t.Errorf("%s: feature delivered = %v, want %v", why, got, want)
	}
}

func enforcedFixture(t *testing.T) *Store {
	t.Helper()
	st := accessFixture(t)
	st.SetAccessMode(AccessMode{Enforce: true})
	return st
}

func rename(t *testing.T, st *Store, account, name string) {
	t.Helper()
	if _, err := st.SetOwnName(account, name); err != nil {
		t.Fatalf("rename %s to %q: %v", account, name, err)
	}
}

func sqlExec(t *testing.T, st *Store, q string, args ...any) {
	t.Helper()
	if _, err := st.db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func TestTextsAreDeliveredAfterTheAuthorRenamed(t *testing.T) {
	for _, tc := range []struct {
		who     string
		id      int64
		account string
		first   string
		second  string
	}{
		{"owner, only the case changes", 1, "person:1", "robin", "Robin"},
		{"member, another name altogether", 3, "person:3", "mia", "Maria Berg"},
	} {
		t.Run(tc.who, func(t *testing.T) {
			st := enforcedFixture(t)
			old := writeTexts(t, st, tc.id, tc.first, "old")
			old.expect(t, "before the rename", true)
			rename(t, st, tc.account, tc.second)
			old.expect(t, "after the rename", true)
			writeTexts(t, st, tc.id, tc.second, "new").expect(t, "written under the new name", true)
			rename(t, st, tc.account, "Third Name")
			old.expect(t, "after a second rename", true)
		})
	}
}

func TestTextsOfARemovedRenamedAuthorAreNotDelivered(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remove func(t *testing.T, st *Store)
	}{
		{"role taken away", func(t *testing.T, st *Store) {
			if err := st.RemoveProjectRole("person:1", roleProject, "person:3", RoleViaAPI); err != nil {
				t.Fatal(err)
			}
		}},
		{"demoted to guest", func(t *testing.T, st *Store) {
			if err := st.SetProjectRole("person:1", roleProject, "person:3", RoleGuest, false, RoleViaAPI); err != nil {
				t.Fatal(err)
			}
		}},
		{"account disabled, roles still there", func(t *testing.T, st *Store) {
			sqlExec(t, st, `UPDATE persons SET state='disabled' WHERE id=3`)
		}},
		{"account row gone, history still there", func(t *testing.T, st *Store) {
			sqlExec(t, st, `PRAGMA foreign_keys=OFF`)
			sqlExec(t, st, `DELETE FROM persons WHERE id=3`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := enforcedFixture(t)
			first := writeTexts(t, st, 3, "mia", "first")
			rename(t, st, "person:3", "Maria")
			second := writeTexts(t, st, 3, "Maria", "second")
			tc.remove(t, st)
			first.expect(t, "under the former name", false)
			second.expect(t, "under the last name", false)
		})
	}
}

// A placeholder ("user", "admin") is the one kind of name that is free again
// after a rename. Whoever takes it must not vouch for what the account before
// wrote under it.
func TestTakingOverAFormerNameDeliversNothingOfTheAccountBefore(t *testing.T) {
	st := enforcedFixture(t)
	sqlExec(t, st, `UPDATE persons SET name='user' WHERE id=6`) // nora has no role here
	stranger := writeTexts(t, st, 6, "user", "stranger")
	// The same text without a recorded account, as from before accounts.
	legacy := stranger
	sqlExec(t, st, `UPDATE knowledge_authors SET account_id=0 WHERE knowledge_id=?`, stranger.knowledge.ID)
	legacy.expect(t, "a stranger, no account recorded", false)
	sqlExec(t, st, `UPDATE knowledge_authors SET account_id=6 WHERE knowledge_id=?`, stranger.knowledge.ID)
	stranger.expect(t, "a stranger", false)

	sqlExec(t, st, `INSERT INTO person_name_history(person_id,old_name,old_key,new_name,source,created_at) VALUES(6,'user','','nora','user','2030-01-01T00:00:00Z')`)
	sqlExec(t, st, `UPDATE persons SET name='nora' WHERE id=6`)
	sqlExec(t, st, `INSERT INTO person_name_history(person_id,old_name,old_key,new_name,source,created_at) VALUES(3,'mia','mia','user','user','2030-01-02T00:00:00Z')`)
	sqlExec(t, st, `UPDATE persons SET name='user' WHERE id=3`)
	stranger.expect(t, "mia took the stranger's former name", false)

	// The one-time backfill went by today's name and gave the entry to mia.
	sqlExec(t, st, `UPDATE knowledge_authors SET account_id=3 WHERE knowledge_id=?`, stranger.knowledge.ID)
	stranger.expect(t, "backfilled to the wrong account", false)

	// What mia writes under it carries her account and her time of bearing it.
	own := writeTexts(t, st, 3, "user", "own")
	own.knowledge.CreatedAt = "2030-01-03T00:00:00Z"
	if !st.Access(Principal{ID: "person:2", Label: "lena"}).CanDeliverKnowledge(own.knowledge) {
		t.Error("an entry mia wrote herself is no longer delivered")
	}
}

func TestTwoWritersWhoBoreOneNameInTurnAreBothDelivered(t *testing.T) {
	st := enforcedFixture(t)
	sqlExec(t, st, `INSERT INTO person_name_history(person_id,old_name,old_key,new_name,source,created_at) VALUES(3,'user','','mia','user','2026-01-01T00:00:00Z')`)
	sqlExec(t, st, `INSERT INTO person_name_history(person_id,old_name,old_key,new_name,source,created_at) VALUES(4,'user','','rex','user','2026-02-01T00:00:00Z')`)
	x := writeTexts(t, st, 0, "user", "shared")
	x.expect(t, "both are members", true)
	if err := st.RemoveProjectRole("person:1", roleProject, "person:4", RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	x.expect(t, "one of the two left", false)
}

// A name no account ever bore is a stranger's, even where the backfill gave the
// entry to the instance owner.
func TestAnUnknownNameIsNotDeliveredAsTheInstanceOwners(t *testing.T) {
	st := enforcedFixture(t)
	x := writeTexts(t, st, 1, "claude", "legacy")
	x.expect(t, "no account was ever called that", false)
}

// Taking such a name later, for a while or for good, does not vouch for the texts
// that were signed with it before. Descriptions carry no reliable time of writing
// and no account, so they are not part of this.
func TestANameTakenLaterDoesNotVouchForOlderTexts(t *testing.T) {
	st := enforcedFixture(t)
	x := writeTexts(t, st, 1, "claude", "legacy")
	x.knowledge.CreatedAt, x.feature.CreatedAt, x.feature.UpdatedAt = "2020-01-01T00:00:00Z", "2020-01-01T00:00:00Z", "2020-01-01T00:00:00Z"
	sqlExec(t, st, `UPDATE persons SET created_at='2021-01-01T00:00:00Z'`)
	held := func(why string) {
		t.Helper()
		pa := st.Access(Principal{ID: "person:2", Label: "lena"})
		if pa.CanDeliverKnowledge(x.knowledge) {
			t.Errorf("%s: knowledge is delivered", why)
		}
		if pa.CanDeliverFeature(x.feature) {
			t.Errorf("%s: feature is delivered", why)
		}
	}
	rename(t, st, "person:3", "claude")
	held("while a member bears the name")
	rename(t, st, "person:3", "mia")
	held("after the member gave it up")
}

func TestGuestsAndServicesAfterARename(t *testing.T) {
	st := enforcedFixture(t)
	guest := writeTexts(t, st, 5, "gus", "guest")
	service := writeTexts(t, st, 4, "rex", "service")
	sqlExec(t, st, `UPDATE persons SET kind='service' WHERE id=4`)
	for id, name := range map[int64][2]string{5: {"gus", "Gustav"}, 4: {"rex", "deploy bot"}} {
		sqlExec(t, st, `INSERT INTO person_name_history(person_id,old_name,old_key,new_name,source,created_at) VALUES(?,?,?,?,'idp','2026-01-01T00:00:00Z')`, id, name[0], name[0], name[1])
		sqlExec(t, st, `UPDATE persons SET name=? WHERE id=?`, name[1], id)
	}
	guest.expect(t, "a guest", false)
	service.expect(t, "a service account that is a member", true)
	if err := st.RemoveProjectRole("person:1", roleProject, "person:4", RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	service.expect(t, "a service account without a role", false)
}

// A verified entry of a stranger is delivered as long as who confirmed it is a
// writer, under whatever name.
func TestConfirmationSurvivesARenameOfTheReviewer(t *testing.T) {
	st := enforcedFixture(t)
	k := writeTexts(t, st, 6, "nora", "foreign").knowledge
	k.Confidence, k.ConfirmedBy = "verified", "rex"
	delivered := func() bool { return st.Access(Principal{ID: "person:2", Label: "lena"}).CanDeliverKnowledge(k) }
	rename(t, st, "person:4", "Rex Imperator")
	if !delivered() {
		t.Error("the confirmation was lost with the reviewer's name")
	}
	if err := st.RemoveProjectRole("person:1", roleProject, "person:4", RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	if delivered() {
		t.Error("the confirmation of somebody who left still counts")
	}
}

// In a project nobody has claimed only the author is served, by account.
func TestUnclaimedProjectFollowsTheAccount(t *testing.T) {
	st := enforcedFixture(t)
	const free = "example.test/free/room"
	kid, err := st.InsertKnowledge(Knowledge{Type: "note", Title: "t", Body: "b", Person: "nora", AuthorID: 6, Confidence: "trusted", Scope: scope.Axes{Project: free}})
	if err != nil {
		t.Fatal(err)
	}
	k, err := st.KnowledgeByID(kid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutGhostFile(GhostFile{Project: free, Path: "a.go", Kind: "file", Description: "needle", Person: "nora"}); err != nil {
		t.Fatal(err)
	}
	rename(t, st, "person:6", "Eleonora")
	nora := st.Access(Principal{ID: "person:6", Label: "Eleonora"})
	if !nora.CanDeliverKnowledge(k) {
		t.Error("her entry is gone after the rename")
	}
	found, err := st.SearchGhostFilesWith("", GhostSearch{Project: free, Prefilter: nora.GhostPrefilter()})
	if err != nil || len(found) != 1 || !nora.CanSeeGhost(found[0]) || !nora.CanDeliverGhost(found[0]) {
		t.Errorf("her description is gone after the rename: %v %v", found, err)
	}
	window, err := st.KnowledgeWindow(nora.RestrictKnowledgeWindow(KnowledgeWindow{}))
	if err != nil || len(window) != 1 {
		t.Errorf("her entry is missing from the start page: %d %v", len(window), err)
	}
	if mia := st.Access(Principal{ID: "person:3", Label: "mia"}); mia.CanDeliverKnowledge(k) || mia.CanDeliverGhost(found[0]) {
		t.Error("another account is served from an unclaimed project")
	}
}

func TestStandingFollowsTheAccountAfterARename(t *testing.T) {
	st := enforcedFixture(t)
	x := writeTexts(t, st, 3, "mia", "s")
	rename(t, st, "person:3", "Maria")
	got := st.Access(Principal{ID: "person:2", Label: "lena"}).Standings().GhostStanding(x.ghost)
	if got.Name != "Maria" || got.Role != RoleMember || got.Own {
		t.Errorf("standing for lena = %+v", got)
	}
	if own := st.Access(Principal{ID: "person:3", Label: "Maria"}).Standings().GhostStanding(x.ghost); !own.Own {
		t.Errorf("standing for the author = %+v", own)
	}
}

// The delivery rule runs over every entry of a bootstrap: it costs map lookups
// per entry and two small queries per request, whatever the number of entries.
func BenchmarkDeliverKnowledge(b *testing.B) {
	st, err := Open(":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	for i, name := range []string{"robin", "mia", "rex"} {
		if _, err := st.AddAccount(name, "", i == 0); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := st.CreateOrg("person:1", "Alpha", "alpha"); err != nil {
		b.Fatal(err)
	}
	if _, err := claimInOrg(st, "person:1", roleProject); err != nil {
		b.Fatal(err)
	}
	var ks []Knowledge
	for range 3000 {
		id, err := st.InsertKnowledge(Knowledge{Type: "note", Title: "t", Body: "b", Person: "robin", AuthorID: 1, Scope: scope.Axes{Project: roleProject}})
		if err != nil {
			b.Fatal(err)
		}
		k, err := st.KnowledgeByID(id)
		if err != nil {
			b.Fatal(err)
		}
		ks = append(ks, k)
	}
	for _, deliver := range []bool{false, true} {
		b.Run(map[bool]string{false: "see", true: "see and deliver"}[deliver], func(b *testing.B) {
			for b.Loop() {
				pa := st.Access(Principal{ID: "person:1", Label: "robin"})
				pa.WarmKnowledgeAuthors(ks)
				for _, k := range ks {
					if !pa.CanSeeKnowledge(k) || (deliver && !pa.CanDeliverKnowledge(k)) {
						b.Fatal("own entry refused")
					}
				}
			}
		})
	}
}
