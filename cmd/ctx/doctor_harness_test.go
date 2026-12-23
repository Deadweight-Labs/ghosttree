package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/installer"
)

func harnessesPresent(t *testing.T, present ...string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	old := doctorHarnessPresent
	t.Cleanup(func() { doctorHarnessPresent = old })
	doctorHarnessPresent = func(h, _ string) bool {
		for _, p := range present {
			if p == h {
				return true
			}
		}
		return false
	}
}

func harnessLines(out, harness string) []string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, harness+" ") {
			lines = append(lines, l)
		}
	}
	return lines
}

func TestDoctorWithoutArgumentSkipsHarnessesThatAreNotInstalled(t *testing.T) {
	harnessesPresent(t)
	var out bytes.Buffer
	cmdDoctor(nil, &out)
	text := out.String()
	for _, h := range []string{"claude", "codex", "opencode"} {
		if !strings.Contains(text, h+": not installed (skipped)") {
			t.Errorf("no skip line for %s:\n%s", h, text)
		}
		if l := harnessLines(text, h); len(l) != 0 {
			t.Errorf("%s was checked although it is not installed: %v", h, l)
		}
	}
}

func TestDoctorWithoutArgumentStillChecksWhatIsInstalled(t *testing.T) {
	harnessesPresent(t, "claude")
	var out bytes.Buffer
	cmdDoctor(nil, &out)
	text := out.String()
	if len(harnessLines(text, "claude")) == 0 || strings.Contains(text, "claude: not installed") {
		t.Fatalf("installed claude not checked:\n%s", text)
	}
	if !strings.Contains(text, "codex: not installed (skipped)") || len(harnessLines(text, "codex")) != 0 {
		t.Fatalf("codex not skipped:\n%s", text)
	}
}

func TestDoctorWithExplicitHarnessChecksItEvenWhenNotInstalled(t *testing.T) {
	harnessesPresent(t)
	var out bytes.Buffer
	code := cmdDoctor([]string{"codex"}, &out)
	text := out.String()
	if code != 1 || strings.Contains(text, "skipped") || len(harnessLines(text, "codex")) == 0 {
		t.Fatalf("exit %d, explicit harness must be checked as before:\n%s", code, text)
	}
}

func TestHarnessPresentSeesTheConfigDirectoryOrTheCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	if harnessPresent("codex", home) || harnessPresent("opencode", home) {
		t.Fatal("nothing installed, but reported present")
	}
	if err := os.MkdirAll(home+"/.codex", 0o755); err != nil || os.MkdirAll(home+"/.config/opencode", 0o755) != nil {
		t.Fatal(err)
	}
	if !harnessPresent("codex", home) || !harnessPresent("opencode", home) {
		t.Fatal("config directories not recognised")
	}
}

// allHarnessesPresent makes doctor treat every harness as installed, whatever
// the machine running the tests has on PATH.
func allHarnessesPresent(t *testing.T) {
	t.Helper()
	old := doctorHarnessPresent
	t.Cleanup(func() { doctorHarnessPresent = old })
	doctorHarnessPresent = func(string, string) bool { return true }
}

func TestDoctorOnlyWithoutHarnessArgumentAlsoSkipsMissingHarnesses(t *testing.T) {
	harnessesPresent(t, "claude")
	var out bytes.Buffer
	cmdDoctor([]string{"--only", "hooks"}, &out)
	text := out.String()
	if !strings.Contains(text, "codex: not installed (skipped)") || len(harnessLines(text, "codex")) != 0 {
		t.Fatalf("codex not skipped with --only:\n%s", text)
	}
	if len(harnessLines(text, "claude")) == 0 {
		t.Fatalf("installed claude not checked with --only:\n%s", text)
	}
}

func TestDoctorFixWithoutAnyInstalledHarnessDoesNotClaimToHaveRunInstallers(t *testing.T) {
	harnessesPresent(t)
	var out bytes.Buffer
	cmdDoctor([]string{"--fix"}, &out)
	text := out.String()
	if strings.Contains(text, "re-ran installers") || !strings.Contains(text, "no agent installed") {
		t.Fatalf("--fix output:\n%s", text)
	}
}

// OpenCode on the machine is no order to set it up: after ctx install claude its missing
// entry is not a failure, as long as another agent is there that reaches ghosttree.
func TestDoctorSkipsOpencodeThatWasNeverSetUp(t *testing.T) {
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		cmdDoctor(args, &out)
		return out.String()
	}
	config := func(text string) {
		t.Helper()
		dir := os.Getenv("HOME") + "/.config/opencode"
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir+"/opencode.json", []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	harnessesPresent(t, "claude", "opencode")
	const skipped = "opencode: not set up for ghosttree (skipped"
	if out := run(); !strings.Contains(out, skipped) || len(harnessLines(out, "opencode")) != 0 {
		t.Errorf("no config file:\n%s", out)
	}
	config(`{"mcp":{"other":{"type":"local"}}}`)
	if out := run(); !strings.Contains(out, skipped) || len(harnessLines(out, "opencode")) != 0 {
		t.Errorf("config of its own:\n%s", out)
	}
	// --fix repairs what is set up; it does not write into a tool nobody asked for.
	run("--fix")
	if b, err := os.ReadFile(os.Getenv("HOME") + "/.config/opencode/opencode.json"); err != nil || strings.Contains(string(b), "ghosttree") {
		t.Errorf("--fix set OpenCode up: %s %v", b, err)
	}
	// A broken entry, an unreadable file and the explicit question are still checked.
	config(`{"mcp":{"ghosttree":{"type":"remote"}}}`)
	if out := run(); len(harnessLines(out, "opencode")) == 0 {
		t.Errorf("an outdated entry is not checked:\n%s", out)
	}
	config(`{broken`)
	if out := run(); len(harnessLines(out, "opencode")) == 0 {
		t.Errorf("an unreadable file is not checked:\n%s", out)
	}
	config(`{"mcp":[]}`)
	if out := run(); len(harnessLines(out, "opencode")) == 0 {
		t.Errorf("servers of the wrong type are not checked:\n%s", out)
	}
	config(`{}`)
	if out := run("opencode"); len(harnessLines(out, "opencode")) == 0 {
		t.Errorf("doctor opencode does not check it:\n%s", out)
	}
	// Set up once, and then the entry went missing: the section in its AGENTS.md tells.
	if _, err := installer.InstallOpencode(os.Getenv("HOME")); err != nil {
		t.Fatal(err)
	}
	agents := os.Getenv("HOME") + "/.config/opencode/AGENTS.md"
	if err := os.WriteFile(agents, []byte("own rules\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.InstallOpencode(os.Getenv("HOME")); err != nil {
		t.Fatal(err)
	}
	config(`{}`)
	if out := run(); strings.Contains(out, skipped) || len(harnessLines(out, "opencode")) == 0 {
		t.Errorf("a setup that lost its entry is skipped:\n%s", out)
	}
	// The only agent on the machine: nothing reaches ghosttree, and doctor says so.
	harnessesPresent(t, "opencode")
	if out := run(); len(harnessLines(out, "opencode")) == 0 {
		t.Errorf("the only agent is skipped:\n%s", out)
	}
}
