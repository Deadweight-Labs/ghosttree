package installer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstalledHookCommandsNameTheirHarness(t *testing.T) {
	for _, name := range []string{"claude", "codex"} {
		h := harnessNamed(name)
		for _, channel := range []Channel{ChannelSessionStart, ChannelUserPrompt, ChannelPreToolUse} {
			_, command, _, ok := h.hookCommandFor(channel)
			if !ok || !strings.HasSuffix(command, " --harness "+name) {
				t.Errorf("%s/%s command = %q", name, channel, command)
			}
		}
	}
}

func readHooks(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no hooks file at %s: %v", path, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("hooks file is not JSON: %v", err)
	}
	hooks, _ := m["hooks"].(map[string]any)
	if hooks == nil {
		t.Fatalf("no hooks key in %s: %s", path, b)
	}
	return hooks
}

func commandsFor(t *testing.T, hooks map[string]any, event string) []string {
	t.Helper()
	var out []string
	entries, _ := hooks[event].([]any)
	for _, e := range entries {
		entry, _ := e.(map[string]any)
		inner, _ := entry["hooks"].([]any)
		for _, h := range inner {
			hm, _ := h.(map[string]any)
			if cmd, ok := hm["command"].(string); ok {
				out = append(out, cmd)
			}
		}
	}
	return out
}

func TestInstallCodexWiresItsHooks(t *testing.T) {
	home := t.TempDir()
	if _, err := InstallCodex(home); err != nil {
		t.Fatal(err)
	}
	hooks := readHooks(t, filepath.Join(home, ".codex", "hooks.json"))
	for event, want := range map[string]string{
		"SessionStart":     hookCommand + " --harness codex",
		"UserPromptSubmit": promptHookCommand + " --harness codex",
	} {
		got := commandsFor(t, hooks, event)
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s commands = %v, want exactly %q", event, got, want)
		}
	}
}

// Other tools may keep lifecycle hooks in this file. Replacing the list would
// silently disable them.
func TestInstallCodexKeepsForeignHooks(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".codex", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := `{"description":"Global lifecycle hooks.","hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"bash /opt/example/hooks/session-lease.sh","timeout":5}]}]}}`
	if err := os.WriteFile(path, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := InstallCodex(home); err != nil {
		t.Fatal(err)
	}
	got := commandsFor(t, readHooks(t, path), "SessionStart")
	if len(got) != 2 {
		t.Fatalf("SessionStart commands = %v, want the foreign one kept alongside ours", got)
	}
	var foundForeign, foundOurs bool
	for _, cmd := range got {
		foundForeign = foundForeign || strings.Contains(cmd, "/opt/example/hooks/session-lease.sh")
		foundOurs = foundOurs || cmd == hookCommand+" --harness codex"
	}
	if !foundForeign || !foundOurs {
		t.Errorf("commands = %v, want both", got)
	}
	// Keys the installer knows nothing about have to survive too.
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "Global lifecycle hooks.") {
		t.Errorf("an unrelated top-level key was dropped: %s", b)
	}
}

func TestInstallingTwiceChangesNothingTheSecondTime(t *testing.T) {
	home := t.TempDir()
	if _, err := InstallCodex(home); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(home, ".codex", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := InstallCodex(home); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(home, ".codex", "hooks.json"))
	if string(before) != string(after) {
		t.Errorf("second install rewrote the file:\n%s\nvs\n%s", before, after)
	}
}

// The rule section compensates for what does not arrive by itself. The test is
// delivery, not registration: Codex 0.149.0 runs the session-start hook and
// drops its additionalContext, so dropping the paragraph because the hook is
// wired would remove the one channel that works there.
func TestARuleSectionAsksForWhatDoesNotArriveByItself(t *testing.T) {
	home := t.TempDir()
	if _, err := InstallCodex(home); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(home, ".codex", "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	// Auf den Inhalt geprüft, nicht auf einen Satzanfang: die Aufforderung darf
	// umformuliert werden, sie darf nur nicht verschwinden.
	if !strings.Contains(string(b), "call `context_get` once") {
		t.Errorf("codex must keep being asked while its hook context does not arrive:\n%s", b)
	}
	if !strings.Contains(string(b), ".ghosttree/INDEX.md") {
		t.Errorf("a harness without push must also be pointed at the mirror on disk:\n%s", b)
	}
	if !strings.Contains(string(b), "context_remember") {
		t.Errorf("the shared rule text is missing:\n%s", b)
	}

	if _, err := InstallClaude(home); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(filepath.Join(home, ".claude", "CLAUDE.md"))
	if err != nil {
		t.Fatal(err)
	}
	// UMGEKEHRT seit dem 2026-08-25: auch Claude bekommt den Absatz. Er ist
	// selbstprüfend formuliert ("falls kein Kontext erschien"), also für eine
	// Umgebung mit Push eine Bedingung mit leerem Vorderglied — und er muss hier
	// stehen, weil opencode dieselbe Datei liest, sobald es keine eigene globale
	// AGENTS.md gibt. Ein Text, der von "dieser Umgebung" spricht, wäre in einer
	// geteilten Datei für einen der beiden Leser falsch.
	if !strings.Contains(string(b), "If no ghosttree context appeared") {
		t.Errorf("a shared rule file must serve its reader without push too:\n%s", b)
	}
	if strings.Contains(string(b), "No context is pushed into this harness") {
		t.Errorf("the section must not claim something false about a harness that has push:\n%s", b)
	}
}

// Registering a channel is not the same claim as delivering through it, and
// conflating the two is how a wired-but-silent hook would look like success.
func TestWiringAChannelIsNotClaimingItDelivers(t *testing.T) {
	codex := harnessNamed("codex")
	for _, c := range []Channel{ChannelSessionStart, ChannelUserPrompt, ChannelPreToolUse, ChannelMCP} {
		if !codex.Serves(c) || !codex.DeliversContext(c) {
			t.Errorf("codex %s is measured as delivering", c)
		}
	}
}

func TestDoctorReportsAnUnservedChannelAsAGap(t *testing.T) {
	home := t.TempDir()
	// Everything a presence check looks at is in place: MCP registered, rule
	// section written. Only the channels are unserved.
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte(codexMCPSection()), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := writeMarkerFile(filepath.Join(home, ".codex", "AGENTS.md"), ruleText); err != nil {
		t.Fatal(err)
	}

	var gaps []string
	for _, c := range VerifyCodex(home) {
		if !c.OK {
			gaps = append(gaps, c.Name)
		}
	}
	want := map[string]bool{"codex session-start hook": true, "codex user-prompt-submit hook": true}
	for _, name := range gaps {
		delete(want, name)
	}
	if len(want) != 0 {
		t.Errorf("doctor stayed silent about %v; reported gaps were %v", want, gaps)
	}

	// And it goes quiet once the channels are actually served.
	if _, err := InstallCodex(home); err != nil {
		t.Fatal(err)
	}
	for _, c := range VerifyCodex(home) {
		// Die Freigabe kann der Installer nicht erteilen: sie ist ein Schritt des
		// Menschen in Codex' eigener Oberfläche. Dass sie danach weiter offen
		// steht, ist die Aussage des Checks und kein Fehlschlag dieses Tests.
		if strings.Contains(c.Name, "trust") {
			continue
		}
		if !c.OK {
			t.Errorf("check %q still failing after install: %s", c.Name, c.Detail)
		}
	}
}

func TestBothHarnessesWireTheSameChannels(t *testing.T) {
	// The finding behind REQ-160: the two runtimes accept the same events with
	// the same payloads, so neither deserves a weaker wiring than the other. If
	// that ever stops being true, the difference belongs in the declaration,
	// where the doctor and the rule text both read it.
	claude := harnessNamed("claude")
	codex := harnessNamed("codex")
	for _, c := range []Channel{ChannelSessionStart, ChannelUserPrompt, ChannelMCP} {
		if !claude.Serves(c) || !codex.Serves(c) {
			t.Errorf("channel %q: claude=%v codex=%v", c, claude.Serves(c), codex.Serves(c))
		}
	}
}

func TestPreToolUseHookIsWiredWithAMatcher(t *testing.T) {
	home := t.TempDir()
	if _, err := InstallClaude(home); err != nil {
		t.Fatal(err)
	}
	settings, err := readJSONFile(filepath.Join(home, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	hooks, _ := settings["hooks"].(map[string]any)
	groups, _ := hooks["PreToolUse"].([]any)
	if len(groups) == 0 {
		t.Fatal("PreToolUse must be wired")
	}
	found := false
	for _, g := range groups {
		group, _ := g.(map[string]any)
		matcher, _ := group["matcher"].(string)
		inner, _ := group["hooks"].([]any)
		for _, h := range inner {
			hm, _ := h.(map[string]any)
			if cmd, _ := hm["command"].(string); cmd == preToolHookCommand+" --harness claude" {
				found = true
				// Ohne Matcher startet ctx bei jedem Bash-Aufruf mit.
				if matcher == "" {
					t.Fatal("the PreToolUse hook must carry a matcher, or it spawns on every Bash call")
				}
				for _, tool := range []string{"Read", "Edit", "Write", "NotebookEdit"} {
					if !strings.Contains(matcher, tool) {
						t.Fatalf("matcher %q does not cover %s", matcher, tool)
					}
				}
			}
		}
	}
	if !found {
		t.Fatal("the ghosttree PreToolUse hook was not written")
	}
}

// Codex bekommt keinen Matcher, und eine Installation, die noch einen trägt,
// verliert ihn. Beide zuvor eingetragenen Werte — Claudes Werkzeugnamen und das
// später gemessene `exec` — führten dazu, dass Codex den Hook wegfilterte und
// gar nicht erst startete (#1449). Der Fall mit vorhandenem Matcher steht hier
// mit im Test, weil jede bestehende Installation genau so aussieht.
func TestCodexPreToolUseCarriesNoMatcher(t *testing.T) {
	for _, old := range []string{
		`{"hooks":{"PreToolUse":[{"matcher":"Read|Edit|Write|NotebookEdit","hooks":[{"type":"command","command":"ctx hook pre-tool-use"}]}]}}`,
		`{"hooks":{"PreToolUse":[{"matcher":"exec","hooks":[{"type":"command","command":"ctx hook pre-tool-use"}]}]}}`,
	} {
		home := t.TempDir()
		path := filepath.Join(home, ".codex", "hooks.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := InstallCodex(home); err != nil {
			t.Fatal(err)
		}
		settings, err := readJSONFile(path)
		if err != nil {
			t.Fatal(err)
		}
		hooks, _ := settings["hooks"].(map[string]any)
		groups, _ := hooks["PreToolUse"].([]any)
		found := false
		for _, g := range groups {
			group, _ := g.(map[string]any)
			inner, _ := group["hooks"].([]any)
			for _, h := range inner {
				hm, _ := h.(map[string]any)
				if hm["command"] != preToolHookCommand+" --harness codex" {
					continue
				}
				found = true
				if matcher, ok := group["matcher"].(string); ok && matcher != "" {
					t.Fatalf("a matcher keeps Codex from running the hook at all; got %q (was %s)", matcher, old)
				}
			}
		}
		if !found {
			t.Fatalf("the ghosttree PreToolUse hook was not written (was %s)", old)
		}
	}
}

func TestUpdatingAMatcherDoesNotRetargetForeignHandlers(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".codex", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	shared := `{"hooks":{"PreToolUse":[{"matcher":"Read","hooks":[{"type":"command","command":"foreign-read-hook"},{"type":"command","command":"ctx hook pre-tool-use"}]}]}}`
	if err := os.WriteFile(path, []byte(shared), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallCodex(home); err != nil {
		t.Fatal(err)
	}
	settings, err := readJSONFile(path)
	if err != nil {
		t.Fatal(err)
	}
	hooks, _ := settings["hooks"].(map[string]any)
	groups, _ := hooks["PreToolUse"].([]any)
	want := map[string]string{"foreign-read-hook": "Read", preToolHookCommand + " --harness codex": ""}
	for _, g := range groups {
		group, _ := g.(map[string]any)
		matcher, _ := group["matcher"].(string)
		inner, _ := group["hooks"].([]any)
		for _, h := range inner {
			hm, _ := h.(map[string]any)
			command, _ := hm["command"].(string)
			if expected, ok := want[command]; ok && matcher == expected {
				delete(want, command)
			}
		}
	}
	if len(want) != 0 {
		t.Fatalf("matchers changed for the wrong handlers: still want %v in %#v", want, groups)
	}
}

func TestDoctorRejectsAWrongHookMatcher(t *testing.T) {
	home := t.TempDir()
	if _, err := InstallCodex(home); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".codex", "hooks.json")
	settings, err := readJSONFile(path)
	if err != nil {
		t.Fatal(err)
	}
	hooks := settings["hooks"].(map[string]any)
	groups := hooks["PreToolUse"].([]any)
	groups[0].(map[string]any)["matcher"] = "Read|Edit|Write|NotebookEdit"
	if err := writeJSONFile(path, settings); err != nil {
		t.Fatal(err)
	}
	for _, check := range VerifyCodex(home) {
		if check.Name == "codex pre-tool-use hook" {
			if check.OK {
				t.Fatal("doctor must reject a hook whose command exists behind the wrong matcher")
			}
			return
		}
	}
	t.Fatal("pre-tool-use check missing")
}

func TestWiringPreToolUseKeepsForeignHooks(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	foreign := `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"foreign-session-lease.sh"}]}]}}`
	if err := os.WriteFile(path, []byte(foreign), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallClaude(home); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "foreign-session-lease.sh") {
		t.Fatal("a foreign PreToolUse hook must survive installation")
	}
}

// The pause gate is a second PreToolUse entry with an EMPTY matcher: a pause
// must stop Bash, Task and MCP calls too, which the context hook's matcher does
// not cover. It is idempotent, leaves the context hook alone, and Codex has none.
func TestPauseGateIsWiredWithAnEmptyMatcherForClaudeOnly(t *testing.T) {
	gateGroups := func(path string) (gates, context int, gateMatcher string) {
		settings, err := readJSONFile(path)
		if err != nil {
			t.Fatal(err)
		}
		hooks, _ := settings["hooks"].(map[string]any)
		groups, _ := hooks["PreToolUse"].([]any)
		for _, g := range groups {
			group, _ := g.(map[string]any)
			inner, _ := group["hooks"].([]any)
			for _, h := range inner {
				cmd, _ := h.(map[string]any)["command"].(string)
				switch {
				case strings.HasPrefix(cmd, pauseGateHookCommand):
					gates++
					gateMatcher, _ = group["matcher"].(string)
				case strings.HasPrefix(cmd, preToolHookCommand):
					context++
				}
			}
		}
		return
	}
	home := t.TempDir()
	for i := 0; i < 2; i++ { // second run: idempotent
		if _, err := InstallClaude(home); err != nil {
			t.Fatal(err)
		}
	}
	gates, ctxHooks, matcher := gateGroups(filepath.Join(home, ".claude", "settings.json"))
	if gates != 1 || ctxHooks != 1 || matcher != "" {
		t.Fatalf("claude: gates=%d context=%d gate matcher=%q", gates, ctxHooks, matcher)
	}
	if h := harnessNamed("claude"); h.DeliversContext(ChannelPauseGate) || !h.Serves(ChannelPauseGate) {
		t.Fatal("the gate is served but is not a context channel")
	}
	checks := channelChecks(harnessNamed("claude"), home)
	found := false
	for _, c := range checks {
		if strings.Contains(c.Name, "pause-gate") {
			found = true
			if !c.OK {
				t.Fatalf("doctor check fails after install: %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("doctor has no pause-gate check")
	}
	if harnessNamed("codex").Serves(ChannelPauseGate) {
		t.Fatal("codex has no measured pause interface")
	}
}

func TestTomlStringEscapesControlCharactersAndRoundTrips(t *testing.T) {
	in := "/opt/a\"b\\c\td\ne\rf\x01g\x7fh"
	got := tomlString(in)
	for _, r := range got {
		if r < 0x20 || r == 0x7f {
			t.Fatalf("raw control character %U in %q", r, got)
		}
	}
	want := `"/opt/a\"b\\c\td\ne\rf\u0001g\u007Fh"`
	if got != want {
		t.Errorf("tomlString = %s, want %s", got, want)
	}
	table := codexMCPSectionFor(in)
	if back := codexTableCommand(table); back != in {
		t.Errorf("round trip = %q, want %q", back, in)
	}
}

// Abläufe (REQ-604) lösen an Bash-Befehlen aus. Der Claude-Hook für PreToolUse
// muss Bash deshalb einschließen, und eine Installation mit dem alten Matcher
// ohne Bash wird beim nächsten ctx install umgestellt.
func TestClaudePreToolUseHookIncludesBashAndUpgradesTheOldMatcher(t *testing.T) {
	home := t.TempDir()
	if _, err := InstallClaude(home); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".claude", "settings.json")
	matcherOf := func() string {
		t.Helper()
		settings, err := readJSONFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range settings["hooks"].(map[string]any)["PreToolUse"].([]any) {
			group := g.(map[string]any)
			for _, h := range group["hooks"].([]any) {
				if strings.Contains(h.(map[string]any)["command"].(string), "hook pre-tool-use") {
					return group["matcher"].(string)
				}
			}
		}
		t.Fatal("no pre-tool-use hook")
		return ""
	}
	if m := matcherOf(); !strings.Contains("|"+m+"|", "|Bash|") {
		t.Fatalf("matcher %q leaves out Bash", m)
	}
	// Alter Stand: Matcher ohne Bash.
	settings, err := readJSONFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range settings["hooks"].(map[string]any)["PreToolUse"].([]any) {
		group := g.(map[string]any)
		for _, h := range group["hooks"].([]any) {
			if strings.Contains(h.(map[string]any)["command"].(string), "hook pre-tool-use") {
				group["matcher"] = "Read|Edit|Write|NotebookEdit"
			}
		}
	}
	if err := writeJSONFile(path, settings); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallClaude(home); err != nil {
		t.Fatal(err)
	}
	if m := matcherOf(); !strings.Contains("|"+m+"|", "|Bash|") {
		t.Fatalf("ctx install kept the old matcher %q", m)
	}
	raw, _ := os.ReadFile(path)
	if n := strings.Count(string(raw), "hook pre-tool-use"); n != 1 {
		t.Fatalf("pre-tool-use hook registered %d times after the upgrade:\n%s", n, raw)
	}
}

// Without the gate hook ctx mcp cannot tell where a call was made (REQ-928).
func TestAMissingGateHookNamesTheMissingAnchors(t *testing.T) {
	for _, check := range VerifyClaude(t.TempDir()) {
		if check.Component != ComponentHooks {
			continue
		}
		gate := check.Name == "claude "+string(ChannelPauseGate)+" hook"
		if named := strings.Contains(check.Fix, "commit and branch"); named != gate || check.OK {
			t.Errorf("%s: ok %v, fix %q", check.Name, check.OK, check.Fix)
		}
	}
}
