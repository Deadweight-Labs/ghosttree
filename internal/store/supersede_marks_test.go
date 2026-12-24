package store

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// AC-935.1: which regression state a replacement has afterwards. It never claims
// more than the entries it replaces said together.
func TestWhichRegressionStateGoesOver(t *testing.T) {
	pit := func(id int64, state, test string) markedEntry {
		return markedEntry{id: id, typ: "pitfall", project: "p", state: state, test: test}
	}
	next := pit(9, "", "")
	for _, c := range []struct {
		name        string
		next        markedEntry
		olds        []markedEntry
		mayNot      bool
		state, test string
		left        []string // why, in order
	}{
		{name: "covered", next: next, olds: []markedEntry{pit(1, "covered", "TestA")}, state: "covered", test: "TestA"},
		{name: "uncovered", next: next, olds: []markedEntry{pit(1, "uncovered", "")}, state: "uncovered"},
		{name: "not applicable", next: next, olds: []markedEntry{pit(1, "not_applicable", "")}, state: "not_applicable"},
		{name: "never judged", next: next, olds: []markedEntry{pit(1, "", "")}},
		{name: "no right", next: next, olds: []markedEntry{pit(1, "covered", "TestA")}, mayNot: true, left: []string{whyRight}},
		{name: "same test twice", next: next, olds: []markedEntry{pit(1, "covered", "TestA"), pit(2, "covered", "TestA")}, state: "covered", test: "TestA"},
		{name: "two tests", next: next, olds: []markedEntry{pit(1, "covered", "TestA"), pit(2, "covered", "TestB")}, state: "covered", test: "TestA; TestB"},
		{name: "a gap stays a gap", next: next, olds: []markedEntry{pit(1, "covered", "TestA"), pit(2, "uncovered", "")}, state: "uncovered", left: []string{whyUncovered}},
		{name: "a gap next to one never judged", next: next, olds: []markedEntry{pit(1, "", ""), pit(2, "uncovered", "")}, state: "uncovered"},
		{name: "covered next to one never judged", next: next, olds: []markedEntry{pit(1, "covered", "TestA"), pit(2, "", "")}, left: []string{whyUnjudged}},
		{name: "a note has no regression question", next: next, olds: []markedEntry{pit(1, "covered", "TestA"), {id: 2, typ: "note", project: "p"}}, state: "covered", test: "TestA"},
		{name: "covered next to not applicable", next: next, olds: []markedEntry{pit(1, "not_applicable", ""), pit(2, "covered", "TestA")}, state: "covered", test: "TestA", left: []string{whyOtherCover}},
		{name: "covered without a test", next: next, olds: []markedEntry{pit(1, "covered", " ")}, left: []string{whyNoTest}},
		{name: "one of two names no test", next: next, olds: []markedEntry{pit(1, "covered", ""), pit(2, "covered", "TestB")}, left: []string{whyNoTest, whyUnjudged}},
		{name: "other type", next: markedEntry{id: 9, typ: "decision", project: "p"}, olds: []markedEntry{pit(1, "covered", "TestA")}, left: []string{whyType}},
		{name: "a gap of another type", next: next, olds: []markedEntry{pit(1, "covered", "TestA"), {id: 2, typ: "note", project: "p", state: "uncovered"}}, left: []string{whyType, whyUncovered}},
		{name: "joined tests again", next: next, olds: []markedEntry{pit(1, "covered", "TestA; TestB"), pit(2, "covered", "TestA")}, state: "covered", test: "TestA; TestB"},
		{name: "own judgement", next: pit(9, "covered", "TestOwn"), olds: []markedEntry{pit(1, "uncovered", "")}, left: []string{whyOwn}},
		{name: "own judgement, the same", next: pit(9, "covered", "TestA"), olds: []markedEntry{pit(1, "covered", "TestA")}},
	} {
		m := planMarks(c.next, c.olds, !c.mayNot)
		var left []string
		for _, l := range m.Left {
			left = append(left, l.Why)
		}
		if m.Regression != c.state || m.Test != c.test || strings.Join(left, "|") != strings.Join(c.left, "|") {
			t.Errorf("%s: %q (%q), left %q", c.name, m.Regression, m.Test, left)
		}
		if m.Regression == "covered" && strings.TrimSpace(m.Test) == "" {
			t.Errorf("%s: covered without a test", c.name)
		}
	}
}

// Both ways of superseding write the marks, through the writer queue too, and make
// no new version of the entry for them.
func TestSupersedingCarriesTheMarks(t *testing.T) {
	s := openTest(t)
	judge := relActor
	judge.MayJudge = true
	entry := func(ax scope.Axes) int64 {
		t.Helper()
		id, err := s.InsertKnowledge(Knowledge{Type: "pitfall", Title: "t", Body: "b", Scope: ax})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	box := scope.Axes{Machine: "box"}
	marked := func() int64 {
		t.Helper()
		id := entry(box)
		if err := s.SetKnowledgeEverywhere(id, true); err != nil {
			t.Fatal(err)
		}
		if err := s.SetRegressionCover(id, "covered", "TestBox"); err != nil {
			t.Fatal(err)
		}
		return id
	}
	check := func(name string, id int64, m CarriedMarks, want bool) {
		t.Helper()
		k, err := s.KnowledgeByID(id)
		if err != nil {
			t.Fatal(err)
		}
		tied, err := s.TiedBroadKnowledge("any/project")
		if err != nil {
			t.Fatal(err)
		}
		if tied[id] != want || m.Everywhere != want || (k.RegressionState == "covered" && k.RegressionTest == "TestBox") != want || (m.Regression == "covered") != want {
			t.Errorf("%s: everywhere %v, %q %q, answer %+v", name, tied[id], k.RegressionState, k.RegressionTest, m)
		}
		if !want && len(m.Left) != 2 {
			t.Errorf("%s: left %+v", name, m.Left)
		}
		if h, _ := s.KnowledgeHistory(id); len(h) != 0 {
			t.Errorf("%s: the marks made a version", name)
		}
	}
	for _, c := range []struct {
		name  string
		actor RelationActor
		want  bool
	}{{"may judge", judge, true}, {"may not", relActor, false}} {
		id := entry(box)
		m, err := s.SupersedeKnowledge(id, []int64{marked()}, "r", c.actor)
		if err != nil {
			t.Fatal(err)
		}
		check("existing, "+c.name, id, m, c.want)
		id, m, err = s.InsertKnowledgeSuperseding(Knowledge{Type: "pitfall", Title: "n", Body: "b", Scope: box}, []int64{marked()}, "r", c.actor)
		if err != nil {
			t.Fatal(err)
		}
		check("new, "+c.name, id, m, c.want)
	}

	// The flag of an entry that has moved into a project means nothing there.
	old, next := entry(scope.Axes{Project: "p"}), entry(scope.Axes{Project: "p"})
	if _, err := s.DB().Exec(`UPDATE knowledge SET everywhere=1 WHERE id=?`, old); err != nil {
		t.Fatal(err)
	}
	if m, err := s.SupersedeKnowledge(next, []int64{old}, "r", judge); err != nil || !m.Empty() {
		t.Errorf("project entry: %+v, %v", m, err)
	}
}

// Superseding one by one ends where superseding all at once does, in any order; a
// state somebody set or cleared on the replacement is not worked out again.
func TestTheOrderOfSupersedingDoesNotMatter(t *testing.T) {
	s := openTest(t)
	judge := relActor
	judge.MayJudge = true
	pitfall := func(state, test string) int64 {
		t.Helper()
		id, err := s.InsertKnowledge(Knowledge{Type: "pitfall", Title: "t", Body: "b", Scope: scope.Axes{Project: "p"}})
		if err != nil {
			t.Fatal(err)
		}
		if state != "" {
			if err := s.SetRegressionCover(id, state, test); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	supersede := func(next int64, actor RelationActor, olds ...int64) CarriedMarks {
		t.Helper()
		m, err := s.SupersedeKnowledge(next, olds, "r", actor)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	has := func(name string, id int64, state, test string) {
		t.Helper()
		k, err := s.KnowledgeByID(id)
		if err != nil || k.RegressionState != state || k.RegressionTest != test {
			t.Errorf("%s: %q (%q) %v, want %q (%q)", name, k.RegressionState, k.RegressionTest, err, state, test)
		}
	}
	type old struct{ state, test string }
	for name, c := range map[string]struct {
		a, b        old
		state, test string
	}{
		"covered, uncovered":     {old{"covered", "TestA"}, old{"uncovered", ""}, "uncovered", ""},
		"uncovered, covered":     {old{"uncovered", ""}, old{"covered", "TestA"}, "uncovered", ""},
		"covered, never judged":  {old{"covered", "TestA"}, old{}, "", ""},
		"never judged, covered":  {old{}, old{"covered", "TestA"}, "", ""},
		"two tests":              {old{"covered", "TestA"}, old{"covered", "TestB"}, "covered", "TestA; TestB"},
		"covered, not a subject": {old{"covered", "TestA"}, old{"not_applicable", ""}, "covered", "TestA"},
	} {
		once, step := pitfall("", ""), pitfall("", "")
		supersede(once, judge, pitfall(c.a.state, c.a.test), pitfall(c.b.state, c.b.test))
		supersede(step, judge, pitfall(c.a.state, c.a.test))
		m := supersede(step, judge, pitfall(c.b.state, c.b.test))
		has(name+", at once", once, c.state, c.test)
		has(name+", one by one", step, c.state, c.test)
		if c.a.state == "covered" && c.state != "covered" && len(m.Left) == 0 {
			t.Errorf("%s: the answer does not say that the cover went: %+v", name, m)
		}
	}

	// The newer entry first, then the older one, then a gap; and a writer without the
	// right in between does not make a judgement of what was taken over.
	b, a := pitfall("covered", "TestB"), pitfall("covered", "TestA")
	back := pitfall("", "")
	supersede(back, judge, a)
	supersede(back, judge, b)
	has("newer first", back, "covered", "TestB; TestA")
	supersede(back, relActor, pitfall("", ""))
	has("without the right", back, "covered", "TestB; TestA")
	m := supersede(back, judge, pitfall("uncovered", ""))
	has("a gap at last", back, "uncovered", "")
	if len(m.Left) != 2 || m.Left[0].Why != whyUncovered {
		t.Errorf("a gap at last: %+v", m)
	}

	// Any order of any entries, one by one or in two steps, against all at once.
	kinds := []old{{"covered", "TestA"}, {"covered", "TestB"}, {"covered", "TestA; TestB"}, {"uncovered", ""}, {"not_applicable", ""}, {}}
	r := rand.New(rand.NewPCG(935, 398))
	for range 150 {
		n := 2 + r.IntN(3)
		var picked []old
		first, second := make([]int64, n), make([]int64, n)
		for i := range n {
			k := kinds[r.IntN(len(kinds))]
			picked = append(picked, k)
			first[i], second[i] = pitfall(k.state, k.test), 0
		}
		for i, k := range picked {
			second[i] = pitfall(k.state, k.test)
		}
		once, step := pitfall("", ""), pitfall("", "")
		supersede(once, judge, first...)
		order := r.Perm(n)
		cut := 1 + r.IntN(n)
		var head []int64
		for _, i := range order[:cut] {
			head = append(head, second[i])
		}
		supersede(step, judge, head...)
		for _, i := range order[cut:] {
			supersede(step, judge, second[i])
		}
		want, err := s.KnowledgeByID(once)
		if err != nil {
			t.Fatal(err)
		}
		has(fmt.Sprintf("%v in order %v, first %d", picked, order, cut), step, want.RegressionState, want.RegressionTest)
	}

	own := pitfall("covered", "TestOwn")
	supersede(own, judge, pitfall("covered", "TestA"))
	supersede(own, judge, pitfall("uncovered", ""))
	has("own judgement", own, "covered", "TestOwn")

	cleared := pitfall("", "")
	supersede(cleared, judge, pitfall("covered", "TestA"))
	if err := s.SetRegressionCover(cleared, "", ""); err != nil {
		t.Fatal(err)
	}
	supersede(cleared, judge, pitfall("covered", "TestB"))
	has("cleared by somebody", cleared, "", "")

	held := pitfall("", "")
	supersede(held, judge, pitfall("covered", "TestA"))
	supersede(held, relActor, pitfall("uncovered", ""))
	has("a writer without the right changes nothing", held, "covered", "TestA")
}

// A judgement that is taken back does not live on in what replaced the entry,
// over any number of steps; one that somebody made there does.
func TestATakenBackCoverLeavesTheReplacementsToo(t *testing.T) {
	s := openTest(t)
	judge := relActor
	judge.MayJudge = true
	var ids []int64
	for range 5 {
		id, err := s.InsertKnowledge(Knowledge{Type: "pitfall", Title: "t", Body: "b", Scope: scope.Axes{Project: "p"}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	state := func(id int64) string {
		k, err := s.KnowledgeByID(id)
		must(err)
		return strings.TrimSpace(k.RegressionState + " " + k.RegressionTest)
	}
	must(s.SetRegressionCover(ids[0], "covered", "TestA"))
	for i := range 2 {
		_, err := s.SupersedeKnowledge(ids[i+1], []int64{ids[i]}, "r", judge)
		must(err)
	}
	if state(ids[2]) != "covered TestA" {
		t.Fatalf("not carried: %q", state(ids[2]))
	}
	must(s.TakeBackRegressionCover(ids[0], "", ""))
	for _, id := range ids[:3] {
		if state(id) != "" {
			t.Errorf("%d is still %q", id, state(id))
		}
	}

	must(s.SetRegressionCover(ids[3], "covered", "TestB"))
	_, err := s.SupersedeKnowledge(ids[4], []int64{ids[3]}, "r", judge)
	must(err)
	// The same words, said about this entry: still its own judgement.
	must(s.SetRegressionCover(ids[4], "covered", "TestB"))
	must(s.TakeBackRegressionCover(ids[3], "", ""))
	if state(ids[3]) != "" || state(ids[4]) != "covered TestB" {
		t.Errorf("%q, %q", state(ids[3]), state(ids[4]))
	}
}

// Taking a supersession back takes back what came with it.
func TestUndoingASupersessionWorksTheStateOutAgain(t *testing.T) {
	s := openTest(t)
	judge := relActor
	judge.MayJudge = true
	entry := func(test string) int64 {
		t.Helper()
		id, err := s.InsertKnowledge(Knowledge{Type: "pitfall", Title: "t", Body: "b", Scope: scope.Axes{Project: "p"}})
		if err != nil {
			t.Fatal(err)
		}
		if test != "" {
			if err := s.SetRegressionCover(id, "covered", test); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	a, b, keep := entry("TestA"), entry("TestB"), entry("")
	for _, step := range []struct {
		id   int64
		want string
	}{{b, "TestA"}, {a, ""}} {
		if step.id == b {
			if _, err := s.SupersedeKnowledge(keep, []int64{a, b}, "r", judge); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.UndoSupersede(keep, []KnowledgeLink{{ID: step.id, Status: "active"}}, "back", judge); err != nil {
			t.Fatal(err)
		}
		if k, err := s.KnowledgeByID(keep); err != nil || k.RegressionTest != step.want || (k.RegressionState == "covered") != (step.want != "") {
			t.Errorf("after %d: %q (%q) %v", step.id, k.RegressionState, k.RegressionTest, err)
		}
	}
}
