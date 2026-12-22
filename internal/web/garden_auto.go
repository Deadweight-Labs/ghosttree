package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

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
	autoNote       = "note"
)

// gardenUndo is what an undo needs beyond the before and after of the log.
type gardenUndo struct {
	Links      []store.KnowledgeLink `json:"links,omitempty"`
	Ghost      *store.GhostFile      `json:"ghost,omitempty"`
	Regression string                `json:"regression,omitempty"`
	Status     string                `json:"status,omitempty"`
}

func (u gardenUndo) String() string {
	raw, _ := json.Marshal(u)
	return string(raw)
}

// errPrivateTarget: the proposal is about something private or held back.
var errPrivateTarget = errors.New("the target of the proposal is private or held back")

// applyFailureKeys are the texts of the reasons a proposal was not applied.
var applyFailureKeys = map[string]string{
	store.ApplyOutdated: "wf.apply.why.outdated", store.ApplyChanged: "wf.apply.why.changed", store.ApplyUnvouched: "wf.apply.why.unvouched",
	store.ApplyNoRight: "wf.apply.why.no_right", store.ApplyPrivate: "wf.apply.why.private", store.ApplyAuthorGone: "wf.apply.why.author_gone",
	store.ApplyPurged: "wf.apply.why.purged", store.ApplyLocked: "wf.apply.why.locked", store.ApplyFailed: "wf.apply.why.failed",
}

func gardenFailure(err error) string {
	switch {
	case errors.Is(err, errPrivateTarget):
		return store.ApplyPrivate
	case errors.Is(err, errNotGardens):
		return store.ApplyUnvouched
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
	applied, _ := a.applyGardenRules(g, false)
	return applied
}

// applyGardenRules acts on the authority of the owner who switched the rules on,
// with that person's rights as they are now (a demoted owner's rules approve
// nothing), and logs every change with what it was before. The first three
// rules take only proposals filed after the rules were last set, unless an owner
// asks for the backlog; GardenRuleAll takes every open one.
func (a *app) applyGardenRules(g store.GardenSettings, backlog bool) (applied, failed int) {
	// The rules act only on repositories an owner picked by name; "all
	// repositories" approves nothing on its own.
	if !g.Enabled || len(g.Rules) == 0 || g.UpdatedBy <= 0 || len(g.Repos) == 0 {
		return 0, 0
	}
	enabler := "person:" + strconv.FormatInt(g.UpdatedBy, 10)
	if !store.OrgRoleHas(a.store.OrgRole(g.OrgID, enabler), store.RightOrgAI) {
		return 0, 0
	}
	acct, err := a.store.AccountByPrincipalID(enabler)
	if err != nil {
		return 0, 0
	}
	a.autoApply.Lock()
	defer a.autoApply.Unlock()
	pa := a.store.Access(store.Principal{ID: enabler, Label: acct.Name, TokenKind: store.WebSessionKind})
	by := acct.Name + " (Regel, automatisch)"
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
		for _, note := range notes {
			if a.store.GardenAutoNoted(note.ID) || (!all && !backlog && note.CreatedAt < g.UpdatedAt) {
				continue
			}
			// Taken over by the machine check and taken back by a person: theirs.
			if _, ok := a.store.GardenerCheckOfNote(note.ID); ok {
				continue
			}
			var e store.GardenAuto
			if all {
				e, err = a.approveAny(pa, note, by)
				e.Rule = store.GardenRuleAll
			} else {
				var ok bool
				if e, ok = a.autoApprove(pa, g, note, by); !ok {
					continue // no rule covers it, or its narrow check does not hold
				}
			}
			if err == nil {
				err = a.logGardenAuto(e, g, note, by, enabler)
			}
			if err != nil {
				failed++
				_ = a.store.RecordApplyFailure(note.ID, note.Scope.Project, gardenFailure(err))
				continue
			}
			applied++
			_ = a.store.ClearApplyFailure(note.ID)
		}
	}
	return applied, failed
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

// autoApprove applies one note when one of the three narrow rules covers it.
func (a *app) autoApprove(pa *store.ProjectAccess, g store.GardenSettings, note store.Knowledge, by string) (store.GardenAuto, bool) {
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
			return e, false
		}
		e, err = a.approveDescribe(plan, by)
		e.Rule = store.GardenRuleDescription
	case strings.HasPrefix(note.SessionRef, gardenRegressionRef) && g.HasRule(store.GardenRuleTest):
		plan, perr := a.planCover(pa, note)
		if perr != nil || plan.state != "covered" {
			return e, false
		}
		e, err = a.approveCover(plan)
		e.Rule = store.GardenRuleTest
	default:
		return e, false
	}
	return e, err == nil
}

// approveAny applies one note of any kind the way the review page would.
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
		return a.approveDescribe(plan, by)
	}
	targets, err := a.gardenTargets(note)
	if err != nil {
		return none, err
	}
	if kind, _, ok := parseRelationRef(note.SessionRef); ok && kind == gardenKindDuplicate {
		plan, err := a.planMerge(pa, note)
		if err != nil {
			return none, err
		}
		return a.approveMerge(pa, plan, by)
	}
	if _, kind, ok := parseRegressionRef(note.SessionRef); ok && (kind == gardenKindExisting || kind == gardenKindUntestable) {
		plan, err := a.planCover(pa, note)
		if err != nil {
			return none, err
		}
		return a.approveCover(plan)
	}
	// Everything else is the plain approval: the note itself takes effect.
	plan := planDecision(pa, note, "approve", by, "")
	if err := pa.CheckKnowledge(note, plan.act); err != nil {
		return none, err
	}
	if plan.conflict || plan.act != store.ActVerify {
		return none, errNothingToDo
	}
	if e, ok, err := a.approveStale(pa, note, targets, by); ok || err != nil {
		return e, err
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
		if err != nil {
			return nil, errNothingToDo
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

// approveStale marks the entry a note calls outdated as stale, as the machine
// check does: not deleted, and not when a person verified it or somebody
// changed it after the note was written. ok is false when it leaves the entry
// alone; then only the note takes effect.
func (a *app) approveStale(pa *store.ProjectAccess, note store.Knowledge, targets []store.Knowledge, by string) (store.GardenAuto, bool, error) {
	if len(targets) != 1 || !strings.HasPrefix(note.Title, "[Gärtner] Veraltet? ") {
		return store.GardenAuto{}, false, nil
	}
	k := targets[0]
	if k.Status != "active" || k.Confidence == "verified" || parseTime(k.UpdatedAt).After(parseTime(note.CreatedAt)) || pa.CheckKnowledge(k, store.ActEdit) != nil {
		return store.GardenAuto{}, false, nil
	}
	if err := a.store.UpdateKnowledgeBy(k.ID, map[string]string{"status": "stale"}, by); err != nil {
		return store.GardenAuto{}, false, err
	}
	return store.GardenAuto{TargetKind: autoStale, TargetID: knref.Format(k.ID), Before: k.Status, After: "stale", Undo: gardenUndo{Status: k.Status}.String()}, true, nil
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
	if err != nil {
		return none, errNothingToDo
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
	evidence := fmt.Sprintf("%s (Gärtner-Vorschlag %s, automatisch freigegeben, Regel von %s)", ref, knref.Format(note.ID), by)
	evID, err := a.store.ReplaceVanishedEvidence(criterion, note.Scope.Project, evidence, by)
	if errors.Is(err, store.ErrNotVanished) {
		return none, errNothingToDo
	}
	if err != nil {
		return none, err
	}
	return store.GardenAuto{TargetKind: autoProof, TargetID: strconv.FormatInt(criterion, 10) + ":" + strconv.FormatInt(evID, 10), After: evidence}, nil
}

func (a *app) approveDescribe(plan describePlan, by string) (store.GardenAuto, error) {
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
	before := strings.TrimSpace(plan.pitfall.RegressionState + " " + plan.pitfall.RegressionTest)
	if err := a.store.SetRegressionCover(plan.pitfall.ID, plan.state, plan.test); err != nil {
		return store.GardenAuto{}, err
	}
	return store.GardenAuto{TargetKind: autoRegression, TargetID: strconv.FormatInt(plan.pitfall.ID, 10), Before: before, After: plan.test,
		Undo: gardenUndo{Regression: plan.state}.String()}, nil
}

func (a *app) approveMerge(pa *store.ProjectAccess, plan mergePlan, by string) (store.GardenAuto, error) {
	links, err := a.store.SupersededLinks(plan.replaced())
	if err != nil {
		return store.GardenAuto{}, err
	}
	if err := a.applyMerge(plan, "automatisch freigegeben, Regel von "+by, store.RelationActor{Name: by, AccountID: pa.ViewerAccount(), Via: "web"}); err != nil {
		return store.GardenAuto{}, err
	}
	var old []string
	for _, id := range plan.replaced() {
		old = append(old, knref.Format(id))
	}
	return store.GardenAuto{TargetKind: autoMerge, TargetID: knref.Format(plan.keep.ID), Before: strings.Join(old, ", "), After: knref.Format(plan.keep.ID),
		Undo: gardenUndo{Links: links}.String()}, nil
}

// undoGardenAuto takes back one logged automatic approval and settles the
// result of the run it belongs to. Callers check the right first (the gardener's
// tab and the run page of the tab Workflows).
func (a *app) undoGardenAuto(e store.GardenAuto, actor string) error {
	if err := a.revertGardenAuto(e, actor); err != nil {
		return err
	}
	if err := a.store.MarkGardenAutoUndone(e.ID, actor); err != nil {
		return err
	}
	by, _ := store.AccountNumericID(actor)
	// A person's no to the proposal: its note leaves with the effect, unless a
	// person confirmed or changed it since.
	if k, err := a.store.KnowledgeByID(e.NoteID); err == nil && k.Status == "active" && k.Confidence == "trusted" && k.ConfirmedBy == "" {
		if err := a.store.UpdateKnowledgeBy(k.ID, map[string]string{"status": "deprecated"}, a.actorName(actor)); err != nil {
			return err
		}
	}
	_ = a.store.SettleSystemResultOfNote(e.NoteID, store.ResultAuto, store.ResultUndone, by)
	return nil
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
		return a.store.SetRegressionCover(kid, state, test)
	case autoMerge:
		keep, ok := knref.Parse(e.TargetID)
		if !ok {
			return store.ErrGardenAutoGone
		}
		account, _ := store.AccountNumericID(actor)
		return a.store.UndoSupersede(keep, u.Links, reason, store.RelationActor{Name: name, AccountID: account, Via: "web"})
	case autoStale:
		id, ok := knref.Parse(e.TargetID)
		k, err := a.store.KnowledgeByID(id)
		if !ok || err != nil || k.Status != "stale" || u.Status == "" {
			return store.ErrGardenAutoGone
		}
		return a.store.UpdateKnowledgeBy(id, map[string]string{"status": u.Status}, name)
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
	applied, failed := a.applyGardenRules(g, true)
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
		applied, failed = applied+rep.Applied, failed+rep.Failed
	}
	a.orgDone(w, r, o.Slug, "applied", doneNote{Text: a.langFor(r).msg("wf.apply.done", applied, failed)})
}
