package web

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// formatVerbRE finds the places of a catalog text that are filled in: %s, %d, %[2]s, %-5d.
var formatVerbRE = regexp.MustCompile(`%(?:\[\d+\])?[-+# 0-9.]*[a-zA-Z%]`)
var markupRE = regexp.MustCompile(`<[^>]*>|\{\{[^}]*\}\}|&[a-z]+;`)

// proseOf is what a person reads in a catalog text: no places to fill in, no markup.
func proseOf(text string) string {
	return markupRE.ReplaceAllString(formatVerbRE.ReplaceAllString(text, " "), " ")
}

// namesRE finds what is a name in a text and no word of it: REQ-12, is:open, ctx db slim-sessions.
var namesRE = regexp.MustCompile(`[a-z.]+\.com/\S+|\b[A-Z]{2,6}-\d+\b|\b[a-z]+:[A-Za-z0-9_-]+\b|\bctx(?: [a-z][a-z-]*)+`)

// pullRE is a Pull Request, which holds the word Request without being a Request.
var pullRE = regexp.MustCompile(`(?i)\b(?:pull|merge)[- ]?requests?\b`)

func catalogKeys(c map[string]string) []string {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// REQ-844 AC-4: every concept is fixed in both languages, and the table is not stale.
func TestGlossaryFixesEveryTermInBothLanguages(t *testing.T) {
	seen := map[string]bool{}
	for _, term := range glossary {
		if seen[term.Key] {
			t.Errorf("the term %q is in the glossary twice", term.Key)
		}
		seen[term.Key] = true
		if len(term.EN) == 0 || len(term.DE) == 0 || term.Why == "" || term.Spelling == nil || term.NotDE == nil || term.NotEN == nil {
			t.Errorf("the term %q is not complete: name in both languages, spelling, the words not used, and the reason", term.Key)
		}
		if term.Loan && !slices.Equal(term.DE, term.EN[:len(term.DE)]) && !strings.EqualFold(term.DE[0], term.EN[0]) {
			t.Errorf("the term %q is a loan word, but German %v and English %v differ", term.Key, term.DE, term.EN)
		}
		// A term nobody uses is a term the catalogs went away from.
		used := func(catalog map[string]string, forms []string) bool {
			for _, text := range catalog {
				for _, f := range forms {
					if strings.Contains(proseOf(text), f) {
						return true
					}
				}
			}
			return false
		}
		if !used(messagesDE, term.DE) {
			t.Errorf("no German text uses %v for %q", term.DE, term.Key)
		}
		if !used(messages, term.EN) {
			t.Errorf("no English text uses %v for %q", term.EN, term.Key)
		}
	}
	for _, want := range []string{"issue", "pull_request", "knowledge", "idea", "pain", "package", "feature", "session", "room", "runbook", "workflow", "gardener", "task", "review"} {
		if !seen[want] {
			t.Errorf("the glossary has no term %q", want)
		}
	}
}

// glossaryExceptions are texts that use a word of the glossary for something else; each one says
// what it is. The login of a browser is a "Sitzung", the Session of an agent is a "Session".
var glossaryExceptions = map[string]string{
	"adm.device.note":             "session = the sign-in of a browser",
	"login.device_link":           "session = the sign-in of a browser",
	"mail.profile.password_reset": "sessions = the sign-ins of a browser",
	"mail.profile.password_saved": "sessions = the sign-ins of a browser",
}

// checkCatalog holds one catalog against the glossary. lang is "de" or "en".
func checkCatalog(t *testing.T, catalog map[string]string, isDE bool) {
	t.Helper()
	for _, key := range catalogKeys(catalog) {
		prose := namesRE.ReplaceAllString(proseOf(catalog[key]), " ")
		for _, term := range glossary {
			forms, not := term.EN, term.NotEN
			if isDE {
				forms, not = term.DE, term.NotDE
			}
			if _, ok := glossaryExceptions[key]; ok && term.Key == "session" {
				continue
			}
			// Pull Request is a word of its own; only its own term reads it.
			text := prose
			if term.Key != "pull_request" {
				text = pullRE.ReplaceAllString(prose, " ")
			}
			if m := not.FindString(text); m != "" {
				t.Errorf("%s: %q says %q for %q; the glossary says %v", key, catalog[key], m, term.Key, forms)
			}
			for _, m := range term.Spelling.FindAllString(text, -1) {
				if !slices.Contains(forms, m) && !not.MatchString(m) {
					t.Errorf("%s: %q writes %q for %q; the glossary writes %v", key, catalog[key], m, term.Key, forms)
				}
			}
		}
	}
}

// REQ-844 AC-4: the German catalog calls each object only what the glossary calls it.
func TestGermanCatalogUsesOnlyGlossaryTermsForTheObjects(t *testing.T) {
	checkCatalog(t, messagesDE, true)
}

// And the English one: the same objects, one name each.
func TestEnglishCatalogUsesOnlyGlossaryTermsForTheObjects(t *testing.T) {
	checkCatalog(t, messages, false)
}

// REQ-844 AC-4, REQ-715: every key is in both languages (messages_test.go compares the
// placeholders; this one is the glossary's own demand that no object is named in one language only).
func TestEveryCatalogKeyExistsInBothLanguages(t *testing.T) {
	for k := range messages {
		if _, ok := messagesDE[k]; !ok {
			t.Errorf("%s has no German text", k)
		}
	}
	for k := range messagesDE {
		if _, ok := messages[k]; !ok {
			t.Errorf("%s has no English text", k)
		}
	}
}

// An exception that is not needed any more is removed: each one names a German text that
// still says "Sitzung" for the sign-in of a browser.
func TestGlossaryExceptionsAreStillNeeded(t *testing.T) {
	var session *regexp.Regexp
	for _, term := range glossary {
		if term.Key == "session" {
			session = term.NotDE
		}
	}
	for key, why := range glossaryExceptions {
		text, ok := messagesDE[key]
		if !ok || !session.MatchString(proseOf(text)) {
			t.Errorf("the exception %q (%s) is not needed: remove it", key, why)
		}
	}
}
