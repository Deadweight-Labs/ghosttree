package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// REQ-844 AC-1: the account settings are /ui/settings; the old addresses lead there.
func TestOldProfileAddressesLeadToTheSettings(t *testing.T) {
	e := ovEnv(t)
	for from, want := range map[string]string{
		"/ui/profile":                                "/ui/settings",
		"/ui/profile?view=settings":                  "/ui/settings",
		"/ui/profile?view=settings&notice=saved":     "/ui/settings?notice=saved",
		"/ui/profile?notice=sessions_shared&n=3":     "/ui/settings?n=3&notice=sessions_shared",
		"/ui/profile?notice=github_linked":           "/ui/settings?notice=github_linked",
		"/ui/profile?view=settings&notice=a%26b%3Dc": "/ui/settings?notice=a%26b%3Dc",
	} {
		resp, err := e.Member.Get(e.Base + from)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusFound || loc != want {
			t.Errorf("%s -> %d %q, want 302 %q", from, resp.StatusCode, loc, want)
		}
	}
	// A foreign address in the query stays in the query and never becomes the target.
	resp, err := e.Member.Get(e.Base + "/ui/profile?next=//evil.example/x&view=settings")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); !strings.HasPrefix(loc, "/ui/settings?") || strings.Contains(loc, "//evil") || strings.Contains(loc, "view=") {
		t.Errorf("the redirect follows the query: %q", loc)
	}
}

// REQ-844 AC-1: the page has a navigation at the left with the sections, the old anchors have
// a section to go to, and the page of the person has no settings any more.
func TestSettingsPageHasANavigationAndThePersonPageHasNoSettings(t *testing.T) {
	e := ovEnv(t)
	status, page := fetchPage(t, e.Member, e.Base+"/ui/settings")
	if status != http.StatusOK {
		t.Fatalf("GET /ui/settings = %d", status)
	}
	nav := part(t, page, `<nav class="box snav"`, "</nav>")
	for _, want := range []string{`href="#profile"`, `href="#language"`, `data-alias="sprache"`, `href="#notifications"`, `data-alias="benachrichtigungen"`,
		`href="#sessions"`, `href="/ui/account/tokens"`, `href="#connections"`} {
		if !strings.Contains(nav, want) {
			t.Errorf("the navigation lacks %s: %s", want, nav)
		}
	}
	for _, id := range []string{"profile", "language", "notifications", "sessions", "connections"} {
		if !strings.Contains(page, `class="sh2" id="`+id+`"`) {
			t.Errorf("the page has no section %q", id)
		}
	}
	if !strings.Contains(page, "/static/ui-settings.js") {
		t.Error("the page does not load the script that opens one section at a time")
	}
	// The page of devices and tokens carries the same navigation, with addresses that lead back.
	_, tokens := fetchPage(t, e.Member, e.Base+"/ui/account/tokens")
	if tn := part(t, tokens, `<nav class="box snav"`, "</nav>"); !strings.Contains(tn, `href="/ui/settings#language"`) || !strings.Contains(tn, `class="on" href="/ui/account/tokens"`) {
		t.Errorf("the navigation of the devices does not lead back to the settings: %s", tn)
	}
	// The person page: no sections of the settings, no forms of the account.
	ns, err := e.St.EnsureUserNamespace("person:2")
	if err != nil {
		t.Fatal(err)
	}
	_, person := fetchPage(t, e.Member, e.Base+"/ui/"+ns.Slug)
	for _, gone := range []string{`id="language"`, `id="notifications"`, `class="box snav"`, "/ui/profile/notifications", "/ui/profile/session-sharing", `action="/ui/profile"`} {
		if strings.Contains(person, gone) {
			t.Errorf("the page of a person still carries settings: %s", gone)
		}
	}
	// No link of the interface leads to the old addresses.
	for _, old := range []string{`href="/ui/profile`, "view=settings"} {
		if strings.Contains(page, old) || strings.Contains(person, old) {
			t.Errorf("a link still leads to the old address %q", old)
		}
	}
}

var navLabelRE = regexp.MustCompile(`(?s)<div class="snav-h">(.*?)</div>|<a href="#[a-z-]+">.*?<span>(.*?)</span></a>`)

// settingsNav reads the groups of the navigation of the organization settings: heading and entries.
func settingsNav(t *testing.T, page string) (groups []string, entries map[string][]string) {
	t.Helper()
	nav := part(t, page, `<nav class="box snav"`, "</nav>")
	entries = map[string][]string{}
	cur := ""
	for _, m := range navLabelRE.FindAllStringSubmatch(nav, -1) {
		if m[1] != "" {
			cur = m[1]
			groups = append(groups, cur)
			continue
		}
		entries[cur] = append(entries[cur], m[2])
	}
	return groups, entries
}

// REQ-844 AC-2: the organization settings are in groups, no entry has the name of another, and
// whoever has no right to an administrative group does not see it.
func TestOrgSettingsAreInGroupsWithoutTwinNamesAndOnlyForWhoMayUseThem(t *testing.T) {
	e := ovEnv(t)
	_, owner := fetchPage(t, e.Owner, e.Base+"/ui/orgs?org=alpha")
	groups, entries := settingsNav(t, owner)
	if len(groups) < 3 || groups[0] != "General" || groups[1] != "Members and permissions" {
		t.Fatalf("the groups of the owner: %v", groups)
	}
	seen := map[string]string{}
	for g, list := range entries {
		for _, name := range list {
			if other, ok := seen[strings.ToLower(name)]; ok {
				t.Errorf("%q is the name of two entries (%s and %s)", name, other, g)
			}
			seen[strings.ToLower(name)] = g
		}
	}
	for _, g := range groups {
		if _, ok := seen[strings.ToLower(g)]; ok {
			t.Errorf("the group %q has the name of an entry", g)
		}
		if len(entries[g]) == 0 {
			t.Errorf("the group %q is empty", g)
		}
	}
	// The owner sees the four groups, in this order.
	if want := []string{"General", "Members and permissions", "AI and automation", "Integrations"}; strings.Join(groups, "|") != strings.Join(want, "|") {
		t.Errorf("the owner of alpha sees the groups %v, want %v", groups, want)
	}

	// A member sees the connections of the organization (what there is and what it costs)
	// and nothing else of the administration.
	_, member := fetchPage(t, e.Member, e.Base+"/ui/orgs?org=alpha")
	_, me := settingsNav(t, member)
	if got := me["AI and automation"]; len(got) > 1 {
		t.Errorf("a member sees the entries %v of the group AI and automation", got)
	}
	// The sections are not in the body of the page either, not only out of the navigation.
	for _, id := range []string{"ai-server", "models", "gardener", "garden", "assign", "guests", "transcripts", "workflows", "explain"} {
		if strings.Contains(member, `id="`+id+`"`) {
			t.Errorf("the page of a member carries the section %q", id)
		}
	}
	for _, id := range []string{`href="#workflows"`, `href="#explain"`, `href="#ai-server"`, `href="#models"`, `href="#gardener"`, `href="#garden"`, `href="#assign"`, `href="#guests"`, `href="#transcripts"`} {
		if strings.Contains(part(t, member, `<nav class="box snav"`, "</nav>"), id) {
			t.Errorf("a member is offered %s", id)
		}
	}
}
