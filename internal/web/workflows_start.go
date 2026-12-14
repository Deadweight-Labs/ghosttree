package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// Runs by hand (REQ-832): the button "Start run" on the page of a workflow, its
// small form, and the way the page of a run shows a dry run.

// wfStartPRs is how many merged pull requests the form offers, newest first.
const wfStartPRs = 50

// wfStartView is the form of a run by hand: what it asks for depends on what
// triggers the workflow.
type wfStartView struct {
	// Kind is the subject the workflow runs on: pr, idea, or schedule (none).
	Kind    string
	PRs     []store.MergedPullRequest
	Project string
	Name    string
	Token   string
	// Chapter: the workflow writes the chronicle, so the form offers "as a chapter" (REQ-836).
	Chapter bool
}

// wfStartFor builds the form for a workflow whose newest text is given; nil
// when the event of the workflow is not one a run can be started for.
func (a *app) wfStartFor(pa *store.ProjectAccess, r *http.Request, remote, name, text string) *wfStartView {
	parsed, _ := workflow.Parse(text)
	v := &wfStartView{Project: remote, Name: name, Token: csrfOf(r), Chapter: strings.HasPrefix(parsed.Uses, workflow.ChronicleName)}
	switch parsed.On {
	case store.EventPRMerged:
		v.Kind = "pr"
		v.PRs, _ = pa.MergedPullRequests(remote, wfStartPRs)
	case store.EventPROpened, store.EventPRPushed:
		// A run by hand on a pull request that is still open (REQ-833, REQ-838).
		v.Kind = "pr"
		v.PRs, _ = pa.OpenPullRequests(remote, wfStartPRs)
	case store.EventIdeaCreated, store.EventIdeaDiscussionClosed:
		v.Kind = "idea"
	case store.EventSchedule:
		v.Kind = "schedule"
	default:
		return nil
	}
	return v
}

// workflowStart is POST /ui/workflows/run: queue a run of a workflow by hand,
// optionally as a dry run, and go to its page. Leads and owners may.
func (a *app) workflowStart(w http.ResponseWriter, r *http.Request) {
	pa := a.access(r)
	project, name := strings.TrimSpace(r.FormValue("project")), strings.TrimSpace(r.FormValue("name"))
	if project == "" || !a.projectVisible(r, pa, project) || !pa.CanSeeWorkflows(project) {
		http.NotFound(w, r)
		return
	}
	in := store.WorkflowStartInput{Project: project, Workflow: name, DryRun: r.FormValue("dry_run") == "1", Chapter: r.FormValue("chapter") == "1"}
	var badNumber bool
	number := func(raw, prefix string) int64 {
		raw = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(raw)), prefix)
		if raw == "" {
			return 0
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			badNumber = true
		}
		return n
	}
	in.PR, in.Idea = number(r.FormValue("pr"), "#"), number(r.FormValue("idea"), "IDEA-")
	if badNumber {
		http.Redirect(w, r, workflowHref(project, name)+"?start=subject", http.StatusSeeOther)
		return
	}
	run, err := pa.StartWorkflowRun(in)
	switch {
	case errors.Is(err, store.ErrWorkflowStartOff):
		http.Redirect(w, r, workflowHref(project, name)+"?start=off", http.StatusSeeOther)
		return
	case errors.Is(err, store.ErrWorkflowStartRate):
		http.Redirect(w, r, workflowHref(project, name)+"?start=rate", http.StatusSeeOther)
		return
	case errors.Is(err, store.ErrWorkflowStart):
		http.Redirect(w, r, workflowHref(project, name)+"?start=subject", http.StatusSeeOther)
		return
	case err != nil:
		a.accessDenied(w, r, err)
		return
	}
	http.Redirect(w, r, workflowRunHref(repoHref(project), run.ID), http.StatusSeeOther)
}

// wfStartedBy is the name of whoever started a run by hand.
func (a *app) wfStartedBy(principal string) string {
	n, err := strconv.ParseInt(strings.TrimPrefix(principal, "person:"), 10, 64)
	if err != nil {
		return principal
	}
	return a.accountName(n)
}

// wfDryOutcomes word what a dry run would have done with a result.
var wfDryOutcomes = map[string]struct{ key, tone, state string }{
	store.DryWouldPropose: {"wf.dry.would_propose", "neu", store.DryWouldPropose},
	store.DryWouldApply:   {"wf.dry.would_apply", "ok", store.DryWouldApply},
	store.DryRefused:      {"wf.result.rejected", "out", store.ResultRejected},
	store.DryLinked:       {"wf.result.linked", "ok", "linked"},
}

// wfDryResultRows are what a dry run would have created, for its page.
// Title, body and quotes are model text from the inputs, shown only to whoever
// sees the review page (withText), as for real results; everyone else sees kind,
// outcome and reason.
func (a *app) wfDryResultRows(pa *store.ProjectAccess, remote string, runID int64, withText bool) []wfResultRow {
	results, err := a.store.WorkflowDryResultsOf(runID)
	if err != nil {
		return nil
	}
	var out []wfResultRow
	for _, res := range results {
		if !pa.SeesOwned(res.Owner) {
			// From a private session of somebody else: theirs alone (REQ-833).
			continue
		}
		look := wfDryOutcomes[res.Outcome]
		row := wfResultRow{ID: res.ID, KindKey: wfKindKeys[res.Kind], StateKey: look.key, Tone: look.tone, State: look.state, Ref: res.Ref, Dry: true}
		if row.KindKey == "" {
			row.KindKey = "wf.kind.other"
		}
		if res.Outcome == store.DryRefused {
			row.ReasonKey = wfResultReasons[res.Reason]
			if row.ReasonKey == "" {
				row.ReasonKey = "wf.result.why.invalid"
			}
		}
		if strings.HasPrefix(res.Ref, "REQ-") {
			n, _, _ := strings.Cut(strings.TrimPrefix(res.Ref, "REQ-"), "#")
			row.RefHref = repoHref(remote) + "/issues/" + n
		}
		var r workflow.Result
		if withText && json.Unmarshal([]byte(res.Payload), &r) == nil {
			row.Title, row.Body, row.Quotes = r.Title, r.Body, r.Evidence
		}
		row.EvidenceOK = res.EvidenceOK && withText
		out = append(out, row)
	}
	return out
}
