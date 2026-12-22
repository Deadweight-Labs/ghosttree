package workflow

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The release policy (REQ-95, KN-5670): for each kind of result, what counts
// as a person's decision and what an owner may let stand by itself, on which
// evidence, and how it is taken back. It is a table so that it can be read in
// one place; release_policy_test.go holds it to what Gate.autoApplies really
// does, so the table cannot drift from the behaviour.
//
// The rule that sits above every row: nothing is deleted, nothing is set to
// verified by itself, nothing is changed because it is old, and nothing taken
// from a session its owner did not open to the members is applied without that
// owner (KN-5650, KN-6055).

// Release says how a result of one kind comes into effect.
type Release string

const (
	// ReleaseAlways: the result needs no decision (a hint asks for nothing).
	ReleaseAlways Release = "always"
	// ReleaseOptIn: an owner may switch the kind on; then every result that
	// passes the gate applies (KN-6055), marked where its quote is not in text
	// the project's members wrote. Without the switch it is a proposal.
	ReleaseOptIn Release = "owner"
	// ReleaseRule: it is released by a rule that is checked on stored evidence,
	// by a scheduled pass of the server and not by the run that made it (see
	// store.DistilledKnowledgeRule).
	ReleaseRule Release = "rule"
	// ReleaseNever: always a proposal. A person accepts it, or nothing happens.
	ReleaseNever Release = "never"
)

// KindRelease is one row of the policy.
type KindRelease struct {
	Kind    string
	Release Release
	// Evidence is what has to stand before it applies by itself; empty where
	// nothing applies by itself.
	Evidence string
	// Back is how it is taken back; empty for a proposal nothing has changed for.
	Back string
}

// ReleasePolicy has one row per kind of result, plus the distilled knowledge of
// the session distiller, which is not a result of a workflow run.
var ReleasePolicy = []KindRelease{
	{ResultHint, ReleaseAlways, "none: a note that asks for nothing", "read or expires after 14 days"},
	{ResultKnowledge, ReleaseOptIn, "a quote found in the inputs; the entry starts quarantined and nothing delivers it", "undo retires the entry"},
	{ResultIssue, ReleaseOptIn, "a quote found in the inputs", "undo from the run page"},
	{ResultIdea, ReleaseOptIn, "a quote found in the inputs", "undo from the run page"},
	{ResultPain, ReleaseOptIn, "a quote found in the inputs", "undo from the run page"},
	{ResultCriterion, ReleaseOptIn, "a quote found in the inputs", "undo from the run page"},
	{ResultRelation, ReleaseOptIn, "a quote found in the inputs", "undo removes the relation"},
	{ResultFollowUp, ReleaseOptIn, "a quote found in the inputs", "undo from the run page"},
	{ResultCriterionMet, ReleaseOptIn, "a commit or file of the change as proof, checked by the block", "undo opens the criterion again while that proof is its latest"},
	{ResultPainClose, ReleaseOptIn, "a commit or file of the change as proof, and what remains; only mitigated, never resolved", "undo puts back the state, the rest and the proof from before"},
	{ResultRequirement, ReleaseOptIn, "a quote found in the inputs; an approved idea refuses it", "undo writes a version of the concept without it"},
	{ResultComment, ReleaseOptIn, "a quote found in the inputs", "undo withdraws the comment"},
	{ResultDescription, ReleaseOptIn, "a quote found in the inputs; only a file without a description", "undo removes the description while it is the run's"},
	{ResultKnowledgeRetire, ReleaseOptIn, "a quote of the entry itself; the entry is archived, not deleted", "undo makes the entry active again"},
	{ResultKnowledgePromote, ReleaseOptIn, "a quote of the entry itself", "undo puts the entry back on its branch"},
	{ResultChronicle, ReleaseAlways, "none: the chronicle is a small newsletter, published without acceptance; what came from a private session is a proposal of its owner", "an owner withdraws the entry (undo or the chronicle page) or edits it"},
	{ResultReview, ReleaseNever, "", ""},
	{GardenerProposalKind, ReleaseRule, gardenerCheckEvidence(), "undo from the run page puts the effect back (the description it wrote is removed, the pitfall is unjudged, the entry is active again) and the proposal waits for a person again; what a person changed since is left alone"},
	{"distilled_knowledge", ReleaseRule, distilledEvidence(store.DistilledKnowledgeRule), "taken back to staged when the rule stops holding, or when it was delivered more often than nine in ten of the entries that proved useful and was never searched for or used; entries a person verified are never touched"},
}

// ReleaseOf is the row of a kind.
func ReleaseOf(kind string) (KindRelease, bool) {
	i := slices.IndexFunc(ReleasePolicy, func(r KindRelease) bool { return r.Kind == kind })
	if i < 0 {
		return KindRelease{}, false
	}
	return ReleasePolicy[i], true
}

// KnowledgeReleaseName is the block "knowledge release": a scheduled pass
// without a model that lets distilled knowledge out of quarantine by the rule
// of store.DistilledKnowledgeRule and takes back what no longer stands.
const KnowledgeReleaseName = "ghosttree/knowledge-release"

// GardenerProposalKind is the row of the policy for the proposals of the
// gardener that the machine check may take over (KN-5767, an exception to KN-5670
// (a) that is limited to proof a program can check).
const GardenerProposalKind = "gardener_proposal"

// gardenerCheckEvidence words the rule of the machine check from its own numbers.
func gardenerCheckEvidence() string {
	return fmt.Sprintf("only for the kinds the owner switched on (%s); a mechanical check holds at the default branch (the description fits the blob of the file and the file has none, the test is in the code and the last CI run of the commit is green, the path or symbol the entry names is gone); a second model, not the gardener's own and without its reasoning, agrees with a verbatim quote that is found in the code without comments (for an outdated entry in the entry's own text); nothing from a private session; nothing verified by a person; at most %d per run and %d per day and project; accepted as machine checked, never as verified (KN-5767)",
		strings.Join(store.GardenerCheckKinds, ", "), store.GardenerCheckCaps.PerRun, store.GardenerCheckCaps.PerDay)
}

// distilledEvidence words the rule of store.DistilledKnowledgeRule from its own
// numbers, so that the table cannot say something else than the rule does.
func distilledEvidence(r store.ReleaseRule) string {
	return fmt.Sprintf("only if the owner switched it on; quotes from %d sessions of %d different accounts, each at least %d characters, still in its chunk, from what a person or an agent said before any tool call, sharing at least %d words with the claim; no open duplicate or contradiction note; no private session among the evidence; at most %d per run and %d per day and project",
		r.MinSessions, r.MinAccounts, r.MinQuoteRunes, r.MinSupport, r.MaxPerRun, r.MaxPerDay)
}
