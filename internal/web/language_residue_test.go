package web

import (
	"html"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// REQ-715 AC-5: the main pages show no word of the other language, except the words of the
// glossary. Three tests find the rest: the catalogs (a German text with English words in it and
// the other way round), the pages as they are drawn in both languages (text that is the
// other language's catalog text, or has its small words), and the Go code (no sentence that
// goes past the catalog; scan_test below).

// wordsEN are small and common English words no German text uses, and wordsDE the German
// ones no English text uses. A word both languages have (an, in, so, was, die, war, bar, gift)
// is not in either list.
var wordsEN = wordSet(`the and with your you this that from have has are can not for of to or by is on no it its be been into
	open closed save cancel delete search settings create edit members projects overview waiting loading
	new all any more less none yet only just when then than there here where which who whose what why how
	please choose select click enter wait try again back next previous add remove`)

var wordsDE = wordSet(`der das und nicht kein keine keinen mit für oder wird ist sind auf zu zum zur von noch wenn dein deine deinen
	alle nur bei aus nach über ohne eine einen einem einer eines sich auch aber dann dass wie wo wer wen was?
	offen geschlossen speichern abbrechen löschen suchen mitglieder projekte übersicht einstellungen sprache
	neu mehr keine bitte wähle zurück weiter hinzufügen entfernen`)

func wordSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(s) {
		out[strings.TrimSuffix(w, "?")] = !strings.HasSuffix(w, "?")
	}
	// a word marked with ? is ambiguous and stays out of the list
	for _, w := range strings.Fields(s) {
		if strings.HasSuffix(w, "?") {
			delete(out, strings.TrimSuffix(w, "?"))
		}
	}
	return out
}

var wordRE = regexp.MustCompile(`[A-Za-zÄÖÜäöüß]+`)

// foreignWords are the words of a text that belong to the other language.
func foreignWords(text string, other map[string]bool, own map[string]bool) []string {
	var out []string
	for _, w := range wordRE.FindAllString(text, -1) {
		lw := strings.ToLower(w)
		if other[lw] && !own[lw] {
			out = append(out, w)
		}
	}
	return out
}

// REQ-715 AC-5: no catalog text has the small words of the other language. Names that are quoted
// (a command, a file, a key) are left out.
func TestCatalogTextsHaveNoWordsOfTheOtherLanguage(t *testing.T) {
	quoted := regexp.MustCompile("Single Sign-on|`[^`]*`|\"[^\"]*\"|“[^”]*”|„[^“]*“|'[^']*'")
	for _, key := range catalogKeys(messagesDE) {
		prose := quoted.ReplaceAllString(namesRE.ReplaceAllString(proseOf(messagesDE[key]), " "), " ")
		if w := foreignWords(prose, wordsEN, wordsDE); len(w) > 0 && messagesDE[key] != messages[key] {
			t.Errorf("%s: the German text %q has English words %v", key, messagesDE[key], w)
		}
	}
	for _, key := range catalogKeys(messages) {
		prose := quoted.ReplaceAllString(namesRE.ReplaceAllString(proseOf(messages[key]), " "), " ")
		if w := foreignWords(prose, wordsDE, wordsEN); len(w) > 0 && messagesDE[key] != messages[key] {
			t.Errorf("%s: the English text %q has German words %v", key, messages[key], w)
		}
	}
}

var (
	dropRE        = regexp.MustCompile(`(?is)<(script|style|svg|template|head)\b.*?</\s*(script|style|svg|template|head)\s*>`)
	residueTagRE  = regexp.MustCompile(`(?s)<[^>]*>`)
	residueAttrRE = regexp.MustCompile(`(?i)\b(?:title|aria-label|placeholder|alt|data-confirm|data-label|data-empty)="([^"]*)"`)
	spaceRE       = regexp.MustCompile(`\s+`)
)

// visibleTexts are the pieces of text a person reads on a page: the text between tags and the
// attributes that become text (title, aria-label, placeholder).
func visibleTexts(page string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(spaceRE.ReplaceAllString(html.UnescapeString(s), " "))
		if len(s) > 1 && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, m := range residueAttrRE.FindAllStringSubmatch(page, -1) {
		add(m[1])
	}
	body := dropRE.ReplaceAllString(page, " ")
	for _, piece := range strings.Split(residueTagRE.ReplaceAllString(body, "\n"), "\n") {
		add(piece)
	}
	sort.Strings(out)
	return out
}

// pageIn draws a page for a client, following a redirect inside the site.
func pageIn(t *testing.T, e shellEnv, c *http.Client, path string) string {
	t.Helper()
	for i := 0; i < 3; i++ {
		resp, err := c.Get(e.Base + path)
		if err != nil {
			t.Fatal(err)
		}
		if loc := resp.Header.Get("Location"); resp.StatusCode >= 300 && resp.StatusCode < 400 && strings.HasPrefix(loc, "/") {
			resp.Body.Close()
			path = loc
			continue
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d", path, resp.StatusCode)
		}
		return body(t, resp)
	}
	t.Fatalf("GET %s: too many redirects", path)
	return ""
}

// The main pages of REQ-715 AC-5: overview, issues, the workshop of ideas, room, workflows, settings, inbox.
var residuePages = []struct{ name, path string }{
	{"overview", "/ui/"},
	{"issues", "/ui/x/shell/issues"},
	{"ideas workshop", "/ui/x/shell/ideas"},
	{"pulls", "/ui/x/shell/pulls"},
	{"room", "/ui/coord"},
	{"workflows", "/ui/x/shell/workflows"},
	{"account settings", "/ui/settings"},
	{"devices", "/ui/account/tokens"},
	{"organization settings", "/ui/orgs?org=alpha"},
	{"inbox", "/ui/inbox"},
	{"knowledge", "/ui/x/shell/knowledge"},
	{"packages", "/ui/x/shell/packages"},
	{"issue", "/ui/x/shell/issues/1"},
	{"organization", "/ui/alpha"},
	{"organization agents", "/ui/alpha/agents"},
	{"agents", "/ui/agents"},
	{"sessions", "/ui/sessions"},
	{"runbooks", "/ui/x/shell/runbooks"},
	{"features", "/ui/x/shell/features"},
	{"tasks", "/ui/x/shell/tasks"},
	{"insights", "/ui/x/shell/insights"},
}

// Data that people or the tests wrote is not translated: a token called "legacy" is not the catalog's word for it.
var residueData = map[string]bool{"legacy": true}

// REQ-715 AC-5: each main page, drawn in German and in English, carries nothing of the other language: no text that
// is the other language's catalog text, and no small words of it. Text people or agents wrote (the seeded
// titles are English words without small words) is not translated and is not looked at.
func TestMainPagesShowNoWordsOfTheOtherLanguage(t *testing.T) {
	e := ovEnv(t)
	fillVisible(t, e.St)
	// A text of the other language's catalog that the own catalog does not have under any key is a leak.
	valuesOf := func(c map[string]string) map[string]bool {
		out := map[string]bool{}
		for _, v := range c {
			out[v] = true
		}
		return out
	}
	en, de := valuesOf(messages), valuesOf(messagesDE)
	leakEN, leakDE := map[string]bool{}, map[string]bool{}
	for v := range de {
		if !en[v] {
			leakEN[v] = true
		}
	}
	for v := range en {
		if !de[v] {
			leakDE[v] = true
		}
	}
	for _, c := range []struct {
		code, name string
		stop       map[string]bool
		own        map[string]bool
		leak       map[string]bool
	}{{"en", "English", wordsDE, wordsEN, leakEN}, {"de", "German", wordsEN, wordsDE, leakDE}} {
		for _, acct := range []string{"person:1", "person:2"} {
			if err := e.St.SetAccountLanguage(acct, c.code); err != nil {
				t.Fatal(err)
			}
		}
		for _, p := range residuePages {
			client := e.Owner
			page := pageIn(t, e, client, p.path)
			if !strings.Contains(page, `<html lang="`+c.code+`"`) {
				t.Fatalf("%s in %s: the page is not in that language", p.name, c.name)
			}
			for _, text := range visibleTexts(page) {
				if residueData[text] {
					continue
				}
				if c.leak[text] {
					t.Errorf("%s in %s: %q is a text of the other language's catalog", p.name, c.name, text)
					continue
				}
				if w := foreignWords(namesRE.ReplaceAllString(text, " "), c.stop, c.own); len(w) > 0 {
					t.Errorf("%s in %s: %q has words of the other language %v", p.name, c.name, text, w)
				}
			}
		}
	}
}
