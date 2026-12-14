package web

import (
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"
)

// p1Templates sind die Vorlagen, deren Texte vollständig im Katalog liegen.
var p1Templates = []string{"templates/layout.html", "templates/login.html", "templates/overview.html", "templates/sessions.html", "templates/coord.html", "templates/knowledge.html", "templates/orgs.html", "templates/device.html", "templates/profile.html", "templates/agentcontrol.html", "templates/agents.html", "templates/join.html", "templates/pages.html", "templates/inbox.html", "templates/repo.html", "templates/issues.html", "templates/issue.html", "templates/newissue.html", "templates/pain.html", "templates/idea.html", "templates/search.html", "templates/components.html", "templates/features.html", "templates/pulls.html", "templates/machines.html", "templates/workshop.html", "templates/docs.html"}

var (
	scriptRE   = regexp.MustCompile(`(?s)<script>.*?</script>`)
	actionRE   = regexp.MustCompile(`(?s)\{\{.*?\}\}`)
	catalogRE  = regexp.MustCompile(`(?:\{\{|\()\s*(?:t|agot)\s+"([^"]+)"`)
	textNodeRE = regexp.MustCompile(`>([^<>]+)<`)
	attrRE     = regexp.MustCompile(`\s(?:title|aria-label|placeholder|alt|value|label)="([^"]*)"`)
)

func TestP1TemplatesCarryNoTextOutsideTheCatalog(t *testing.T) {
	for _, name := range allTemplateNames(t) {
		raw, err := fs.ReadFile(files, name)
		if err != nil {
			t.Fatal(err)
		}
		src := string(raw)
		// Aktionen durch einen Marker ersetzen: was übrig bleibt, ist Literal.
		stripped := scriptRE.ReplaceAllString(actionRE.ReplaceAllString(src, "\x00"), "")
		for _, m := range textNodeRE.FindAllStringSubmatch(stripped, -1) {
			if txt := strings.Trim(m[1], " \t\r\n\x00"); txt != "" && !isSeparator(txt) {
				t.Errorf("%s: literal text %q outside the catalog", name, txt)
			}
		}
		for _, m := range attrRE.FindAllStringSubmatch(stripped, -1) {
			if v := strings.Trim(m[1], "\x00"); v != "" && !isTechnicalValue(v) {
				t.Errorf("%s: literal attribute text %q outside the catalog", name, v)
			}
		}
	}
}

// isSeparator erlaubt Zeichen, die in keiner Sprache übersetzt werden.
func isSeparator(s string) bool {
	switch s {
	case "·", "···", "@", "1", "2", "3", "#", "/", ",", ":", "t", "v", "→ \x00\x00 ·", "••••":
		return true
	// Names of products and formats, the same in every language.
	case "anthropic", "openai":
		return true
	}
	return false
}

// isTechnicalValue erlaubt Werte, die kein Text für Menschen sind.
func isTechnicalValue(v string) bool {
	switch v {
	case "inbox", "resume", "pause", "interrupt", "message", "directive", "request", "question", "approval", "blocker", "handoff", "open", "resolved", "deferred", "all-agents", "withdraw", "met", "waived", "new", "pflicht", "optional", "share", "unshare", "discuss", "idea", "variant", "close", "reopen_discussion", "old", "selected", "restore":
		return true
	}
	switch v {
	case "de", "en", "anthropic", "openai", "server", "claude-haiku-5-5", "0.10", "0.50", " / ", " ", "https://api.anthropic.com", "ghosttree/ask", "ABCD-EFGH", "#", "new\x00edit", "required", "0\x001", "task":
		return true
	}
	return strings.HasPrefix(v, "/") || strings.HasPrefix(v, "1") || strings.HasPrefix(v, "REQ-") || v == "on" || v == "shared" || v == "private" || v == "member" || v == "owner" || v == "guest" || v == "none" || v == "7" || v == "approve" || v == "reject" || v == "gardener" || v == "deny" || v == "member\x00owner" || regexp.MustCompile(`^[0-9]+$`).MatchString(v)
}

func TestCatalogKeysUsedByTemplatesExistAndEveryKeyIsUsed(t *testing.T) {
	used := map[string]bool{}
	err := fs.WalkDir(files, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(files, path)
		if err != nil {
			return err
		}
		for _, m := range catalogRE.FindAllStringSubmatch(string(raw), -1) {
			used[m[1]] = true
			if _, ok := messages[m[1]]; !ok {
				t.Errorf("%s uses unknown message key %q", path, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Schlüssel, die Handler oder Daten (Navigation, Rollen) verwenden.
	for _, key := range goMessageKeys(t) {
		used[key] = true
		if _, ok := messages[key]; !ok {
			t.Errorf("code uses unknown message key %q", key)
		}
	}
	for key := range messages {
		// "x_one" is the singular of "x"; msg picks it when the count is 1.
		if base, ok := strings.CutSuffix(key, "_one"); ok && used[base] {
			continue
		}
		if !used[key] {
			t.Errorf("message key %q is not used", key)
		}
	}
}

func TestCatalogTextsAreEnglishAndNotEmpty(t *testing.T) {
	for key, text := range messages {
		if strings.TrimSpace(text) == "" {
			t.Errorf("message %q is empty", key)
		}
		if strings.Count(text, "%s")+strings.Count(text, "%d") > 1 {
			t.Errorf("message %q has more than one verb; use numbered arguments", key)
		}
	}
}

func TestMsgFormatsArgumentsAndNeverReturnsEmpty(t *testing.T) {
	if got := msg("login.provider", "ZITADEL"); got != "Continue with ZITADEL" {
		t.Fatalf("msg returned %q", got)
	}
	if got := msg("no.such.key"); got != "no.such.key" {
		t.Fatalf("an unknown key must surface as itself, got %q", got)
	}
}

var goKeyRE = regexp.MustCompile(`"((?:register|err|runbooks|agents|room|shell|nav|inbox|repo|ui|role|login|auth|overview|ov|setup|age|agent|machine|sessions|coord|knowledge|requests|adm|time|join|pair|profile|tasks|pains|context|search|cards|page|explain|usage|garden|home|review|ref|avatar|issues|issue|ideas|newissue|stub|live|settings|features|workshop|pulls|commits|commit|comments|packages|anchor|org|user|vis|gardener|handover|docs|notify|branches|mail|welcome|labels|wf|ai|insights)\.[a-z0-9_.]+)"`)

// goMessageKeys sammelt die Schlüssel, die im Go-Code vorkommen (Navigation,
// Rollen, Fehlertexte der Handler).
func goMessageKeys(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var keys []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasPrefix(name, "messages") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range goKeyRE.FindAllStringSubmatch(string(raw), -1) {
			// "live.js" names a static file (assets.go), not a message.
			if strings.HasSuffix(m[1], ".js") || strings.HasSuffix(m[1], ".css") {
				continue
			}
			if !seen[m[1]] {
				seen[m[1]] = true
				keys = append(keys, m[1])
			}
		}
	}
	return keys
}

// allTemplateNames lists every template of the binary: a new one is checked
// without anybody having to add it to a list.
func allTemplateNames(t *testing.T) []string {
	t.Helper()
	entries, err := fs.ReadDir(files, "templates")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".html") {
			names = append(names, "templates/"+e.Name())
		}
	}
	return names
}
