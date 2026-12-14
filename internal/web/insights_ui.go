package web

import (
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// RepoHref ist die Adresse der Projektseite in der Oberfläche; der API-Server
// legt damit die Verweise der Kennzahlen an (server.WithRepoHref).
func RepoHref(remote string) string { return repoHref(remote) }

var insightKindKeys = map[string]string{
	"request": "insights.kind.request", "idea": "insights.kind.idea", "pain": "insights.kind.pain", "knowledge": "insights.kind.knowledge",
}

// insightsStat ist eine Zahl mit dem Verweis auf die Liste dahinter.
type insightsStat struct {
	Label, N, Href string
}

type insightsPulse struct {
	Title string
	Stats []insightsStat
}

type insightsChart struct {
	Title string
	// Key names the series in the heading: a colour dot and a word each.
	Key []insightsKey
	SVG template.HTML
}

type insightsKey struct{ Class, Label string }

type insightsRow struct {
	Label                  string
	Created, Done, Dropped insightsStat
}

type insightsFlow struct {
	Name, Runs, Failed, Cost, Href string
	// Budget is the count of runs a cap stopped, "" when none.
	Budget string
}

type insightsView struct {
	Base    string
	Buckets []issueStateTab
	Pulses  []insightsPulse
	Charts  []insightsChart
	Rows    []insightsRow
	Flows   []insightsFlow
	// Props is what became of the proposals of each workflow (REQ-847).
	Props []insightsProp
}

// insightsPage ist /ui/{org}/{repo}/insights: oben der Rückblick der letzten 7
// und 30 Tage, darunter der Verlauf je Woche oder Monat. Die Zahlen sind die der
// API (store.Insights); jede führt auf die Liste, die sie gezählt hat.
func (a *app) insightsPage(w http.ResponseWriter, r *http.Request) {
	l := a.langFor(r)
	view := repoFrom(r)
	project := view.Project
	pa := a.access(r)
	if _, stop := a.gateList(w, r, pa, project, store.ResRequest); stop {
		return
	}
	bucket := "week"
	if r.URL.Query().Get("bucket") == "month" {
		bucket = "month"
	}
	in, err := pa.Insights(store.InsightsFilter{Project: project, Bucket: bucket, Link: store.InsightLinker(view.Href, project)})
	if errors.Is(err, store.ErrAccessNotFound) || errors.Is(err, store.ErrAccessForbidden) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	base := view.Href + "/insights"
	v := &insightsView{Base: base}
	for _, b := range []struct{ key, label string }{{"week", "insights.bucket.week"}, {"month", "insights.bucket.month"}} {
		href := base
		if b.key == "month" {
			href = base + "?bucket=month"
		}
		v.Buckets = append(v.Buckets, issueStateTab{Icon: "clock", Label: b.label, Href: href, On: bucket == b.key})
	}
	for _, p := range in.Pulse {
		stats := []insightsStat{
			{l.msg("insights.done"), strconv.Itoa(p.Done.N), p.Done.Href},
			{l.msg("insights.new"), strconv.Itoa(p.New.N), p.New.Href},
		}
		// A source the viewer may not read is left out, not shown as zero.
		for _, o := range []struct {
			key string
			c   *store.Count
		}{{"insights.open_packages", p.OpenPackages}, {"insights.merged_prs", p.MergedPRs}, {"insights.agents", p.Agents}} {
			if o.c != nil {
				stats = append(stats, insightsStat{l.msg(o.key), strconv.Itoa(o.c.N), o.c.Href})
			}
		}
		v.Pulses = append(v.Pulses, insightsPulse{Title: l.msg("insights.pulse", p.Days), Stats: stats})
	}

	if pa.GateList(project, store.ResGhost, true) == nil {
		if p, ok := a.insightsCoverage(l, view); ok {
			v.Pulses = append(v.Pulses, p)
		}
	}

	cats := make([]string, len(in.Buckets))
	for i, b := range in.Buckets {
		cats[i] = l.date(parseDay(b.Start), false)
	}
	titleOf := func(b store.InsightBucket, what string, n string) string {
		if b.Start == b.End {
			return b.Start + ": " + n + " " + what
		}
		return b.Start + " – " + b.End + ": " + n + " " + what
	}
	count := func(f func(store.InsightBucket) store.Count) []float64 {
		out := make([]float64, len(in.Buckets))
		for i, b := range in.Buckets {
			out[i] = float64(f(b).N)
		}
		return out
	}
	hrefs := func(f func(store.InsightBucket) string) []string {
		out := make([]string, len(in.Buckets))
		for i, b := range in.Buckets {
			out[i] = f(b)
		}
		return out
	}
	tips := func(what string, f func(store.InsightBucket) string) []string {
		out := make([]string, len(in.Buckets))
		for i, b := range in.Buckets {
			out[i] = titleOf(b, what, f(b))
		}
		return out
	}
	itoa := func(n int) string { return strconv.Itoa(n) }

	newTxt, doneTxt := l.msg("insights.new"), l.msg("insights.done")
	v.Charts = append(v.Charts, insightsChart{Title: l.msg("insights.chart.flow"), Key: []insightsKey{{"new", newTxt}, {"done", doneTxt}}, SVG: barChart(l.msg("insights.chart.flow"), cats, []barSeries{
		{Class: "new", Vals: count(func(b store.InsightBucket) store.Count { return b.Created["request"] }),
			Hrefs: hrefs(func(b store.InsightBucket) string { return b.Created["request"].Href }),
			Tips:  tips(newTxt, func(b store.InsightBucket) string { return itoa(b.Created["request"].N) })},
		{Class: "done", Vals: count(func(b store.InsightBucket) store.Count { return b.Done["request"] }),
			Hrefs: hrefs(func(b store.InsightBucket) string { return b.Done["request"].Href }),
			Tips:  tips(doneTxt, func(b store.InsightBucket) string { return itoa(b.Done["request"].N) })},
	}, nil, func(f float64) string { return fmt.Sprintf("%.0f", f) })})

	lead := make([]float64, len(in.Buckets))
	p90 := make([]float64, len(in.Buckets))
	for i, b := range in.Buckets {
		lead[i], p90[i] = b.LeadTime.MedianHours/24, b.LeadTime.P90Hours/24
	}
	days := func(f float64) string { return strconv.FormatFloat(math.Round(f*10)/10, 'f', -1, 64) }
	v.Charts = append(v.Charts, insightsChart{Title: l.msg("insights.chart.lead"), Key: []insightsKey{{"lead", l.msg("insights.median")}, {"p90", "p90"}}, SVG: barChart(l.msg("insights.chart.lead"), cats, []barSeries{
		{Class: "lead", Vals: lead, Hrefs: hrefs(func(b store.InsightBucket) string { return b.LeadTime.Href }),
			Tips: tips(l.msg("insights.days_median"), func(b store.InsightBucket) string { return days(b.LeadTime.MedianHours / 24) })},
	}, p90, days)})

	v.Charts = append(v.Charts, insightsChart{Title: l.msg("insights.chart.open"), SVG: barChart(l.msg("insights.chart.open"), cats, []barSeries{
		{Class: "open", Vals: count(func(b store.InsightBucket) store.Count { return b.Open }),
			Hrefs: hrefs(func(b store.InsightBucket) string { return b.Open.Href }),
			Tips:  tips(l.msg("insights.open"), func(b store.InsightBucket) string { return itoa(b.Open.N) })},
	}, nil, func(f float64) string { return fmt.Sprintf("%.0f", f) })})

	if in.Total.Workflow != nil && in.Total.Workflow.Runs.N > 0 {
		cost := make([]float64, len(in.Buckets))
		for i, b := range in.Buckets {
			if b.Workflow != nil {
				cost[i] = b.Workflow.CostUSD
			}
		}
		v.Charts = append(v.Charts, insightsChart{Title: l.msg("insights.chart.cost"), SVG: barChart(l.msg("insights.chart.cost"), cats, []barSeries{
			{Class: "cost", Vals: cost, Hrefs: hrefs(func(b store.InsightBucket) string { return b.Workflow.Runs.Href }),
				Tips: tips("$", func(b store.InsightBucket) string {
					return fmt.Sprintf("%.2f · %s", b.Workflow.CostUSD, l.msg("insights.runs", b.Workflow.Runs.N))
				})},
		}, nil, func(f float64) string { return "$" + strconv.FormatFloat(math.Round(f*100)/100, 'f', -1, 64) })})
	}

	if in.Total.Workflow != nil && in.Total.Workflow.Wishes.Wishes > 0 {
		captured := make([]float64, len(in.Buckets))
		fresh := make([]float64, len(in.Buckets))
		for i, b := range in.Buckets {
			if b.Workflow != nil {
				captured[i] = float64(b.Workflow.Wishes.Captured + b.Workflow.Wishes.Partial + b.Workflow.Wishes.Done)
				fresh[i] = float64(b.Workflow.Wishes.New)
			}
		}
		whole := func(f float64) string { return fmt.Sprintf("%.0f", f) }
		v.Charts = append(v.Charts, insightsChart{Title: l.msg("insights.chart.wishes"), Key: []insightsKey{{"lead", l.msg("insights.wishes.captured")}, {"open", l.msg("insights.wishes.new")}},
			SVG: barChart(l.msg("insights.chart.wishes"), cats, []barSeries{
				{Class: "lead", Vals: captured, Tips: tips(l.msg("insights.wishes.captured"), func(b store.InsightBucket) string {
					return itoa(b.Workflow.Wishes.Captured + b.Workflow.Wishes.Partial + b.Workflow.Wishes.Done)
				})},
				{Class: "open", Vals: fresh, Tips: tips(l.msg("insights.wishes.new"), func(b store.InsightBucket) string { return itoa(b.Workflow.Wishes.New) })},
			}, nil, whole)})
	}

	for _, kind := range store.InsightKinds {
		if _, shown := in.Total.Created[kind]; !shown {
			continue
		}
		st := func(label string, c store.Count) insightsStat { return insightsStat{label, itoa(c.N), c.Href} }
		row := insightsRow{
			Label:   l.msg(insightKindKeys[kind]),
			Created: st(newTxt, in.Total.Created[kind]),
			Done:    st(doneTxt, in.Total.Done[kind]),
			Dropped: st(l.msg("insights.dropped"), in.Total.Dropped[kind]),
		}
		// Knowledge is never done, only taken out of use: no "0 done" cell.
		if kind == "knowledge" {
			row.Done = insightsStat{}
		}
		v.Rows = append(v.Rows, row)
	}
	var byFlow []store.WorkflowCell
	if in.Total.Workflow != nil {
		byFlow = in.Total.Workflow.By
	}
	for _, f := range byFlow {
		v.Flows = append(v.Flows, insightsFlow{Name: f.Workflow, Runs: itoa(f.Runs), Failed: itoa(f.Failed), Budget: insightsBudget(l, f.Budget), Cost: fmt.Sprintf("$%.2f", f.CostUSD), Href: f.Href})
	}
	if pa.CanSeeWorkflows(project) {
		v.Props = a.insightsProposals(l, project, time.Now().UTC())
	}
	a.renderBrowser(w, r, "insights", pageData{Title: l.msg("repo.tab.insights"), Project: project, InsightsV: v})
}

// insightsProp is what became of the proposals of one workflow: accepted,
// rejected and unread, the rate and the cost per accepted one. Below the
// minimum of runs with a verdict it holds no numbers, only how far it is.
type insightsProp struct {
	Name, Href                 string
	Enough                     bool
	Accepted, Rejected, Unread string
	Rate, Cost, Parked, Wait   string
	LowHref                    string
}

// insightsPropWindow is how far back the figures of proposals reach.
const insightsPropWindow = 90 * 24 * time.Hour

func (a *app) insightsProposals(l lang, project string, now time.Time) []insightsProp {
	stats, err := a.store.WorkflowProposalStats([]string{project}, now.Add(-insightsPropWindow).Format(time.RFC3339))
	if err != nil {
		return nil
	}
	var out []insightsProp
	for _, s := range stats {
		p := insightsProp{Name: s.Workflow, Enough: s.Enough()}
		if !strings.Contains(s.Workflow, "/") {
			p.Href = workflowHref(project, s.Workflow)
		}
		if !p.Enough {
			p.Wait = l.msg("insights.props.too_few", store.ProposalMinJudgedRuns) + " · " + l.msg("insights.props.so_far", s.JudgedRuns)
			out = append(out, p)
			continue
		}
		p.Accepted, p.Rejected, p.Unread = strconv.Itoa(s.Accepted), strconv.Itoa(s.Rejected), strconv.Itoa(s.Unread)
		p.Rate = fmt.Sprintf("%d %%", int(math.Round(s.Rate()*100)))
		if s.Accepted > 0 {
			p.Cost = wfCost(l, s.CostPerAccepted())
		}
		if s.Parked > 0 {
			p.Parked = l.msg("insights.props.parked", s.Parked)
		}
		if s.Low() && p.Href != "" {
			p.LowHref = p.Href
		}
		out = append(out, p)
	}
	return out
}

func parseDay(s string) time.Time {
	t, _ := time.Parse("2006-01-02", s)
	return t
}

// barSeries ist eine Reihe Säulen; Hrefs und Tips tragen je Säule den Verweis
// auf die Liste und den Hinweistext.
type barSeries struct {
	Class       string
	Vals        []float64
	Hrefs, Tips []string
}

// niceMax rundet den größten Wert auf 1, 2, 5 mal eine Zehnerpotenz.
func niceMax(v float64) float64 {
	if v <= 0 {
		return 1
	}
	exp := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 2, 5, 10} {
		if v <= m*exp {
			return m * exp
		}
	}
	return 10 * exp
}

// barChart zeichnet Säulen als Inline-SVG: je Kategorie eine Gruppe, je Reihe
// eine Säule, die auf ihre Liste führt. marks sind optionale Striche je
// Kategorie (das p90 der Durchlaufzeit). Farben und Schrift kommen aus den
// Tokens über Klassen (ui-insights.css); die viewBox ist so gewählt, dass die
// Schrift bei 360 px Breite noch rund 10 px hat.
func barChart(label string, cats []string, series []barSeries, marks []float64, format func(float64) string) template.HTML {
	const (
		W, H                     = 480.0, 190.0
		left, right, top, bottom = 40.0, 6.0, 10.0, 26.0
	)
	n := len(cats)
	if n == 0 {
		return ""
	}
	maxV := 0.0
	for _, s := range series {
		for _, v := range s.Vals {
			maxV = math.Max(maxV, v)
		}
	}
	for _, v := range marks {
		maxV = math.Max(maxV, v)
	}
	maxV = niceMax(maxV)
	pw, ph := W-left-right, H-top-bottom
	yOf := func(v float64) float64 { return top + ph - ph*v/maxV }
	esc := template.HTMLEscapeString
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="ins-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="%s" focusable="false">`, W, H, esc(label))
	for _, g := range []float64{0, maxV / 2, maxV} {
		y := yOf(g)
		fmt.Fprintf(&b, `<line class="ins-grid" x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f"/><text class="ins-ylab" x="%.1f" y="%.1f" text-anchor="end">%s</text>`,
			left, W-right, y, y, left-5, y+4, esc(format(g)))
	}
	slot := pw / float64(n)
	group := slot * 0.74
	bw := group / float64(len(series))
	step := int(math.Ceil(float64(n) / 6))
	for i := 0; i < n; i++ {
		x0 := left + slot*float64(i) + (slot-group)/2
		for si, s := range series {
			v := s.Vals[i]
			if v <= 0 {
				continue
			}
			y := yOf(v)
			h := math.Max(top+ph-y, 1.5)
			rect := fmt.Sprintf(`<rect class="ins-bar %s" x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="1.5"><title>%s</title></rect>`,
				s.Class, x0+bw*float64(si), top+ph-h, math.Max(bw-1, 1), h, esc(s.Tips[i]))
			if s.Hrefs[i] != "" {
				rect = `<a href="` + esc(s.Hrefs[i]) + `">` + rect + `</a>`
			}
			b.WriteString(rect)
		}
		if marks != nil && marks[i] > 0 {
			y := yOf(marks[i])
			fmt.Fprintf(&b, `<line class="ins-mark" x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f"/>`, x0, x0+group, y, y)
		}
		if (n-1-i)%step == 0 {
			fmt.Fprintf(&b, `<text class="ins-xlab" x="%.1f" y="%.1f" text-anchor="middle">%s</text>`, x0+group/2, H-8, esc(cats[i]))
		}
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// insightsBudget words the runs a cap stopped; "" when there is none.
func insightsBudget(l lang, n int) string {
	if n <= 0 {
		return ""
	}
	return l.msg("insights.budget", n)
}
