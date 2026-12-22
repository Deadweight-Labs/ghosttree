package workflow

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/gitanchor"
	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	"github.com/Deadweight-Labs/ghosttree/internal/pain"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Results that apply without a person (KN-6055): the check a person's click
// adds for a verdict on an entry, the later application of proposals that were
// open before their kind was switched on, and the way back of the kinds whose
// effect is a change to something that exists.

// applyAuto applies a result at the run. A verdict on an entry needs the rights
// over the entry that a person who accepts it needs; here the account the run
// acts for has to hold them.
func (w writer) applyAuto(r Result) (string, error) {
	if isBranchKnowledgeKind(r.Kind) {
		k, err := w.st.KnowledgeByID(r.KnowledgeID)
		if err != nil {
			return "", err
		}
		if err := checkVerdictActor(w.st, w.run.Project, w.account, k, r); err != nil {
			return "", ErrProposalAuthorGone
		}
	}
	return w.apply(r, 0)
}

// validDescription checks a description of a file: a path, a text of the shape
// the gardener's have, and no description that stands there already.
func validDescription(st *store.Store, project string, r Result) string {
	if !store.ValidGhostPath(r.Path) {
		return store.ResultBadTarget
	}
	if _, why := store.CleanGhostDescription(r.Body); why != "" {
		return store.ResultInvalid
	}
	if _, err := st.GhostFileByPath(project, r.Path); !errors.Is(err, sql.ErrNoRows) {
		return store.ResultBadTarget
	}
	return ""
}

func (w writer) applyDescription(r Result) (string, error) {
	desc, why := store.CleanGhostDescription(r.Body)
	if why != "" {
		return "", errors.New("not a description")
	}
	if _, err := w.st.PutGhostFile(store.GhostFile{Project: w.run.Project, Path: r.Path, Kind: "file", Description: desc,
		Person: w.person, Harness: Harness, SessionRef: w.ref(), GitAnchor: gitanchor.Web()}); err != nil {
		return "", err
	}
	return r.Path, nil
}

// SweepReport counts what ApplyOpenProposals did.
type SweepReport struct{ Applied, Closed, Failed int }

// ApplyOpenProposals applies the open proposals of a project whose kind applies
// by itself now, as an accepting click of the owner by would, but as automatic
// results. Only proposals of workflow runs are touched, and none from a private
// session. One whose target is settled or gone is closed (REQ-918), unless a
// person reopened it before; any other that cannot be applied stays open with
// its reason.
func ApplyOpenProposals(st *store.Store, project string, by int64) (SweepReport, error) {
	var rep SweepReport
	policy := st.WorkflowPolicyOfProject(project)
	pa := st.Access(store.Principal{ID: fmt.Sprintf("person:%d", by), TokenKind: store.WebSessionKind})
	results, err := st.OpenWorkflowResults(project)
	if err != nil {
		return rep, err
	}
	for _, res := range results {
		// The chronicle has no switch: its entries always apply (KN-5766).
		if (!policy.Auto(res.Kind) && res.Kind != ResultChronicle) || slices.Contains(policy.DenyKinds, res.Kind) {
			continue
		}
		note, err := st.KnowledgeByID(res.NoteID)
		if err != nil || note.Harness != Harness || !store.ReservedForWorkflowRun(note.SessionRef) {
			// What the gardener and the distiller filed has rules of its own.
			continue
		}
		if err := applyOpen(st, pa, res, note, by); err != nil {
			reason := applyFailure(st, res, err)
			if err := st.RecordApplyFailure(res.NoteID, project, reason); err != nil {
				return rep, err
			}
			if reason != store.ApplyOutdated || res.UndoneAt != "" || pa.CheckKnowledge(note, store.ActEdit) != nil {
				rep.Failed++
				continue
			}
			switch err := st.CloseOutdatedProposal(note.ID, by, note.SessionRef+" (automatic)", nil); {
			case err == nil:
				rep.Closed++
			case errors.Is(err, store.ErrNotCurrent), errors.Is(err, store.ErrWorkflowResult):
				rep.Failed++ // somebody decided it meanwhile
			default:
				return rep, err
			}
			continue
		}
		rep.Applied++
		if err := st.ClearApplyFailure(res.NoteID); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// errChronicleLocked: the text fails the lock for entries nobody read before.
var errChronicleLocked = errors.New("the chronicle entry needs a reader")

func applyOpen(st *store.Store, pa *store.ProjectAccess, res store.WorkflowResult, note store.Knowledge, by int64) error {
	if note.Status != "active" || note.Confidence != "staged" {
		return ErrProposalChanged
	}
	if err := pa.CheckKnowledge(note, store.ActVerify); err != nil {
		return err
	}
	if res.Kind == ResultChronicle {
		var r Result
		if json.Unmarshal([]byte(res.Payload), &r) != nil {
			return ErrNotProposal
		}
		if store.CheckChronicleAuto(r.Title, r.Body, r.Open) != nil {
			return errChronicleLocked
		}
	}
	if _, err := acceptProposal(st, note.ID, by, store.ResultAuto); err != nil {
		return err
	}
	// An entry of knowledge is the note itself and starts quarantined, as one a
	// run applies does. Any other note has done its work and is archived.
	patch := map[string]string{"status": "deprecated"}
	if res.Kind == ResultKnowledge {
		patch = map[string]string{"confidence": "quarantined"}
	}
	return st.UpdateKnowledgeBy(note.ID, patch, note.SessionRef+" (automatic)")
}

// settledCodes are the refusals that say the target of a proposal is closed. Any
// other refusal is about the proposal itself (its text holds a secret, it is too
// long) or passes (somebody else wrote at the same moment) and closes nothing.
var settledCodes = []string{"request_terminal", "criterion_terminal", "idea_closed", "feature_retired"}

// targetMissing says whether something the proposal is about no longer exists. It
// asks the store and not the refusal: "not found" is also the answer to an account
// that may not read the target, and to a read that failed.
func targetMissing(st *store.Store, res store.WorkflowResult) (bool, error) {
	var r Result
	if err := json.Unmarshal([]byte(res.Payload), &r); err != nil {
		return false, err
	}
	pkg := r.PackageID
	if r.Kind != ResultFollowUp {
		pkg = 0 // any other kind applies without its package
	}
	for _, t := range []struct {
		kind string
		id   int64
	}{{"request", r.RequestID}, {"request", r.OtherID}, {"idea", r.IdeaID}, {"feature", r.FeatureID}, {"knowledge", r.KnowledgeID}, {"pain", r.PainID}, {"package", pkg}} {
		if t.id <= 0 {
			continue
		}
		if there, err := st.ObjectExists(t.kind, t.id); err != nil || !there {
			return err == nil, err
		}
	}
	if r.Kind != ResultCriterionMet {
		return false, nil
	}
	_, _, err := st.CriterionIDOf(r.RequestID, r.Criterion)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return false, err
}

// notFound is the reason when an application found something missing: outdated
// only when the target really is gone.
func notFound(st *store.Store, res store.WorkflowResult, refused bool) string {
	missing, err := targetMissing(st, res)
	switch {
	case err == nil && missing:
		return store.ApplyOutdated
	case err == nil && refused:
		return store.ApplyNoRight
	}
	return store.ApplyFailed
}

// applyFailure is the code of the reason a proposal could not be applied.
func applyFailure(st *store.Store, res store.WorkflowResult, err error) string {
	code := requestdomain.Code(err)
	switch {
	case errors.Is(err, errChronicleLocked):
		return store.ApplyLocked
	case errors.Is(err, ErrNotProposal):
		return store.ApplyPurged
	case errors.Is(err, ErrProposalAuthorGone):
		return store.ApplyAuthorGone
	case errors.Is(err, ErrProposalChanged), errors.Is(err, store.ErrWorkflowResult):
		return store.ApplyChanged
	case errors.Is(err, store.ErrAccessForbidden), errors.Is(err, store.ErrAccessNotFound):
		return store.ApplyNoRight
	case slices.Contains(settledCodes, code):
		return store.ApplyOutdated
	case strings.HasSuffix(code, "_not_found"):
		return notFound(st, res, true)
	case errors.Is(err, sql.ErrNoRows):
		return notFound(st, res, false)
	}
	return store.ApplyFailed
}

// undoApplied takes back a result whose effect was a change to something that
// exists. Each looks first whether the run's change still stands.
func undoApplied(st *store.Store, res store.WorkflowResult, by int64, reason, person string) error {
	if res.Kind == ResultHint {
		n, ok := strings.CutPrefix(res.Ref, hintRefPrefix)
		if !ok {
			return store.ErrWorkflowResult
		}
		return st.WithdrawInboxHints(res.Project, hintKey(res.RunID, n))
	}
	if res.Kind == ResultComment {
		_, c, _ := strings.Cut(res.Ref, "#")
		id, err := strconv.ParseInt(c, 10, 64)
		if err != nil {
			return store.ErrWorkflowResult
		}
		pa, _, err := runAccess(st, res)
		if err != nil {
			return err
		}
		// A comment somebody edited since is no longer the run's.
		if c, err := pa.CommentView(id); err != nil {
			return err
		} else if c.Revision > 1 {
			return store.ErrApplyUndo
		}
		_, err = pa.DeleteComment(id, store.CommentActor{Person: person})
		return err
	}
	var r Result
	if res.Payload == "" || json.Unmarshal([]byte(res.Payload), &r) != nil {
		return store.ErrWorkflowResult
	}
	switch res.Kind {
	case ResultCriterionMet:
		_, c, _ := strings.Cut(res.Ref, "#")
		id, err := strconv.ParseInt(c, 10, 64)
		if err != nil {
			return store.ErrWorkflowResult
		}
		_, ref := splitProof(r.Proof)
		if err := st.UndoMetCriterion(id, ref, reason, person); err != nil {
			return err
		}
		return reopenPackageClose(st, r.PackageID)
	case ResultPainClose:
		return undoPainClose(st, res, r, reason, person)
	case ResultRequirement:
		return undoRequirement(st, res, r, by, person)
	case ResultDescription:
		ok, err := st.UndoGardenGhost(res.Project, r.Path, store.WorkflowRunRefPrefix+strconv.FormatInt(res.RunID, 10))
		if err == nil && !ok {
			err = store.ErrWorkflowResult
		}
		return err
	}
	return store.ErrWorkflowResult
}

// reopenPackageClose is the counterpart of settlePackage: a package that was
// complete has an open required criterion again.
func reopenPackageClose(st *store.Store, packageID int64) error {
	if packageID <= 0 {
		return nil
	}
	d, err := st.PackageByID(packageID)
	if err != nil || d.CloseState != requestdomain.CloseComplete {
		return nil
	}
	open, err := st.OpenRequiredCriteria(packageID)
	if err != nil || len(open) == 0 {
		return err
	}
	return st.SetPackageClose(packageID, requestdomain.CloseUnchecked, 0, d.CloseRun)
}

// undoPainClose puts a pain back to what it was before the run mitigated it,
// if the run's change is the latest one.
func undoPainClose(st *store.Store, res store.WorkflowResult, r Result, reason, person string) error {
	pa, account, err := runAccess(st, res)
	if err != nil {
		return err
	}
	d, err := pa.PainDetailView(r.PainID)
	if err != nil {
		return err
	}
	var states []pain.Event
	for _, e := range d.Events {
		if e.ToState != "" {
			states = append(states, e)
		}
	}
	slices.SortFunc(states, func(x, y pain.Event) int { return int(x.ID - y.ID) })
	n := len(states)
	if n == 0 || d.Pain.State != pain.Mitigated || states[n-1].Note != painCloseNote(res.RunID) {
		return store.ErrWorkflowResult
	}
	by := pain.Actor{AccountID: account, Person: person}
	if states[n-1].FromState != pain.Mitigated {
		_, err = pa.SetPainState(r.PainID, pain.Active, "", pain.Evidence{}, reason, by)
		return err
	}
	if n < 2 || states[n-2].ToState != pain.Mitigated {
		return store.ErrWorkflowResult
	}
	was := states[n-2]
	_, err = pa.SetPainState(r.PainID, pain.Mitigated, was.Remaining, pain.Evidence{Kind: was.EvidenceKind, Ref: was.EvidenceRef}, reason, by)
	return err
}

// undoRequirement writes a version of the concept without the requirement, as
// the person who takes it back and with their right to change the concept: from
// the approval of an idea on, that is more than the right to review.
func undoRequirement(st *store.Store, res store.WorkflowResult, r Result, by int64, person string) error {
	pa := st.Access(store.Principal{ID: fmt.Sprintf("person:%d", by), Label: person, TokenKind: store.WebSessionKind})
	cur, _, err := pa.IdeaConcept(r.IdeaID, 0)
	if err != nil {
		return err
	}
	reqs := slices.Clone(cur.Concept.Requirements)
	at := -1
	for i, q := range reqs {
		if normalizeSpace(q) == normalizeSpace(r.Title) {
			at = i
		}
	}
	if at < 0 {
		return store.ErrWorkflowResult
	}
	reqs = slices.Delete(reqs, at, at+1)
	_, _, err = pa.PutIdeaConcept(r.IdeaID, store.PutIdeaConceptInput{Patch: idea.ConceptPatch{Requirements: &reqs}, Base: cur.Revision,
		Message: fmt.Sprintf("Anforderung aus Workflow-Lauf %d zurückgenommen", res.RunID), Actor: idea.Actor{AccountID: by, Person: person}})
	return err
}
