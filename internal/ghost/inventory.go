package ghost

import (
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/gitsafe"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// BuildInventory lists the tracked files of a checkout with their blobs, for the
// coverage (REQ-433). The blobs come from the index, so no file is read; only a
// file whose blob differs from the one a decision was made on costs a diff, to
// say how much it changed.
//
// decided maps a path to the blob its description, its exemption or its "nothing
// to say" was bound to; a path without an entry has nothing to drift from and
// carries -1.
func BuildInventory(repoRoot string, decided map[string]string, maxDiffs int, deadline time.Time) ([]store.GhostInventoryEntry, error) {
	out, err := gitsafe.Command("-C", repoRoot, "ls-files", "-s", "-z").Output()
	if err != nil {
		return nil, err
	}
	var entries []store.GhostInventoryEntry
	for _, rec := range strings.Split(string(out), "\x00") {
		// <mode> <blob> <stage>\t<path>
		meta, p, ok := strings.Cut(rec, "\t")
		if !ok || p == "" || len(p) > MaxPathLen || strings.HasPrefix(p, ".ghosttree/") {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) < 3 || fields[2] != "0" || fields[0] == "160000" { // unmerged, submodule
			continue
		}
		e := store.GhostInventoryEntry{Path: p, GitBlob: fields[1], Drift: -1}
		if old := decided[p]; old != "" {
			if old == e.GitBlob {
				e.Drift = 0
			} else if maxDiffs > 0 && time.Now().Before(deadline) {
				// The rest, once the budget is spent, stays -1: changed, extent unknown.
				maxDiffs--
				if changed, ok := ChangedLines(repoRoot, old, e.GitBlob); ok {
					if n := lineCountOf(repoRoot, e.GitBlob); n > 0 {
						e.Drift = min(100, changed*100/n)
					}
				}
			}
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// lineCountOf is the number of lines of a blob; 0 when it cannot be read.
func lineCountOf(repoRoot, blob string) int {
	out, err := gitsafe.Command("-C", repoRoot, "cat-file", "blob", blob).Output()
	if err != nil {
		return 0
	}
	n := strings.Count(string(out), "\n")
	if len(out) > 0 && out[len(out)-1] != '\n' {
		n++
	}
	return n
}
