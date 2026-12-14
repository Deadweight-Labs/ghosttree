package workflow

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func cover(id int64, test string) coverEntry {
	names, paths := coverNames(test)
	return coverEntry{note: store.ReviewNote{KnowledgeID: id, Type: "pitfall", Title: "Titel " + fmt.Sprint(id), TitleOK: true}, test: test, names: names, paths: paths}
}

const regressionPatch = `--- internal/a/a_test.go (modified, +3 -8)
@@ -1,5 +1,3 @@ package a
 package a
-func TestGone(t *testing.T) {
-}
-func TestOld(t *testing.T) {
-}
+func TestNew(t *testing.T) {
+}
@@ -20,2 +18,3 @@ func TestSkipMe(t *testing.T) {
 	x := 1
+	t.Skip("later")
 	_ = x
--- internal/b/b_test.go (removed, +0 -2)
@@ -1,2 +0,0 @@
-func TestFileGone(t *testing.T) {
-}
`

// REQ-849 AC-1: a removed, renamed or skipped covering test is a finding with KN-n.
func TestRegressionGuardFindsRemovedRenamedAndSkippedCoveringTests(t *testing.T) {
	covered := []coverEntry{
		cover(1, "TestGone in internal/a/a_test.go"),
		cover(2, "TestOld"),
		cover(3, "TestSkipMe"),
		cover(4, "TestFileGone"),
		cover(5, "TestUntouched"),
	}
	got := map[int64]store.ReviewNote{}
	for _, n := range regressionNotes(parseDiff(regressionPatch), covered) {
		got[n.KnowledgeID] = n
	}
	want := map[int64]string{1: store.NoteRenamed, 2: store.NoteRenamed, 3: store.NoteSkipped, 4: store.NoteRemoved}
	for id, change := range want {
		if got[id].Change != change || got[id].Kind != store.NoteRegression {
			t.Errorf("KN-%d: %+v, want %s", id, got[id], change)
		}
	}
	if _, ok := got[5]; ok || len(got) != 4 {
		t.Errorf("an untouched test was reported: %+v", got)
	}
	// A test that the change declares again is not removed.
	moved := "--- a/x_test.go (modified, +1 -1)\n@@ -1,1 +1,1 @@\n-func TestGone(t *testing.T) {\n+func TestGone(t *testing.T) {\n"
	if n := regressionNotes(parseDiff(moved), covered[:1]); len(n) != 0 {
		t.Errorf("a kept test reported: %+v", n)
	}
}

// Nothing from a private session goes to GitHub: a public repository gets numbers
// only, a private one titles except for entries of a private session.
func TestReviewNotesShowNumbersOnPublicRepositoriesAndNoPrivateTitles(t *testing.T) {
	notes := []store.ReviewNote{
		{Kind: store.NoteRegression, KnowledgeID: 12, Change: store.NoteRemoved, Test: "TestGone", File: "a_test.go", Title: "Geheimer Titel", TitleOK: true},
		{Kind: store.NoteAnchor, KnowledgeID: 7, Type: "pitfall", Title: "Privat aus Session", TitleOK: false},
		{Kind: store.NoteAnchor, KnowledgeID: 8, Type: "decision", Title: "Offener Titel", TitleOK: true},
	}
	pub := renderReviewNotes(notes, false)
	for _, bad := range []string{"Geheimer", "Privat", "Offener", "TestGone", "a_test.go", "pitfall"} {
		if strings.Contains(pub, bad) {
			t.Errorf("public output leaks %q:\n%s", bad, pub)
		}
	}
	for _, want := range []string{"KN-12", "KN-7", "KN-8"} {
		if !strings.Contains(pub, want) {
			t.Errorf("public output lacks %q", want)
		}
	}
	priv := renderReviewNotes(notes, true)
	if strings.Contains(priv, "Privat aus Session") || !strings.Contains(priv, "Geheimer Titel") || !strings.Contains(priv, "Offener Titel") {
		t.Errorf("private output:\n%s", priv)
	}
	rv := store.PRReview{State: store.ReviewPass, Notes: notes}
	if strings.Contains(renderReviewBody(rv, false, false, ""), "Titel") {
		t.Error("the body of a public check run carries a title")
	}
}

// AC-838 (a): a criterion the ledger has met or waived is not judged again and
// counts as neither open nor proven.
func TestSettledCriteriaAreNotJudgedAgain(t *testing.T) {
	scope := []store.ReviewItem{
		{Ref: "AC-1.1", State: "met", Required: true},
		{Ref: "AC-1.2", State: "waived", Required: true},
		{Ref: "AC-1.3", State: "open", Required: true},
	}
	ans := []reviewAnswerItem{{Ref: "AC-1.1", Verdict: "contradicted", Quote: "something long enough here"}}
	items := judgeReview(scope, ans, "", nil)
	if items[0].Verdict != store.VerdictDone || items[1].Verdict != store.VerdictDone || items[2].Verdict != store.VerdictOpen {
		t.Fatalf("%+v", items)
	}
	proven, open, contradicted, blocking := ReviewOutcome{Items: items}.Counts()
	if proven != 0 || open != 1 || contradicted != 0 || blocking != 1 {
		t.Errorf("counts %d %d %d %d", proven, open, contradicted, blocking)
	}
	rv := store.PRReview{State: store.ReviewPass, Items: items, Done: 2, Proven: 0}
	if h := reviewHeadline(rv, true, false); !strings.Contains(h, "2 already done") {
		t.Errorf("headline %q", h)
	}
}

func bigDiff(files, perFile int, marker string) string {
	var b strings.Builder
	for f := 0; f < files; f++ {
		fmt.Fprintf(&b, "--- pkg/f%02d.go (modified, +%d -0)\n@@ -1,0 +1,%d @@\n", f, perFile, perFile)
		for i := 0; i < perFile; i++ {
			line := fmt.Sprintf("+\tvalue%d := compute(%d)", i, i)
			if f == files-1 && i == perFile-1 {
				line = "+\tfunc " + marker + "() {}"
			}
			b.WriteString(line + strings.Repeat(" ", 60) + "\n")
		}
	}
	return b.String()
}

// AC-838 (b): the budget is spread over the files, the relevant file is seen
// even as the last of a huge pull request, and the diff stays incomplete.
func TestLargeDiffSharesTheBudgetOverFiles(t *testing.T) {
	d := bigDiff(40, 120, "ObscureCriterionHandler")
	if len(d) < 350_000 {
		t.Fatalf("diff too small: %d", len(d))
	}
	cut := budgetDiff(d, maxDiffChars, diffTermsOf([]string{"obscurecriterionhandler must exist"}))
	if len(cut) > maxDiffChars {
		t.Fatalf("over budget: %d", len(cut))
	}
	if !strings.HasSuffix(cut, forge.DiffTruncatedMarker) || !diffIncomplete(cut, parseDiff(cut)) {
		t.Error("a cut diff must end with the marker and count as incomplete")
	}
	if !strings.Contains(cut, "ObscureCriterionHandler") {
		t.Error("the relevant file was not shown")
	}
	for f := 0; f < 40; f++ {
		if !strings.Contains(cut, fmt.Sprintf("--- pkg/f%02d.go", f)) {
			t.Errorf("file %d has no header", f)
		}
	}
	plain := budgetDiff(d, maxDiffChars, nil)
	if !strings.Contains(plain, "pkg/f39.go") || !strings.Contains(plain, "pkg/f20.go (modified") {
		t.Error("without terms the files share evenly")
	}
	if got := budgetDiff("small", 100, nil); got != "small" {
		t.Errorf("a diff that fits changed: %q", got)
	}
}

// REQ-849 AC-3: a pain is proposed as mitigated only with proof, quote and a
// sentence on the rest; "resolved" does not exist.
func TestPainCloseProposesMitigatedOnlyWithProofAndRemainder(t *testing.T) {
	pk := &ClosePackage{ID: 3, Pains: []ClosePain{{ID: 4, Title: "Reviews sind blind", State: "active"}, {ID: 5, Title: "Zweites", State: "active"}, {ID: 6, Title: "Drittes", State: "active"}, {ID: 7, Title: "Viertes", State: "active"}}}
	sha := strings.Repeat("ab", 20)
	change := normalizeSpace("func Frobnicate() { audit() }")
	said := []closePainVerdict{
		{Ref: "PAIN-4", Verdict: "mitigates", Remaining: "Die Prüfung läuft noch nicht für Forks.", Proof: sha[:8], Quote: "func Frobnicate() { audit() }"},
		{Ref: "PAIN-5", Verdict: "mitigates", Remaining: "", Proof: sha[:8], Quote: "func Frobnicate() { audit() }"},
		{Ref: "PAIN-6", Verdict: "resolved", Remaining: "nichts mehr übrig hier", Proof: sha[:8], Quote: "func Frobnicate() { audit() }"},
		{Ref: "PAIN-7", Verdict: "mitigates", Remaining: "Rest bleibt in anderem Teil.", Proof: sha[:8], Quote: "not in the diff at all"},
	}
	out, refused := painCloseResults(pk, said, []string{sha}, nil, change)
	if len(out) != 1 || out[0].PainID != 4 || out[0].Kind != ResultPainClose || out[0].Proof != "commit:"+sha[:12] || refused != 2 {
		t.Fatalf("%+v refused %d", out, refused)
	}
	if out[0].Evidence[0] != "PAIN-4 [active] Reviews sind blind" {
		t.Errorf("evidence %q", out[0].Evidence)
	}
}

// KN-5670/KN-5676: a pain proposal never applies by itself, and one from a run
// that read a private session belongs to its owner.
func TestPainCloseNeverAppliesByItselfAndKeepsItsOwner(t *testing.T) {
	r := Result{Kind: ResultPainClose, PainID: 1}
	g := Gate{Policy: store.WorkflowPolicy{}, Owners: map[string]int64{"s1": 9}}
	if g.autoApplies(r) {
		t.Error("a pain proposal applied by itself")
	}
	if owner, ok := g.ownerOf(r); !ok || owner != 9 {
		t.Errorf("owner %d %v", owner, ok)
	}
	if !isKnownKind(ResultPainClose) {
		t.Error("the kind is not in the list of kinds")
	}
}

func isKnownKind(k string) bool {
	for _, x := range ResultKinds {
		if x == k {
			return true
		}
	}
	return false
}
