package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Der Owner einer Organisation entscheidet, ob das Sprachmodell des Servers
// ihre Texte liest; ein Mitglied sieht den Abschnitt nicht und kann nichts ändern.
func TestOrgOwnerSetsTheLanguageModelSwitch(t *testing.T) {
	e := shellWebAll(t)
	org, err := e.St.OrgByRef("alpha")
	if err != nil {
		t.Fatal(err)
	}
	// Alpha gehört dem Instanz-Owner: der Schalter ist an.
	if !e.St.ExternalModelsFor(org.ID) {
		t.Fatal("the org of the instance owner starts with the switch off")
	}
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/orgs?org=alpha")
	mustContain(t, "owner settings", page, `action="/ui/orgs/models"`, "Language model of the server")
	_, member := fetchPage(t, e.Member, e.Base+"/ui/orgs?org=alpha")
	mustNotContain(t, "member settings", member, `action="/ui/orgs/models"`)

	// Ein Mitglied ändert nichts.
	postForm(t, e, e.Member, "/ui/orgs/models", url.Values{"org": {"alpha"}})
	if !e.St.ExternalModelsFor(org.ID) {
		t.Fatal("a member switched the setting")
	}
	// Der Owner schaltet aus (Kästchen ohne Haken sendet nichts).
	if r := postForm(t, e, e.Owner, "/ui/orgs/models", url.Values{"org": {"alpha"}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("owner post: %d", r.StatusCode)
	}
	if e.St.ExternalModelsFor(org.ID) {
		t.Fatal("the owner could not switch it off")
	}
	_, page = fetchPage(t, e.Owner, e.Base+"/ui/orgs?org=alpha")
	if strings.Contains(page, `name="external_models" value="1" checked`) {
		t.Fatal("the box is still checked after switching off")
	}
	if r := postForm(t, e, e.Owner, "/ui/orgs/models", url.Values{"org": {"alpha"}, "external_models": {"1"}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("owner post: %d", r.StatusCode)
	}
	if !e.St.ExternalModelsFor(org.ID) {
		t.Fatal("the owner could not switch it on")
	}
}

// Die Richtlinienseite bietet jede Art an, die ohne Prüfung gelten kann, zeigt
// Hinweis und Chronik als immer geltend und sagt, was trotzdem wartet.
func TestWorkflowPolicyPageOffersEveryKindForAuto(t *testing.T) {
	e := shellWebAll(t)
	_, page := fetchPage(t, e.Owner, e.Base+"/ui/orgs?org=alpha")
	mustContain(t, "policy page", page, "What comes from a private session waits for its owner", "always applies", `action="/ui/orgs/apply-open"`)
	for _, kind := range store.WorkflowAutoKinds {
		if kind != "hint" && kind != "description" && kind != "followup" {
			mustContain(t, "policy page", page, `name="auto_kind" value="`+kind+`"`)
		}
	}
	mustNotContain(t, "policy page", page, `name="auto_kind" value="chronicle"`, `name="auto_kind" value="review"`,
		// Nothing produces a description of a file but the gardener, and nothing a follow-up.
		`name="auto_kind" value="description"`, `name="auto_kind" value="followup"`)
}
