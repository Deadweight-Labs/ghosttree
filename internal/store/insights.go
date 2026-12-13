package store

import (
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	"github.com/Deadweight-Labs/ghosttree/internal/pain"
)

// insightResource ist das Recht, mit dem der Betrachter die Art lesen darf.
var insightResource = map[string]Resource{"request": ResRequest, "idea": ResIdea, "pain": ResPain, "knowledge": ResKnowledge}

// Kennzahlen eines Projekts (REQ-835): angelegt, erledigt, verworfen,
// Durchlaufzeit, offener Bestand, belegte Kriterien und Workflow-Läufe je
// Woche oder Monat. Alles wird aus dem Bestand gezählt, ohne Modellaufruf. Jede
// Zahl trägt die Suchzeile, die genau die gezählten Objekte listet, und über
// InsightsFilter.Link einen Verweis darauf.

// InsightKinds sind die Arten, die angelegt, erledigt und verworfen werden
// können, in fester Reihenfolge.
var InsightKinds = []string{"request", "idea", "pain", "knowledge"}

const insightMaxBuckets = 120

// droppedStates sind die Zustände, die in der Suchzeile "verworfen" heißen. is:closed
// taugt dafür nicht: es meint "nicht offen" und schlösse das Erledigte ein.
var droppedStates = map[string]string{"request": "dropped", "idea": "dismissed", "pain": "accepted,obsolete"}

// InsightsFilter ist die Abfrage. From und To sind Tage (UTC), beide
// einschließlich; leer heißt: die letzten zwölf Wochen oder Monate bis heute.
type InsightsFilter struct {
	Project  string
	From, To time.Time
	Bucket   string // week (Vorgabe) oder month
	Branch   string
	Package  int64
	Feature  int64
	Label    string
	// Link macht aus Art und Suchzeile einen Verweis auf die Liste. Art ist eine
	// Objektart (request, idea, pain, knowledge, criterion) oder ein Reiter
	// (packages, pulls, sessions, workflows). Ohne Link bleibt Href leer.
	Link func(kind, query string) string `json:"-"`
	// access begrenzt auf das, was der Betrachter lesen darf (ProjectAccess.Insights).
	access *ProjectAccess
	// Now ersetzt die Uhr in Tests.
	Now time.Time `json:"-"`
}

// InsightsError ist ein Fehler der Anfrage, kein Fehler des Speichers.
type InsightsError struct{ Msg string }

func (e *InsightsError) Error() string { return e.Msg }

// Count ist eine Zahl mit der Suchzeile und dem Verweis auf die Liste dahinter.
type Count struct {
	N     int    `json:"n"`
	Query string `json:"query,omitempty"`
	Href  string `json:"href,omitempty"`
}

// LeadTime ist die Durchlaufzeit der in der Spanne erledigten Requests, vom
// Anlegen bis zum Erledigen, in Stunden.
type LeadTime struct {
	N           int     `json:"n"`
	MedianHours float64 `json:"median_hours"`
	P90Hours    float64 `json:"p90_hours"`
	Query       string  `json:"query,omitempty"`
	Href        string  `json:"href,omitempty"`
}

// WorkflowCell sind die Läufe und Kosten eines Bausteins in einer Spanne.
type WorkflowCell struct {
	Workflow string `json:"workflow"`
	Runs     int    `json:"runs"`
	Failed   int    `json:"failed"`
	// Budget counts the runs a cap stopped (also counted in Failed): a run that
	// ends there is a warning, not silence (REQ-846).
	Budget  int     `json:"budget,omitempty"`
	CostUSD float64 `json:"cost_usd"`
	Href    string  `json:"href,omitempty"`
}

// WorkflowSpan fasst die Workflow-Läufe einer Spanne zusammen.
type WorkflowSpan struct {
	Runs    Count          `json:"runs"`
	CostUSD float64        `json:"cost_usd"`
	By      []WorkflowCell `json:"by_workflow"`
	// Wishes is the tally of the intake runs (REQ-833): what people typed and
	// how each wish was judged. Real runs only, never a dry run.
	Wishes WishTally `json:"wishes"`
}

// WishTally sums the balances of intake runs: wishes found, and of them
// captured already, partly captured, done, and new.
type WishTally struct {
	Wishes   int `json:"wishes"`
	Captured int `json:"captured"`
	Partial  int `json:"partial"`
	Done     int `json:"done"`
	New      int `json:"new"`
}

// InsightBucket ist eine Spanne (Woche, Monat oder der ganze Zeitraum). Start
// und End sind Tage, beide einschließlich, auf den Zeitraum beschnitten.
type InsightBucket struct {
	Start    string           `json:"start"`
	End      string           `json:"end"`
	Created  map[string]Count `json:"created"`
	Done     map[string]Count `json:"done"`
	Dropped  map[string]Count `json:"dropped"`
	LeadTime LeadTime         `json:"lead_time"`
	Open     Count            `json:"open"`
	Criteria map[string]Count `json:"criteria"`
	Workflow *WorkflowSpan    `json:"workflows,omitempty"`
}

// Pulse ist der Rückblick der letzten Tage ab jetzt.
type Pulse struct {
	Days int   `json:"days"`
	Done Count `json:"done"`
	New  Count `json:"new"`
	// OpenPackages, MergedPRs und Agents fehlen, wenn der Betrachter die Quelle nicht lesen darf.
	OpenPackages *Count `json:"open_packages,omitempty"`
	MergedPRs    *Count `json:"merged_prs,omitempty"`
	Agents       *Count `json:"active_agents,omitempty"`
}

// Insights ist die Antwort.
type Insights struct {
	Project string          `json:"project"`
	From    string          `json:"from"`
	To      string          `json:"to"`
	Bucket  string          `json:"bucket"`
	Filters map[string]any  `json:"filters,omitempty"`
	Buckets []InsightBucket `json:"buckets"`
	Total   InsightBucket   `json:"total"`
	Pulse   []Pulse         `json:"pulse"`
}

type insightItem struct {
	id                     int64
	created, done, dropped time.Time
	// Angaben für den Lesefilter.
	person, heldBy, branch, machine, confidence, origin, sessionRef string
	author                                                          int64
}

func parseStamp(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func dayOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func bucketStart(t time.Time, bucket string) time.Time {
	d := dayOf(t)
	if bucket == "month" {
		return time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
}

func bucketNext(t time.Time, bucket string) time.Time {
	if bucket == "month" {
		return t.AddDate(0, 1, 0)
	}
	return t.AddDate(0, 0, 7)
}

func within(t, from, to time.Time) bool { return !t.IsZero() && !t.Before(from) && t.Before(to) }

// Insights zählt die Kennzahlen eines Projekts so, wie der Betrachter sie lesen
// darf: Requests, Ideen, Pains und Wissen nach demselben Lesefilter wie die
// Suche (die verlinkte Liste zeigt genau die gezählten Objekte), Workflow-Läufe,
// Pakete, PRs und Agenten nur mit dem Leserecht der jeweiligen Quelle. Eine
// Quelle ohne Recht fehlt in der Antwort, sie steht nicht als Null da.
func (a *ProjectAccess) Insights(f InsightsFilter) (Insights, error) {
	if err := a.Check(f.Project, ResRequest, ActRead, Object{}); err != nil {
		return Insights{}, err
	}
	f.access = a
	return a.st.insights(f)
}

// insights zählt ohne Rechtefilter und ist nur für Aufrufer da, die ihn
// selbst gesetzt haben.
func (s *Store) insights(f InsightsFilter) (Insights, error) {
	if s.reader != nil {
		return s.reader.insights(f)
	}
	var out Insights
	if f.Bucket == "" {
		f.Bucket = "week"
	}
	if f.Bucket != "week" && f.Bucket != "month" {
		return out, &InsightsError{"bucket is week or month"}
	}
	now := f.Now
	if now.IsZero() {
		now = time.Now()
	}
	now = now.UTC()
	to := dayOf(f.To)
	if f.To.IsZero() {
		to = dayOf(now)
	}
	from := dayOf(f.From)
	if f.From.IsZero() {
		from = bucketStart(to, f.Bucket)
		for i := 0; i < 11; i++ {
			if f.Bucket == "month" {
				from = from.AddDate(0, -1, 0)
			} else {
				from = from.AddDate(0, 0, -7)
			}
		}
	}
	if from.After(to) {
		return out, &InsightsError{"from is after to"}
	}
	end := to.AddDate(0, 0, 1)

	var spans [][2]time.Time
	for b := bucketStart(from, f.Bucket); b.Before(end); b = bucketNext(b, f.Bucket) {
		lo, hi := b, bucketNext(b, f.Bucket)
		if lo.Before(from) {
			lo = from
		}
		if hi.After(end) {
			hi = end
		}
		spans = append(spans, [2]time.Time{lo, hi})
		if len(spans) > insightMaxBuckets {
			return out, &InsightsError{fmt.Sprintf("more than %d buckets: narrow from and to or use bucket=month", insightMaxBuckets)}
		}
	}

	data, err := s.loadInsightData(f)
	if err != nil {
		return out, err
	}
	out = Insights{Project: f.Project, From: from.Format("2006-01-02"), To: to.Format("2006-01-02"), Bucket: f.Bucket, Filters: insightFilterEcho(f)}
	for _, sp := range spans {
		out.Buckets = append(out.Buckets, data.bucket(f, sp[0], sp[1]))
	}
	out.Total = data.bucket(f, from, end)
	for _, days := range []int{7, 30} {
		p, err := s.insightPulse(f, data, now, days)
		if err != nil {
			return out, err
		}
		out.Pulse = append(out.Pulse, p)
	}
	return out, nil
}

func insightFilterEcho(f InsightsFilter) map[string]any {
	m := map[string]any{}
	if f.Branch != "" {
		m["branch"] = f.Branch
	}
	if f.Package > 0 {
		m["package"] = f.Package
	}
	if f.Feature > 0 {
		m["feature"] = f.Feature
	}
	if f.Label != "" {
		m["label"] = f.Label
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

type insightData struct {
	byKind map[string]struct{ created, done, dropped []time.Time }
	// kinds sind die Arten, die der Betrachter lesen darf; workflows, ob er die Läufe lesen darf.
	kinds     map[string]bool
	workflows bool
	requests  []insightItem
	criteria  []struct{ met, waived time.Time }
	runs      []insightRun
	filtering bool
}

type insightRun struct {
	workflow string
	failed   bool
	budget   bool
	cost     float64
	at       time.Time
	wishes   WishTally
}

// loadInsightData liest die Zeitpunkte aller Objekte des Projekts, die den
// Filtern genügen. Branch, Paket, Feature und Label gelten wie in der Suche
// (ObjectFacts), damit Zahl und Verweis dieselben Objekte meinen. Workflow-Läufe
// kennen diese Achsen nicht und werden nie gefiltert.
func (s *Store) loadInsightData(f InsightsFilter) (*insightData, error) {
	d := &insightData{byKind: map[string]struct{ created, done, dropped []time.Time }{}, kinds: map[string]bool{}}
	d.filtering = f.Branch != "" || f.Package > 0 || f.Feature > 0 || f.Label != ""
	visible := func(kind string, it insightItem) bool {
		a := f.access
		if a == nil {
			return true
		}
		switch kind {
		case "request":
			ref := ObjectRef{ID: it.id, Project: f.Project, Person: it.person, HeldBy: it.heldBy}
			obj, ok := a.RequestObject(ref)
			return ok && a.Check(f.Project, ResRequest, ActRead, obj) == nil
		case "idea":
			return a.CanSeeIdea(idea.Idea{ID: it.id, Project: f.Project, AuthorID: it.author})
		case "pain":
			return a.CanSeePain(pain.Pain{ID: it.id, Project: f.Project, AuthorID: it.author})
		}
		k := Knowledge{ID: it.id, Person: it.person, Confidence: it.confidence, Origin: it.origin, SessionRef: it.sessionRef}
		k.Scope.Project, k.Scope.Branch, k.Scope.Machine = f.Project, it.branch, it.machine
		return a.CanSeeKnowledge(k)
	}
	keep := func(kind string, items []insightItem) (map[int64]bool, error) {
		if !d.filtering {
			return nil, nil
		}
		ids := make([]int64, len(items))
		for i, it := range items {
			ids[i] = it.id
		}
		facts, err := s.ObjectFacts(kind, ids)
		if err != nil {
			return nil, err
		}
		ok := map[int64]bool{}
		for id, of := range facts {
			// The search compares against what the viewer may see of the object, not the truth.
			if f.access != nil {
				of = f.access.FactsView(f.Project, of)
			}
			if f.Branch != "" && !hasString(of.Branches, f.Branch) {
				continue
			}
			if f.Package > 0 && !hasInt(of.Packages, f.Package) {
				continue
			}
			if f.Feature > 0 && !hasInt(of.Features, f.Feature) {
				continue
			}
			if f.Label != "" && !hasString(lowerStrings(of.Labels), strings.ToLower(f.Label)) {
				continue
			}
			ok[id] = true
		}
		return ok, nil
	}
	load := func(kind, q string, scan func(rows interface{ Scan(...any) error }) (insightItem, error)) error {
		rows, err := s.db.Query(q, f.Project)
		if err != nil {
			return err
		}
		var items []insightItem
		for rows.Next() {
			it, err := scan(rows)
			if err != nil {
				rows.Close()
				return err
			}
			items = append(items, it)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if f.access != nil {
			if res := insightResource[kind]; f.access.Check(f.Project, res, ActRead, Object{}) != nil {
				return nil
			}
			shown := items[:0]
			for _, it := range items {
				if visible(kind, it) {
					shown = append(shown, it)
				}
			}
			items = shown
		}
		d.kinds[kind] = true
		ok, err := keep(kind, items)
		if err != nil {
			return err
		}
		var agg struct{ created, done, dropped []time.Time }
		for _, it := range items {
			if ok != nil && !ok[it.id] {
				continue
			}
			agg.created = append(agg.created, it.created)
			if !it.done.IsZero() {
				agg.done = append(agg.done, it.done)
			}
			if !it.dropped.IsZero() {
				agg.dropped = append(agg.dropped, it.dropped)
			}
			if kind == "request" {
				d.requests = append(d.requests, it)
			}
		}
		d.byKind[kind] = agg
		return nil
	}
	scan := func(extra func(it *insightItem) []any) func(rows interface{ Scan(...any) error }) (insightItem, error) {
		return func(rows interface{ Scan(...any) error }) (insightItem, error) {
			var it insightItem
			var created, done, dropped string
			dest := []any{&it.id, &created, &done, &dropped}
			if extra != nil {
				dest = append(dest, extra(&it)...)
			}
			if err := rows.Scan(dest...); err != nil {
				return insightItem{}, err
			}
			it.created, it.done, it.dropped = parseStamp(created), parseStamp(done), parseStamp(dropped)
			return it, nil
		}
	}
	scanReq := scan(func(it *insightItem) []any { return []any{&it.person, &it.heldBy} })
	scanAuthor := scan(func(it *insightItem) []any { return []any{&it.author} })
	scanKnow := scan(func(it *insightItem) []any {
		return []any{&it.branch, &it.machine, &it.confidence, &it.person, &it.origin, &it.sessionRef}
	})
	// Ideen, Pains und Wissen halten den Abschluss nur in updated_at fest; die
	// Suchzeile closed: liest denselben Wert.
	if err := load("request", `SELECT id,created_at,CASE WHEN state='done' THEN done_at ELSE '' END,CASE WHEN state='dropped' THEN dropped_at ELSE '' END,person,CASE WHEN origin='distilled' AND person='' THEN session_ref ELSE '' END FROM requests WHERE project=?`, scanReq); err != nil {
		return nil, err
	}
	if err := load("idea", `SELECT id,created_at,CASE WHEN state='accepted' THEN updated_at ELSE '' END,CASE WHEN state='dismissed' THEN updated_at ELSE '' END,COALESCE((SELECT a.account_id FROM idea_authors a WHERE a.idea_id=ideas.id),0) FROM ideas WHERE project=?`, scanAuthor); err != nil {
		return nil, err
	}
	if err := load("pain", `SELECT id,created_at,CASE WHEN state='resolved' THEN updated_at ELSE '' END,CASE WHEN state IN ('accepted','obsolete') THEN updated_at ELSE '' END,COALESCE((SELECT a.account_id FROM pain_authors a WHERE a.pain_id=pains.id),0) FROM pains WHERE project=?`, scanAuthor); err != nil {
		return nil, err
	}
	if err := load("knowledge", `SELECT id,created_at,'',CASE WHEN status IN ('superseded','deprecated','archived') THEN updated_at ELSE '' END,branch,machine,confidence,person,origin,session_ref FROM knowledge WHERE project=? AND confidence IN ('trusted','verified')`, scanKnow); err != nil {
		return nil, err
	}

	var allowed map[int64]bool
	if d.filtering || f.access != nil {
		allowed = map[int64]bool{}
		for _, it := range d.requests {
			allowed[it.id] = true
		}
	}
	crows, err := s.db.Query(`SELECT c.request_id,c.met_at,c.waived_at FROM request_criteria c JOIN requests r ON r.id=c.request_id WHERE r.project=? AND c.state IN ('met','waived')`, f.Project)
	if err != nil {
		return nil, err
	}
	for crows.Next() {
		var rid int64
		var met, waived string
		if err := crows.Scan(&rid, &met, &waived); err != nil {
			crows.Close()
			return nil, err
		}
		if allowed != nil && !allowed[rid] {
			continue
		}
		d.criteria = append(d.criteria, struct{ met, waived time.Time }{parseStamp(met), parseStamp(waived)})
	}
	if err := crows.Err(); err != nil {
		crows.Close()
		return nil, err
	}
	crows.Close()

	d.workflows = f.access == nil || f.access.CanSeeWorkflows(f.Project)
	if !d.workflows {
		return d, nil
	}
	rrows, err := s.db.Query(`SELECT r.workflow,r.state,r.cost_usd,r.created_at,COALESCE(b.w,0),COALESCE(b.c,0),COALESCE(b.p,0),COALESCE(b.d,0),COALESCE(b.n,0)
		FROM workflow_runs r LEFT JOIN (SELECT run_id, SUM(wishes) w, SUM(captured) c, SUM(partial) p, SUM(done) d, SUM(new_idea+new_pain+new_request+new_criterion) n
			FROM workflow_run_balances WHERE owner=0 GROUP BY run_id) b ON b.run_id=r.id AND r.dry_run=0
		WHERE r.project=?`, f.Project)
	if err != nil {
		return nil, err
	}
	defer rrows.Close()
	for rrows.Next() {
		var r insightRun
		var state, at string
		if err := rrows.Scan(&r.workflow, &state, &r.cost, &at, &r.wishes.Wishes, &r.wishes.Captured, &r.wishes.Partial, &r.wishes.Done, &r.wishes.New); err != nil {
			return nil, err
		}
		r.failed = state == "failed" || state == "budget"
		r.budget = state == "budget"
		r.at = parseStamp(at)
		d.runs = append(d.runs, r)
	}
	return d, rrows.Err()
}

func hasInt(s []int64, v int64) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func lowerStrings(s []string) []string {
	out := make([]string, len(s))
	for i, v := range s {
		out[i] = strings.ToLower(v)
	}
	return out
}

func quoteQualifier(v string) string {
	if strings.ContainsAny(v, " \t:\"") {
		return `"` + strings.ReplaceAll(v, `"`, "") + `"`
	}
	return v
}

// insightFilterTerms hängt die Filter an eine Suchzeile.
func insightFilterTerms(f InsightsFilter) string {
	var b strings.Builder
	if f.Branch != "" {
		b.WriteString(" branch:" + quoteQualifier(f.Branch))
	}
	if f.Package > 0 {
		b.WriteString(" package:" + strconv.FormatInt(f.Package, 10))
	}
	if f.Feature > 0 {
		b.WriteString(" feature:" + strconv.FormatInt(f.Feature, 10))
	}
	if f.Label != "" {
		b.WriteString(" label:" + quoteQualifier(f.Label))
	}
	return b.String()
}

func (d *insightData) bucket(f InsightsFilter, lo, hi time.Time) InsightBucket {
	last := hi.AddDate(0, 0, -1)
	day := func(t time.Time) string { return t.Format("2006-01-02") }
	rng := day(lo) + ".." + day(last)
	b := InsightBucket{
		Start: day(lo), End: day(last),
		Created: map[string]Count{}, Done: map[string]Count{}, Dropped: map[string]Count{}, Criteria: map[string]Count{},
	}
	terms := insightFilterTerms(f)
	count := func(kind string, n int, q string) Count {
		c := Count{N: n, Query: q}
		if f.Link != nil && q != "" {
			c.Href = f.Link(kind, q)
		}
		return c
	}
	for _, kind := range InsightKinds {
		if !d.kinds[kind] {
			continue
		}
		agg := d.byKind[kind]
		n := func(ts []time.Time) int {
			c := 0
			for _, t := range ts {
				if within(t, lo, hi) {
					c++
				}
			}
			return c
		}
		base := "is:" + kind
		b.Created[kind] = count(kind, n(agg.created), base+" created:"+rng+terms)
		switch kind {
		case "knowledge":
			// Wissen wird nie erledigt, nur aus dem Gebrauch genommen.
			b.Done[kind] = count(kind, 0, "")
			b.Dropped[kind] = count(kind, n(agg.dropped), base+" is:superseded,deprecated,archived updated:"+rng+terms)
		default:
			b.Done[kind] = count(kind, n(agg.done), base+" is:done closed:"+rng+terms)
			b.Dropped[kind] = count(kind, n(agg.dropped), base+" is:"+droppedStates[kind]+" closed:"+rng+terms)
		}
	}

	// Durchlaufzeit und offener Bestand: nur Requests.
	var hours []float64
	open := 0
	for _, it := range d.requests {
		if within(it.done, lo, hi) {
			hours = append(hours, it.done.Sub(it.created).Hours())
		}
		closed := it.done
		if closed.IsZero() {
			closed = it.dropped
		}
		if !it.created.IsZero() && it.created.Before(hi) && (closed.IsZero() || !closed.Before(hi)) {
			open++
		}
	}
	sort.Float64s(hours)
	lt := LeadTime{N: len(hours), Query: "is:request is:done closed:" + rng + terms}
	if len(hours) > 0 {
		lt.MedianHours = round1(median(hours))
		lt.P90Hours = round1(hours[int(math.Ceil(0.9*float64(len(hours))))-1])
	}
	if f.Link != nil {
		lt.Href = f.Link("request", lt.Query)
	}
	b.LeadTime = lt
	b.Open = count("request", open, "is:request created:.."+day(last)+" -closed:.."+day(last)+terms)

	met, waived := 0, 0
	for _, c := range d.criteria {
		if within(c.met, lo, hi) {
			met++
		}
		if within(c.waived, lo, hi) {
			waived++
		}
	}
	// The web search page lists no criteria, so these two carry the search line (for the
	// API, CLI and MCP search) but no link.
	b.Criteria["met"] = Count{N: met, Query: "kind:criterion is:done closed:" + rng + terms}
	b.Criteria["waived"] = Count{N: waived, Query: "kind:criterion is:waived closed:" + rng + terms}

	if !d.workflows {
		return b
	}
	cells := map[string]*WorkflowCell{}
	total := WorkflowSpan{}
	for _, r := range d.runs {
		if !within(r.at, lo, hi) {
			continue
		}
		c := cells[r.workflow]
		if c == nil {
			c = &WorkflowCell{Workflow: r.workflow}
			cells[r.workflow] = c
		}
		c.Runs++
		c.CostUSD += r.cost
		if r.failed {
			c.Failed++
		}
		if r.budget {
			c.Budget++
		}
		total.Runs.N++
		total.CostUSD += r.cost
		total.Wishes.Wishes += r.wishes.Wishes
		total.Wishes.Captured += r.wishes.Captured
		total.Wishes.Partial += r.wishes.Partial
		total.Wishes.Done += r.wishes.Done
		total.Wishes.New += r.wishes.New
	}
	total.CostUSD = round6(total.CostUSD)
	total.By = []WorkflowCell{}
	for _, c := range cells {
		c.CostUSD = round6(c.CostUSD)
		if f.Link != nil {
			c.Href = f.Link("workflows", "")
		}
		total.By = append(total.By, *c)
	}
	sort.Slice(total.By, func(i, j int) bool { return total.By[i].Workflow < total.By[j].Workflow })
	if f.Link != nil {
		total.Runs.Href = f.Link("workflows", "")
	}
	b.Workflow = &total
	return b
}

func median(sorted []float64) float64 {
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// insightPulse zählt die letzten Tage ab jetzt.
func (s *Store) insightPulse(f InsightsFilter, d *insightData, now time.Time, days int) (Pulse, error) {
	hi := now.Add(time.Second)
	lo := dayOf(now).AddDate(0, 0, -(days - 1))
	rng := lo.Format("2006-01-02") + ".." + now.Format("2006-01-02")
	terms := insightFilterTerms(f)
	p := Pulse{Days: days}
	req := d.byKind["request"]
	nIn := func(ts []time.Time) int {
		c := 0
		for _, t := range ts {
			if within(t, lo, hi) {
				c++
			}
		}
		return c
	}
	link := func(kind, q string, n int) Count {
		c := Count{N: n, Query: q}
		if f.Link != nil {
			c.Href = f.Link(kind, q)
		}
		return c
	}
	p.Done = link("request", "is:request is:done closed:"+rng+terms, nIn(req.done))
	p.New = link("request", "is:request created:"+rng+terms, nIn(req.created))
	a := f.access
	if a == nil || a.Check(f.Project, ResPackage, ActRead, Object{}) == nil {
		open := 0
		if a != nil {
			list, err := a.PackagesOfProject(f.Project, "open")
			if err != nil {
				return p, err
			}
			open = len(list)
		} else if err := s.db.QueryRow(`SELECT COUNT(*) FROM work_packages WHERE project=? AND state='open'`, f.Project).Scan(&open); err != nil {
			return p, err
		}
		c := link("packages", "", open)
		p.OpenPackages = &c
	}
	if a == nil || a.Check(f.Project, ResProject, ActRead, Object{}) == nil {
		merged := 0
		mrows, err := s.db.Query(`SELECT merged_at FROM git_pull_requests WHERE project=? AND state='merged' AND merged_at!=''`, f.Project)
		if err != nil {
			return p, err
		}
		for mrows.Next() {
			var at string
			if err := mrows.Scan(&at); err != nil {
				mrows.Close()
				return p, err
			}
			if within(parseStamp(at), lo, hi) {
				merged++
			}
		}
		if err := mrows.Err(); err != nil {
			mrows.Close()
			return p, err
		}
		mrows.Close()
		c := link("pulls", "", merged)
		p.MergedPRs = &c
	}
	if a == nil || a.Check(f.Project, ResSessionMeta, ActRead, Object{}) == nil {
		arows, err := s.db.Query(`SELECT harness||':'||external_id,last_seen_at,account_id,shared,visibility FROM sessions WHERE project=?`, f.Project)
		if err != nil {
			return p, err
		}
		// The rows are read to the end first: the access check queries the database too.
		type seenSession struct {
			id   string
			sess Session
		}
		var recent []seenSession
		for arows.Next() {
			var id, at, vis string
			var account int64
			var shared bool
			if err := arows.Scan(&id, &at, &account, &shared, &vis); err != nil {
				arows.Close()
				return p, err
			}
			if !within(parseStamp(at), lo, hi) {
				continue
			}
			sess := Session{AccountID: account, Shared: shared, Visibility: vis}
			sess.Scope.Project = f.Project
			recent = append(recent, seenSession{id, sess})
		}
		if err := arows.Err(); err != nil {
			arows.Close()
			return p, err
		}
		arows.Close()
		seen := map[string]bool{}
		for _, r := range recent {
			if a == nil || a.CanSeeSessionMeta(r.sess) {
				seen[r.id] = true
			}
		}
		c := link("sessions", "", len(seen))
		p.Agents = &c
	}
	return p, nil
}

// InsightLinker baut InsightsFilter.Link für ein Projekt: die Suche mit genau der
// Zeile, die gezählt hat, oder der Reiter des Projekts. repoHref ist die Adresse
// der Projektseite in der Oberfläche.
func InsightLinker(repoHref, remote string) func(kind, query string) string {
	return func(kind, query string) string {
		switch kind {
		case "packages", "pulls", "sessions", "workflows":
			return repoHref + "/" + kind
		}
		return "/ui/search?" + url.Values{"project": {remote}, "q": {query}}.Encode()
	}
}

// Summary schreibt den Rückblick in einer Zeile. Eine Quelle, die der
// Betrachter nicht lesen darf, fehlt darin.
func (p Pulse) Summary() string {
	parts := []string{fmt.Sprintf("%d done", p.Done.N), fmt.Sprintf("%d new", p.New.N)}
	if p.OpenPackages != nil {
		parts = append(parts, fmt.Sprintf("%d open packages", p.OpenPackages.N))
	}
	if p.MergedPRs != nil {
		parts = append(parts, fmt.Sprintf("%d merged PRs", p.MergedPRs.N))
	}
	if p.Agents != nil {
		parts = append(parts, fmt.Sprintf("%d active agents", p.Agents.N))
	}
	return strings.Join(parts, ", ")
}

// WorkflowRuns sind Läufe und Kosten der Spanne; ok ist falsch, wenn der
// Betrachter die Läufe nicht lesen darf.
func (b InsightBucket) WorkflowRuns() (runs int, costUSD float64, ok bool) {
	if b.Workflow == nil {
		return 0, 0, false
	}
	return b.Workflow.Runs.N, b.Workflow.CostUSD, true
}
