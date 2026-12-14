package web

import (
	"strconv"
	"strings"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The state a merge close gives a package (REQ-834), as the board of the
// package, its list and the pull request page word it, and the verdicts of the
// run that found it.

var (
	packageCloseKeys = map[string]string{requestdomain.CloseUnchecked: "packages.close.unchecked", requestdomain.CloseComplete: "packages.close.complete",
		requestdomain.CloseRemainder: "packages.close.remainder"}
	packageCloseTone = map[string]string{requestdomain.CloseUnchecked: "p-mute", requestdomain.CloseComplete: "p-ok", requestdomain.CloseRemainder: "p-warn"}
)

// packageCloseView is the state after the merge on the board of a package:
// empty for a package that was not merged.
type packageCloseView struct {
	Label, Tone string
	// FollowUp leads to the follow-up issue, Waiting says that it still waits
	// for a confirmation, RunHref leads to the run that found the state.
	FollowUp, FollowUpHref string
	Waiting                bool
	RunHref, RunLabel      string
}

// packageCloseOf words the state of a package; ok is false before a merge.
// The follow-up is shown only to a viewer who may read it, so that its number
// never tells what the viewer may not see.
func packageCloseOf(l lang, base string, p requestdomain.Package, readable func(id int64) bool) (v packageCloseView, ok bool) {
	if p.CloseState == "" {
		return v, false
	}
	v.Label, v.Tone = label(l, packageCloseKeys, p.CloseState), packageCloseTone[p.CloseState]
	if p.CloseState == requestdomain.CloseRemainder {
		if p.CloseFollowUp > 0 && readable(p.CloseFollowUp) {
			v.FollowUp = l.msg("packages.close.followup", p.CloseFollowUp)
			v.FollowUpHref = base + "/issues/" + strconv.FormatInt(p.CloseFollowUp, 10)
		} else if p.CloseFollowUp == 0 {
			v.Waiting = true
		}
	}
	if p.CloseRun > 0 {
		v.RunLabel, v.RunHref = l.msg("packages.close.run", p.CloseRun), base+"/workflows/runs/"+strconv.FormatInt(p.CloseRun, 10)
	}
	return v, true
}

var verdictKeys = map[string]string{store.VerdictMet: "wf.verdict.met", store.VerdictNotMet: "wf.verdict.not_met", store.VerdictUncertain: "wf.verdict.uncertain"}

// wfVerdictRow is one verdict of a merge close on the page of its run.
type wfVerdictRow struct {
	Ref, Href, Proof, Reason string
	Optional                 bool
	VerdictKey, Tone         string
}

// wfVerdictRows are the verdicts of a run on the open criteria of its package,
// as far as the viewer may read the issue they belong to. A run that judged
// nothing has none.
func (a *app) wfVerdictRows(pa *store.ProjectAccess, project string, runID int64) []wfVerdictRow {
	list, err := a.store.WorkflowVerdictsOf(runID)
	if err != nil {
		return nil
	}
	// The reasons and proofs are model text from the inputs of the run: when the
	// run read private sessions of others they are theirs (REQ-833).
	hidden := store.PrivateHiddenFrom(a.store.WorkflowRunPrivateOwners(runID), pa.ViewerAccount())
	var out []wfVerdictRow
	for _, v := range list {
		if !a.requestReadable(pa, v.RequestID) {
			continue
		}
		if hidden {
			v.Reason, v.Proof = "", ""
		}
		row := wfVerdictRow{Ref: v.Ref(), Href: repoHref(project) + "/issues/" + strconv.FormatInt(v.RequestID, 10) + "#criterion-" + strconv.Itoa(v.Number),
			Optional: v.Role == requestdomain.RoleOptional, Reason: v.Reason, VerdictKey: verdictKeys[v.Verdict], Tone: "warn"}
		switch v.Verdict {
		case store.VerdictMet:
			row.Tone = "ok"
		case store.VerdictNotMet:
			row.Tone = "dan"
		}
		if kind, ref, ok := strings.Cut(v.Proof, ":"); ok && ref != "" {
			row.Proof = kind + " " + ref
		}
		out = append(out, row)
	}
	return out
}
