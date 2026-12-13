package main

import (
	"flag"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/config"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

const insightsUsage = `usage: ctx insights [--project P] [--from YYYY-MM-DD] [--to YYYY-MM-DD] [--bucket week|month]
                    [--branch B] [--package N] [--feature N] [--label L] [--json]

Counts from the stock, no model call: created, done and dropped per kind,
lead time (median and p90), open requests, met criteria and workflow runs with
their cost, per week or month. --json prints the same document as
GET /api/projects/{p}/insights, with a link on every number.`

// cmdInsights ist ctx insights (REQ-835): dieselben Zahlen wie die API.
func cmdInsights(args []string, stdout io.Writer) int {
	args, jsonMode := removeBoolArg(args, "--json")
	fs := flag.NewFlagSet("insights", flag.ContinueOnError)
	fs.SetOutput(stdout)
	project := fs.String("project", "", "project (remote or unique short name); default: the current one")
	var p client.InsightsParams
	fs.StringVar(&p.From, "from", "", "first day, default: twelve buckets back")
	fs.StringVar(&p.To, "to", "", "last day, default: today")
	fs.StringVar(&p.Bucket, "bucket", "", "week (default) or month")
	fs.StringVar(&p.Branch, "branch", "", "only objects on this branch")
	fs.StringVar(&p.Label, "label", "", "only objects with this label")
	fs.Int64Var(&p.Package, "package", 0, "only requests of this work package")
	fs.Int64Var(&p.Feature, "feature", 0, "only objects that touch this feature")
	fs.Usage = func() { fmt.Fprintln(stdout, insightsUsage) }
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		fmt.Fprintln(stdout, insightsUsage)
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
	out, err := c.Insights(remote, p)
	if err != nil || jsonMode {
		return writeRequestCLIResult(stdout, jsonMode, out, nil, err)
	}
	writeInsightsTable(stdout, out)
	return 0
}

func writeInsightsTable(stdout io.Writer, in store.Insights) {
	fmt.Fprintf(stdout, "%s  %s .. %s per %s\n\n", in.Project, in.From, in.To, in.Bucket)
	for _, pl := range in.Pulse {
		fmt.Fprintf(stdout, "last %2d days: %s\n", pl.Days, pl.Summary())
	}
	fmt.Fprintln(stdout)
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "from\tcreated\tdone\tdropped\tmedian h\tp90 h\topen\tcriteria\truns\tcost $")
	row := func(b store.InsightBucket) {
		sum := func(m map[string]store.Count) int {
			n := 0
			for _, c := range m {
				n += c.N
			}
			return n
		}
		runs, cost, _ := b.WorkflowRuns()
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%.1f\t%.1f\t%d\t%d\t%d\t%.2f\n", b.Start, sum(b.Created), sum(b.Done), sum(b.Dropped),
			b.LeadTime.MedianHours, b.LeadTime.P90Hours, b.Open.N, b.Criteria["met"].N, runs, cost)
	}
	for _, b := range in.Buckets {
		row(b)
	}
	tw.Flush()
	if in.Total.Workflow != nil && len(in.Total.Workflow.By) > 0 {
		fmt.Fprintln(stdout, "\nworkflows:")
		for _, w := range in.Total.Workflow.By {
			fmt.Fprintf(stdout, "  %-28s %4d runs  %3d failed  $%.2f\n", w.Workflow, w.Runs, w.Failed, w.CostUSD)
		}
	}
	if in.Total.Workflow != nil && in.Total.Workflow.Wishes.Wishes > 0 {
		w := in.Total.Workflow.Wishes
		fmt.Fprintf(stdout, "\nwishes judged by the intake: %d (captured %d, partly %d, done %d, new %d)\n", w.Wishes, w.Captured, w.Partial, w.Done, w.New)
	}
	fmt.Fprintln(stdout, "\nper kind (whole period):")
	for _, k := range store.InsightKinds {
		if _, shown := in.Total.Created[k]; !shown {
			continue
		}
		fmt.Fprintf(stdout, "  %-10s created %d, done %d, dropped %d\n", k, in.Total.Created[k].N, in.Total.Done[k].N, in.Total.Dropped[k].N)
	}
}
