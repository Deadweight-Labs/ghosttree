package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"sort"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

const dbKnowledgeStatsUsage = `usage: ctx db knowledge-stats --db <path> [--project <remote>] [--json]

Measure, without changing anything, what REQ-88 and REQ-95 ask to know first:

  - how large the share of repeated findings is per project: groups of active
    knowledge entries whose words overlap (a filter that errs towards a second
    look, so the share is an upper bound), the same for the ledger, and the
    strongest pairs so a person can judge by eye whether it looks at the right
    thing;
  - on how many independent sessions the entries rest (0, 1, 2, 3 or more), and
    what the release rule would let out of quarantine and what it would hold
    back, by reason, with a dry run per project;
  - how often entries were delivered, split by whether they were ever used or
    searched for, and the threshold of the way back that follows from it;
  - how long the title list is that every distillation prompt carries, in lines,
    bytes and estimated tokens.

Without --project the report covers every project and prints one block for
each, with the strongest pairs of knowledge entries (five at most per project).

The file is opened read only (mode=ro), nothing is created or migrated, and the
server may keep running. The database file is not touched; SQLite may leave an
empty -wal and a -shm file beside a database in WAL mode when it is read.`

func cmdDBKnowledgeStats(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("db knowledge-stats", flag.ContinueOnError)
	fs.SetOutput(stdout)
	dbPath := fs.String("db", "", "path to the ghosttree database")
	project := fs.String("project", "", "only this project (as stored, e.g. github.com/owner/repo)")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	fs.Usage = func() { fmt.Fprintln(stdout, dbKnowledgeStatsUsage) }
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *dbPath == "" || fs.NArg() > 0 {
		fmt.Fprintln(stdout, dbKnowledgeStatsUsage)
		return 2
	}
	m, err := store.MeasureKnowledgeAt(*dbPath, *project)
	if err != nil {
		fmt.Fprintf(stdout, "knowledge-stats failed: %v\n", err)
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(m); err != nil {
			return 1
		}
		return 0
	}
	printKnowledgeStats(stdout, m)
	return 0
}

func printKnowledgeStats(w io.Writer, m store.KnowledgeMeasure) {
	var items, redundant, reqItems, reqRedundant int
	for _, d := range m.Dupes {
		items += d.Knowledge.Items
		redundant += d.Knowledge.Redundant
		reqItems += d.Requests.Items
		reqRedundant += d.Requests.Redundant
	}
	share := func(a, b int) string {
		if b == 0 {
			return "-"
		}
		return fmt.Sprintf("%.1f%%", 100*float64(a)/float64(b))
	}
	fmt.Fprintf(w, "all projects: knowledge %d active entries, %d redundant by the filter (%s); ledger %d requests, %d redundant (%s)\n",
		items, redundant, share(redundant, items), reqItems, reqRedundant, share(reqRedundant, reqItems))
	fmt.Fprintf(w, "quarantined distilled entries: %d (on 0/1/2/3+ sessions: %d/%d/%d/%d)\n",
		m.Quarantined, m.BySessions[0], m.BySessions[1], m.BySessions[2], m.BySessions[3])
	u := m.Usage
	fmt.Fprintf(w, "usage: %d entries used or searched (deliveries p50 %d, p90 %d), %d never used (p50 %d, p90 %d); way-back threshold %d deliveries from %d used entries, %d unused entries over it\n",
		u.Used, u.UsedP50, u.UsedP90, u.Unused, u.UnusedP50, u.UnusedP90, u.Threshold, u.UsedEntries, u.UnusedOverThreshold)
	for _, d := range m.Dupes {
		k := d.Knowledge
		fmt.Fprintf(w, "\n%s\n  knowledge: %d entries, %d groups of alike entries (%d entries, largest %d), %d redundant = %s\n",
			d.Project, k.Items, k.Clusters, k.Involved, k.Largest, k.Redundant, share(k.Redundant, k.Items))
		fmt.Fprintf(w, "  ledger:    %d requests, %d groups, %d redundant = %s\n", d.Requests.Items, d.Requests.Clusters, d.Requests.Redundant, share(d.Requests.Redundant, d.Requests.Items))
		fmt.Fprintf(w, "  distilled entries on 0/1/2/3+ sessions: %d/%d/%d/%d\n", d.Recurrence[0], d.Recurrence[1], d.Recurrence[2], d.Recurrence[3])
		fmt.Fprintf(w, "  old title list of the prompt (every entry): %d lines, %d bytes, about %d tokens\n", d.PromptTitles, d.PromptBytes, d.PromptTokens)
		fmt.Fprintf(w, "  candidates in the prompt now: at most %d lines, %d bytes, about %d tokens per session (the entries most like it, with the start of their text)\n", d.CandidateLines, d.CandidateBytes, d.CandidateTokens)
		for _, e := range d.Examples {
			fmt.Fprintf(w, "  pair %.2f  #%d %q  ~  #%d %q\n", e.Score, e.A, e.TitleA, e.B, e.TitleB)
		}
		if r, ok := m.Release[d.Project]; ok {
			fmt.Fprintf(w, "  release rule, dry run: %d looked at, would release %d, hold back %d%s, would take back %d%s\n",
				r.Looked, r.Released, r.Total(r.Held), reasonList(r.Held), r.Total(r.Reverted), reasonList(r.Reverted))
		}
	}
}

func reasonList(m map[string]int) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	s := " ("
	for i, k := range keys {
		if i > 0 {
			s += ", "
		}
		s += fmt.Sprintf("%s %d", k, m[k])
	}
	return s + ")"
}
