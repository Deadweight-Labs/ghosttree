package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/collector"
	"github.com/Deadweight-Labs/ghosttree/internal/config"
	"github.com/Deadweight-Labs/ghosttree/internal/ghost"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

const ghostCoverageUsage = `       ctx ghost status [--report] [--state <zustand>] [pfad]
       ctx ghost exempt <pfad-oder-muster> --reason <grund> [--temporary [--until <datum>] [--request <nr>]]
       ctx ghost exemptions [--all]
       ctx ghost unexempt <nr>

  status      Abdeckung der Beschreibungen: beschrieben, veraltet, ausgenommen, fehlt
  --report    vorher die Dateiliste dieses Checkouts melden (nur Leads; Checkout auf dem Standard-Branch) (sonst gilt die zuletzt gemeldete)
  --state     die Pfade eines Zustands auflisten: described, stale, exempt, missing, permanent, temporary
  exempt      Datei oder Muster begründet ausnehmen; dauerhaft, oder mit --temporary für eine Datei,
              bis sie sich deutlich ändert, das Datum erreicht ist (--until JJJJ-MM-TT) oder der Request erledigt ist
  unexempt    eine Ausnahme zurücknehmen`

// ghostRepo is the repository the command runs in, as every ctx ghost command
// needs it.
func ghostRepo(stdout io.Writer) (*client.Client, collector.GitContext, bool) {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stdout, "keine Konfiguration: %v (erst 'ctx setup')\n", err)
		return nil, collector.GitContext{}, false
	}
	cwd, _ := os.Getwd()
	gitCtx := collector.ResolveGitContext(cwd)
	if gitCtx.Project == "" || gitCtx.Root == "" {
		fmt.Fprintln(stdout, "kein Repository — eine Dateibeschreibung hängt an einem Projekt")
		return nil, gitCtx, false
	}
	return client.New(cfg), gitCtx, true
}

var errNotDefaultBranch = errors.New("the file list comes from a checkout of the default branch (origin/HEAD); this one is on another branch or has no origin/HEAD")

const (
	// inventoryMaxDiffs and inventoryBudget bound one report: files beyond them
	// carry "changed, extent unknown" instead of a measured drift.
	inventoryMaxDiffs = 300
	inventoryBudget   = 10 * time.Second
)

// onDefaultBranch: the checkout is on what origin/HEAD names. Without one the
// default is unknown, and an unknown branch never replaces the project's list.
func onDefaultBranch(root, branch string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return branch != "" && collector.DefaultBaseRef(ctx, root) != "" && collector.IsDefaultBranch(ctx, root, branch)
}

// reportGhostInventory sends the tracked files of the checkout with the version
// each decision was made on. Best effort for callers that are not the command
// itself: the coverage is an account of what is there, never a gate.
func reportGhostInventory(c *client.Client, project, root, branch string) (int, error) {
	if !onDefaultBranch(root, branch) {
		return 0, errNotDefaultBranch
	}
	decided := map[string]string{}
	ghosts, err := c.GhostTreeWithheld(project)
	if err != nil {
		return 0, err
	}
	for _, g := range ghosts {
		if g.Kind != "dir" && g.GitBlob != "" {
			decided[g.Path] = g.GitBlob
		}
	}
	if exempt, err := c.GhostExemptions(project, "", false); err == nil {
		for _, e := range exempt {
			if e.Kind == store.ExemptTemporary && e.GitBlob != "" && decided[e.Pattern] == "" {
				decided[e.Pattern] = e.GitBlob
			}
		}
	}
	if reviews, err := c.GhostReviews(project, ""); err == nil {
		for _, r := range reviews {
			if decided[r.Path] == "" {
				decided[r.Path] = r.GitBlob
			}
		}
	}
	entries, err := ghost.BuildInventory(root, decided, inventoryMaxDiffs, time.Now().Add(inventoryBudget))
	if err != nil {
		return 0, err
	}
	return len(entries), c.PutGhostInventory(store.GhostInventory{Project: project, Branch: branch, Entries: entries})
}

// inventoryEvery is how often a checkout reports its file list at session
// start: it costs a listing and a diff for each file changed since a decision.
const inventoryEvery = 6 * time.Hour

// reportInventoryIfDue keeps the coverage of the descriptions current without
// anybody asking (REQ-433). The checkout of the default branch reports; one of
// another branch only when the server has no file list yet, so that a feature
// branch never replaces the list of the project. Never fatal, like the rest of
// the projection.
func reportInventoryIfDue(c *client.Client, gitCtx collector.GitContext) {
	if !onDefaultBranch(gitCtx.Root, gitCtx.Branch) {
		return
	}
	stamp := inventoryStamp(gitCtx.Project)
	if stamp == "" {
		return
	}
	if fi, err := os.Stat(stamp); err == nil && time.Since(fi.ModTime()) < inventoryEvery {
		return
	}
	// The stamp is written whether the report worked or not: a server that
	// refuses it must not be asked again at every session start. A failure is
	// kept in the stamp, and ctx ghost status tells of it once.
	note := ""
	if _, err := reportGhostInventory(c, gitCtx.Project, gitCtx.Root, gitCtx.Branch); err != nil && !isForbidden(err) {
		// A member's checkout is not meant to report: 403 is the rule, not a failure.
		note = err.Error()
	}
	if os.MkdirAll(filepath.Dir(stamp), 0o700) == nil {
		_ = os.WriteFile(stamp, []byte(note), 0o600)
	}
}

func inventoryStamp(project string) string {
	dir, err := hookStateDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "inventory", sanitizeStamp(project)+".stamp")
}

// lastInventoryFailure is what the last automatic report ended with, "" when it worked.
func lastInventoryFailure(project string) string {
	if stamp := inventoryStamp(project); stamp != "" {
		if b, err := os.ReadFile(stamp); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}

func sanitizeStamp(project string) string {
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r == 0 {
			return '_'
		}
		return r
	}, project)
}

func ghostStatus(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("ghost status", flag.ContinueOnError)
	fs.SetOutput(stdout)
	report := fs.Bool("report", false, "report this checkout's files first")
	state := fs.String("state", "", "list the paths of one state")
	if err := fs.Parse(reorderFlags(args)); err != nil {
		return 2
	}
	c, gitCtx, ok := ghostRepo(stdout)
	if !ok {
		return 1
	}
	prefix := strings.Trim(filepath.ToSlash(fs.Arg(0)), "/")
	if prefix == "." {
		prefix = ""
	}
	if *report {
		if _, err := reportGhostInventory(c, gitCtx.Project, gitCtx.Root, gitCtx.Branch); err != nil {
			fmt.Fprintf(stdout, "Dateiliste nicht gemeldet: %v\n", err)
			return 1
		}
	}
	cov, err := c.GhostCoverage(gitCtx.Project, prefix, *state)
	if err != nil {
		fmt.Fprintf(stdout, "Abdeckung nicht lesbar: %v\n", err)
		return 1
	}
	printCoverage(stdout, cov)
	if msg := lastInventoryFailure(gitCtx.Project); msg != "" && !*report {
		fmt.Fprintf(stdout, "\nDie letzte automatische Meldung der Dateiliste ist fehlgeschlagen: %s\n", msg)
	}
	return 0
}

// reorderFlags lets a flag stand after the path, as ghost history does with --voll.
func reorderFlags(args []string) []string {
	var flags, rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && a != "--report" && a != "-report" && a != "--all" && a != "-all" && a != "--temporary" && a != "-temporary" && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		rest = append(rest, a)
	}
	return append(flags, rest...)
}

func printCoverage(stdout io.Writer, cov ghost.CoverageAnswer) {
	name := cov.Prefix
	if name == "" {
		name = "(Repo-Wurzel)"
	}
	if !cov.Inventory {
		fmt.Fprintf(stdout, "%s: noch keine Dateiliste gemeldet — ctx ghost status --report\n", name)
		return
	}
	t := cov.Totals
	fmt.Fprintf(stdout, "%s: %d von %d Dateien erledigt (%d %%)\n", name, t.Described+t.ExemptPermanent+t.ExemptTemporary, t.Total, cov.Share)
	fmt.Fprintf(stdout, "  beschrieben          %d\n", t.Described)
	fmt.Fprintf(stdout, "  veraltet             %d\n", t.Stale)
	fmt.Fprintf(stdout, "  ausgenommen, dauerhaft %d\n", t.ExemptPermanent)
	fmt.Fprintf(stdout, "  ausgenommen, temporär  %d\n", t.ExemptTemporary)
	fmt.Fprintf(stdout, "  fehlt                %d", t.Missing)
	if t.Expired > 0 {
		fmt.Fprintf(stdout, "  (davon %d mit abgelaufener Ausnahme)", t.Expired)
	}
	fmt.Fprintln(stdout)
	if cov.Paused > 0 {
		fmt.Fprintf(stdout, "  pausierte Ausnahmen von Mitgliedern: %d (zu breit für die neue Dateiliste; ein Lead setzt sie neu)\n", cov.Paused)
	}
	if cov.AsOf != "" {
		fmt.Fprintf(stdout, "  Stand der Dateiliste: %s", shortDay(cov.AsOf))
		if cov.Branch != "" {
			fmt.Fprintf(stdout, ", Branch %s", cov.Branch)
		}
		fmt.Fprintln(stdout)
	}
	if len(cov.Paths) > 0 {
		fmt.Fprintln(stdout)
		for _, p := range cov.Paths {
			fmt.Fprintf(stdout, "  %s", p.Path)
			if p.Reason != "" {
				fmt.Fprintf(stdout, "  — %s", p.Reason)
			}
			fmt.Fprintln(stdout)
		}
	}
	if len(cov.Expired) > 0 {
		fmt.Fprintln(stdout, "\nAbgelaufene Ausnahmen (die Datei braucht eine neue Entscheidung):")
		for i, p := range cov.Expired {
			if i == 20 {
				fmt.Fprintf(stdout, "  … und %d weitere\n", len(cov.Expired)-i)
				break
			}
			fmt.Fprintf(stdout, "  %s  — %s (%s)\n", p.Path, p.Reason, expiredWhy(p.Why))
		}
	}
	if len(cov.Children) > 0 && len(cov.Paths) == 0 {
		fmt.Fprintln(stdout)
		for _, ch := range cov.Children {
			p := ch.Path
			if ch.Kind == "dir" {
				p += "/"
			}
			fmt.Fprintf(stdout, "  %-40s %3d %%  (%d von %d, veraltet %d, fehlt %d)\n", p, ch.Totals.Share(),
				ch.Totals.Described+ch.Totals.ExemptPermanent+ch.Totals.ExemptTemporary, ch.Totals.Total, ch.Totals.Stale, ch.Totals.Missing)
		}
	}
}

func expiredWhy(why string) string {
	switch why {
	case "expired":
		return "Ablaufdatum erreicht"
	case "request":
		return "Request erledigt"
	case "changed":
		return "Datei deutlich geändert"
	}
	return why
}

func ghostExempt(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("ghost exempt", flag.ContinueOnError)
	fs.SetOutput(stdout)
	reason := fs.String("reason", "", "why the path needs no description")
	temporary := fs.Bool("temporary", false, "temporary: for one file, until it changes markedly or the date or request ends it")
	until := fs.String("until", "", "temporary: expiry date, YYYY-MM-DD")
	request := fs.Int64("request", 0, "temporary: ends when this request is done")
	if err := fs.Parse(reorderFlags(args)); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stdout, ghostUsage)
		return 2
	}
	c, gitCtx, ok := ghostRepo(stdout)
	if !ok {
		return 1
	}
	pattern, err := ghost.CleanPath(repoRelative(gitCtx.Root, fs.Arg(0)), ghost.MaxPatternLen)
	if err != nil {
		fmt.Fprintf(stdout, "%q ist kein Pfad oder Muster im Repository (relativ, ohne ..)\n", fs.Arg(0))
		return 2
	}
	in := ghost.ExemptionRequest{Project: gitCtx.Project, Pattern: pattern, Kind: store.ExemptPermanent, Reason: *reason}
	if *temporary {
		in.Kind = store.ExemptTemporary
		_, blob, _, err := ghost.HashFile(filepath.Join(gitCtx.Root, filepath.FromSlash(pattern)))
		if err != nil {
			fmt.Fprintf(stdout, "eine temporäre Ausnahme gilt für eine Datei, die es hier gibt: %v\n", err)
			return 1
		}
		in.GitBlob, in.RequestID = blob, *request
		if *until != "" {
			day, err := time.Parse("2006-01-02", *until)
			if err != nil {
				fmt.Fprintln(stdout, "--until erwartet JJJJ-MM-TT")
				return 2
			}
			in.ExpiresAt = day.UTC().Format(time.RFC3339)
		}
	} else if *until != "" || *request != 0 {
		fmt.Fprintln(stdout, "--until und --request gehören zu --temporary")
		return 2
	}
	id, err := c.ExemptGhost(in)
	if err != nil {
		fmt.Fprintf(stdout, "nicht vermerkt: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "ausgenommen (%s): %s — Nr. %d\n", in.Kind, pattern, id)
	return 0
}

// repoRelative turns what was typed into a path relative to the repository
// root: a file or directory named relative to the working directory, or an
// absolute one, is resolved; a glob stays as typed, it is meant for the root.
func repoRelative(root, typed string) string {
	typed = filepath.ToSlash(typed)
	if ghost.HasGlob(typed) {
		return typed
	}
	abs := typed
	if !filepath.IsAbs(abs) {
		cwd, err := os.Getwd()
		if err != nil {
			return typed
		}
		abs = filepath.Join(cwd, filepath.FromSlash(typed))
	}
	if rel, err := filepath.Rel(root, abs); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return typed
}

func ghostExemptions(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("ghost exemptions", flag.ContinueOnError)
	fs.SetOutput(stdout)
	all := fs.Bool("all", false, "include the ones taken back")
	if err := fs.Parse(reorderFlags(args)); err != nil {
		return 2
	}
	c, gitCtx, ok := ghostRepo(stdout)
	if !ok {
		return 1
	}
	list, err := c.GhostExemptions(gitCtx.Project, "", *all)
	if err != nil {
		fmt.Fprintf(stdout, "Ausnahmen nicht lesbar: %v\n", err)
		return 1
	}
	for _, e := range list {
		kind := "dauerhaft"
		if e.Kind == store.ExemptTemporary {
			kind = "temporär"
		}
		fmt.Fprintf(stdout, "%4d  %-9s  %s  — %s", e.ID, kind, e.Pattern, e.Reason)
		if e.Person != "" {
			fmt.Fprintf(stdout, "  (%s, %s)", e.Person, shortDay(e.At))
		}
		if e.Paused {
			fmt.Fprint(stdout, "  [pausiert: zu breit für die Dateiliste, ein Lead setzt sie neu]")
		}
		if e.RevokedAt != "" {
			fmt.Fprintf(stdout, "  [zurückgenommen %s]", shortDay(e.RevokedAt))
		}
		fmt.Fprintln(stdout)
	}
	return 0
}

func ghostUnexempt(args []string, stdout io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stdout, ghostUsage)
		return 2
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id <= 0 {
		fmt.Fprintln(stdout, "die Nummer einer Ausnahme, siehe ctx ghost exemptions")
		return 2
	}
	c, gitCtx, ok := ghostRepo(stdout)
	if !ok {
		return 1
	}
	if err := c.RevokeGhostExemption(gitCtx.Project, id); err != nil {
		fmt.Fprintf(stdout, "nicht zurückgenommen: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Ausnahme %d zurückgenommen\n", id)
	return 0
}
