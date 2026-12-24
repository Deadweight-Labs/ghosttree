package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/collector"
	"github.com/Deadweight-Labs/ghosttree/internal/config"
	"github.com/Deadweight-Labs/ghosttree/internal/ghost"
	"github.com/Deadweight-Labs/ghosttree/internal/hookbudget"
	"github.com/Deadweight-Labs/ghosttree/internal/installer"
	"github.com/Deadweight-Labs/ghosttree/internal/profile"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// cmdDoctor inspects the wiring rather than the data: `ctx status` answers
// "is it running", doctor answers "would a fresh agent session actually reach
// ghosttree". Installing is idempotent but one-shot, and nothing else notices
// when a harness config drifts out from under it.
// doctorHarnessPresent is a seam for tests.
var doctorHarnessPresent = harnessPresent

func cmdDoctor(args []string, stdout io.Writer) int {
	harness := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		harness, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stdout)
	fix := fs.Bool("fix", false, "re-run the installers for whatever is broken")
	var only repeatedStrings
	fs.Var(&only, "only", "check only this component (repeatable)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		return 2
	}
	harnesses, selections, shared, err := resolveDoctorScope(harness, only)
	if err != nil {
		fmt.Fprintln(stdout, err)
		return 2
	}

	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(stdout, "cannot determine home directory: %v\n", err)
		return 1
	}
	if harness == "" {
		// Without a harness argument only what is installed is checked; a
		// missing one is not a failure of this machine.
		present := harnesses[:0:0]
		for _, name := range harnesses {
			if doctorHarnessPresent(name, home) {
				present = append(present, name)
			} else {
				fmt.Fprintf(stdout, "%s: not installed (skipped)\n", name)
			}
		}
		// OpenCode beside another agent is no order to set it up. Alone it is checked:
		// then no agent on this machine reaches ghosttree, and that is a failure.
		if len(present) > 1 && slices.Contains(present, "opencode") && installer.OpencodeUntouched(home) {
			fmt.Fprintf(stdout, "opencode: not set up for ghosttree (skipped; '%s install opencode' sets it up)\n", installer.CtxCommandForHumans())
			present = slices.DeleteFunc(present, func(name string) bool { return name == "opencode" })
		}
		harnesses = present
	}

	restore, ctxErr := useRunningCtx(home)
	defer restore()
	if *fix {
		if ctxErr != nil {
			fmt.Fprintf(stdout, "fix not applied: %v\n", ctxErr)
			return 1
		}
		for _, name := range harnesses {
			if _, err := installer.InstallSelected(name, home, selections[name]); err != nil {
				fmt.Fprintf(stdout, "fix %s: %v\n", name, err)
			}
		}
		// Ein vorhandener, aber falscher ghclaude-Link wird erneuert; wer
		// keinen hat, bekommt hier keinen.
		if link, _, _, err := ghclaudeLink(home); err == nil {
			if st, err := os.Lstat(link); err == nil && st.Mode()&os.ModeSymlink != 0 {
				if _, _, err := ensureGhclaude(home); err != nil {
					fmt.Fprintf(stdout, "fix ghclaude: %v\n", err)
				}
			}
		}
		if len(harnesses) > 0 {
			fmt.Fprint(stdout, "re-ran installers\n\n")
		} else {
			fmt.Fprint(stdout, "no agent installed, no installer to re-run\n\n")
		}
	}

	var checks []installer.Check
	for _, name := range harnesses {
		checks = append(checks, installer.VerifySelected(name, home, selections[name])...)
	}
	checks = append(checks, selectedSharedChecks(shared, home)...)

	if printDoctorChecks(stdout, checks) {
		return 0
	}
	return 1
}

var sharedDoctorOrder = []string{"binary", "client", "server", "collector", "tree", "budget", "ghclaude"}

func resolveDoctorScope(harness string, only []string) ([]string, map[string]installer.ComponentSet, map[string]bool, error) {
	harnesses := []string{"claude", "codex", "opencode"}
	if harness != "" {
		if len(installer.SupportedComponents(harness)) == 0 {
			return nil, nil, nil, fmt.Errorf("unknown harness %q", harness)
		}
		harnesses = []string{harness}
	}
	shared := map[string]bool{}
	var harnessOnly []string
	for _, value := range only {
		if slices.Contains(sharedDoctorOrder, value) {
			shared[value] = true
			continue
		}
		if !slices.Contains([]string{"mcp", "hooks", "rules", "skills"}, value) {
			return nil, nil, nil, fmt.Errorf("unknown component %q", value)
		}
		harnessOnly = append(harnessOnly, value)
	}
	selections := make(map[string]installer.ComponentSet)
	if len(only) == 0 {
		for _, name := range harnesses {
			selected, _ := installer.ResolveComponents(name, nil)
			selections[name] = selected
		}
		for _, name := range sharedDoctorOrder {
			shared[name] = true
		}
		return harnesses, selections, shared, nil
	}
	for _, name := range harnesses {
		selected := installer.ComponentSet{}
		supported := installer.SupportedComponents(name)
		for _, raw := range harnessOnly {
			component := installer.Component(raw)
			if slices.Contains(supported, component) {
				selected[component] = true
			} else if harness != "" {
				_, err := installer.ResolveComponents(name, []string{raw})
				return nil, nil, nil, err
			}
		}
		if len(selected) != 0 {
			selections[name] = selected
		}
	}
	if slices.Contains(harnessOnly, "mcp") {
		shared["binary"], shared["client"], shared["server"] = true, true, true
	}
	if slices.Contains(harnessOnly, "hooks") {
		shared["binary"] = true
	}
	selectedHarnesses := harnesses[:0]
	for _, name := range harnesses {
		if len(selections[name]) != 0 {
			selectedHarnesses = append(selectedHarnesses, name)
		}
	}
	return selectedHarnesses, selections, shared, nil
}

func selectedSharedChecks(selected map[string]bool, home string) []installer.Check {
	var checks []installer.Check
	for _, component := range sharedDoctorOrder {
		if !selected[component] {
			continue
		}
		switch component {
		case "binary":
			checks = append(checks, binaryCheck())
		case "ghclaude":
			checks = append(checks, ghclaudeCheck(home))
		case "client":
			cfgChecks := configChecks()
			if len(cfgChecks) > 0 {
				checks = append(checks, cfgChecks[0])
			}
			checks = append(checks, linkChecks()...)
		case "server":
			cfgChecks := configChecks()
			if len(cfgChecks) > 1 {
				checks = append(checks, cfgChecks[1])
				if cfgChecks[1].OK {
					if cfg, err := config.Load(); err == nil {
						checks = append(checks, serverVersionCheck(cfg))
					}
				}
			} else {
				checks = append(checks, installer.Check{Name: "server reachable", Detail: "not checked without client config", Fix: "run 'ctx setup --server <url> --token <token>'"})
			}
		case "collector":
			checks = append(checks, collectorChecks(home)...)
		case "tree":
			cwd, err := os.Getwd()
			if err == nil {
				gitCtx := collector.ResolveGitContext(cwd)
				if gitCtx.Root != "" {
					checks = append(checks, checkedInDocumentCheck(gitCtx.Root))
				}
			}
			checks = append(checks, ghostChecks()...)
		case "budget":
			checks = append(checks, hookBudgetChecks()...)
		}
	}
	return checks
}

func checkedInDocumentCheck(repoRoot string) installer.Check {
	var found []string
	docsRoot := filepath.Join(repoRoot, "docs")
	_ = filepath.WalkDir(docsRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		wrapped := "/" + strings.ToLower(rel) + "/"
		if strings.HasSuffix(strings.ToLower(rel), ".md") &&
			(strings.Contains(wrapped, "/specs/") || strings.Contains(wrapped, "/plans/")) {
			found = append(found, rel)
		}
		return nil
	})
	if len(found) == 0 {
		return installer.Check{Name: "document worktree", OK: true, Detail: "no specs or plans checked into docs/"}
	}
	sort.Strings(found)
	shown := found
	if len(shown) > 5 {
		shown = shown[:5]
	}
	return installer.Check{
		Name:   "document worktree",
		Detail: fmt.Sprintf("%d checked-in specs or plans: %s", len(found), strings.Join(shown, ", ")),
		Fix:    "publish each file with 'ctx doc import <file> --kind <kind> --clean'",
	}
}

func printDoctorChecks(stdout io.Writer, checks []installer.Check) bool {
	width := 0
	for _, c := range checks {
		if len(c.Name) > width {
			width = len(c.Name)
		}
	}
	ok := true
	for _, c := range checks {
		status := "OK"
		if c.Unverified {
			status = "UNVERIFIED"
		} else if !c.OK {
			status, ok = "FAIL", false
		}
		fmt.Fprintf(stdout, "%-*s  %s  %s\n", width, c.Name, status, c.Detail)
		if !c.OK && c.Fix != "" {
			fmt.Fprintf(stdout, "%-*s        fix: %s\n", width, "", c.Fix)
		}
	}
	return ok
}

// binaryCheck reports whether a shell finds ctx. Harness configs written by
// ctx install carry the absolute path and do not depend on it, so a missing
// PATH entry only matters to someone typing ctx; configs that still run the
// bare name fail in their own checks.
func binaryCheck() installer.Check {
	path, err := exec.LookPath("ctx")
	if err == nil {
		return installer.Check{Name: "ctx on PATH", OK: true, Detail: path}
	}
	check := installer.Check{
		Name:       "ctx on PATH",
		Unverified: true,
		Detail:     "not found in a shell; harness configs written by 'ctx install' use the absolute path and are not affected",
	}
	if exe, err := os.Executable(); err == nil {
		check.Fix = "to type ctx in a shell, add its directory to PATH: export PATH=\"" + filepath.Dir(exe) + ":$PATH\" in your shell profile"
	}
	return check
}

func collectorChecks(home string) []installer.Check {
	var checks []installer.Check
	roots := collector.DefaultRoots(home)
	for _, harness := range []string{"claude-code", "codex"} {
		var root string
		for path, owner := range roots {
			if owner == harness {
				root = path
				break
			}
		}
		check := installer.Check{Name: "collector " + harness + " root", Detail: root}
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			check.OK = true
		} else if os.IsNotExist(err) {
			check.Unverified = true
			check.Detail += " (no transcript directory yet)"
		} else if err != nil {
			check.Detail += ": " + err.Error()
		}
		checks = append(checks, check)
	}

	statePath := collector.DefaultStatePath()
	stateCheck := installer.Check{Name: "collector state", Detail: statePath}
	if _, err := os.Stat(statePath); os.IsNotExist(err) {
		stateCheck.Unverified = true
		stateCheck.Detail += " (not created yet)"
	} else if err != nil {
		stateCheck.Detail += ": " + err.Error()
	} else if state, err := collector.LoadState(statePath); err != nil {
		stateCheck.Detail += " (invalid: " + err.Error() + ")"
	} else {
		stateCheck.OK = true
		stateCheck.Detail = fmt.Sprintf("%s (%d transcripts)", statePath, len(state.Files))
	}
	checks = append(checks, stateCheck)

	active := installer.Check{Name: "collector active", Detail: "ghosttree-watch.service", Fix: "run '" + installer.CtxCommandForHumans() + " install watch' to set up the collector service, or 'ctx watch' in a terminal"}
	if pid, running := watchProcess(); running {
		active.OK = true
		active.Detail = fmt.Sprintf("watch process pid %d", pid)
		checks = append(checks, active)
		if c, ok := watchBinaryCheck(); ok {
			checks = append(checks, c)
		}
		return checks
	}
	state, detail := installer.WatchServiceState()
	switch state {
	case installer.ServiceActive:
		active.OK = true
		active.Detail = detail
	case installer.ServiceMissing:
		active.Unverified = true
		active.Detail = detail + " and no watch pid observed"
	case installer.ServiceInactive:
		active.Detail = detail
	default:
		active.Unverified = true
		active.Detail = detail + " and no watch pid observed"
		if strings.HasPrefix(detail, "systemd user") {
			if hint := installer.UserBusHint(); hint != "" {
				active.Fix = hint + ", or 'ctx watch' in a terminal"
			}
		}
	}
	return append(checks, active)
}

func configChecks() []installer.Check {
	cfg, err := config.Load()
	if err != nil {
		return []installer.Check{{
			Name:   "client config",
			Detail: config.Path() + " (missing)",
			Fix:    "run 'ctx setup --server <url> --token <token>'",
		}}
	}
	checks := []installer.Check{{
		Name: "client config", OK: true,
		Detail: fmt.Sprintf("%s (machine %s)", config.Path(), cfg.Machine),
	}}
	if err := client.New(cfg).Health(); err != nil {
		return append(checks, installer.Check{
			Name:   "server reachable",
			Detail: fmt.Sprintf("%s: %v", cfg.ServerURL, err),
			Fix:    "check the server URL, network path, and running service",
		})
	}
	return append(checks, installer.Check{Name: "server reachable", OK: true, Detail: cfg.ServerURL})
}

// ghostChecks meldet Beschreibungen, deren Datei es nicht mehr gibt. Sie
// bleiben in der Datenbank — gelöscht wird hier nichts, weil eine verschobene
// Datei beim nächsten Anfassen über ihren Blob wiedergefunden wird und die
// Beschreibung dann noch da sein muss.
//
// Kein Repo, keine Konfiguration oder kein erreichbarer Server heisst
// schweigen: der Doctor prüft die Verdrahtung, und ein abwesender Server ist
// bereits eine eigene Zeile weiter oben.
func ghostChecks() []installer.Check {
	cwd, err := os.Getwd()
	if err != nil {
		return nil
	}
	gitCtx := collector.ResolveGitContext(cwd)
	if gitCtx.Project == "" || gitCtx.Root == "" {
		return nil
	}
	cfg, err := config.Load()
	if err != nil {
		return nil
	}
	c := client.New(cfg)
	if err := c.Health(); err != nil {
		return nil
	}
	entries, err := ghost.RepoEntries(gitCtx.Root)
	if err != nil {
		return nil
	}
	var files []string
	for _, e := range entries {
		if e.Kind == "file" {
			files = append(files, e.Path)
		}
	}
	if len(files) == 0 {
		return []installer.Check{{Name: "ghost tree", Unverified: true, Detail: "Git lists no files; the state of the descriptions is unknown"}}
	}
	stored, err := c.GhostTreeWithheld(gitCtx.Project)
	if err != nil {
		return nil
	}
	live := map[string]bool{}
	for _, p := range files {
		live[p] = true
		for _, parent := range store.ParentPaths(p) {
			live[parent] = true
		}
	}
	var orphans []string
	for _, g := range stored {
		if !live[g.Path] {
			orphans = append(orphans, g.Path)
		}
	}
	if len(orphans) == 0 {
		return []installer.Check{{
			Name: "ghost tree", OK: true,
			Detail: fmt.Sprintf("%d of %d paths described, %s", len(stored), len(entries), describedBulk(stored)),
		}}
	}
	sort.Strings(orphans)
	shown := orphans
	if len(shown) > 5 {
		shown = shown[:5]
	}
	return []installer.Check{{
		Name:   "ghost tree",
		Detail: fmt.Sprintf("%d descriptions without a file: %s", len(orphans), strings.Join(shown, ", ")),
		Fix:    "'ctx ghost archive <path>' shows a preview; archive paths that are really deleted with --reason <reason> --confirm-deleted. ctx mirror recognizes moves but deletes no descriptions",
	}}
}

func describedBulk(stored []store.GhostFile) string {
	total, largest := 0, 0
	for _, g := range stored {
		n := len(g.Description)
		total += n
		if n > largest {
			largest = n
		}
	}
	return fmt.Sprintf("%s of text, largest %s", humanBytes(total), humanBytes(largest))
}

// budgetLimits is what the hooks may add to one session, by profile: the full
// limit and the one of a lean session (REQ-643). A receipt does not say which
// profile its session had, so every line names both.
func budgetLimits() string {
	return fmt.Sprintf("up to %s, lean: %s", groupThousands(profile.FullHookBudget), groupThousands(profile.LeanHookBudget))
}

// groupThousands writes 24000 as 24,000.
func groupThousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func hookBudgetChecks() []installer.Check {
	own := fmt.Sprintf("profile of this shell: %s (%s)", profile.FromEnv(), profile.EnvVar)
	receipts, err := hookbudget.Recent()
	if err != nil {
		return []installer.Check{{Name: "context budget", Detail: err.Error(), Fix: "check the local budget files; do not delete them, that would reset the limit of the session"}}
	}
	if len(receipts) == 0 {
		return []installer.Check{{Name: "context budget", Unverified: true,
			Detail: fmt.Sprintf("%s characters per session; %s; no local receipts, what was delivered so far is unknown", budgetLimits(), own)}}
	}
	checks := []installer.Check{{Name: "context budget", OK: true,
		Detail: fmt.Sprintf("%s Unicode characters per session for all three hooks; %s; counted from local receipts, what was delivered before counting began is unknown", budgetLimits(), own)}}
	if len(receipts) > 5 {
		receipts = receipts[:5]
	}
	for _, r := range receipts {
		pending := r.ReservedChars - r.EmittedChars
		detail := fmt.Sprintf("%d characters delivered (of %s); %d reserved without confirmation; since %s",
			r.EmittedChars, budgetLimits(), pending, r.StartedAt.Format("2006-01-02 15:04:05Z07:00"))
		if r.Exhausted {
			detail += "; further automatic output is stopped"
		}
		checks = append(checks, installer.Check{Name: "context budget " + r.SessionHash[:8], OK: true, Unverified: pending > 0, Detail: detail})
	}
	return checks
}

func humanBytes(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f KB", float64(n)/1024)
}
