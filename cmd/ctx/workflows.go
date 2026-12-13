package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/forge"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// workflowTick is how often the server looks for new events and queued runs.
// A merge becomes a run within one tick (REQ-693 promises five minutes).
const workflowTick = 15 * time.Second

const (
	// envReviewBot: "0" switches off the comment and the review of the bot, which the
	// main GitHub App writes with its right "Pull requests: write" (REQ-838); without
	// the right the write is refused once an hour and the check run stands alone.
	envReviewBot = "GHOSTTREE_REVIEW_BOT"
	// reviewSyncEvery is how often the server writes what GitHub does not show
	// yet of a review: a verdict that could not be written, an override.
	reviewSyncEvery = 30 * time.Second
)

// startWorkflows runs the dispatcher and executor of workflows in the
// background of the server, each in a goroutine of its own. A round without
// due schedules, new events or queued runs only reads. The returned function
// waits for them to stop, for a bounded time.
func startWorkflows(ctx context.Context, st *store.Store, logger *slog.Logger, ai aiRuntime, checkPublicURL string) func() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		resolver := workflow.NewDefResolver(st)
		// A pull request's diff comes from the GitHub App where it is set up
		// (REQ-696); without it the changed files stand in.
		if app := forge.NewGitHubApp(forge.AppConfigFromOS()); app.Configured() {
			resolver.PRDiff = func(ctx context.Context, project string, pr int64) (string, error) {
				inst, ok := st.ProjectInstallation(project)
				if !ok {
					return "", forge.ErrPermissionMissing
				}
				return app.PullRequestDiff(ctx, inst, project, pr, 80_000)
			}
			// The review of a pull request (REQ-838) shows as the check run
			// "ghosttree Review". The comment and the review of the bot need the
			// right Pull requests: write; the main App has it, a server whose App
			// lacks it skips them without an error.
			pub := &workflow.ReviewPublisher{Store: st, Forge: app, BaseURL: checkPublicURL, Bot: os.Getenv(envReviewBot) != "0",
				OnError: func(err error) { logger.Error("pr_review", "error", err.Error()) }}
			resolver.Review = pub
			go pub.Loop(ctx, reviewSyncEvery)
		}
		// Research on the net only where the operator named a search
		// service (REQ-698); without it no workflow searches.
		if web, err := workflow.ResearchFromEnv(); err != nil {
			logger.Error("workflows", "research", err.Error())
		} else if web != nil {
			resolver.Web, resolver.Research = web, web.Researcher()
		}
		e := &workflow.Engine{Store: st, Resolver: resolver, Log: logger, AIBaseURL: ai.BaseURL, AIEndRun: ai.EndRun}
		e.Run(ctx, workflowTick)
	}()
	return func() { <-done }
}
