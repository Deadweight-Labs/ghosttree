package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	"github.com/Deadweight-Labs/ghosttree/internal/pain"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func nStr(s string) *string { return &s }

// featureFixture legt ein Feature mit zwei Fassungen, einer Idee und einem Paket an.
func featureFixture(t *testing.T, e shellEnv, pa *store.ProjectAccess, project string) (feature.Feature, idea.Idea) {
	t.Helper()
	i, err := pa.CreateIdea(store.CreateIdeaInput{Project: project, Title: "Voice answers", Body: "Answer the inbox by voice.", Actor: idea.Actor{AccountID: 1, Person: "alice"}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := pa.CreateFeature(store.CreateFeatureInput{Project: project, Message: "first description", Actor: feature.Actor{AccountID: 1, Person: "alice"},
		Content: feature.Patch{Name: nStr("Inbox"), Summary: nStr("One place for everything that waits for you."),
			Behavior: nStr("The inbox lists questions, tasks and mentions.\n\nA tick marks one as done."), Limits: nStr("No voice yet."),
			CLI: nStr("`ctx inbox`"), UI: nStr("The bell in the header."), Areas: &[]string{"internal/web"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pa.LinkFeature(f.ID, feature.KindIdea, i.ID, feature.RelAffects, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pa.UpdateFeature(f.ID, store.UpdateFeatureInput{Patch: feature.Patch{Limits: nStr("Voice answers are planned.")}, Message: "limits changed", PR: 12, Actor: feature.Actor{AccountID: 1, Person: "alice"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.St.CreatePackage(requestdomain.PackageInput{Project: project, Branch: "feat/voice", Name: "Voice package", PR: 12, Person: "alice"}); err != nil {
		t.Fatal(err)
	}
	f, err = pa.FeatureView(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	return f, i
}

func TestFeatureTabListsTheFeaturesWithTheirStateIdeasAndPullRequests(t *testing.T) {
	e, pa := listEnv(t)
	f, i := featureFixture(t, e, pa, shellProject)
	base := e.Base + "/ui/x/shell/features"
	code, page := fetchPage(t, e.Owner, base)
	if code != http.StatusOK {
		t.Fatalf("feature list = %d", code)
	}
	for _, want := range []string{`href="/ui/x/shell/features"`, "Inbox", "One place for everything that waits for you.", "Version 2", `href="/ui/x/shell/features/` + strconv.FormatInt(f.ID, 10) + `"`,
		`href="/ui/x/shell/ideas/` + strconv.FormatInt(i.ID, 10) + `"`, "#12", "Active", "Retired", `class="rband`} {
		if !strings.Contains(page, want) {
			t.Errorf("feature list lacks %q", want)
		}
	}
	if _, retired := fetchPage(t, e.Owner, base+"?state=retired"); strings.Contains(retired, "One place for everything") || !strings.Contains(retired, "No retired features.") {
		t.Error("the retired tab shows an active feature or no empty line")
	}
	if _, hit := fetchPage(t, e.Owner, base+"?q=bell"); !strings.Contains(hit, "Inbox") {
		t.Error("the search misses the feature")
	}
	if _, miss := fetchPage(t, e.Owner, base+"?q=nothing-like-this"); strings.Contains(miss, "One place for everything") || !strings.Contains(miss, "No feature matches this search.") {
		t.Error("a search without a hit still lists the feature")
	}
	// A guest reads features too.
	if code, guest := fetchPage(t, e.Guest, base); code != http.StatusOK || !strings.Contains(guest, "Inbox") {
		t.Errorf("guest feature list = %d", code)
	}
	// What the viewer has no role in is unknown.
	if code, _ := fetchPage(t, e.Member, e.Base+"/ui/x/hidden/features"); code != http.StatusForbidden {
		t.Errorf("features of a hidden project = %d", code)
	}
}

func TestFeaturePageShowsDescriptionVersionsIdeasAndPullRequests(t *testing.T) {
	e, pa := listEnv(t)
	f, _ := featureFixture(t, e, pa, shellProject)
	path := "/ui/x/shell/features/" + strconv.FormatInt(f.ID, 10)
	code, page := fetchPage(t, e.Owner, e.Base+path)
	if code != http.StatusOK {
		t.Fatalf("feature page = %d", code)
	}
	for _, want := range []string{"Inbox", "#" + strconv.FormatInt(f.ID, 10), "One place for everything that waits for you.", "The inbox lists questions, tasks and mentions.", "A tick marks one as done.",
		"Voice answers are planned.", "Limits", "Usage", "CLI", "ctx inbox", "Interface", "The bell in the header.", "Areas", "internal/web",
		"wrote version 2", "limits changed", "described the feature", "first description", "Voice answers", "Pull requests", "#12", "Voice package", "Idea", "Ideas", `class="tlx tl0"`, `class="cmt first"`} {
		if !strings.Contains(page, want) {
			t.Errorf("feature page lacks %q", want)
		}
	}
	for _, leak := range []string{"SECRET", "<script>"} {
		if strings.Contains(page, leak) {
			t.Errorf("feature page contains %q", leak)
		}
	}
	// An address with another repository does not find it, nor does a number that is none.
	for _, p := range []string{"/ui/x/hidden/features/" + strconv.FormatInt(f.ID, 10), "/ui/x/shell/features/9999", "/ui/x/shell/features/abc"} {
		if code, _ := fetchPage(t, e.Owner, e.Base+p); code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", p, code)
		}
	}
	// The same page reads for a guest, without anything to change.
	if code, guest := fetchPage(t, e.Guest, e.Base+path); code != http.StatusOK || strings.Contains(guest, `action="/ui/features/`) {
		t.Errorf("guest feature page = %d", code)
	}
}

// PAIN-88: the page lists the knowledge entries and pains tied to the feature,
// each with its number, title and what it is, linking to its own page.
func TestFeaturePageShowsKnowledgeAndPainsTiedToIt(t *testing.T) {
	e, pa := listEnv(t)
	f, _ := featureFixture(t, e, pa, shellProject)
	kid, err := e.St.InsertKnowledge(store.Knowledge{Type: "pitfall", Title: "The bell counts twice", Body: "b", Scope: scope.Axes{Project: shellProject}, Person: "alice", Confidence: "trusted"})
	if err != nil {
		t.Fatal(err)
	}
	pn, err := pa.CreatePain(store.CreatePainInput{Project: shellProject, Title: "Nobody sees a muted question", Actor: pain.Actor{AccountID: 1, Person: "alice"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pa.LinkFeature(f.ID, feature.KindKnowledge, kid, "", "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := pa.LinkFeature(f.ID, feature.KindPain, pn.Pain.ID, "", "alice"); err != nil {
		t.Fatal(err)
	}
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/features/"+strconv.FormatInt(f.ID, 10))
	for _, want := range []string{"<h3>Knowledge</h3>", "KN-" + strconv.FormatInt(kid, 10), "The bell counts twice", "Pitfall", `href="/ui/x/shell/knowledge/` + strconv.FormatInt(kid, 10) + `"`,
		"<h3>Pains</h3>", "PAIN-" + strconv.FormatInt(pn.Pain.ID, 10), "Nobody sees a muted question", `href="/ui/x/shell/pains/` + strconv.FormatInt(pn.Pain.ID, 10) + `"`} {
		if !strings.Contains(page, want) {
			t.Errorf("feature page lacks %q", want)
		}
	}
	// A feature without them shows neither block.
	g, err := pa.CreateFeature(store.CreateFeatureInput{Project: shellProject, Actor: feature.Actor{AccountID: 1, Person: "alice"}, Content: feature.Patch{Name: nStr("Bare"), Summary: nStr("Nothing tied.")}})
	if err != nil {
		t.Fatal(err)
	}
	_, bare := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/features/"+strconv.FormatInt(g.ID, 10))
	if strings.Contains(bare, "<h3>Knowledge</h3>") || strings.Contains(bare, "<h3>Pains</h3>") {
		t.Error("an empty block is shown")
	}
}

// PAIN-89: a lead sees the done feature issues that sit in no feature, as a short
// list under the features; an empty list is one line, and a member sees neither.
func TestFeatureTabListsDoneIssuesInNoFeatureForLeads(t *testing.T) {
	e, pa := listEnv(t)
	base := e.Base + "/ui/x/shell/features"
	loose := rqMake(t, e.St, rqSpec{Title: "Loose finished work", Criteria: []string{"one"}})
	covered := rqMake(t, e.St, rqSpec{Title: "Covered finished work", Criteria: []string{"one"}})
	for _, id := range []int64{loose.Request.ID, covered.Request.ID} {
		if _, err := e.St.DB().Exec(`UPDATE requests SET state='done' WHERE id=?`, id); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := featureFixture(t, e, pa, shellProject)
	if _, err := pa.LinkFeature(f.ID, feature.KindRequest, covered.Request.ID, feature.RelAffects, "alice"); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]*http.Client{"owner": e.Owner, "lead": e.Lead} {
		_, page := fetchPage(t, c, base)
		for _, want := range []string{"Done, in no feature", "Loose finished work", `href="/ui/x/shell/issues/` + strconv.FormatInt(loose.Request.ID, 10) + `"`} {
			if !strings.Contains(page, want) {
				t.Errorf("%s: feature tab lacks %q", name, want)
			}
		}
		if strings.Contains(page, "Covered finished work") {
			t.Errorf("%s: an issue of a feature is listed", name)
		}
	}
	for name, c := range map[string]*http.Client{"member": e.Member, "guest": e.Guest} {
		if _, page := fetchPage(t, c, base); strings.Contains(page, "Done, in no feature") || strings.Contains(page, "Loose finished work") {
			t.Errorf("%s sees the list", name)
		}
	}
	if _, retired := fetchPage(t, e.Owner, base+"?state=retired"); strings.Contains(retired, "Done, in no feature") {
		t.Error("the list shows on the retired tab")
	}
	// Once the issue is in a feature the lead gets the one empty line.
	if _, err := pa.LinkFeature(f.ID, feature.KindRequest, loose.Request.ID, feature.RelAffects, "alice"); err != nil {
		t.Fatal(err)
	}
	_, none := fetchPage(t, e.Owner, base)
	if !strings.Contains(none, "Done, in no feature") || !strings.Contains(none, "Every finished feature issue is in a feature.") || strings.Contains(none, "Loose finished work") {
		t.Error("an empty list is not one line")
	}
}

func TestFeatureRetiredShowsItsReason(t *testing.T) {
	e, pa := listEnv(t)
	f, _ := featureFixture(t, e, pa, shellProject)
	if _, err := pa.SetFeatureState(f.ID, feature.Retired, "Replaced by the new inbox"); err != nil {
		t.Fatal(err)
	}
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/features/"+strconv.FormatInt(f.ID, 10))
	for _, want := range []string{"Replaced by the new inbox", "retired the feature"} {
		if !strings.Contains(page, want) {
			t.Errorf("retired feature page lacks %q", want)
		}
	}
	_, list := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/features?state=retired")
	if !strings.Contains(list, "Inbox") || !strings.Contains(list, "Retired") {
		t.Error("the retired tab misses the feature")
	}
}

func TestFeatureShortFormLeadsToTheAddressInTheRepositoryAndHidesForeignOnes(t *testing.T) {
	e, pa := listEnv(t)
	f, _ := featureFixture(t, e, pa, shellProject)
	hidden, _ := featureFixture(t, e, pa, shellHiddenProject)
	resp, err := e.Owner.Get(e.Base + "/ui/f/" + strconv.FormatInt(f.ID, 10))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/ui/x/shell/features/"+strconv.FormatInt(f.ID, 10) {
		t.Errorf("short form -> %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	for name, c := range map[string]*http.Client{"member": e.Member, "guest": e.Guest, "lead": e.Lead} {
		if code, _ := fetchPage(t, c, e.Base+"/ui/f/"+strconv.FormatInt(hidden.ID, 10)); code != http.StatusNotFound {
			t.Errorf("%s reads the short form of a hidden feature: %d", name, code)
		}
	}
	for _, bad := range []string{"/ui/f/0", "/ui/f/abc", "/ui/f/99999"} {
		if code, _ := fetchPage(t, e.Owner, e.Base+bad); code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", bad, code)
		}
	}
}

func TestFeatureReferencePillHasItsOwnIcon(t *testing.T) {
	pill := string(refPillHTML(langEN, "feature", 12, "/ui/f/12"))
	for _, want := range []string{`class="ref pill k-feat"`, `data-ref="FEAT-12"`, `aria-label="Feature 12"`, "<svg"} {
		if !strings.Contains(pill, want) {
			t.Errorf("feature pill lacks %q: %s", want, pill)
		}
	}
	if !strings.Contains(string(refHTML(langEN, "feature", 12, "")), "FEAT-12") {
		t.Error("the short form of a feature reference lacks the number")
	}
}

func TestIdeaWorkshopShowsTodayNextToWantedForAffectedFeatures(t *testing.T) {
	e, pa := listEnv(t)
	f, i := featureFixture(t, e, pa, shellProject)
	actor := idea.Actor{AccountID: 1, Person: "alice"}
	if _, _, err := pa.PutIdeaConcept(i.ID, store.PutIdeaConceptInput{Patch: idea.ConceptPatch{What: nStr("The inbox answers by voice.")}, Actor: actor}); err != nil {
		t.Fatal(err)
	}
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/x/shell/ideas/"+strconv.FormatInt(i.ID, 10))
	for _, want := range []string{"Changes these features", "Today", "Wanted", "One place for everything that waits for you.", "The inbox answers by voice.", `href="/ui/x/shell/features/` + strconv.FormatInt(f.ID, 10) + `"`} {
		if !strings.Contains(page, want) {
			t.Errorf("workshop lacks %q", want)
		}
	}
}

// AC-934.3: a signed-in writer takes a withheld text over on the page.
func TestFeaturePageLetsAWriterTakeAWithheldTextOver(t *testing.T) {
	e, pa := listEnv(t)
	e.St.SetAccessMode(store.AccessMode{Enforce: true})
	f, _ := featureFixture(t, e, pa, shellProject)
	id := strconv.FormatInt(f.ID, 10)
	page, action := e.Base+"/ui/x/shell/features/"+id, "/ui/features/"+id+"/adopt"
	if _, out := fetchPage(t, e.Member, page); strings.Contains(out, action) {
		t.Error("a delivered feature offers the take-over")
	}
	if _, _, err := pa.UpdateFeature(f.ID, store.UpdateFeatureInput{Patch: feature.Patch{Limits: nStr("Written by a guest.")}, Actor: feature.Actor{AccountID: 3, Person: "gina"}}); err != nil {
		t.Fatal(err)
	}
	if _, out := fetchPage(t, e.Guest, page); strings.Contains(out, action) || !strings.Contains(out, "Written by a guest.") {
		t.Error("a guest may take it over or lost the text")
	}
	if _, out := fetchPage(t, e.Member, page); !strings.Contains(out, action) || !strings.Contains(out, "Written by a guest.") || !strings.Contains(out, "Agents do not get this text.") {
		t.Error("a member does not see the take-over")
	}
	delivered := func() bool {
		x, err := pa.FeatureView(f.ID)
		return err == nil && e.St.Access(store.Principal{ID: "person:1", Label: "alice"}).CanDeliverFeature(x)
	}
	for name, token := range map[string][]string{"missing": nil, "wrong": {"nope"}} {
		r := sameOriginPostForm(t, e.Member, e.Base+action, url.Values{"project": {shellProject}, "base": {"3"}, "csrf_token": token})
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden || delivered() {
			t.Errorf("%s csrf token = %d", name, r.StatusCode)
		}
	}
	if r := postForm(t, e, e.Guest, action, url.Values{"project": {shellProject}, "base": {"3"}}); r.StatusCode != http.StatusForbidden || delivered() {
		t.Errorf("guest = %d", r.StatusCode)
	}
	if r := postForm(t, e, e.Member, action, url.Values{"project": {shellProject}, "base": {"2"}}); r.StatusCode == http.StatusSeeOther && strings.Contains(r.Header.Get("Location"), "done=adopted") || delivered() {
		t.Errorf("an older version = %d", r.StatusCode)
	}
	if r := postForm(t, e, e.Member, action, url.Values{"project": {shellProject}, "base": {"3"}}); r.StatusCode != http.StatusSeeOther || !strings.Contains(r.Header.Get("Location"), "done=adopted") || !delivered() {
		t.Fatalf("member = %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	if _, out := fetchPage(t, e.Member, page); strings.Contains(out, action) || !strings.Contains(out, "took over the text of version 3") || !strings.Contains(out, "wrote version 3") {
		t.Error("the page does not say who took the text over")
	}
}
