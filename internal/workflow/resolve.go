package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Reasons a run of a definition is skipped.
const (
	// SkipDisabled: the workflow was switched off after its run was queued.
	SkipDisabled = "disabled"
	// SkipInvalid: the newest version no longer passes the check (a block
	// left the catalogue, say).
	SkipInvalid = "invalid"
	// SkipAuthorRights: the account that saved the version it runs may no
	// longer act for the project (demoted below lead, removed, disabled). A run
	// acts for that account; without the right it does not start (REQ-695).
	SkipAuthorRights = "author_rights"
)

// skipError ends a run as skipped with a reason instead of failed.
type skipError struct{ reason string }

func (e skipError) Error() string { return "skipped: " + e.reason }

// Skip makes a resolver error that skips the run with the reason.
func Skip(reason string) error { return skipError{reason} }

// DefResolver resolves a run to what it executes (REQ-695): a run of a stored
// workflow takes the newest version of its definition at the moment it starts
// (DEC-45: a saved change applies to the next run), checks it again and hands
// the block of the catalogue the definition and its inputs. A run that names a
// block directly (a trigger of stage E0, ghosttree/echo) runs that block.
type DefResolver struct {
	Store   *store.Store
	Catalog Catalog
	// PRDiff reads the diff of a pull request where the server can (its GitHub
	// App); nil means the changed files stand in for it (stage E3).
	PRDiff func(ctx context.Context, project string, pr int64) (string, error)
	// Research searches the net for a block that takes it, when the
	// definition asks and the owner's policy allows; nil: no research.
	Research Researcher
	// Web is the research of an own prompt (stage 3): the tools web.search
	// and web.fetch, when the definition asks and the owner's policy allows;
	// nil when the server has no search service (REQ-698).
	Web *WebResearch
	// Review shows the reviews of pull requests on GitHub (REQ-838); nil keeps
	// them in ghosttree.
	Review *ReviewPublisher
	// Code reads the default branch for the gardener check (KN-5767); nil: the
	// check takes nothing over.
	Code CodeSource
	// MergeBudgetUSD is what the steps of one merge may spend together
	// (REQ-846); 0 means DefaultMergeBudgetUSD.
	MergeBudgetUSD float64
	// Now is the clock of the daily look at unassigned turns; nil is time.Now.
	Now func() time.Time
	// Turns keeps the turns of sessions between runs (turns.go); nil gives each
	// run its own.
	Turns *TurnCache
}

func (r DefResolver) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// NewDefResolver is the resolver of a server with the default catalogue.
func NewDefResolver(st *store.Store) DefResolver {
	return DefResolver{Store: st, Catalog: DefaultCatalog(), Turns: NewTurnCache()}
}

func (r DefResolver) Resolve(ctx context.Context, run store.WorkflowRun) (Block, string, error) {
	if strings.Contains(run.Workflow, "/") {
		return r.Catalog.Builtins().Resolve(ctx, run)
	}
	def, err := r.Store.WorkflowDefByName(run.Project, run.Workflow)
	if errors.Is(err, store.ErrWorkflowDefMissing) {
		return nil, "", ErrUnknownWorkflow
	}
	if err != nil {
		return nil, "", err
	}
	version := store.WorkflowVersionLabel(def.Version)
	if !def.Enabled {
		return nil, version, Skip(SkipDisabled)
	}
	d, rep := Check(def.Text, Env{Catalog: r.Catalog})
	if !rep.OK() {
		return nil, version, Skip(SkipInvalid)
	}
	// The owner's policy as it is now: a workflow saved before the owner
	// forbade what it does does not run (REQ-695).
	policy := r.Store.WorkflowPolicyOfProject(run.Project)
	if v := PolicyOf(policy).Violation(d); v != "" {
		return nil, version, Skip(v)
	}
	spec, _ := r.Catalog.Lookup(d.Uses)
	if d.Stage() == StagePrompt {
		// An own prompt runs in the loop with its declared tools (REQ-698).
		spec = BlockSpec{Name: AgentName, Model: true, Run: Agent}
	}
	if spec.Run == nil {
		return nil, version, Skip(SkipExternal)
	}
	inner := spec.Run
	run.WorkflowVersion = version
	// The run acts for the author of this version, with the rights the author
	// holds now, not the ones the author had when saving it.
	if r.Store.WorkflowRunAccount(run) > 0 && r.Store.WorkflowRunActor(run) == 0 {
		return nil, version, Skip(SkipAuthorRights)
	}
	isIntake := spec.Alias == IntakeName || spec.Name == IntakeName
	// A step of the merge keeps to its order, its one rule of evidence and the
	// budget of the merge (mergepipeline.go, REQ-846).
	mergeStep := IsMergeStep(spec.Name)
	// once is one reading of the inputs, one model call and one pass through the
	// gate. A schedule of the intake looks at several open packages, each in its
	// own pass; they share what counts against the caps of the run (used) and
	// hand their tallies on (balances) instead of each writing its own.
	once := func(ctx context.Context, in Input, pass intakePass, used map[string]int, balances *[]store.WorkflowBalance) (store.WorkflowRunOutcome, error) {
		pkg := pass.pkg
		// The inputs of the run: what the definition declares and what the
		// block always reads, assembled with the rights of the account the
		// run acts for.
		d := d
		d.Inputs = mergeNames(d.Inputs, spec.Inputs)
		merged := mergeStep && in.Event.Kind == store.EventPRMerged
		if !merged {
			// What the steps before proposed exists only at a merge.
			d.Inputs = slices.DeleteFunc(d.Inputs, func(n string) bool { return n == MergeEarlierInput })
		}
		// The budget and the earlier steps belong to the real merge of the pull
		// request, also for a run started by hand against it.
		mergeEvent := mergeEventID(r.Store, run, in.Event)
		var spentBefore, budget float64
		if merged && !run.DryRun {
			budget = r.mergeBudget()
			if spentBefore = r.Store.WorkflowEventCost(mergeEvent, run.ID); spentBefore >= budget {
				return mergeStop(r.Store, run, in.Event.SubjectID, spentBefore, budget), nil
			}
		}
		// A repeated call, for a cut answer, needs room under every cap: the merge's
		// budget (not for a dry run), the run's and the month's.
		in.Budget = callBudget(r.Store, run, &d, spentBefore, budget)
		asm := newAssembler(r.Store, run, in.Event, r.Store.WorkflowRunActor(run), r.PRDiff)
		asm.pkg = pkg
		asm.unassigned, asm.owner, asm.notBefore = pass.unassigned, pass.owner, pass.notBefore
		asm.turnCache = r.Turns
		// A look at an open pull request or package reads what came after the last
		// one, and so does the merge (REQ-881): what a run about the same subject
		// examined is not read again.
		subjectKind, subjectID := checkinSubject(in.Event, pkg)
		if pass.unassigned {
			subjectKind, subjectID = store.CheckinUnassigned, unassignedSubject
		}
		checkin := isIntake && subjectID != "" && !pass.unassigned && (in.Event.Kind == store.EventPRPushed || in.Event.Kind == store.EventSchedule)
		remember := isIntake && subjectID != "" && !checkin
		// A merge started by hand (a trial, a dry run against a merged pull
		// request) reads every assigned message again: it is how a person checks
		// what the workflow sees. What it proposes is still not proposed twice
		// (Proposed). A check-in and the daily look always go on from the last.
		if isIntake && subjectID != "" && (checkin || pass.unassigned || !run.Manual()) {
			asm.seenSeq = r.Store.WorkflowSeenSeq(run.Project, subjectKind, subjectID)
		}
		if d.Research && spec.Research && r.Research != nil {
			if q := researchQuery(asm); q != "" {
				if found, err := r.Research(ctx, q); err == nil && strings.TrimSpace(found) != "" {
					asm.data.Research = cut(found, maxDiffChars/2)
					d.Inputs = mergeNames(d.Inputs, []string{"research"})
				}
			}
		}
		in.Def = &d
		in.Values = InputValues(d.Inputs, in.Event)
		for _, n := range d.Inputs {
			if spec, ok := InputByName(n); (ok && spec.Assembled) || n == "research" {
				if v, ok := asm.value(ctx, n); ok {
					if in.Values == nil {
						in.Values = map[string]string{}
					}
					in.Values[n] = v
				}
			}
		}
		in.Data = &asm.data
		// The run read the sessions of the project, private ones too: whose they
		// are decides who reads what comes out of them (REQ-833, KN-5650). Set
		// before the model is called, so that the text the run keeps is hidden
		// from the first moment.
		owners := privateOwners(asm.data.Sessions)
		if len(owners) > 0 {
			ids := make([]int64, 0, len(owners))
			for _, o := range owners {
				ids = append(ids, o)
			}
			if err := r.Store.SetWorkflowRunPrivate(run.ID, append(r.Store.WorkflowRunPrivateOwners(run.ID), ids...)); err != nil {
				return store.WorkflowRunOutcome{}, err
			}
		}
		if isIntake {
			// A check-in does not propose again what an earlier run proposed.
			var refs []string
			for _, s := range asm.data.Sessions {
				refs = append(refs, s.Ref)
			}
			if earlier, err := r.Store.WorkflowProposedWishes(run.Project, refs); err == nil {
				asm.data.Proposed = ProposedSet(earlier)
			}
		}
		if d.Stage() == StagePrompt {
			in.Tools = newToolbox(asm, &d, r.Web)
			in.Tools.allowSearchWords(inputsText(&d, in.Values))
		}
		var results []Result
		in.Propose = func(r Result) { results = append(results, r) }
		finishReview := r.beginReview(ctx, run, &d, spec, policy, asm)
		in.Code = r.Code
		out, err := inner.Run(ctx, in)
		finishReview(ctx, err, &out)
		var stopped budgetStop
		if errors.As(err, &stopped) {
			// A cut answer that no cap leaves room to ask again: the run ends on the
			// cap, with what it asked and got, not as a failure.
			var stop store.WorkflowRunOutcome
			if stopped.Reason == store.SkipMergeBudget {
				own := 0.0
				if u, uerr := r.Store.AIRunUsageOf(run.ID); uerr == nil {
					own = u.CostUSD
				}
				stop = mergeStop(r.Store, run, in.Event.SubjectID, spentBefore+own, budget)
			} else {
				stop = store.WorkflowRunOutcome{State: store.RunBudget, Reason: stopped.Reason, Result: "the answer was cut off and the cap leaves no room to ask again"}
			}
			stop.Inputs, stop.Output = out.Inputs, out.Output
			return stop, nil
		}
		if len(owners) > 0 {
			// Counts of a run that read private sessions would tell what the
			// owners wish; each owner reads them on the run page.
			out.Result = "read private sessions: counts are shown to their owners"
		}
		if err == nil && len(asm.data.Balances) > 0 {
			if balances != nil {
				*balances = append(*balances, asm.data.Balances...)
			} else if berr := r.Store.SetWorkflowBalance(run.ID, asm.data.Balances); berr != nil {
				// The tally is data on the run, also for a dry run: it is what the
				// run found, and writes nothing into the project.
				return out, berr
			}
		}
		if err == nil && len(asm.data.Verdicts) > 0 {
			// The verdicts of a merge close are data on the run, also for a dry run.
			if verr := r.Store.SetWorkflowVerdicts(run.ID, asm.data.Verdicts); verr != nil {
				return out, verr
			}
		}
		// What a block settles beside its results (the state of a package) is
		// written once the gate has written them, never for a dry run.
		after := func() error {
			if run.DryRun || ctx.Err() != nil {
				return nil
			}
			if checkin && len(asm.data.Sessions) > 0 {
				if cerr := recordCheckin(r.Store, run, subjectKind, subjectID, &asm.data); cerr != nil {
					return cerr
				}
			}
			if remember && len(asm.data.Sessions) > 0 {
				if cerr := r.Store.RecordWorkflowSeen(run.Project, subjectKind, subjectID, seenOf(asm.data.Sessions)); cerr != nil {
					return cerr
				}
			}
			if cerr := recordUnassigned(r.Store, run.Project, asm); cerr != nil {
				return cerr
			}
			if spec.After == nil {
				return nil
			}
			return spec.After(r.Store, run, &asm.data)
		}
		if err != nil || ctx.Err() != nil {
			return out, err
		}
		repeats := 0
		if merged && !run.DryRun {
			// A step does not propose what an earlier step of the merge did.
			var pub, priv int
			results, pub, priv = dropRepeats(results, earlierResults(r.Store, run, mergeEvent))
			repeats = pub
			_ = priv // dropped silently: whose proposal it repeats is not said
		}
		if len(results) == 0 {
			if repeats > 0 && len(owners) == 0 {
				out.Result = strings.TrimPrefix(out.Result+fmt.Sprintf("; %d repeats of earlier steps dropped", repeats), "; ")
			}
			return out, after()
		}
		// Evidence counts only from the declared inputs, never from the prompt
		// or the instruction around them.
		// What the read tools returned counts as input as well: the model
		// may quote it, and it was read with the run's rights.
		gateInputs := inputsText(&d, in.Values)
		if mergeStep {
			// One rule of evidence for the steps of a merge: of the pull request,
			// only the lines its diff adds.
			gateInputs = evidenceInputs(&d, in.Values)
		}
		g := Gate{Store: r.Store, Run: run, Def: &d, Policy: policy, Trusted: trustedText(&d, in.Values, in.Tools.TrustedEvidence()), Inputs: gateInputs + in.Tools.Evidence(), Sources: asm.sources(),
			Owners: owners, Used: used}
		grep, gerr := g.Apply(results)
		if gerr != nil {
			return out, gerr
		}
		if len(owners) == 0 {
			if out.Result != "" {
				out.Result += "; "
			}
			if repeats > 0 {
				out.Result += fmt.Sprintf("%d repeats of earlier steps dropped; ", repeats)
			}
			if run.DryRun {
				out.Result += grep.Dry()
			} else {
				out.Result += grep.String()
			}
		}
		return out, after()
	}
	return BlockFunc(func(ctx context.Context, in Input) (store.WorkflowRunOutcome, error) {
		if isIntake && in.Event.Kind == store.EventSchedule && in.Event.SubjectKind == store.CheckinUnassigned {
			return r.unassignedIntake(ctx, in, run, once)
		}
		if isIntake && in.Event.Kind == store.EventSchedule {
			return r.dailyIntake(ctx, in, run, once)
		}
		return once(ctx, in, intakePass{}, nil, nil)
	}), version, nil
}

// maxDailyPackages bounds how many open packages one daily run looks at.
const maxDailyPackages = 5

// dailyIntake is the intake on a schedule (REQ-833, AC-833.8): while a package
// of the project is open, each of them is looked at once a day, reading only
// the sessions' messages since the last look. A project without an open
// package has nothing to look at, and the run is skipped without a model call.
func (r DefResolver) dailyIntake(ctx context.Context, in Input, run store.WorkflowRun,
	once func(context.Context, Input, intakePass, map[string]int, *[]store.WorkflowBalance) (store.WorkflowRunOutcome, error)) (store.WorkflowRunOutcome, error) {
	pkgs, err := r.Store.OpenWorkPackages(run.Project)
	if err != nil {
		return store.WorkflowRunOutcome{}, err
	}
	if len(pkgs) > maxDailyPackages {
		pkgs = pkgs[:maxDailyPackages]
	}
	var total store.WorkflowRunOutcome
	var balances []store.WorkflowBalance
	var parts []string
	used := map[string]int{}
	for _, p := range pkgs {
		p := p
		ev := in.Event
		ev.SubjectKind, ev.SubjectID = "package", strconv.FormatInt(p.ID, 10)
		ev.Data = map[string]string{"title": p.Name, "head": p.Branch, "pr": strconv.FormatInt(p.PR, 10)}
		sub := in
		sub.Event = ev
		out, err := once(ctx, sub, intakePass{pkg: &p}, used, &balances)
		total.Inputs += out.Inputs + "\n"
		total.Output += out.Output + "\n"
		if out.Result != "" {
			parts = append(parts, fmt.Sprintf("package %d: %s", p.ID, out.Result))
		}
		if err != nil {
			total.Result = strings.Join(parts, "; ")
			total.State, total.Reason = store.RunFailed, err.Error()
			return total, err
		}
	}
	// The turns that nothing with an intake ahead carries are looked at once, in
	// a run of their own per owner (REQ-881, AC-881.9): one private session hides
	// only its owner's run, not the packages of the day.
	queued, err := r.queueUnassigned(run, in.Event)
	if err != nil {
		total.Result = strings.Join(parts, "; ")
		total.State, total.Reason = store.RunFailed, err.Error()
		return total, err
	}
	if len(pkgs) == 0 && queued == 0 {
		return store.WorkflowRunOutcome{State: store.RunSkipped, Reason: "no_open_package"}, nil
	}
	if queued > 0 {
		parts = append(parts, fmt.Sprintf("unassigned turns: %d runs queued", queued))
	}
	if len(balances) > 0 {
		// A session that belongs to two packages has one row.
		if err := r.Store.SetWorkflowBalance(run.ID, mergeBalances(balances)); err != nil {
			return total, err
		}
	}
	total.State, total.Result = store.RunDone, strings.Join(parts, "; ")
	return total, nil
}

// SkipExternal: the block runs outside the engine (the gardener's unit) and
// is started by its own settings, not by a trigger.
const SkipExternal = "external"

// PolicyOf is the policy of the check from the stored one.
func PolicyOf(p store.WorkflowPolicy) Policy {
	return Policy{DenyInstruction: p.DenyInstruction, DenyPrompt: p.DenyPrompt, DenyResearch: p.DenyResearch, DenyKinds: p.DenyKinds}
}

// InputValues puts together the declared inputs of a run from its event.
func InputValues(names []string, ev store.WorkflowEvent) map[string]string {
	if len(names) == 0 {
		return nil
	}
	raw, _ := json.MarshalIndent(ev, "", "  ")
	out := map[string]string{}
	for _, n := range names {
		if v, ok := inputValue(n, ev, string(raw)); ok {
			out[n] = v
		}
	}
	return out
}

// mergeNames is a followed by what b adds, without repeats.
func mergeNames(a, b []string) []string {
	out := append([]string{}, a...)
	for _, n := range b {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// researchQuery is all a research step may send out: the title and the start
// of the summary of the idea, never its concept, its discussion or anything of
// the project beyond it (IDEA-45, security).
func researchQuery(a *assembler) string {
	ws := a.workshop()
	if ws == nil {
		return ""
	}
	q := ws.Idea.Title
	if ws.Summary != nil {
		q += " " + cut(oneLine(ws.Summary.Body), 200)
	}
	return cut(strings.TrimSpace(q), 300)
}

// renderInputs writes the inputs of a run as a block of text for a prompt, in
// the order the definition declares them.
func renderInputs(d *Def, values map[string]string) string {
	if d == nil || len(d.Inputs) == 0 {
		return ""
	}
	var b strings.Builder
	for _, n := range d.Inputs {
		fmt.Fprintf(&b, "<input name=%q>\n%s\n</input>\n", n, neutralizeInput(values[n]))
	}
	return b.String()
}

// inputsText is the text of the declared inputs, against which evidence is
// checked.
// foreignInput says whether the text of a declared input may have been written
// by a stranger: an input marked Foreign, or the research of the net.
func foreignInput(name string) bool {
	if name == "research" {
		return true
	}
	spec, ok := InputByName(name)
	return ok && spec.Foreign
}

// trustedText is the text of the declared inputs that members wrote, with what
// the tools returned from text of members (Toolbox.TrustedEvidence).
func trustedText(d *Def, values map[string]string, toolEvidence string) string {
	var b strings.Builder
	for _, n := range d.Inputs {
		if foreignInput(n) {
			continue
		}
		b.WriteString(values[n])
		b.WriteString("\n")
	}
	b.WriteString(toolEvidence)
	return b.String()
}

func inputsText(d *Def, values map[string]string) string {
	var b strings.Builder
	for _, n := range d.Inputs {
		b.WriteString(values[n])
		b.WriteString("\n")
	}
	return b.String()
}

// maxUnassignedRuns bounds the runs per owner one daily look queues; the
// sessions of further owners are owed to the next day.
const maxUnassignedRuns = 10

// notBeforeKey carries the window of the daily look to its runs per owner.
const notBeforeKey = "not_before"

// queueUnassigned queues the daily look at the unassigned turns, one run per
// owner group with sessions to look at: the shared sessions (owner 0) and each
// owner's private ones. A private session whose owner is unknown is read by
// nobody and gets no run.
func (r DefResolver) queueUnassigned(run store.WorkflowRun, ev store.WorkflowEvent) (int, error) {
	notBefore := r.now().Add(-unassignedLookBack)
	asm := newAssembler(r.Store, run, ev, r.Store.WorkflowRunActor(run), nil)
	asm.unassigned, asm.notBefore = true, notBefore
	if asm.pa == nil {
		return 0, nil
	}
	ids, bounds, err := asm.unassignedCandidates()
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	sessions, err := r.Store.SessionsWithOwners(ids)
	if err != nil {
		return 0, err
	}
	var groups []int64
	var later []store.PendingSession
	for _, id := range ids {
		sess, ok := sessions[id]
		if !ok || sess.Scope.Project != run.Project || !asm.pa.Allow(sess.Scope.Project, store.ResTranscript, store.ActRead, store.Object{Shared: true}) {
			continue
		}
		g := sessionGroup(SessionText{Private: !sharedWithProject(sess), Owner: r.Store.SessionOwnerID(sess)})
		switch {
		case g < 0 || slices.Contains(groups, g):
		case len(groups) < maxUnassignedRuns:
			groups = append(groups, g)
		default:
			b, ok := bounds[id]
			if !ok {
				b = notBefore
			}
			later = append(later, store.PendingSession{SessionID: id, NotBefore: formatBound(b)})
		}
	}
	if len(later) > 0 && !run.DryRun {
		if err := r.Store.SetUnassignedPending(run.Project, later, nil); err != nil {
			return 0, err
		}
	}
	slices.Sort(groups)
	for _, g := range groups {
		if _, _, err := r.Store.QueueWorkflowPartRun(run.ID, store.CheckinUnassigned, strconv.FormatInt(g, 10), map[string]string{notBeforeKey: notBefore.UTC().Format(time.RFC3339)}); err != nil {
			return 0, err
		}
	}
	return len(groups), nil
}

// unassignedIntake is one run of the daily look at the unassigned turns: the
// sessions of the owner group its subject names.
func (r DefResolver) unassignedIntake(ctx context.Context, in Input, run store.WorkflowRun,
	once func(context.Context, Input, intakePass, map[string]int, *[]store.WorkflowBalance) (store.WorkflowRunOutcome, error)) (store.WorkflowRunOutcome, error) {
	owner, err := strconv.ParseInt(in.Event.SubjectID, 10, 64)
	if err != nil {
		return store.WorkflowRunOutcome{State: store.RunSkipped, Reason: "unknown_owner"}, nil
	}
	notBefore, err := time.Parse(time.RFC3339, in.Event.Data[notBeforeKey])
	if err != nil {
		notBefore = r.now().Add(-unassignedLookBack)
	}
	out, err := once(ctx, in, intakePass{unassigned: true, owner: owner, notBefore: notBefore}, nil, nil)
	if err != nil {
		out.State, out.Reason = store.RunFailed, err.Error()
		return out, err
	}
	switch {
	case (out.State == "" || out.State == store.RunDone) && strings.TrimSpace(out.Inputs) == "":
		// Nothing new: the run asked no model.
		out.State, out.Reason = store.RunSkipped, "nothing_unassigned"
	case out.State == "":
		out.State = store.RunDone
	}
	return out, nil
}

// recordUnassigned writes what the daily look owes and read (assembler.owe):
// the sessions left for the next look, those read whole, and of the turns of
// closed pull requests and packages it read, the subject they belong to, so
// that it does not read them again.
func recordUnassigned(st *store.Store, project string, asm *assembler) error {
	if len(asm.pendingAdd) > 0 || len(asm.pendingDone) > 0 {
		var add []store.PendingSession
		for id, nb := range asm.pendingAdd {
			add = append(add, store.PendingSession{SessionID: id, NotBefore: nb})
		}
		if err := st.SetUnassignedPending(project, add, asm.pendingDone); err != nil {
			return err
		}
	}
	for key, seen := range asm.subjectSeen {
		kind, id, ok := strings.Cut(key, ":")
		if !ok {
			continue
		}
		if err := st.RecordWorkflowSeen(project, kind, id, seen); err != nil {
			return err
		}
	}
	return nil
}
