package workflow

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/humantask"
	"github.com/Deadweight-Labs/ghosttree/internal/pain"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The merge close (REQ-834): when a pull request with a work package is merged,
// one run judges every open criterion of the package once against the change
// that was merged, and what stays open becomes a follow-up issue. The model
// proposes, the block checks what it can before the gate does: a criterion is
// proposed as met only with a proof that names a commit or a file of the
// change and a passage that stands word for word in the diff or the commits;
// without both the verdict is "uncertain". Those proofs come from the pull
// request, which a stranger may have written, so the gate never applies such a
// proposal by itself. The follow-up is built from the criteria of the package,
// text that members wrote, so the owner's policy may let it apply at once.

// PackageCloseName is the block of the merge close.
const PackageCloseName = "ghosttree/package-close"

//go:embed prompts/package_close.txt
var promptPackageClose string

// maxCloseTokens bounds the answer: one entry per open criterion.
const maxCloseTokens = 6000

// Limits of what the package input holds, so that a large package costs a known amount.
const (
	maxCloseMembers  = 40
	maxCloseCriteria = 300
	maxCloseReason   = 300
	maxClosePains    = 10
	// minRemainingRunes is the shortest sentence on what remains of a pain.
	minRemainingRunes = 12
)

// ClosePackage is the work package of a merged pull request as the merge close
// reads it: the issues the members of the project may read, each with its
// criteria.
type ClosePackage struct {
	ID, PR int64
	// FollowUp is the follow-up issue the package already has and that is still
	// open: a second run points to it instead of making another.
	FollowUp int64
	Members  []CloseMember
	// Hidden counts required issues the members may not read: they are not
	// judged, and a package with one is never called complete.
	Hidden int
	// FollowUpProposed: a proposal of a follow-up already waits for a person.
	FollowUpProposed bool
	// Truncated counts issues and criteria left out because the package is
	// larger than the input may be; like Hidden, it keeps the package from being
	// called complete.
	Truncated int
	// Pains are the open pains the issues of the package answer (REQ-849), as
	// far as the members read them and no proposal of theirs already waits.
	Pains []ClosePain
}

// ClosePain is one pain the package answers.
type ClosePain struct {
	ID    int64
	Title string
	State string
}

// Line is how the pain stands in the input; a quote of it is evidence of the
// proposal, so the block builds it.
func (p ClosePain) Line() string {
	return fmt.Sprintf("PAIN-%d [%s] %s", p.ID, p.State, cut(oneLine(p.Title), 200))
}

// CloseMember is one issue of the package.
type CloseMember struct {
	RequestID int64
	Title     string
	Role      string
	Criteria  []CloseCriterion
}

// CloseCriterion is one criterion with the proofs it already has.
type CloseCriterion struct {
	Number int
	Text   string
	State  string
	Proofs []string
}

// Line is how the criterion stands in the input; a quote of it is the evidence
// of a follow-up, so the block builds it and the model cannot choose it.
func (c CloseCriterion) Line(request int64) string {
	return fmt.Sprintf("AC-%d.%d [%s] %s", request, c.Number, c.State, cut(oneLine(c.Text), 240))
}

// Text is the input pr.package.
func (p *ClosePackage) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "PKG-%d, pull request #%d\n", p.ID, p.PR)
	for _, m := range p.Members {
		fmt.Fprintf(&b, "REQ-%d [%s] %s\n", m.RequestID, m.Role, cut(oneLine(m.Title), 200))
		for _, c := range m.Criteria {
			b.WriteString("  " + c.Line(m.RequestID))
			if len(c.Proofs) > 0 {
				b.WriteString(" (proof: " + strings.Join(c.Proofs, "; ") + ")")
			}
			b.WriteString("\n")
		}
	}
	if p.Hidden+p.Truncated > 0 {
		fmt.Fprintf(&b, "(%d issues or criteria are not shown)\n", p.Hidden+p.Truncated)
	}
	if len(p.Pains) > 0 {
		b.WriteString("Pains the issues answer:\n")
		for _, pn := range p.Pains {
			b.WriteString("  " + pn.Line() + "\n")
		}
	}
	return strings.TrimSpace(b.String())
}

// open lists the open criteria with the issue and role they belong to.
func (p *ClosePackage) open() []closeOpen {
	var out []closeOpen
	for _, m := range p.Members {
		for _, c := range m.Criteria {
			if c.State == "open" {
				out = append(out, closeOpen{Member: m, Criterion: c})
			}
		}
	}
	return out
}

type closeOpen struct {
	Member    CloseMember
	Criterion CloseCriterion
}

func (o closeOpen) ref() string {
	return fmt.Sprintf("AC-%d.%d", o.Member.RequestID, o.Criterion.Number)
}

// CloseOutcome is what the block found, for the step after the gate.
type CloseOutcome struct {
	PackageID int64
	// Remainder: required criteria stayed open in the verdicts, or the package
	// already has an open follow-up. Whether the package is complete is decided
	// after the gate from the criteria in the store (afterPackageClose).
	Remainder bool
	// FollowUp is an open follow-up the package already had.
	FollowUp int64
	// Judged are the criteria the model judged in this run.
	Judged map[store.CriterionRef]bool
}

// closePackage reads the package of the pull request of the event, as far as
// the members of the project read it (audience.go).
func (a *assembler) closePackage() *ClosePackage {
	if a.loaded["package"] {
		return a.data.Package
	}
	a.loaded["package"] = true
	n, err := strconv.ParseInt(a.ev.SubjectID, 10, 64)
	if err != nil || a.ev.SubjectKind != "pr" {
		return nil
	}
	d, err := a.st.PackageForPR(a.run.Project, n)
	if err != nil {
		return nil
	}
	p := &ClosePackage{ID: d.ID, PR: n}
	if id, ok := a.st.PackageCloseFollowUpOpen(d.ID); ok {
		p.FollowUp = id
	}
	p.FollowUpProposed = a.st.PackageFollowUpProposed(a.run.Project, d.ID)
	for _, m := range d.Members {
		if !a.membersReadRequest(m.RequestID) {
			if m.Role == requestdomain.RolePflicht {
				p.Hidden++
			}
			continue
		}
		if len(p.Members) >= maxCloseMembers {
			p.Truncated++
			continue
		}
		det, err := a.st.RequestByID(m.RequestID)
		if err != nil {
			// Not read, so not judged: the package is not called complete.
			p.Truncated++
			continue
		}
		cm := CloseMember{RequestID: m.RequestID, Title: det.Request.Title, Role: m.Role}
		for _, c := range det.Criteria {
			cc := CloseCriterion{Number: c.Number, Text: c.Description, State: c.State}
			for _, e := range c.Evidence {
				cc.Proofs = append(cc.Proofs, cut(oneLine(e.Kind+" "+e.Ref), 80))
			}
			if len(cm.Criteria) >= maxCloseCriteria {
				p.Truncated++
				continue
			}
			cm.Criteria = append(cm.Criteria, cc)
		}
		p.Members = append(p.Members, cm)
		p.addPains(a, m.RequestID)
	}
	a.data.Package = p
	return p
}

// addPains takes the open pains that motivate an issue of the package, as far as
// the members of the project read them.
func (p *ClosePackage) addPains(a *assembler, requestID int64) {
	if a.pa == nil {
		return
	}
	for _, pn := range a.pa.PainsFor("request", requestID) {
		if len(p.Pains) >= maxClosePains {
			return
		}
		if !a.membersReadPain(pn) || (pn.State != pain.Active && pn.State != pain.Mitigated) ||
			a.st.PainCloseProposed(a.run.Project, pn.ID) || slices.ContainsFunc(p.Pains, func(c ClosePain) bool { return c.ID == pn.ID }) {
			continue
		}
		p.Pains = append(p.Pains, ClosePain{ID: pn.ID, Title: pn.Title, State: pn.State})
	}
}

// closePainVerdict is one pain in the model's answer.
type closePainVerdict struct {
	Ref       string `json:"ref"`
	Verdict   string `json:"verdict"`
	Remaining string `json:"remaining"`
	Proof     string `json:"proof"`
	Quote     string `json:"quote"`
}

// painCloseResults checks the model's verdicts on the pains of the package and
// returns the proposals that stand. A pain is proposed as mitigated only with a
// proof that names a commit or a file of the change, a passage of what the diff
// ADDS and a sentence on what remains; the verdict "resolved" does not exist, and
// whatever else the model says leaves the pain alone. The count is of verdicts
// that were not accepted.
func painCloseResults(pk *ClosePackage, said []closePainVerdict, shas, paths []string, change string) (out []Result, refused int) {
	byRef := map[string]closePainVerdict{}
	for _, v := range said {
		ref := strings.ToUpper(strings.TrimSpace(v.Ref))
		if _, dup := byRef[ref]; !dup {
			byRef[ref] = v
		}
	}
	for _, pn := range pk.Pains {
		v, ok := byRef["PAIN-"+strconv.FormatInt(pn.ID, 10)]
		if !ok || strings.ToLower(strings.TrimSpace(v.Verdict)) != "mitigates" {
			continue
		}
		proof := proofOf(v.Proof, shas, paths)
		quote := normalizeSpace(v.Quote)
		remaining := cut(oneLine(v.Remaining), maxCloseReason)
		if proof == "" || len([]rune(quote)) < MinEvidenceRunes || !strings.Contains(change, quote) || len([]rune(remaining)) < minRemainingRunes {
			refused++
			continue
		}
		out = append(out, Result{Kind: ResultPainClose, Title: pn.Title, Body: remaining, Evidence: []string{pn.Line(), v.Quote}, PainID: pn.ID, Proof: proof, PackageID: pk.ID})
	}
	return out, refused
}

// closeVerdict is one entry of the model's answer.
type closeVerdict struct {
	Ref     string `json:"ref"`
	Verdict string `json:"verdict"`
	Reason  string `json:"reason"`
	Proof   string `json:"proof"`
	Quote   string `json:"quote"`
}

// proofOf is the proof a reference names as "commit:<sha>" or "file:<path>",
// empty when it names no commit and no file of the change.
func proofOf(ref string, shas, paths []string) string {
	for _, tok := range strings.Fields(strings.ToLower(ref)) {
		tok = strings.Trim(tok, ".,;:()[]\"'`")
		if len(tok) >= 7 && hexToken.MatchString(tok) {
			for _, sha := range shas {
				if strings.HasPrefix(sha, tok) || strings.HasPrefix(tok, sha) {
					return "commit:" + short(sha)
				}
			}
		}
		for _, p := range paths {
			lp := strings.ToLower(p)
			if tok == lp || (strings.ContainsAny(tok, "/.") && len(tok) >= 4 && (strings.HasSuffix(lp, "/"+tok) || strings.HasSuffix(tok, "/"+lp))) {
				return "file:" + p
			}
		}
	}
	return ""
}

// splitProof reads "commit:<sha>" or "file:<path>"; empty for anything else.
func splitProof(proof string) (kind, ref string) {
	kind, ref, _ = strings.Cut(proof, ":")
	if (kind != "commit" && kind != "file") || strings.TrimSpace(ref) == "" {
		return "", ""
	}
	return kind, ref
}

// PackageClose is the block "merge close".
var PackageClose = BlockFunc(func(ctx context.Context, in Input) (store.WorkflowRunOutcome, error) {
	if in.Def == nil || in.Data == nil {
		return store.WorkflowRunOutcome{}, errNoDefinition
	}
	pk := in.Data.Package
	if pk == nil {
		return done("", "", "no work package for this pull request"), nil
	}
	open := pk.open()
	if len(open) == 0 && len(pk.Pains) == 0 {
		// Nothing to judge: no call, no cost.
		in.Data.Close = &CloseOutcome{PackageID: pk.ID, Remainder: pk.FollowUp > 0, FollowUp: pk.FollowUp}
		return done("", "", "no open criteria in the package"), nil
	}
	var ans struct {
		Criteria []closeVerdict     `json:"criteria"`
		Pains    []closePainVerdict `json:"pains"`
	}
	prompt, answer, err := callJSONTokens(ctx, in, promptPackageClose, &ans, maxCloseTokens)
	if err != nil {
		return store.WorkflowRunOutcome{Inputs: prompt, Output: answer}, err
	}
	byRef := map[string]closeVerdict{}
	discarded := 0
	for _, v := range ans.Criteria {
		ref := strings.ToUpper(strings.TrimSpace(v.Ref))
		known := false
		for _, o := range open {
			known = known || o.ref() == ref
		}
		if _, dup := byRef[ref]; dup || !known {
			// A criterion that is not open in the package, or judged twice.
			discarded++
			continue
		}
		byRef[ref] = v
	}
	shas, paths := changeAnchors(in.Data, in.Values)
	// A quote for "met" comes from the diff, never from a commit message or the
	// text of the pull request, which the author of the change writes freely.
	diff := in.Values["pr.diff"]
	if strings.HasPrefix(diff, "(no diff") {
		diff = ""
	}
	// Only what the change adds counts: not a file header, not a line it removes.
	var addedLines []string
	for _, s := range parseDiff(diff) {
		addedLines = append(addedLines, s.added)
	}
	// A pain is proposed as mitigated on code only (KN-5675): no comment, no
	// prose or test data file.
	var codeLines []string
	for _, s := range parseDiff(diff) {
		codeLines = append(codeLines, s.code)
	}
	painChange := normalizeSpace(strings.Join(codeLines, "\n"))
	change := normalizeSpace(strings.Join(addedLines, "\n"))
	var (
		verdicts            []store.WorkflowVerdict
		remain              []closeOpen
		met, notMet, unsure int
	)
	for _, o := range open {
		v, said := byRef[o.ref()]
		verdict := strings.ToLower(strings.TrimSpace(v.Verdict))
		reason := cut(oneLine(v.Reason), maxCloseReason)
		row := store.WorkflowVerdict{RequestID: o.Member.RequestID, Number: o.Criterion.Number, Role: o.Member.Role}
		switch {
		case !said:
			verdict, reason = store.VerdictUncertain, "the answer did not judge this criterion"
		case verdict == store.VerdictMet:
			proof := proofOf(v.Proof, shas, paths)
			quote := normalizeSpace(v.Quote)
			if proof == "" || len([]rune(quote)) < MinEvidenceRunes || !strings.Contains(change, quote) {
				// Met needs a proof of the change that can be checked: a commit or
				// a file of it, and a passage that stands in its diff or commits.
				verdict, reason = store.VerdictUncertain, "no checkable proof in the change: "+reason
				break
			}
			row.Proof = proof
			in.Propose(Result{Kind: ResultCriterionMet, Title: o.Criterion.Text, Body: reason, Evidence: []string{o.Criterion.Line(o.Member.RequestID), v.Quote},
				RequestID: o.Member.RequestID, Criterion: o.Criterion.Number, Proof: proof, PackageID: pk.ID})
		case verdict == store.VerdictNotMet:
		default:
			verdict = store.VerdictUncertain
		}
		row.Verdict, row.Reason = verdict, reason
		switch verdict {
		case store.VerdictMet:
			met++
		case store.VerdictNotMet:
			notMet++
		default:
			unsure++
		}
		verdicts = append(verdicts, row)
		if verdict != store.VerdictMet && o.Member.Role == requestdomain.RolePflicht {
			remain = append(remain, o)
		}
	}
	in.Data.Verdicts = verdicts
	painProposals, painRefused := painCloseResults(pk, ans.Pains, shas, paths, painChange)
	for _, r := range painProposals {
		in.Propose(r)
	}
	judged := map[store.CriterionRef]bool{}
	for _, v := range verdicts {
		judged[store.CriterionRef{RequestID: v.RequestID, Number: v.Number}] = true
	}
	in.Data.Close = &CloseOutcome{PackageID: pk.ID, Remainder: len(remain) > 0 || pk.FollowUp > 0, FollowUp: pk.FollowUp, Judged: judged}
	// One follow-up per package: not while a proposal of one waits for a person.
	if len(remain) > 0 && !pk.FollowUpProposed {
		in.Propose(followUpOf(pk, remain))
	}
	summary := fmt.Sprintf("%d open criteria: %d met with proof, %d not met, %d uncertain; %d answers discarded",
		len(open), met, notMet, unsure, discarded)
	if len(pk.Pains) > 0 {
		summary += fmt.Sprintf("; %d pains: %d proposed as mitigated, %d without checkable proof", len(pk.Pains), len(painProposals), painRefused)
	}
	return done(prompt, answer, summary), nil
})

// followUpOf is the follow-up issue for the required criteria that stayed open:
// exactly those. Its text is built from what members wrote (criteria, titles)
// and numbers (REQ, PKG, PR), never from the model's words, so that the owner's
// automatic approval applies no model text (KN-4923); the model's reasons stay
// with the verdicts on the run page. Its evidence is the lines of the criteria
// in the package input, which the block builds.
func followUpOf(pk *ClosePackage, remain []closeOpen) Result {
	r := Result{Kind: ResultFollowUp, PackageID: pk.ID, PR: pk.PR, SameAs: pk.FollowUp}
	var body strings.Builder
	fmt.Fprintf(&body, "Aus PKG-%d, PR #%d (gemergt). Nach dem Merge sind diese Pflichtkriterien offen:\n", pk.ID, pk.PR)
	seen := map[int64]bool{}
	for _, o := range remain {
		r.Criteria = append(r.Criteria, o.Criterion.Text)
		r.Evidence = append(r.Evidence, o.Criterion.Line(o.Member.RequestID))
		fmt.Fprintf(&body, "\n- %s %s", o.ref(), cut(oneLine(o.Criterion.Text), 240))
		if !seen[o.Member.RequestID] {
			seen[o.Member.RequestID] = true
			r.Origins = append(r.Origins, o.Member.RequestID)
		}
	}
	title := cut(oneLine(remain[0].Member.Title), 80)
	if len(r.Origins) > 1 {
		title += fmt.Sprintf(" (+%d weitere)", len(r.Origins)-1)
	}
	if n := pk.Hidden + pk.Truncated; n > 0 {
		fmt.Fprintf(&body, "\n\nHinweis: %d Issues oder Kriterien des Pakets konnten nicht geprüft werden.", n)
	}
	r.Title = fmt.Sprintf("Folgeauftrag zu PR #%d: %s", pk.PR, title)
	r.Body = body.String()
	return r
}

// afterPackageClose settles the state of the package once the gate has written
// the results, from the criteria as the store has them now, not from the
// verdicts: a proposal that nobody accepted, or that the gate refused, leaves
// its criterion open.
//   - remainder: a follow-up was made or exists, or a required criterion the
//     model judged is still open and no proposal waits for it (the gate refused
//     it); the follow-up is linked when there is one;
//   - unchecked: a required criterion is open because a proposal waits for a
//     person, or because nobody judged it (not read, truncated);
//   - complete: no required criterion is open.
//
// A run that failed never gets here, so its package stays unchecked. Accepting
// a proposal later settles an unchecked package again (settlePackage).
func afterPackageClose(st *store.Store, run store.WorkflowRun, data *Data) error {
	c := data.Close
	if c == nil {
		return nil
	}
	results, err := st.WorkflowResultsOf(run.ID)
	if err != nil {
		return err
	}
	followUp := c.FollowUp
	waiting := map[store.CriterionRef]bool{}
	for _, res := range results {
		switch {
		case res.Kind == ResultFollowUp && (res.State == store.ResultAuto || res.State == store.ResultAccepted):
			if id, err := strconv.ParseInt(strings.TrimPrefix(res.Ref, "REQ-"), 10, 64); err == nil {
				followUp = id
			}
		case res.Kind == ResultCriterionMet && res.State == store.ResultProposed:
			var r Result
			if json.Unmarshal([]byte(res.Payload), &r) == nil {
				waiting[store.CriterionRef{RequestID: r.RequestID, Number: r.Criterion}] = true
			}
		}
	}
	open, err := st.OpenRequiredCriteria(c.PackageID)
	if err != nil {
		return err
	}
	state := requestdomain.CloseComplete
	switch {
	case c.Remainder:
		state = requestdomain.CloseRemainder
	default:
		for _, o := range open {
			switch {
			case waiting[o] || !c.Judged[o]:
				if state == requestdomain.CloseComplete {
					state = requestdomain.CloseUnchecked
				}
			default:
				state = requestdomain.CloseRemainder
			}
		}
	}
	if state != requestdomain.CloseRemainder {
		followUp = 0
	}
	return st.SetPackageClose(c.PackageID, state, followUp, run.ID)
}

// settlePackage moves an unchecked package to complete once its last required
// criterion is met, which a person's click on a proposal can be.
func (w writer) settlePackage(packageID int64) {
	d, err := w.st.PackageByID(packageID)
	if err != nil || d.CloseState != requestdomain.CloseUnchecked {
		return
	}
	if open, err := w.st.OpenRequiredCriteria(packageID); err == nil && len(open) == 0 {
		_ = w.st.SetPackageClose(packageID, requestdomain.CloseComplete, 0, d.CloseRun)
	}
}

// validPackageClose checks what a follow-up or a met criterion is about.
func validPackageClose(st *store.Store, project string, r Result) string {
	switch r.Kind {
	case ResultCriterionMet:
		if !openRequestIn(st, project, r.RequestID) {
			return store.ResultBadTarget
		}
		if _, state, err := st.CriterionIDOf(r.RequestID, r.Criterion); err != nil || state != "open" {
			return store.ResultBadTarget
		}
		if kind, _ := splitProof(r.Proof); kind == "" {
			return store.ResultInvalid
		}
	case ResultFollowUp:
		if len(r.Criteria) == 0 || len(r.Origins) == 0 {
			return store.ResultInvalid
		}
		if p, err := st.PackageRef(r.PackageID); err != nil || p != project {
			return store.ResultBadTarget
		}
		for _, o := range r.Origins {
			if d, err := st.RequestByID(o); err != nil || d.Request.Scope.Project != project {
				return store.ResultBadTarget
			}
		}
		if _, open := st.PackageCloseFollowUpOpen(r.PackageID); open {
			// The package already has its follow-up (a proposal accepted twice).
			return store.ResultBadTarget
		}
	}
	return ""
}

// validPainClose checks what a pain proposal is about: a pain of the project that
// is still open work, a sentence on what remains, and a proof of the change.
func validPainClose(st *store.Store, project string, r Result) string {
	d, err := st.PainByID(r.PainID)
	if err != nil || d.Project != project || (d.State != pain.Active && d.State != pain.Mitigated) {
		return store.ResultBadTarget
	}
	if len([]rune(strings.TrimSpace(r.Body))) < minRemainingRunes {
		return store.ResultInvalid
	}
	if kind, _ := splitProof(r.Proof); kind == "" {
		return store.ResultInvalid
	}
	return ""
}

// errNoProof: the proposal names no proof that could be recorded.
var errNoProof = errors.New("the proposal names no proof")

// applyPainClose makes a proposal effective: the pain becomes mitigated, never
// resolved, with the proof the block checked and the sentence on what remains.
func (w writer) applyPainClose(r Result) (string, error) {
	kind, ref := splitProof(r.Proof)
	if kind == "" {
		return "", errNoProof
	}
	if _, err := w.access().SetPainState(r.PainID, pain.Mitigated, r.Body, pain.Evidence{Kind: kind, Ref: ref},
		painCloseNote(w.run.ID), pain.Actor{AccountID: w.account, Person: w.person}); err != nil {
		return "", err
	}
	return fmt.Sprintf("PAIN-%d", r.PainID), nil
}

// painCloseNote is the note of the change; the undo finds the run's own by it.
func painCloseNote(runID int64) string {
	return fmt.Sprintf("proposed by the merge close, run %d", runID)
}

// applyCriterionMet makes a proposal effective: the criterion is met, with the
// commit or file the block checked as its proof.
func (w writer) applyCriterionMet(r Result) (string, error) {
	kind, ref := splitProof(r.Proof)
	if kind == "" {
		return "", errNoProof
	}
	id, state, err := w.st.CriterionIDOf(r.RequestID, r.Criterion)
	if err != nil {
		return "", err
	}
	if state != "open" {
		return "", requestdomain.NewRuleError("criterion_terminal", "the criterion is "+state, "reopen it first", nil)
	}
	if err := w.st.SetCriterionState(id, "met", requestdomain.Evidence{Kind: kind, Ref: ref, Person: w.actor()}); err != nil {
		return "", err
	}
	if r.PackageID > 0 {
		w.settlePackage(r.PackageID)
	}
	return fmt.Sprintf("REQ-%d#%d", r.RequestID, id), nil
}

// applyFollowUp makes the follow-up issue: its criteria are exactly the open
// ones, it is derived from every issue the rest comes from, it joins the
// package, and the package names it. A person who confirmed a proposal has
// already been told (notifyFollowUp at the proposal); an automatic approval
// tells them now.
func (w writer) applyFollowUp(r Result, noteID int64) (string, error) {
	// A retry finds the issue the package already names as its follow-up from this
	// run, through the package's own column; the public idempotency key is not
	// used, since anyone may take a key that can be guessed.
	var d requestdomain.Detail
	var err error
	reused := false
	if pk, perr := w.st.PackageByID(r.PackageID); perr == nil && pk.CloseFollowUp > 0 {
		if det, derr := w.st.RequestByID(pk.CloseFollowUp); derr == nil && det.Request.State == "open" && det.Request.SessionRef == w.ref() {
			d, reused = det, true
		}
	}
	if !reused {
		d, err = w.st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "change", Title: r.Title, Description: r.Body,
			Scope: scope.Axes{Project: w.run.Project}, Person: w.person, SessionRef: w.ref()}, Criteria: r.Criteria, AuthorID: w.account})
	}
	if err != nil {
		return "", err
	}
	id := d.Request.ID
	if err := w.st.SetPackageFollowUp(r.PackageID, id, w.person); err != nil {
		return "", err
	}
	have := map[int64]bool{}
	for _, rel := range d.Relations {
		if rel.Kind == "derived" {
			have[rel.OtherRequestID] = true
		}
	}
	for _, o := range r.Origins {
		if have[o] {
			continue
		}
		if _, err := w.st.AddRequestRelation(id, requestdomain.Relation{Kind: "derived", OtherRequestID: o}, w.actor()); err != nil {
			return "", err
		}
	}
	if noteID == 0 {
		w.notifyFollowUp(r, id)
	}
	return fmt.Sprintf("REQ-%d", id), nil
}

// notifyFollowUp puts a message in the inbox of the person responsible for the
// package: the one who made it, else the one who asked for the first issue the
// rest comes from, else the account the run acts for (the owner or a lead). The
// message is a task of kind action on the follow-up, or, while the follow-up
// waits for a confirmation, on the first issue it comes from. It is best
// effort: the follow-up and its package state stand without it.
func (w writer) notifyFollowUp(r Result, created int64) {
	request := created
	for _, o := range r.Origins {
		if request == 0 && openRequestIn(w.st, w.run.Project, o) {
			request = o
		}
	}
	if request == 0 {
		return
	}
	in := humantask.CreateInput{RequestID: request, Project: w.run.Project, Kind: "action"}
	if created > 0 {
		in.Title = fmt.Sprintf("Folgeauftrag REQ-%d prüfen (Rest von PR #%d)", created, r.PR)
		in.Description = r.Body
		in.CheckHint = "Der Folgeauftrag trägt genau die offenen Kriterien."
		in.Steps = []humantask.Step{{Text: fmt.Sprintf("REQ-%d öffnen und die Kriterien lesen", created)}, {Text: "Erledigen lassen oder verwerfen"}}
	} else {
		in.Title = fmt.Sprintf("Folgeauftrag bestätigen (Rest von PR #%d, %d offene Kriterien)", r.PR, len(r.Criteria))
		in.Description = r.Body
		in.CheckHint = "Der Folgeauftrag ist angelegt."
		in.Steps = []humantask.Step{{Text: fmt.Sprintf("Lauf %d unter Workflows öffnen", w.run.ID)}, {Text: "Den Vorschlag Folgeauftrag annehmen (ein Klick) oder verwerfen"}}
	}
	pa := w.access()
	actor := humantask.Actor{AccountID: w.account, Person: w.person}
	for _, who := range w.responsible(r) {
		in.Assignee = who
		if _, err := pa.CreateHumanTask(in, actor); err == nil {
			return
		}
	}
	in.Assignee = ""
	_, _ = pa.CreateHumanTask(in, actor)
}

// responsible are the people to ask, in order: the maker of the package, then
// the author of the first issue the rest comes from. The task falls back to the
// account the run acts for when none of them is a member of the project.
func (w writer) responsible(r Result) []string {
	var out []string
	if d, err := w.st.PackageByID(r.PackageID); err == nil && d.CreatedBy != "" {
		out = append(out, d.CreatedBy)
	}
	for _, o := range r.Origins {
		if d, err := w.st.RequestByID(o); err == nil && d.Request.Person != "" {
			out = append(out, d.Request.Person)
			break
		}
	}
	return out
}
