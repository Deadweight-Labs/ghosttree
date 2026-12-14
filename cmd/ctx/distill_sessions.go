package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/embed"
	"github.com/Deadweight-Labs/ghosttree/internal/llm"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/sessiondistill"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func cmdDistillSessions(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("distill-sessions", flag.ContinueOnError)
	fs.SetOutput(stdout)
	db := fs.String("db", "ghosttree.db", "path to sqlite database")
	idle := fs.Duration("idle", time.Hour, "minimum session idle time")
	limit := fs.Int("limit", 20, "maximum sessions per run")
	project := fs.String("project", "", "restrict to one project (canonical remote)")
	submit := fs.Bool("submit", false, "send pending sessions as one batch job")
	requests := fs.Bool("requests", false, "removed: wishes are read by the workflow block ghosttree/intake")
	collect := fs.Bool("collect", false, "ingest results of finished batch jobs")
	dryRun := fs.Bool("dry-run", false, "with --submit or --reprocess-version: report without changing anything")
	reprocess := fs.String("reprocess-version", "", "put sessions distilled under this prompt version back in the queue")
	budgetTotal := fs.Float64("budget-total", 0, "with --submit: most the batches of one pass may cost in total over all projects, in USD (0: no cap); a project whose batch would pass it is left for the next pass")
	asWorkflow := fs.Bool("workflow", false, "run as the system workflow ghosttree/distill-sessions: only the projects of namespaces whose owner switched it on, one recorded run per project")
	nCandidates := fs.Int("candidates", sessiondistill.DefaultCandidates, "how many existing entries each prompt shows: the ones most like the session, by embedding or, without an embedding server, by words")
	emb := addEmbedFlags(fs, false)
	if fs.Parse(args) != nil || *idle <= 0 || *limit <= 0 || *budgetTotal < 0 || *nCandidates <= 0 {
		return 2
	}
	embedCfg, err := emb.resolve()
	if err != nil {
		fmt.Fprintf(stdout, "%v\n", err)
		return 2
	}
	if *requests && *collect {
		// Batches of the old mode may still be running: collecting them goes on,
		// and nothing new is submitted.
		fmt.Fprintln(stdout, "distill-sessions --requests is gone (wishes are read by the workflow block ghosttree/intake): only collecting finished batches, nothing is submitted")
		*requests, *submit = false, false
	}
	if *requests {
		// The wishes of a session are read by the workflow block
		// ghosttree/intake now (REQ-833): it judges each wish against what the
		// session itself recorded and the open work, which this mode never saw.
		fmt.Fprintln(stdout, "distill-sessions --requests is gone: wishes are read by the workflow block ghosttree/intake (workflow template \"Wünsche im PR\", or start it by hand on a pull request)")
		return 2
	}
	st, err := store.Open(*db)
	if err != nil {
		fmt.Fprintf(stdout, "open db: %v\n", err)
		return 1
	}
	defer st.Close()
	candidates := newCandidates(st, embedCfg, *nCandidates, stdout)
	filter := scope.CanonicalAxes(scope.Axes{Project: *project})
	cutoff := time.Now().Add(-*idle).UTC().Format(time.RFC3339Nano)
	// As the system workflow it works only where an owner switched it on, and
	// records what it did as runs of its block (REQ-837).
	filters := []scope.Axes{filter}
	var rec *distillRecorder
	if *asWorkflow {
		rec = &distillRecorder{st: st, started: time.Now(), runs: map[string]*store.DistillRun{}, allowed: map[string]bool{}}
		defer rec.flush(stdout)
		projects, err := st.DistillProjects()
		if err != nil {
			fmt.Fprintf(stdout, "list projects: %v\n", err)
			return 1
		}
		for _, p := range projects {
			rec.allowed[p] = true
		}
		filters = filters[:0]
		for _, p := range projects {
			if *project == "" || scope.CanonicalAxes(scope.Axes{Project: p}).Project == filter.Project {
				filters = append(filters, scope.CanonicalAxes(scope.Axes{Project: p}))
			}
		}
		if len(filters) == 0 {
			fmt.Fprintln(stdout, "the distiller is switched off for every namespace: nothing is submitted (finished batches are still collected)")
		}
	}

	// Releasing runs before anything else, so one invocation can release and
	// resubmit; it never happens as a side effect of bumping the version. It
	// also runs before the provider is configured, because deciding what to
	// redo is a question about the database and should work on a machine that
	// holds no API key.
	if *reprocess != "" {
		if code := releaseForReprocessing(st, *reprocess, filter, *dryRun, stdout); code != 0 || *dryRun {
			return code
		}
	}
	cfg, err := llm.LoadConfig()
	if err != nil {
		fmt.Fprintf(stdout, "LLM config failed: %v\n", err)
		return 1
	}
	model, err := llm.New(cfg)
	if err != nil {
		fmt.Fprintf(stdout, "LLM config failed: %v\n", err)
		return 1
	}
	if !*submit && !*collect {
		if *budgetTotal > 0 {
			fmt.Fprintln(stdout, "--budget-total needs --submit: the synchronous path reports no cost and cannot be capped")
			return 2
		}
		code := 0
		for _, f := range filters {
			if c := distillSynchronously(st, model, candidates, f, cutoff, *limit, rec, stdout); c != 0 {
				code = c
			}
		}
		return code
	}
	batch, ok := model.(llm.BatchClient)
	if !ok {
		fmt.Fprintf(stdout, "the configured provider has no batch endpoint\n")
		return 1
	}
	// Collect first: a finished batch releases its sessions, and the ones it
	// failed on belong in the batch this same run is about to submit.
	if *collect {
		if code := collectBatches(st, batch, rec, stdout); code != 0 {
			return code
		}
	}
	if *submit {
		code, spent := 0, 0.0
		for _, f := range filters {
			if *budgetTotal > 0 {
				// The batch is priced at its cap before it is sent; one that would
				// pass the total of this pass waits for the next.
				next, err := projectedBatchCost(st, batch, candidates, f, cutoff, cfg.Model, *limit, *requests)
				if err != nil {
					fmt.Fprintf(stdout, "submit: %v\n", err)
					code = 1
					continue
				}
				if !budgetAllows(*budgetTotal, spent, next) {
					fmt.Fprintf(stdout, "%s: a batch of at most $%.2f would pass the total of $%.2f for this pass (spent so far $%.2f): left for the next pass\n", f.Project, next, *budgetTotal, spent)
					continue
				}
				spent += next
			}
			if c := submitBatch(st, batch, candidates, f, cutoff, cfg.Model, *limit, *dryRun, *requests, rec, stdout); c != 0 {
				code = c
			}
		}
		return code
	}
	return 0
}

// releaseForReprocessing is what actually costs money later, so it says how
// much before it does anything. Bumping PromptVersion alone changes nothing;
// this is the deliberate act that puts already-processed sessions back.
func releaseForReprocessing(st *store.Store, version string, filter scope.Axes, dryRun bool, stdout io.Writer) int {
	if version == sessiondistill.PromptVersion {
		fmt.Fprintf(stdout, "refusing to release %q: that is the current prompt version, so every session would be redone immediately\n", version)
		return 2
	}
	affected, err := st.ReleaseDistillations(version, filter, dryRun)
	if err != nil {
		fmt.Fprintf(stdout, "release: %v\n", err)
		return 1
	}
	scopeLabel := "all projects"
	if filter.Project != "" {
		scopeLabel = filter.Project
	}
	if dryRun {
		fmt.Fprintf(stdout, "would release %d sessions distilled under %q in %s for reprocessing as %q\n",
			affected, version, scopeLabel, sessiondistill.PromptVersion)
		return 0
	}
	fmt.Fprintf(stdout, "released %d sessions distilled under %q in %s; they will be resubmitted as %q\n",
		affected, version, scopeLabel, sessiondistill.PromptVersion)
	return 0
}

// budgetAllows says whether a batch that costs at most next still fits the
// total of a pass; a total of 0 is no cap.
func budgetAllows(total, spent, next float64) bool {
	return total <= 0 || spent+next <= total
}

// projectedBatchCost is the most the batch of one project would cost, worked out
// without sending it.
func projectedBatchCost(st *store.Store, client llm.BatchClient, candidates *sessiondistill.Candidates, filter scope.Axes, cutoff, model string, limit int, requests bool) (float64, error) {
	report, err := sessiondistill.SubmitBatch(context.Background(), st, client, sessiondistill.SubmitOptions{
		Filter: filter, IdleBefore: cutoff, Limit: limit, Model: model,
		Budget: sessiondistill.DefaultBudget, DryRun: true, Requests: requests, Candidates: candidates,
	})
	if err != nil {
		return 0, err
	}
	return sessiondistill.BatchCostUSD(report.EstimatedTokens, report.Sessions*sessiondistill.MaxOutputTokens), nil
}

func submitBatch(st *store.Store, client llm.BatchClient, candidates *sessiondistill.Candidates, filter scope.Axes, cutoff, model string, limit int, dryRun, requests bool, rec *distillRecorder, stdout io.Writer) int {
	report, err := sessiondistill.SubmitBatch(context.Background(), st, client, sessiondistill.SubmitOptions{
		Filter: filter, IdleBefore: cutoff, Limit: limit, Model: model,
		Budget: sessiondistill.DefaultBudget, DryRun: dryRun, Requests: requests, Candidates: candidates,
	})
	if err != nil {
		fmt.Fprintf(stdout, "submit: %v\n", err)
		return 1
	}
	if report.TrimmedSessions > 0 {
		// Say it out loud: a trimmed transcript and an uneventful one produce
		// the same small result otherwise.
		fmt.Fprintf(stdout, "%d sessions over budget, %d chunks omitted\n", report.TrimmedSessions, report.DroppedChunks)
	}
	if report.SkippedWithoutProject > 0 {
		fmt.Fprintf(stdout, "%d sessions skipped: they ran outside a repository and have no project to file findings under\n",
			report.SkippedWithoutProject)
	}
	if report.Sessions == 0 {
		fmt.Fprintf(stdout, "nothing to submit\n")
		return 0
	}
	// Output is priced at the cap because nothing better is knowable before the
	// answer exists; the input figure is the local character estimate. Both are
	// replaced by usage.prompt_tokens at collect time.
	cost := sessiondistill.BatchCostUSD(report.EstimatedTokens, report.Sessions*sessiondistill.MaxOutputTokens)
	printCandidates(stdout, report)
	if dryRun {
		fmt.Fprintf(stdout, "would submit %d sessions, ~%d input tokens, at most $%.2f\n",
			report.Sessions, report.EstimatedTokens, cost)
		return 0
	}
	fmt.Fprintf(stdout, "submitted batch %s: %d sessions, ~%d input tokens, at most $%.2f\n",
		report.ProviderID, report.Sessions, report.EstimatedTokens, cost)
	for project, n := range report.ByProject {
		rec.run(project).Submitted += n
	}
	return 0
}

func collectBatches(st *store.Store, client llm.BatchClient, rec *distillRecorder, stdout io.Writer) int {
	report, err := sessiondistill.CollectBatches(context.Background(), st, client)
	if err != nil {
		fmt.Fprintf(stdout, "collect: %v\n", err)
		return 1
	}
	if report.Pending > 0 {
		fmt.Fprintf(stdout, "%d batches still running\n", report.Pending)
	}
	if report.Batches == 0 {
		return 0
	}
	fmt.Fprintf(stdout, "collected %d batches: %d sessions distilled into %d quarantined items, %d failed (%d truncated)\n",
		report.Batches, report.Sessions, report.Items, report.Failed, report.Truncated)
	// A failure count without a cause cannot be acted on, and these run under a
	// timer where the journal is the only place anyone will look.
	for _, failure := range report.Failures {
		fmt.Fprintf(stdout, "  %s\n", failure)
	}
	fmt.Fprintf(stdout, "billed %d input and %d output tokens, $%.4f\n",
		report.PromptTokens, report.CompletionTokens,
		sessiondistill.BatchCostUSD(report.PromptTokens, report.CompletionTokens))
	if report.Skipped > 0 {
		fmt.Fprintf(stdout, "%d findings left out: an open proposal says the same\n", report.Skipped)
	}
	for project, u := range report.ByProject {
		r := rec.run(project)
		r.Sessions += u.Sessions
		r.Items += u.Items
		r.Skipped += u.Skipped
		r.CostUSD += sessiondistill.BatchCostUSD(u.PromptTokens, u.CompletionTokens)
		if u.Failed > 0 && u.Sessions == 0 {
			r.State, r.Reason = store.RunFailed, fmt.Sprintf("%d sessions failed", u.Failed)
		}
	}
	return 0
}

func distillSynchronously(st *store.Store, model llm.Client, candidates *sessiondistill.Candidates, filter scope.Axes, cutoff string, limit int, rec *distillRecorder, stdout io.Writer) int {
	sessions, err := st.SessionsPendingDistillation(filter, cutoff, sessiondistill.PromptVersion, limit)
	if err != nil {
		fmt.Fprintf(stdout, "list sessions: %v\n", err)
		return 1
	}
	// The synchronous path gets no usage figures back from Complete, so what it
	// spends is invisible to `ctx cost`. Saying so beats a cost report that
	// silently omits a share of the bill.
	fmt.Fprintf(stdout, "note: the synchronous path reports no token usage and is not counted by 'ctx cost'\n")
	processed, inserted, skipped := 0, 0, 0
	for _, session := range sessions {
		// Same rule as the batch path: findings from a session that ran outside
		// a repository have no project to belong to.
		if session.Scope.Project == "" {
			skipped++
			continue
		}
		chunks, err := st.ReadSession(session.ID, 0, 5000)
		if err != nil || len(chunks) == 0 {
			continue
		}
		digest := sessiondistill.Digest(chunks)
		exists, err := st.SessionDistillationExists(session.ID, digest, sessiondistill.PromptVersion)
		if err != nil || exists {
			continue
		}
		sel, err := candidates.Select(context.Background(), session.Scope.Project, store.DistillViewerOf(session), []int64{session.ID}, chunks)
		if err != nil {
			fmt.Fprintf(stdout, "session %d knowledge: %v\n", session.ID, err)
			return 1
		}
		if sel.Fallback != "" {
			fmt.Fprintf(stdout, "session %d: no embedding (%s), candidates chosen by words\n", session.ID, sel.Fallback)
		}
		titles := sel.Lines
		items, dropped, err := sessiondistill.DistillWithBudget(context.Background(), model, chunks, titles, sessiondistill.DefaultBudget)
		if err != nil {
			fmt.Fprintf(stdout, "session %d distill: %v\n", session.ID, err)
			continue
		}
		if dropped > 0 {
			// Say it out loud: a trimmed transcript and an uneventful one
			// produce the same small result otherwise.
			fmt.Fprintf(stdout, "session %d: transcript over budget, %d of %d chunks omitted\n", session.ID, dropped, len(chunks))
		}
		items, left := sessiondistill.DropProposed(st, session.Scope.Project, items)
		n, err := st.ApplySessionDistillation(session.ID, digest, sessiondistill.PromptVersion, session.Scope, items)
		if err != nil {
			fmt.Fprintf(stdout, "session %d persist: %v\n", session.ID, err)
			continue
		}
		processed++
		inserted += n
		r := rec.run(session.Scope.Project)
		r.Sessions++
		r.Items += n
		r.Skipped += left
		if processed >= limit {
			break
		}
	}
	if skipped > 0 {
		fmt.Fprintf(stdout, "%d sessions skipped: they ran outside a repository and have no project to file findings under\n", skipped)
	}
	fmt.Fprintf(stdout, "distilled %d sessions into %d quarantined knowledge items\n", processed, inserted)
	return 0
}

// distillRecorder collects what one invocation did per project and records it
// as runs of the system workflow ghosttree/distill-sessions when the command
// ends. A nil recorder (the command without --workflow) records nothing.
type distillRecorder struct {
	st      *store.Store
	started time.Time
	runs    map[string]*store.DistillRun
	// allowed are the projects whose namespace switched the distiller on; the
	// others are collected but leave no run.
	allowed map[string]bool
}

// run is the run of a project, created on first use.
func (d *distillRecorder) run(project string) *store.DistillRun {
	if d == nil {
		return &store.DistillRun{}
	}
	if !d.allowed[project] {
		return &store.DistillRun{}
	}
	r := d.runs[project]
	if r == nil {
		r = &store.DistillRun{Project: project, StartedAt: d.started, State: store.RunDone}
		d.runs[project] = r
	}
	return r
}

func (d *distillRecorder) flush(stdout io.Writer) {
	if d == nil {
		return
	}
	for _, r := range d.runs {
		if r.Project == "" {
			continue
		}
		if _, err := d.st.RecordDistillRun(*r); err != nil {
			fmt.Fprintf(stdout, "record run of %s: %v\n", r.Project, err)
		}
	}
}

// newCandidates builds the choice of existing entries for the prompts. Without
// an embedding server configured (--embed-url, GHOSTTREE_EMBED_URL) the word
// filter chooses; the full list of titles is gone either way.
func newCandidates(st *store.Store, cfg embedSettings, k int, stdout io.Writer) *sessiondistill.Candidates {
	c := &sessiondistill.Candidates{Source: st, K: k}
	if !cfg.enabled() {
		return c
	}
	build := cfg.client
	if cfg.separateQuery() {
		build = cfg.queryClient
	}
	client, err := build()
	if err != nil {
		fmt.Fprintf(stdout, "embedding: %v: candidates are chosen by words\n", err)
		return c
	}
	if !embed.Loopback(client.URL()) {
		fmt.Fprintf(stdout, "note: the embedding server is not on this machine; windows of the transcripts of the sessions are sent to it\n")
	}
	c.Embedder = client
	return c
}

// printCandidates says what the existing-entry lists of a submission cost and
// what the full title list would have cost, which is the measurement REQ-88
// asks for (the dry run shows both).
func printCandidates(w io.Writer, r sessiondistill.SubmitReport) {
	c := r.Candidates
	if c.Lines == 0 && c.FullListChars == 0 && c.ByEmbedding+c.ByWords == 0 {
		return
	}
	fmt.Fprintf(w, "existing entries in the prompts: %d lines, ~%d tokens (%d sessions by embedding, %d by words)\n",
		c.Lines, sessiondistill.EstimateTokens(c.Chars), c.ByEmbedding, c.ByWords)
	if c.FullListChars > 0 {
		fmt.Fprintf(w, "  the full title list would have been ~%d tokens, now ~%d: %.0f%% less\n",
			sessiondistill.EstimateTokens(c.FullListChars), sessiondistill.EstimateTokens(c.Chars),
			100*(1-float64(c.Chars)/float64(c.FullListChars)))
	}
	if c.Fallbacks > 0 {
		fmt.Fprintf(w, "  %d sessions without embedding (%s)\n", c.Fallbacks, c.FallbackReason)
	}
}
