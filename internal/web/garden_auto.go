package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/knref"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// The automatic approvals of the gardener's proposals (REQ-624, KN-6055). A
// rule applies a proposal through the plan of the review page, so that every
// check a person's click passes applies here too. What it does beyond the click
// is less: nothing that touches a private session, and the proposal ends as
// trusted with nobody as its confirmer, never as verified.

// Target kinds of store.GardenAuto.
const (
	autoProof      = "criterion"
	autoCriterion  = "criterion_met"
	autoGhost      = "ghost"
	autoRegression = "regression"
	autoMerge      = "merge"
	autoStale      = "stale"
	autoCorrection = "correction"
	autoNote       = "note"
)

// gardenUndo is what an undo needs beyond the before and after of the log.
type gardenUndo struct {
	Links      []store.KnowledgeLink `json:"links,omitempty"`
	Ghost      *store.GhostFile      `json:"ghost,omitempty"`
	Regression string                `json:"regression,omitempty"`
	Status     string                `json:"status,omitempty"`
	// Version is the version of the entry a correction replaced.
	Version int64 `json:"version,omitempty"`
}

func (u gardenUndo) String() string {
	raw, _ := json.Marshal(u)
	return string(raw)
}

// Why a rule leaves a proposal open that a person may still decide.
var (
	// errPrivateTarget: the proposal is about something private or held back.
	errPrivateTarget = errors.New("the target of the proposal is private or held back")
	// errVerified: a person verified the entry the proposal would change.
	errVerified = errors.New("a person verified the entry")
	// errTargetChanged: the entry was changed after the proposal was written.
	errTargetChanged = errors.New("the entry changed after the proposal")
	// errNeedsPerson: the proposal has no effect of its own; it asks for a judgement.
	errNeedsPerson = errors.New("the proposal needs a judgement")
	// errTakenBack: a person took the same change to the same target back before.
	errTakenBack = errors.New("a person took this change back before")
	// errWaits: a proposal of "outdated" is not a day old yet.
	errWaits = errors.New("the proposal waits a day")
)

// applyFailureKeys are the texts of the reasons a proposal was not applied.
var applyFailureKeys = map[string]string{
	store.ApplyOutdated: "wf.apply.why.outdated", store.ApplyChanged: "wf.apply.why.changed", store.ApplyUnvouched: "wf.apply.why.unvouched",
	store.ApplyNoRight: "wf.apply.why.no_right", store.ApplyPrivate: "wf.apply.why.private", store.ApplyAuthorGone: "wf.apply.why.author_gone",
	store.ApplyPurged: "wf.apply.why.purged", store.ApplyLocked: "wf.apply.why.locked", store.ApplyFailed: "wf.apply.why.failed",
	store.ApplyVerified: "wf.apply.why.verified", store.ApplyNeedsPerson: "wf.apply.why.needs_person", store.ApplyUndone: "wf.apply.why.undone",
	store.ApplyWaiting: "wf.apply.why.waiting", store.ApplyDailyCap: "wf.apply.why.daily_cap", store.ApplyUnsynced: "wf.apply.why.unsynced",
}

func gardenFailure(err error) string {
	switch {
	case errors.Is(err, errPrivateTarget):
		return store.ApplyPrivate
	case errors.Is(err, errVerified):
		return store.ApplyVerified
	case errors.Is(err, errTargetChanged), errors.Is(err, store.ErrNotCurrent):
		return store.ApplyChanged
	case errors.Is(err, errNeedsPerson), errors.Is(err, errKeepUnconfirmed):
		return store.ApplyNeedsPerson
	case errors.Is(err, errTakenBack):
		return store.ApplyUndone
	case errors.Is(err, errWaits):
		return store.ApplyWaiting
	case errors.Is(err, errNotGardens):
		return store.ApplyUnvouched
	case errors.Is(err, store.ErrProofUnsynced):
		return store.ApplyUnsynced
	case errors.Is(err, errNothingToDo):
		return store.ApplyOutdated
	case errors.Is(err, store.ErrAccessForbidden), errors.Is(err, store.ErrAccessNotFound):
		return store.ApplyNoRight
	}
	return store.ApplyFailed
}

// applyGardenAuto approves, for one namespace, the open proposals of the
// gardener that a switched-on rule covers, and returns how many.
func (a *app) applyGardenAuto(g store.GardenSettings) int {
	applied, _, _ := a.applyGardenRules(g, false)
	return applied
}

// applyGardenRules acts on the authority of the owner who switched the rules on,
// with that person's rights as they are now (a demoted owner's rules approve
// nothing), and logs every change with what it was before. The first three
// rules take only proposals filed after the rules were last set, unless an owner
// asks for the backlog; GardenRuleAll takes every open one. By themselves the
// rules apply at most g.AutoPerDay proposals per repository in 24 hours; the
// backlog an owner asks for neither has nor uses up that cap. A proposal whose
// target is settled or gone is closed (REQ-918); any other that cannot be applied
// stays open and counts as failed.
func (a *app) applyGardenRules(g store.GardenSettings, backlog bool) (applied, closed, failed int) {
	// The rules act only on repositories an owner picked by name; "all
	// repositories" approves nothing on its own.
	if !g.Enabled || len(g.Rules) == 0 || g.UpdatedBy <= 0 || len(g.Repos) == 0 {
		return 0, 0, 0
	}
	enabler := "person:" + strconv.FormatInt(g.UpdatedBy, 10)
	if !store.OrgRoleHas(a.store.OrgRole(g.OrgID, enabler), store.RightOrgAI) {
		return 0, 0, 0
	}
	acct, err := a.store.AccountByPrincipalID(enabler)
	if err != nil {
		return 0, 0, 0
	}
	a.autoApply.Lock()
	defer a.autoApply.Unlock()
	pa := a.store.Access(store.Principal{ID: enabler, Label: acct.Name, TokenKind: store.WebSessionKind})
	by := store.RuleAuthor(acct.Name)
	all := g.HasRule(store.GardenRuleAll)
	projects, _ := a.store.ListProjects(enabler, g.OrgID)
	for _, p := range projects {
		if !slices.Contains(g.Repos, p.Remote) {
			continue
		}
		notes, err := a.store.OpenGardenerNotes(p.Remote)
		if err != nil {
			continue
		}
		used, err := a.store.GardenAutoCountSince(p.Remote, time.Now().Add(-24*time.Hour))
		if err != nil {
			continue
		}
		for _, note := range notes {
			if a.store.GardenAutoNoted(note.ID) || (!all && !backlog && note.CreatedAt < g.UpdatedAt) {
				continue
			}
			// Taken over by the machine check and taken back by a person: theirs.
			if _, ok := a.store.GardenerCheckOfNote(note.ID); ok {
				continue
			}
			if !backlog && used >= g.AutoPerDay {
				if all && a.store.ApplyFailure(note.ID) == "" {
					_ = a.store.RecordApplyFailure(note.ID, note.Scope.Project, store.ApplyDailyCap)
				}
				continue
			}
			var e store.GardenAuto
			if all {
				e, err = a.approveAny(pa, note, by)
				e.Rule = store.GardenRuleAll
			} else {
				var ok bool
				if e, ok, err = a.autoApprove(pa, g, note, by); !ok {
					continue // no rule covers it, or its narrow check does not hold
				}
			}
			if err == nil {
				e.Backlog = backlog
				err = a.logGardenAuto(e, g, note, by, enabler)
			}
			if err != nil {
				reason := gardenFailure(err)
				_ = a.store.RecordApplyFailure(note.ID, note.Scope.Project, reason)
				if reason == store.ApplyOutdated && a.closeOutdated(pa, g, note, by, backlog) == nil {
					closed++
				} else {
					failed++
				}
				continue
			}
			applied, used = applied+1, used+1
			_ = a.store.ClearApplyFailure(note.ID)
		}
	}
	return applied, closed, failed
}

// closeOutdated closes a note whose target is settled or gone, with the right and
// the effect of a person's no on the review page, and logs it in the same step: the
// log is the way back and keeps the rules from closing again what a person reopened.
func (a *app) closeOutdated(pa *store.ProjectAccess, g store.GardenSettings, note store.Knowledge, by string, backlog bool) error {
	plan := planDecision(pa, note, "reject", by, "")
	if err := pa.CheckKnowledge(note, plan.act); err != nil {
		return err
	}
	return a.store.CloseOutdatedProposal(note.ID, g.UpdatedBy, by, &store.GardenAuto{OrgID: g.OrgID, Rule: store.GardenRuleAll, NoteID: note.ID, Project: note.Scope.Project,
		TargetKind: store.GardenAutoClosed, TargetID: knref.Format(note.ID), After: store.ApplyOutdated, EnabledBy: g.UpdatedBy, Backlog: backlog})
}

// reopenClosed opens a proposal again that was closed as outdated, before a person
// restores its note; any other note passes unchanged.
func (a *app) reopenClosed(r *http.Request, note store.Knowledge) error {
	if e, ok := a.store.SystemResultAuto(store.WorkflowResult{NoteID: note.ID}); ok {
		if e.TargetKind != store.GardenAutoClosed || e.UndoneAt != "" {
			return nil
		}
		return a.takeBackGardenAuto(e.ID, browserPrincipal(r).ID)
	}
	if _, err := a.store.ClosedResultOfNote(note.ID); err != nil {
		return nil
	}
	return a.store.ReopenOutdatedProposal(note.ID, a.accountNumber(r), personOf(r))
}

// logGardenAuto logs an applied proposal and closes its note. Without a log
// there is no way back, so an effect that cannot be logged is reverted.
func (a *app) logGardenAuto(e store.GardenAuto, g store.GardenSettings, note store.Knowledge, by, enabler string) error {
	e.OrgID, e.NoteID, e.Project, e.EnabledBy = g.OrgID, note.ID, note.Scope.Project, g.UpdatedBy
	id, err := a.store.RecordGardenAuto(e)
	if err != nil {
		if rerr := a.revertGardenAuto(e, enabler); rerr != nil {
			return errors.Join(err, rerr)
		}
		return err
	}
	if err := a.store.UpdateKnowledgeBy(note.ID, map[string]string{"confidence": "trusted", "confirmed_by": ""}, by); err != nil {
		e.ID = id
		return errors.Join(err, a.undoGardenAuto(e, enabler))
	}
	// The closing settles the result of the run it came from as accepted; by a
	// rule it counts as automatic.
	_ = a.store.SettleSystemResultOfNote(note.ID, store.ResultAccepted, store.ResultAuto, g.UpdatedBy)
	return nil
}

// autoApprove applies one note when one of the three narrow rules covers it. ok
// is false for a note that simply waits for a person; an error comes only with a
// change a person took back before, which the note then says.
func (a *app) autoApprove(pa *store.ProjectAccess, g store.GardenSettings, note store.Knowledge, by string) (store.GardenAuto, bool, error) {
	var e store.GardenAuto
	var err error
	switch {
	case strings.HasPrefix(note.SessionRef, gardenCriterionRef) && g.HasRule(store.GardenRuleProof):
		e, err = a.approveProof(pa, note, by)
		e.Rule = store.GardenRuleProof
	case strings.HasPrefix(note.SessionRef, gardenGhostRef) && g.HasRule(store.GardenRuleDescription):
		// Only where there was no description at all: one a person wrote is
		// never replaced by this rule.
		plan, perr := a.planDescribe(pa, note)
		if perr != nil || plan.hadOld || plan.facts.Was != "keine" {
			return e, false, nil
		}
		e, err = a.approveDescribe(plan, by)
		e.Rule = store.GardenRuleDescription
	case strings.HasPrefix(note.SessionRef, gardenRegressionRef) && g.HasRule(store.GardenRuleTest):
		plan, perr := a.planCover(pa, note)
		if perr != nil || plan.state != "covered" {
			return e, false, nil
		}
		e, err = a.approveCover(plan)
		e.Rule = store.GardenRuleTest
	default:
		return e, false, nil
	}
	if errors.Is(err, errTakenBack) {
		return e, true, err
	}
	return e, err == nil, nil
}

// takenBack refuses a change that a person took back before, whatever rule made
// it: an undo touches the target, so the gardener sees it as changed and proposes
// the same again under a new note. same says whether a logged change was to the
// same target.
func (a *app) takenBack(project, kind string, same func(store.GardenAuto) bool) error {
	undone, err := a.store.GardenAutoUndone(project, kind)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(undone, same) {
		return errTakenBack
	}
	return nil
}

func sameTarget(id string) func(store.GardenAuto) bool {
	return func(e store.GardenAuto) bool { return e.TargetID == id }
}

// changedSince says whether an entry was changed after the gardener may have read
// it. It reads the entries when a run starts and files its notes at the end, up to
// hours later, so what counts is the start of the run and not the note.
func (a *app) changedSince(k, note store.Knowledge) bool {
	return parseTime(k.UpdatedAt).After(parseTime(a.store.GardenReadAt(note)))
}

// mayReadLogged says whether the viewer may read the texts a line of the log
// quotes: those of the note, and for a correction two versions of its entry. They
// follow the rule of the history, not that of the project's list.
func (a *app) mayReadLogged(pa *store.ProjectAccess, e store.GardenAuto) bool {
	ids := []int64{e.NoteID}
	if e.TargetKind == autoCorrection {
		id, _ := knref.Parse(e.TargetID)
		ids = append(ids, id)
	}
	for _, id := range ids {
		if k, err := a.store.KnowledgeByID(id); err != nil || !pa.CanSeeKnowledgeHistory(k) {
			return false
		}
	}
	return true
}

// approveAny applies one note of any kind the way the review page would. A note
// that would change nothing stays open: accepted, it would be gone unread.
func (a *app) approveAny(pa *store.ProjectAccess, note store.Knowledge, by string) (store.GardenAuto, error) {
	var none store.GardenAuto
	if err := a.gardenerNote(note); err != nil {
		return none, err
	}
	switch {
	case strings.HasPrefix(note.SessionRef, gardenCriterionRef):
		plan, err := a.planCriterion(pa, note)
		if errors.Is(err, errNothingToDo) {
			// Met already: the note may still replace a proof that vanished.
			return a.approveProof(pa, note, by)
		}
		if err != nil {
			return none, err
		}
		if pa.RequestHeldOwner(plan.ref) {
			return none, errPrivateTarget
		}
		if err := a.takenBack(note.Scope.Project, autoCriterion, sameTarget(strconv.FormatInt(plan.criterion.ID, 10))); err != nil {
			return none, err
		}
		evidence, err := a.applyCriterion(plan, "automatisch freigegeben, Regel von "+by, by)
		if err != nil {
			return none, err
		}
		return store.GardenAuto{TargetKind: autoCriterion, TargetID: strconv.FormatInt(plan.criterion.ID, 10),
			Before: fmt.Sprintf("AC-%d.%d", plan.request.Request.ID, plan.criterion.Number), After: evidence}, nil
	case strings.HasPrefix(note.SessionRef, gardenGhostRef):
		plan, err := a.planDescribe(pa, note)
		if err != nil {
			return none, err
		}
		if plan.unseen {
			return none, errNeedsPerson
		}
		return a.approveDescribe(plan, by)
	}
	targets, err := a.gardenTargets(note)
	if err != nil {
		return none, err
	}
	if kind, _, ok := parseRelationRef(note.SessionRef); ok {
		if kind != gardenKindDuplicate {
			return none, errNeedsPerson // which of the two is right is no rule's to say
		}
		plan, err := a.planMerge(pa, note)
		if err != nil {
			return none, err
		}
		return a.approveMerge(pa, plan, by)
	}
	_, cover, _ := parseRegressionRef(note.SessionRef)
	if cover == gardenKindExisting || cover == gardenKindUntestable {
		plan, err := a.planCover(pa, note)
		if err != nil {
			return none, err
		}
		return a.approveCover(plan)
	}
	if len(targets) == 1 && strings.HasPrefix(note.SessionRef, gardenCheckRef) {
		if strings.HasPrefix(note.Title, "[Gärtner] Veraltet? ") {
			return a.approveStale(pa, note, targets[0], by)
		}
		return a.approveCorrection(pa, note, targets[0], by)
	}
	if cover != gardenKindSketch {
		return none, errNeedsPerson
	}
	// The sketch of a test is what its note says: the plain approval, the note
	// itself takes effect.
	plan := planDecision(pa, note, "approve", by, "")
	if err := pa.CheckKnowledge(note, plan.act); err != nil {
		return none, err
	}
	if plan.act != store.ActVerify {
		return none, errPrivateTarget // held back: its owner releases it
	}
	if plan.conflict {
		return none, errNothingToDo
	}
	return store.GardenAuto{TargetKind: autoNote, TargetID: knref.Format(note.ID), After: ellipsize(gardenReason(note.Body), 200)}, nil
}

// gardenTargets are the entries the reference of a note names, held to those its
// title names. An entry held back from the project is nothing a rule touches.
func (a *app) gardenTargets(note store.Knowledge) ([]store.Knowledge, error) {
	ids := gardenTargetIDs(note.SessionRef)
	if len(ids) == 0 {
		return nil, nil
	}
	if err := a.gardenerVouches(note, ids); err != nil {
		return nil, err
	}
	var out []store.Knowledge
	for _, id := range ids {
		k, err := a.store.KnowledgeByID(id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNothingToDo
		}
		if err != nil {
			return nil, err
		}
		if k.Scope.Project != note.Scope.Project {
			return nil, errNotGardens
		}
		if a.store.EntryHeldBack(k) {
			return nil, errPrivateTarget
		}
		out = append(out, k)
	}
	return out, nil
}

func gardenTargetIDs(ref string) []int64 {
	if _, ids, ok := parseRelationRef(ref); ok {
		return ids
	}
	if id, _, ok := parseRegressionRef(ref); ok {
		return []int64{id}
	}
	if raw, ok := strings.CutPrefix(ref, gardenCheckRef); ok {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			return []int64{id}
		}
	}
	return nil
}

// gardenCheckRef is the reference of a note about one entry (garden.ProposalRef).
const gardenCheckRef = "gardener:check-knowledge:"

// judgedEntry holds the entry a note judged to what every rule needs: it is in
// force, no person verified it, nobody changed it after the note was written, no
// person took the same change back before, and the owner may edit it. A stale
// entry settles only a note that calls it outdated; what else is said about it is
// a person's to judge.
func (a *app) judgedEntry(pa *store.ProjectAccess, note, k store.Knowledge, kind string) error {
	switch {
	case !currentEntry(k), k.Status == "stale" && kind == autoStale:
		return errNothingToDo
	case k.Confidence == "verified":
		return errVerified
	}
	// Before the change: an undo is one, and says more.
	if err := a.takenBack(note.Scope.Project, kind, sameTarget(knref.Format(k.ID))); err != nil {
		return err
	}
	if a.changedSince(k, note) {
		return errTargetChanged
	}
	if k.Status == "stale" {
		return errNeedsPerson
	}
	if err := pa.CheckKnowledge(note, store.ActVerify); err != nil {
		return err
	}
	return pa.CheckKnowledge(k, store.ActEdit)
}

// approveStale marks the entry a note calls outdated as stale, as the machine
// check does: not deleted, and only a day after the note was written.
func (a *app) approveStale(pa *store.ProjectAccess, note, k store.Knowledge, by string) (store.GardenAuto, error) {
	if err := a.judgedEntry(pa, note, k, autoStale); err != nil {
		return store.GardenAuto{}, err
	}
	if time.Since(parseTime(note.CreatedAt)) < store.GardenerCheckStaleDelay {
		return store.GardenAuto{}, errWaits
	}
	if err := a.store.UpdateKnowledgeBy(k.ID, map[string]string{"status": "stale"}, by); err != nil {
		return store.GardenAuto{}, err
	}
	return store.GardenAuto{TargetKind: autoStale, TargetID: knref.Format(k.ID), Before: k.Status, After: "stale", Undo: gardenUndo{Status: k.Status}.String()}, nil
}

// approveCorrection makes the text a note proposes the new version of the entry
// it is about; the confidence stays what it was.
func (a *app) approveCorrection(pa *store.ProjectAccess, note, k store.Knowledge, by string) (store.GardenAuto, error) {
	if err := a.judgedEntry(pa, note, k, autoCorrection); err != nil {
		return store.GardenAuto{}, err
	}
	text, ok := correctedText(note.Body, k.Body)
	if !ok {
		return store.GardenAuto{}, errNeedsPerson
	}
	version, err := a.store.CorrectKnowledge(k.ID, k.Body, text, by)
	if err != nil {
		return store.GardenAuto{}, err
	}
	return store.GardenAuto{TargetKind: autoCorrection, TargetID: knref.Format(k.ID), Before: ellipsize(oneLineText(k.Body), 200), After: ellipsize(oneLineText(text), 200),
		Undo: gardenUndo{Version: version}.String()}, nil
}

const (
	// gardenCorrectionMark is the line before the corrected text (garden.Proposal).
	gardenCorrectionMark = "\nVorgeschlagener Text:\n"
	// gardenEntrySeen is how much of an entry the gardener reads (garden.MaxBodyLen).
	gardenEntrySeen = 5000
)

// correctedText is the text a correction note proposes for an entry, when it can
// stand for the whole entry. The gardener may answer with the corrected sentence
// alone, and it sees only the start of a long entry; either would drop the rest,
// so a text that is much shorter than the entry, or one for an entry the gardener
// did not see whole, is left to a person.
func correctedText(note, was string) (string, bool) {
	_, text, ok := strings.Cut(note, gardenCorrectionMark)
	text, was = strings.TrimSpace(text), strings.TrimSpace(was)
	if !ok || text == "" || text == was || len(was) > gardenEntrySeen {
		return "", false
	}
	return text, 3*utf8.RuneCountInString(text) >= 2*utf8.RuneCountInString(was)
}

// approveProof adds the proposed commit as proof to a met criterion whose
// commit proof vanished; the state of the criterion never changes.
func (a *app) approveProof(pa *store.ProjectAccess, note store.Knowledge, by string) (store.GardenAuto, error) {
	var none store.GardenAuto
	if err := a.gardenerNote(note); err != nil {
		return none, err
	}
	if !openGardenNote(note) {
		return none, errNothingToDo
	}
	if err := pa.CheckKnowledge(note, store.ActVerify); err != nil {
		return none, err
	}
	reqID, criterion, ok := parseCriterionRef(note.SessionRef)
	items, okItems := parseProofItems(note.Body)
	if !ok || !okItems {
		return none, errNotGardens
	}
	// The same gate as a person's click: the criterion belongs to the request
	// the reference names, in the note's project, and the enabler may read and
	// work on that request.
	cref, err := a.store.RequestRef(store.RefCriterion, criterion)
	if errors.Is(err, sql.ErrNoRows) {
		return none, errNothingToDo
	}
	if err != nil {
		return none, err
	}
	if cref.ID != reqID || cref.Project == "" || cref.Project != note.Scope.Project {
		return none, errNotGardens
	}
	obj, visible := pa.RequestObject(cref)
	if !visible {
		return none, store.ErrAccessNotFound
	}
	for _, act := range []store.Action{store.ActRead, store.ActWork} {
		if err := pa.Check(cref.Project, store.ResRequest, act, obj); err != nil {
			return none, err
		}
	}
	if pa.RequestHeldOwner(cref) {
		return none, errPrivateTarget
	}
	kind, ref := recordedProof(items)
	if kind != gardenKindCommit {
		return none, errNothingToDo
	}
	target := strconv.FormatInt(criterion, 10) + ":"
	if err := a.takenBack(note.Scope.Project, autoProof, func(e store.GardenAuto) bool { return strings.HasPrefix(e.TargetID, target) }); err != nil {
		return none, err
	}
	evidence := fmt.Sprintf("%s (Gärtner-Vorschlag %s, automatisch freigegeben, Regel von %s)", ref, knref.Format(note.ID), by)
	evID, err := a.store.ReplaceVanishedEvidence(criterion, note.Scope.Project, evidence, by)
	if errors.Is(err, store.ErrNotVanished) && !errors.Is(err, store.ErrProofUnsynced) {
		return none, errNothingToDo
	}
	if err != nil {
		return none, err
	}
	return store.GardenAuto{TargetKind: autoProof, TargetID: target + strconv.FormatInt(evID, 10), After: evidence}, nil
}

func (a *app) approveDescribe(plan describePlan, by string) (store.GardenAuto, error) {
	if err := a.takenBack(plan.note.Scope.Project, autoGhost, sameTarget(plan.path)); err != nil {
		return store.GardenAuto{}, err
	}
	if err := a.applyDescribe(plan, by); err != nil {
		return store.GardenAuto{}, err
	}
	e := store.GardenAuto{TargetKind: autoGhost, TargetID: plan.path, After: ellipsize(plan.facts.Description, 200)}
	if plan.hadOld {
		old := plan.old
		e.Before, e.Undo = ellipsize(old.Description, 200), gardenUndo{Ghost: &old}.String()
	}
	return e, nil
}

func (a *app) approveCover(plan coverPlan) (store.GardenAuto, error) {
	if err := a.takenBack(plan.note.Scope.Project, autoRegression, sameTarget(strconv.FormatInt(plan.pitfall.ID, 10))); err != nil {
		return store.GardenAuto{}, err
	}
	before := strings.TrimSpace(plan.pitfall.RegressionState + " " + plan.pitfall.RegressionTest)
	if err := a.store.SetRegressionCover(plan.pitfall.ID, plan.state, plan.test); err != nil {
		return store.GardenAuto{}, err
	}
	return store.GardenAuto{TargetKind: autoRegression, TargetID: strconv.FormatInt(plan.pitfall.ID, 10), Before: before, After: plan.test,
		Undo: gardenUndo{Regression: plan.state}.String()}, nil
}

// carries says whether an entry holds everything an older one says: its title and
// its text stand in it word for word (line breaks aside), it is of the same type,
// and it applies in the same places. A test recorded for the older one has to be
// recorded here, too. An entry that is not in force carries nothing: it is not
// delivered.
func carries(keep, old store.Knowledge) bool {
	words := func(s string) string { return " " + strings.Join(strings.Fields(s), " ") + " " }
	text := words(keep.Title + "\n" + keep.Body)
	return keep.Status == "active" && keep.Type == old.Type && slices.Equal(keep.Activation.Paths, old.Activation.Paths) &&
		(old.RegressionState == "" || (keep.RegressionState == old.RegressionState && keep.RegressionTest == old.RegressionTest)) &&
		strings.Contains(text, words(old.Title)) && strings.Contains(text, words(old.Body))
}

// approveMerge replaces the older entries of a duplicate, unless a person verified
// one of them or an entry involved was changed after the note was written: the
// gardener called other texts the same. A replaced entry is no longer delivered and
// its text goes nowhere, so the one that stays has to carry it (REQ-926); "says the
// same" is the judgement of a model, and any other merge waits for a person.
func (a *app) approveMerge(pa *store.ProjectAccess, plan mergePlan, by string) (store.GardenAuto, error) {
	var old []string
	for _, k := range plan.replace {
		if k.Confidence == "verified" {
			return store.GardenAuto{}, errVerified
		}
		old = append(old, knref.Format(k.ID))
	}
	if err := a.takenBack(plan.note.Scope.Project, autoMerge, func(e store.GardenAuto) bool {
		return e.TargetID == knref.Format(plan.keep.ID) && slices.ContainsFunc(strings.Split(e.Before, ", "), func(id string) bool { return slices.Contains(old, id) })
	}); err != nil {
		return store.GardenAuto{}, err
	}
	for _, k := range append([]store.Knowledge{plan.keep}, plan.replace...) {
		if a.changedSince(k, plan.note) {
			return store.GardenAuto{}, errTargetChanged
		}
	}
	for _, k := range plan.replace {
		if !carries(plan.keep, k) {
			return store.GardenAuto{}, errNeedsPerson
		}
	}
	links, err := a.store.SupersededLinks(plan.replaced())
	if err != nil {
		return store.GardenAuto{}, err
	}
	// Without MayJudge: carries has seen that the one that stays has the marks
	// already, and the undo does not touch it.
	if _, err := a.applyMerge(plan, "automatisch freigegeben, Regel von "+by, store.RelationActor{Name: by, AccountID: pa.ViewerAccount(), Via: "web"}); err != nil {
		return store.GardenAuto{}, err
	}
	return store.GardenAuto{TargetKind: autoMerge, TargetID: knref.Format(plan.keep.ID), Before: strings.Join(old, ", "), After: knref.Format(plan.keep.ID),
		Undo: gardenUndo{Links: links}.String()}, nil
}

// undoGardenAuto takes back one logged automatic approval and settles the
// result of the run it belongs to. Callers check the right first (the gardener's
// tab and the run page of the tab Workflows) and hold a.autoApply.
func (a *app) undoGardenAuto(e store.GardenAuto, actor string) error {
	by, ok := store.AccountNumericID(actor)
	if !ok {
		return store.ErrAccessForbidden
	}
	if e.TargetKind == store.GardenAutoClosed {
		// Nothing was applied: the proposal is open again, for a person.
		return a.store.ReopenOutdatedProposal(e.NoteID, by, a.actorName(actor))
	}
	if err := a.revertGardenAuto(e, actor); err != nil {
		return err
	}
	return a.store.FinishGardenUndo(e, by, a.actorName(actor))
}

// takeBackGardenAuto is undoGardenAuto for a person's click: one at a time with
// the passes of the rules, on the log as it is once it is its turn.
func (a *app) takeBackGardenAuto(id int64, actor string) error {
	a.autoApply.Lock()
	defer a.autoApply.Unlock()
	e, err := a.store.GardenAutoByID(id)
	if err != nil {
		return err
	}
	if e.UndoneAt != "" {
		return store.ErrGardenAutoGone
	}
	return a.undoGardenAuto(e, actor)
}

func (a *app) actorName(principal string) string {
	if acct, err := a.store.AccountByPrincipalID(principal); err == nil {
		return acct.Name
	}
	return principal
}

// revertGardenAuto takes the effect of an approval back while it still is what
// the rule left; what somebody changed since stays, and the undo is refused.
func (a *app) revertGardenAuto(e store.GardenAuto, actor string) error {
	var u gardenUndo
	if e.Undo != "" {
		if err := json.Unmarshal([]byte(e.Undo), &u); err != nil {
			return err
		}
	}
	name := a.actorName(actor)
	reason := fmt.Sprintf("automatische Freigabe von %s zurückgenommen", knref.Format(e.NoteID))
	switch e.TargetKind {
	case autoProof:
		// The rule only added a proof; the undo takes exactly that one back.
		c, ev, _ := strings.Cut(e.TargetID, ":")
		cid, _ := strconv.ParseInt(c, 10, 64)
		eid, _ := strconv.ParseInt(ev, 10, 64)
		return a.store.RemoveAutoEvidence(eid, cid, e.After)
	case autoCriterion:
		cid, _ := strconv.ParseInt(e.TargetID, 10, 64)
		return a.store.UndoMetCriterion(cid, e.After, reason, name)
	case autoGhost:
		written := gardenGhostWrittenRef + strconv.FormatInt(e.NoteID, 10)
		if u.Ghost != nil {
			return a.store.RestoreGardenGhost(*u.Ghost, written)
		}
		_, err := a.store.UndoGardenGhost(e.Project, e.TargetID, written)
		return err
	case autoRegression:
		// Only while the pitfall still carries what the rule set.
		wrote := u.Regression
		if wrote == "" {
			wrote = "covered"
		}
		kid, _ := strconv.ParseInt(e.TargetID, 10, 64)
		if k, err := a.store.KnowledgeByID(kid); err != nil || k.RegressionState != wrote || k.RegressionTest != e.After {
			return store.ErrGardenAutoGone
		}
		state, test, _ := strings.Cut(e.Before, " ")
		return a.store.TakeBackRegressionCover(kid, state, test)
	case autoMerge:
		account, _ := store.AccountNumericID(actor)
		_, err := a.store.RevertGardenMerge(e, store.RelationActor{Name: name, AccountID: account, Via: "web"})
		return err
	case autoStale:
		id, ok := knref.Parse(e.TargetID)
		k, err := a.store.KnowledgeByID(id)
		if !ok || err != nil || k.Status != "stale" || u.Status == "" {
			return store.ErrGardenAutoGone
		}
		return a.store.UpdateKnowledgeBy(id, map[string]string{"status": u.Status}, name)
	case autoCorrection:
		id, ok := knref.Parse(e.TargetID)
		if !ok {
			return store.ErrGardenAutoGone
		}
		return a.store.RestoreKnowledgeVersion(id, u.Version, name)
	case autoNote:
		// The note is the effect; undoGardenAuto withdraws it.
		if k, err := a.store.KnowledgeByID(e.NoteID); err != nil || k.Status != "active" || k.ConfirmedBy != "" {
			return store.ErrGardenAutoGone
		}
		return nil
	}
	return store.ErrGardenAutoGone
}

// orgApplyOpen applies once what was open before the rules and kinds were
// switched on (POST /ui/orgs/apply-open): the gardener's proposals the rules
// cover and the workflow proposals of the kinds that apply by themselves. Only
// an owner asks for it, from an interactive session.
func (a *app) orgApplyOpen(w http.ResponseWriter, r *http.Request) {
	o, err := a.formOrg(r)
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	me := browserPrincipal(r).ID
	if !store.OrgRoleHas(a.store.OrgRole(o.ID, me), store.RightOrgAI) {
		a.orgFailure(w, r, store.ErrNotOrgOwner)
		return
	}
	g, _ := a.store.GardenSettingsFor(o.ID)
	applied, closed, failed := a.applyGardenRules(g, true)
	projects, err := a.store.ListProjects(me, o.ID)
	if err != nil {
		a.orgFailure(w, r, err)
		return
	}
	a.autoApply.Lock()
	defer a.autoApply.Unlock()
	for _, p := range projects {
		rep, err := workflow.ApplyOpenProposals(a.store, p.Remote, a.accountNumber(r))
		if err != nil {
			a.orgFailure(w, r, err)
			return
		}
		applied, closed, failed = applied+rep.Applied, closed+rep.Closed, failed+rep.Failed
	}
	a.orgDone(w, r, o.Slug, "applied", doneNote{Text: a.langFor(r).msg("wf.apply.done", applied, closed, failed)})
}
