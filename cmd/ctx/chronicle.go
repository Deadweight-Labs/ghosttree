package main

import (
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/config"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

const chronicleUsage = `usage: ctx chronicle [--project P] [--branch main] [--since 7d|2026-12-01] [--kind entry|chapter]
                     [--limit N] [--full] [--json]

The running, very short story of a repository: one entry for each merge into a followed
branch and a chapter now and then, newest first. --since takes a day, a time or a span back
(7d, 2w, 36h). --full adds the sentences and what stays open. --json prints the same
document as GET /api/projects/{p}/chronicle. For a feed, ask GET /api/projects/{p}/chronicle.atom.`

// cmdChronicle is ctx chronicle (REQ-836): the same entries as the API and the page.
func cmdChronicle(args []string, stdout io.Writer) int {
	args, jsonMode := removeBoolArg(args, "--json")
	args, full := removeBoolArg(args, "--full")
	fs := flag.NewFlagSet("chronicle", flag.ContinueOnError)
	fs.SetOutput(stdout)
	project := fs.String("project", "", "project (remote or unique short name); default: the current one")
	var p client.ChronicleParams
	fs.StringVar(&p.Branch, "branch", "", "only this branch, for example main or dev")
	fs.StringVar(&p.Since, "since", "", "a day, a time or a span back such as 7d")
	fs.StringVar(&p.Kind, "kind", "", "entry or chapter")
	fs.IntVar(&p.Limit, "limit", 0, "how many entries, newest first (default 30)")
	fs.Usage = func() { fmt.Fprintln(stdout, chronicleUsage) }
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		fmt.Fprintln(stdout, chronicleUsage)
		return 2
	}
	cfg, err := config.Load()
	if err != nil {
		return writeRequestCLIError(stdout, jsonMode, 1, err)
	}
	c := anchoredClient(cfg)
	remote, err := readProjectArg(c, cfg, *project)
	if err != nil {
		return writeRequestCLIError(stdout, jsonMode, 1, err)
	}
	out, err := c.Chronicle(remote, p)
	if err != nil || jsonMode {
		return writeRequestCLIResult(stdout, jsonMode, out, nil, err)
	}
	writeChronicle(stdout, out, full)
	return 0
}

func writeChronicle(stdout io.Writer, out client.ChronicleList, full bool) {
	if len(out.Entries) == 0 {
		fmt.Fprintln(stdout, "no entries")
		return
	}
	for _, e := range out.Entries {
		kind := "entry  "
		if e.Kind == store.ChronicleChapter {
			kind = "chapter"
		}
		mark := ""
		if e.Auto {
			mark = "  [automatic, unchecked]"
		}
		fmt.Fprintf(stdout, "%s  %-8s %s  %s%s\n", e.CreatedAt[:min(10, len(e.CreatedAt))], e.Branch, kind, e.Headline, mark)
		if len(e.Refs) > 0 {
			fmt.Fprintf(stdout, "    %s\n", strings.Join(e.Refs, ", "))
		}
		if full {
			if e.Body != "" {
				fmt.Fprintf(stdout, "    %s\n", e.Body)
			}
			for _, o := range e.OpenAfter {
				fmt.Fprintf(stdout, "    open: %s\n", o)
			}
		}
	}
}
