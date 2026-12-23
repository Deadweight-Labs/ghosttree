package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	"github.com/Deadweight-Labs/ghosttree/internal/knref"
	"github.com/Deadweight-Labs/ghosttree/internal/pain"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Result is one thing a block wants to create (REQ-695). The block never
// writes: it hands its results to the engine, which keeps only what the
// workflow declared (kind and number), what the owner allows, and what carries
// at least one quote found word for word in the inputs of the run, and writes
// that as a proposal for a person to accept, or at once where the owner switched
// on the automatic approval for the kind.
type Result struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	// Type of a knowledge entry: pitfall, decision or note.
	Type string `json:"type,omitempty"`
	// Evidence are quotes from the inputs of the run; each is checked.
	Evidence []string `json:"evidence"`
	// RequestID is the issue a criterion or a relation is about; OtherID the
	// other issue of a relation, Relation its kind.
	RequestID int64  `json:"request_id,omitempty"`
	OtherID   int64  `json:"other_id,omitempty"`
	Relation  string `json:"relation,omitempty"`
	// IdeaID is the idea a comment, a requirement or a relation to a feature
	// is about; FeatureID the feature of such a relation (Relation "affects").
	IdeaID    int64 `json:"idea_id,omitempty"`
	FeatureID int64 `json:"feature_id,omitempty"`
	// Session names the session (its public address) the evidence comes from:
	// then every quote has to be in what a person typed in that session.
	Session string `json:"session,omitempty"`
	// SameAs is the open issue that already carries a proposed issue: the run
	// points to it instead of proposing a second one.
	SameAs int64 `json:"same_as,omitempty"`
	// Refs, Open, Branch and PR belong to a chronicle result (Title is the headline,
	// Body the sentences, Type "entry" or "chapter"); see chronicle.go.
	Refs   []string `json:"refs,omitempty"`
	Open   []string `json:"open_after,omitempty"`
	Branch string   `json:"branch,omitempty"`
	// KnowledgeID is the entry a verdict of the merge distiller is about
	// (knowledge_retire, knowledge_promote); FromBranch the branch it is on and
	// ToBranch where it goes ("" for the project); Target says which of the two.
	// Only the block sets them, never a model's answer directly.
	KnowledgeID int64  `json:"knowledge_id,omitempty"`
	FromBranch  string `json:"from_branch,omitempty"`
	ToBranch    string `json:"to_branch,omitempty"`
	Target      string `json:"target,omitempty"`
	// The merge close (REQ-834): a met criterion names its number in the issue
	// (RequestID) and the proof the block checked, "commit:<sha>" or
	// "file:<path>". Origins are the issues a follow-up of an earlier version
	// came from.
	Criterion int     `json:"criterion,omitempty"`
	Proof     string  `json:"proof,omitempty"`
	PackageID int64   `json:"package_id,omitempty"`
	PR        int64   `json:"pr,omitempty"`
	Origins   []int64 `json:"origins,omitempty"`
	// PainID is the pain a pain_close result is about (REQ-849): Body is the
	// sentence on what remains, Proof the commit or file of the change.
	PainID int64 `json:"pain_id,omitempty"`
	// Path is the file a description is about; Body is the description.
	Path string `json:"path,omitempty"`
}

// MinEvidenceRunes is the shortest quote that counts as evidence: a word or two
// would be found in almost any input.
const MinEvidenceRunes = 12

// ResultTitlePrefix marks the notes on the review page that stand for a
// proposed issue, criterion or relation of a workflow.
const ResultTitlePrefix = "[Workflow] "

// Harness marks every entry a workflow run writes.
const Harness = "workflow"

func normalizeSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

// hasEvidence says whether every quote is long enough and found in the inputs.
func hasEvidence(quotes []string, inputs string) bool {
	if len(quotes) == 0 {
		return false
	}
	in := normalizeSpace(inputs)
	for _, q := range quotes {
		q = normalizeSpace(q)
		if utf8.RuneCountInString(q) < MinEvidenceRunes || !strings.Contains(in, q) {
			return false
		}
	}
	return true
}

// Gate is the engine's part that writes the results of one run.
type Gate struct {
	Store  *store.Store
	Run    store.WorkflowRun
	Def    *Def
	Policy store.WorkflowPolicy
	// Inputs is the full input of the run, against which evidence is checked.
	Inputs string
	// Trusted is the part of Inputs that members of the project wrote (what the
	// declared inputs not marked Foreign hold, and what the read tools of a
	// prompt without web tools returned). A result that applies by itself on a
	// quote from elsewhere (the text of a pull request, a web page) is marked
	// with store.ResultForeignEvidence on the run page.
	Trusted string
	// Sources are the texts a result may name as its source (Result.Session),
	// by name: what a person typed in one session.
	Sources map[string]string
	// Owners is, per session, the account whose private session it is (REQ-833:
	// workflows read every session, and what comes out of a private one is its
	// owner's until it is accepted). A session that is not in the map was
	// shared.
	Owners map[string]int64
	// Used counts what the results of the run have used of each kind's cap; a
	// run that passes the gate several times shares one (the daily look at
	// several packages). Nil: a count of its own.
	Used map[string]int
}

func (g Gate) ownerKnown(r Result) bool {
	_, ok := g.ownerOf(r)
	return ok
}

func (g Gate) usedCount() map[string]int {
	if g.Used != nil {
		return g.Used
	}
	return map[string]int{}
}

// ownerOf is the account whose private session a result was taken from, and
// false when that cannot be told. It fails closed, and it looks at the free
// text of the result (title, body, reason), not at its quotes or the session it
// names: the model may quote one session and write from another. A run that
// read any private session gives every result to the only private owner there
// is, and refuses it when several come into question. A run that read no
// private session leaves everything public. -1 owns what belongs to a private
// session of nobody: it is read by no one.
func (g Gate) ownerOf(r Result) (owner int64, ok bool) {
	if len(g.Owners) == 0 {
		return 0, true
	}
	all := map[int64]bool{}
	for _, o := range g.Owners {
		all[o] = true
	}
	if len(all) == 1 {
		for o := range all {
			return o, true
		}
	}
	return 0, false
}

// ownerOrZero is ownerOf for a result that passed the gate (which refuses
// the ones whose owner is unknown).
func (g Gate) ownerOrZero(r Result) int64 {
	o, _ := g.ownerOf(r)
	return o
}

// GateReport counts what the gate did.
type GateReport struct {
	Proposed, Auto, Rejected int
	// Linked counts results that point to what is already there.
	Linked int
	// Hints counts the notes written to the inbox (REQ-847).
	Hints int
}

// Dry is the summary of a dry run: what would have happened.
func (g GateReport) Dry() string {
	s := fmt.Sprintf("dry run: %d would be proposed, %d would be applied, %d refused", g.Proposed, g.Auto, g.Rejected)
	if g.Linked > 0 {
		s += fmt.Sprintf(", %d already open", g.Linked)
	}
	return s
}

// String is the short, lasting summary for the run's result (no model text).
func (g GateReport) String() string {
	s := fmt.Sprintf("%d proposed, %d applied, %d refused", g.Proposed, g.Auto, g.Rejected)
	if g.Linked > 0 {
		s += fmt.Sprintf(", %d already open", g.Linked)
	}
	if g.Hints > 0 {
		s += fmt.Sprintf(", %d noted", g.Hints)
	}
	return s
}

// Apply checks and writes the results. A result that is refused is recorded
// with its reason, so that the run page says why. A dry run (REQ-832) goes
// through the same checks, but every outcome is only noted (applyDry): the
// gate is the one place where nothing is written for it, whatever the kind.
func (g Gate) Apply(results []Result) (GateReport, error) {
	if g.Run.DryRun {
		return g.applyDry(results)
	}
	var rep GateReport
	account, person := g.actor()
	used := g.usedCount()
	for _, r := range results {
		rec := store.WorkflowResult{RunID: g.Run.ID, Project: g.Run.Project, Kind: r.Kind, Owner: g.ownerOrZero(r)}
		reason := g.verdict(r, used, account, person)
		switch reason {
		case "":
		case store.ResultExists:
			rec.State, rec.Reason, rec.Ref = store.ResultRejected, store.ResultExists, fmt.Sprintf("REQ-%d", r.SameAs)
			if _, err := g.Store.RecordWorkflowResult(rec); err != nil {
				return rep, err
			}
			rep.Linked++
			continue
		default:
			rec.State, rec.Reason = store.ResultRejected, reason
			if _, err := g.Store.RecordWorkflowResult(rec); err != nil {
				return rep, err
			}
			rep.Rejected++
			continue
		}
		used[r.Kind]++
		if r.Kind == ResultHint {
			// A note for the inbox: no payload to accept later, nothing to undo.
			if err := g.writeHint(r, used[r.Kind]); err != nil {
				rec.State, rec.Reason = store.ResultRejected, store.ResultInvalid
				rep.Rejected++
			} else {
				rec.State, rec.Ref = store.ResultAuto, hintRefPrefix+strconv.Itoa(used[r.Kind])
				rep.Hints++
			}
			if _, err := g.Store.RecordWorkflowResult(rec); err != nil {
				return rep, err
			}
			continue
		}
		payload, _ := json.Marshal(r)
		rec.Payload = string(payload)
		w := writer{st: g.Store, run: g.Run, person: person, account: account}
		if g.autoApplies(r) {
			ref, err := w.applyAuto(r)
			if err != nil {
				rec.State, rec.Reason, rec.Payload = store.ResultRejected, store.ResultInvalid, ""
				_, _ = g.Store.RecordWorkflowResult(rec)
				rep.Rejected++
				continue
			}
			rec.State, rec.Ref, rec.Reason = store.ResultAuto, ref, g.foreignMark(r)
			if _, err := g.Store.RecordWorkflowResult(rec); err != nil {
				return rep, err
			}
			rep.Auto++
			continue
		}
		noteID, err := w.propose(r)
		if err != nil {
			return rep, err
		}
		rec.State, rec.NoteID, rec.Ref = store.ResultProposed, noteID, knref.Format(noteID)
		if _, err := g.Store.RecordWorkflowResult(rec); err != nil {
			return rep, err
		}
		rep.Proposed++
	}
	return rep, nil
}

// applyDry runs every result through the checks of the gate and notes what
// would have happened (store.WorkflowDryResult). It never applies, proposes or
// records a real result: the writer is not even built.
func (g Gate) applyDry(results []Result) (GateReport, error) {
	var rep GateReport
	account, person := g.actor()
	used := g.usedCount()
	for _, r := range results {
		payload, _ := json.Marshal(r)
		rec := store.WorkflowDryResult{RunID: g.Run.ID, Project: g.Run.Project, Kind: r.Kind, Payload: string(payload), EvidenceOK: g.evidenceFound(r), Owner: g.ownerOrZero(r)}
		switch reason := g.verdict(r, used, account, person); {
		case reason == store.ResultExists:
			rec.Outcome, rec.Ref = store.DryLinked, fmt.Sprintf("REQ-%d", r.SameAs)
			rep.Linked++
		case reason != "":
			rec.Outcome, rec.Reason = store.DryRefused, reason
			rep.Rejected++
		case g.autoApplies(r):
			used[r.Kind]++
			rec.Outcome, rec.Reason = store.DryWouldApply, g.foreignMark(r)
			rep.Auto++
		default:
			used[r.Kind]++
			rec.Outcome = store.DryWouldPropose
			rep.Proposed++
		}
		if _, err := g.Store.RecordWorkflowDryResult(rec); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// evidenceFound says whether every quote of a result stands word for word in
// the inputs (and, where the result names a session, in what was typed there).
func (g Gate) evidenceFound(r Result) bool {
	return hasEvidence(r.Evidence, g.Inputs) && (r.Session == "" || hasEvidence(r.Evidence, g.Sources[r.Session]))
}

// actor is the account the run acts for and its name. Only an account that
// still holds the right to act for the project (active, lead or owner there)
// lets the run write in its name: the rights the author had when saving the
// version may be gone by now.
func (g Gate) actor() (account int64, person string) {
	account = g.Store.WorkflowRunActor(g.Run)
	if acc, err := g.Store.AccountByPrincipalID(fmt.Sprintf("person:%d", account)); err == nil && account > 0 {
		person = acc.Name
	}
	return account, person
}

// verdict is the reason the gate refuses a result, empty when it passes, or
// store.ResultExists when the wish is already an open issue and the record only
// points to it. It reads and never writes.
func (g Gate) verdict(r Result, used map[string]int, account int64, person string) string {
	if r.Kind == ResultHint {
		return g.hintVerdict(r, used, account, person)
	}
	switch {
	case g.Def == nil || g.Def.MaxOf(r.Kind) == 0:
		return store.ResultNotDeclared
	case used[r.Kind] >= g.Def.MaxOf(r.Kind):
		return store.ResultOverMax
	case slices.Contains(g.Policy.DenyKinds, r.Kind):
		return store.ResultPolicy
	case !g.evidenceFound(r):
		// The quotes have to stand in the inputs and, where a session is
		// named, be what a person typed in exactly that session.
		return store.ResultNoEvidence
	case !g.ownerKnown(r):
		// Several private sessions come into question: nobody is told a guess.
		return store.ResultInvalid
	case account == 0 || person == "":
		return store.ResultInvalid
	case r.Kind == ResultIssue && r.SameAs > 0:
		// The wish is already an open issue: the record points to it, and
		// nothing is proposed a second time.
		if openRequestIn(g.Store, g.Run.Project, r.SameAs) {
			return store.ResultExists
		}
		return store.ResultBadTarget
	}
	if reason := validResult(g.Store, g.Run.Project, r); reason != "" {
		return reason
	}
	if isBranchKnowledgeKind(r.Kind) {
		return g.branchVerdict(r, account)
	}
	return ""
}

// autoApplies says whether a result applies at once: every result of a kind the
// owner switched on does (KN-6055), except what was taken from a private
// session. Each can be taken back from the run page (UndoAuto).
func (g Gate) autoApplies(r Result) bool {
	if r.Kind == ResultHint {
		return true
	}
	// The chronicle is a small newsletter for people who follow the repository, not an
	// approval (KN-5766, replaces KN-5662): its entries apply at once, whatever the policy says.
	// The protection stands at the other places: references are filtered when read, the text
	// refuses control characters, and the MCP output is framed as model text. What a run wrote
	// from a private session is not published by itself: it stays a proposal of its owner.
	if r.Kind == ResultChronicle {
		owner, ok := g.ownerOf(r)
		// Text that fails the deterministic lock (a web address, a file path, an e-mail address,
		// a secret) is not published by itself: it stays a proposal an owner reads.
		return ok && owner == 0 && store.CheckChronicleAuto(r.Title, r.Body, r.Open) == nil
	}
	if owner, ok := g.ownerOf(r); owner != 0 || !ok {
		// A result from a private session waits for its owner, whatever its
		// kind: an automatic approval would make it public without them
		// (REQ-833).
		return false
	}
	return g.Policy.Auto(r.Kind)
}

// foreignMark is the note on a result that applies by itself although its quote
// is not in text of a member; empty for the chronicle, which rests on the diff
// by design, and for knowledge, which starts quarantined.
func (g Gate) foreignMark(r Result) string {
	if r.Kind == ResultChronicle || r.Kind == ResultHint || r.Kind == ResultKnowledge || g.trustedEvidence(r) {
		return ""
	}
	return store.ResultForeignEvidence
}

// trustedEvidence says whether the quotes of a result stand in text that
// members wrote: the trusted inputs, or what a person typed in the session the
// result names.
func (g Gate) trustedEvidence(r Result) bool {
	if r.Session != "" {
		return hasEvidence(r.Evidence, g.Sources[r.Session])
	}
	return hasEvidence(r.Evidence, g.Trusted)
}

// validResult checks what a result is about: a title, a kind of knowledge, an
// issue of the project for a criterion or a relation.
func validResult(st *store.Store, project string, r Result) string {
	if strings.TrimSpace(r.Title) == "" && r.Kind != ResultRelation && r.Kind != ResultComment {
		return store.ResultInvalid
	}
	inProject := func(id int64) bool { return openRequestIn(st, project, id) }
	ideaOK := func(id int64) bool {
		i, err := st.IdeaByID(id)
		return err == nil && i.Project == project && i.State != "dismissed"
	}
	if r.IdeaID > 0 && !ideaOK(r.IdeaID) {
		return store.ResultBadTarget
	}
	switch r.Kind {
	case ResultKnowledge:
		if r.Type != "" && r.Type != "pitfall" && r.Type != "decision" && r.Type != "note" {
			return store.ResultInvalid
		}
	case ResultIssue, ResultIdea, ResultPain:
	case ResultChronicle:
		return validChronicle(st, project, r)
	case ResultCriterion:
		if !inProject(r.RequestID) {
			return store.ResultBadTarget
		}
	case ResultRelation:
		if r.IdeaID > 0 {
			// An idea affects a feature of the same project.
			fp, ok := st.FeatureProjectOf(r.FeatureID)
			if !ok || fp != project || r.Relation != "affects" {
				return store.ResultBadTarget
			}
			return ""
		}
		if !inProject(r.RequestID) || !inProject(r.OtherID) || r.RequestID == r.OtherID || !slices.Contains([]string{"related", "blocks", "duplicates", "supersedes", "derived"}, r.Relation) {
			return store.ResultBadTarget
		}
	case ResultKnowledgeRetire, ResultKnowledgePromote:
		// A verdict needs its reason, which people read on the result.
		if r.KnowledgeID <= 0 || strings.TrimSpace(r.Body) == "" {
			return store.ResultInvalid
		}
	case ResultCriterionMet:
		return validCriterionMet(st, project, r)
	case ResultPainClose:
		return validPainClose(st, project, r)
	case ResultComment:
		if r.IdeaID == 0 || strings.TrimSpace(r.Body) == "" {
			return store.ResultBadTarget
		}
	case ResultRequirement:
		if r.IdeaID == 0 {
			return store.ResultBadTarget
		}
		if utf8.RuneCountInString(strings.TrimSpace(r.Title)) > idea.MaxRequirement {
			return store.ResultInvalid
		}
	case ResultDescription:
		return validDescription(st, project, r)
	default:
		return store.ResultInvalid
	}
	return ""
}

// writer writes on behalf of a run: everything carries the run's reference,
// so that the chain guard sees the run as the origin of what follows.
// errDryRunWrite: a dry run never writes; the gate keeps it from getting here,
// this is the second line.
var errDryRunWrite = errors.New("a dry run writes nothing")

type writer struct {
	st      *store.Store
	run     store.WorkflowRun
	person  string
	account int64
	// by is the person who accepted the proposal, 0 when the run writes itself.
	by int64
}

// mayComplete says whether who stands behind this write could complete the
// request: the person who accepted it, else the account the run acts for.
func (w writer) mayComplete(request int64) bool {
	account := w.by
	if account == 0 {
		account = w.account
	}
	return w.st.Access(store.Principal{ID: fmt.Sprintf("person:%d", account)}).MayComplete(request)
}

func (w writer) ref() string { return store.WorkflowRunRefPrefix + strconv.FormatInt(w.run.ID, 10) }

// access is the rights of the account the run acts for: a comment, a concept
// and a link of a feature are written through them, as that account would.
func (w writer) access() *store.ProjectAccess {
	return w.st.Access(store.Principal{ID: fmt.Sprintf("person:%d", w.account), Label: w.person})
}

// sessionLine points to the session a wish was typed in.
func sessionLine(ref string) string {
	return "Gesagt in [Session " + ref + "](/ui/sessions/" + url.PathEscape(ref) + ")."
}

// openRequestIn says whether an issue is open and belongs to the project.
func openRequestIn(st *store.Store, project string, id int64) bool {
	d, err := st.RequestByID(id)
	return err == nil && d.Request.Scope.Project == project && d.Request.State == "open"
}

// actor is how the history of a criterion or a relation names who added it:
// the account the run acts for, and the run. Neither carries a session
// reference of its own, so the run's reference stands with the person, where
// whoever reads the history of the issue sees that a workflow wrote it.
func (w writer) actor() string { return w.person + " (" + w.ref() + ")" }

// propose writes the staged entry a person accepts on the review page: the
// knowledge entry itself, or a note that stands for an issue, a criterion or a
// relation.
func (w writer) propose(r Result) (int64, error) {
	if w.run.DryRun {
		return 0, errDryRunWrite
	}
	return w.st.InsertKnowledge(w.note(r))
}

// note is the staged entry of a proposal. Acceptance compares the entry with
// it again, so that what a person read is exactly what is applied.
func (w writer) note(r Result) store.Knowledge {
	k := store.Knowledge{Type: "note", Title: r.Title, Body: r.Body, Scope: scope.Axes{Project: w.run.Project}, Confidence: "staged", Status: "active",
		Origin: "distilled", Person: w.person, Harness: Harness, SessionRef: w.ref(), AuthorID: w.account}
	switch r.Kind {
	case ResultKnowledge:
		if r.Type != "" {
			k.Type = r.Type
		}
	case ResultIssue:
		k.Title = ResultTitlePrefix + "Issue? " + r.Title
	case ResultIdea:
		k.Title = ResultTitlePrefix + "Idee? " + r.Title
	case ResultPain:
		k.Title = ResultTitlePrefix + "Pain? " + r.Title
	case ResultCriterion:
		k.Title = fmt.Sprintf("%sKriterium? REQ-%d: %s", ResultTitlePrefix, r.RequestID, r.Title)
	case ResultCriterionMet:
		k.Title = fmt.Sprintf("%sKriterium erfüllt? AC-%d.%d: %s", ResultTitlePrefix, r.RequestID, r.Criterion, r.Title)
	case ResultPainClose:
		k.Title = fmt.Sprintf("%sPain gemildert? PAIN-%d: %s", ResultTitlePrefix, r.PainID, r.Title)
		k.Body = "Rest, der bleibt: " + r.Body
	case ResultRelation:
		k.Title = fmt.Sprintf("%sBeziehung? REQ-%d %s REQ-%d", ResultTitlePrefix, r.RequestID, r.Relation, r.OtherID)
		if r.IdeaID > 0 {
			k.Title = fmt.Sprintf("%sBeziehung? IDEA-%d %s FEAT-%d", ResultTitlePrefix, r.IdeaID, r.Relation, r.FeatureID)
		}
	case ResultComment:
		k.Title = fmt.Sprintf("%sKommentar? IDEA-%d", ResultTitlePrefix, r.IdeaID)
	case ResultRequirement:
		k.Title = fmt.Sprintf("%sAnforderung? IDEA-%d: %s", ResultTitlePrefix, r.IdeaID, r.Title)
	case ResultDescription:
		k.Title = ResultTitlePrefix + "Beschreibung? " + r.Path
	case ResultChronicle:
		k.Title, k.Body = chronicleNote(r)
	case ResultKnowledgeRetire, ResultKnowledgePromote:
		k.Title = branchNoteTitle(r)
		k.Body += branchNoteNotice(r)
	}
	if k.Body == "" {
		k.Body = r.Title
	}
	k.Body += "\n\nBelege:\n> " + strings.Join(r.Evidence, "\n> ")
	if r.Session != "" {
		k.Body += "\n\n" + sessionLine(r.Session)
	}
	k.Body += fmt.Sprintf("\n\nVorschlag des Workflows %s, Lauf %d.", w.run.Workflow, w.run.ID)
	return k
}

// apply makes a result effective: the knowledge entry, the issue, the
// criterion or the relation. noteID is the accepted note, 0 for an automatic
// approval.
func (w writer) apply(r Result, noteID int64) (string, error) {
	if w.run.DryRun {
		return "", errDryRunWrite
	}
	switch r.Kind {
	case ResultKnowledge:
		if noteID > 0 {
			return knref.Format(noteID), nil
		}
		t := r.Type
		if t == "" {
			t = "note"
		}
		id, err := w.st.InsertKnowledge(store.Knowledge{Type: t, Title: r.Title, Body: r.Body, Scope: scope.Axes{Project: w.run.Project}, Status: "active",
			Origin: "distilled", Person: w.person, Harness: Harness, SessionRef: w.ref(), AuthorID: w.account})
		return knref.Format(id), err
	case ResultIssue:
		desc := r.Body
		if r.Session != "" {
			desc += "\n\n> " + strings.Join(r.Evidence, "\n> ") + "\n\n" + sessionLine(r.Session)
		}
		d, err := w.st.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{Type: "feature", Title: r.Title, Description: strings.TrimSpace(desc),
			Scope: scope.Axes{Project: w.run.Project}, Person: w.person, SessionRef: w.ref()}, AuthorID: w.account})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("REQ-%d", d.Request.ID), nil
	case ResultIdea:
		i, err := w.access().CreateIdea(store.CreateIdeaInput{Project: w.run.Project, Title: r.Title, Body: w.sourcedBody(r), AllowDuplicate: true,
			Actor: idea.Actor{AccountID: w.account, Person: w.person, SessionRef: w.ref(), Agent: true}})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("IDEA-%d", i.ID), nil
	case ResultPain:
		d, err := w.access().CreatePain(store.CreatePainInput{Project: w.run.Project, Title: r.Title, Body: w.sourcedBody(r),
			Actor: pain.Actor{AccountID: w.account, Person: w.person}, AuthorID: w.account})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("PAIN-%d", d.Pain.ID), nil
	case ResultCriterion:
		c, err := w.st.AddCriterion(r.RequestID, r.Title, w.actor())
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("REQ-%d#%d", r.RequestID, c.ID), nil
	case ResultCriterionMet:
		return w.applyCriterionMet(r)
	case ResultPainClose:
		return w.applyPainClose(r)
	case ResultRelation:
		if r.IdeaID > 0 {
			if _, err := w.access().LinkFeature(r.FeatureID, "idea", r.IdeaID, r.Relation, w.actor()); err != nil {
				return "", err
			}
			return fmt.Sprintf("FEAT-%d", r.FeatureID), nil
		}
		rel, err := w.st.AddRequestRelation(r.RequestID, requestdomain.Relation{Kind: r.Relation, OtherRequestID: r.OtherID}, w.actor())
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("relation:%d", rel.ID), nil
	case ResultKnowledgeRetire, ResultKnowledgePromote:
		return w.applyBranchKnowledge(r)
	case ResultComment:
		c, err := w.access().AddComment(store.CommentOnIdea, r.IdeaID, r.Body, store.CommentActor{Person: w.person})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("IDEA-%d#%d", r.IdeaID, c.ID), nil
	case ResultDescription:
		return w.applyDescription(r)
	case ResultChronicle:
		return w.applyChronicle(r, noteID)
	case ResultRequirement:
		pa := w.access()
		cur, _, err := pa.IdeaConcept(r.IdeaID, 0)
		if err != nil {
			return "", err
		}
		reqs := append(append([]string{}, cur.Concept.Requirements...), strings.TrimSpace(r.Title))
		if _, _, err := pa.PutIdeaConcept(r.IdeaID, store.PutIdeaConceptInput{Patch: idea.ConceptPatch{Requirements: &reqs}, Base: cur.Revision,
			Message: fmt.Sprintf("Anforderung aus Workflow-Lauf %d", w.run.ID),
			Actor:   idea.Actor{AccountID: w.account, Person: w.person, SessionRef: w.ref(), Agent: true}}); err != nil {
			return "", err
		}
		return fmt.Sprintf("IDEA-%d", r.IdeaID), nil
	}
	return "", errors.New("unknown kind of result")
}

// sourcedBody is the text of an idea or a pain a run writes: what was asked
// for, the person's own words and the session they were said in.
func (w writer) sourcedBody(r Result) string {
	body := r.Body
	if len(r.Evidence) > 0 {
		body += "\n\n> " + strings.Join(r.Evidence, "\n> ")
	}
	if r.Session != "" {
		body += "\n\n" + sessionLine(r.Session)
	}
	return strings.TrimSpace(body)
}

// ErrNotProposal: the entry is no proposal of a workflow that waits.
var ErrNotProposal = errors.New("not a waiting proposal of a workflow")

// ErrProposalAuthorGone: the account the run acts for no longer holds the right
// to (it is disabled, or no longer lead or owner in the project); the proposal
// is not written in its name. Whoever wants the issue opens it themselves.
var ErrProposalAuthorGone = errors.New("the account the run acts for no longer holds the right to act for the project")

// ErrProposalChanged: the entry of the proposal was edited after the run
// proposed it, or its target is gone; nothing is applied.
var ErrProposalChanged = errors.New("the proposal changed since the run made it")

// AcceptProposal makes the proposal a staged entry stands for effective, after
// a person accepted the entry on the review page. The issue, criterion or
// relation is written on behalf of the run (its reference, its account); the
// person who accepted is recorded on the result. A proposal whose text went with
// the retention can no longer be applied.
func AcceptProposal(st *store.Store, noteID, by int64) (string, error) {
	return acceptProposal(st, noteID, by, store.ResultAccepted)
}

// acceptProposal is AcceptProposal with the state the result ends in: accepted
// by a person, or auto for a proposal that a switched-on kind applies later
// (ApplyOpenProposals), with the rights of the owner who asked for it.
func acceptProposal(st *store.Store, noteID, by int64, state string) (string, error) {
	auto := state == store.ResultAuto
	res, err := st.WorkflowResultOfNote(noteID)
	if err != nil {
		return "", ErrNotProposal
	}
	var r Result
	if res.Payload == "" || json.Unmarshal([]byte(res.Payload), &r) != nil {
		return "", ErrNotProposal
	}
	// A proposal from a private session is accepted by its owner alone.
	if res.Owner != 0 && (auto || res.Owner != by) {
		return "", ErrNotProposal
	}
	if r.Kind == ResultFollowUp {
		return "", errFollowUpCovered
	}
	run, _, err := st.WorkflowRunByID(res.RunID)
	if err != nil {
		return "", err
	}
	// The same rule as when the run proposed it: only an account that still
	// holds the right lets a result be written in its name.
	account := st.WorkflowRunActor(run)
	if account <= 0 {
		return "", ErrProposalAuthorGone
	}
	w := writer{st: st, run: run, account: account, by: by}
	if acc, err := st.AccountByPrincipalID(fmt.Sprintf("person:%d", w.account)); err == nil {
		w.person = acc.Name
	}
	// What the person accepted is the entry as it reads now: if it was changed
	// after the run proposed it, the stored proposal is not what they read.
	k, err := st.KnowledgeByID(noteID)
	want := w.note(r)
	if err != nil || k.Title != want.Title || strings.TrimSpace(k.Body) != strings.TrimSpace(want.Body) {
		return "", ErrProposalChanged
	}
	if validResult(st, run.Project, r) != "" {
		return "", ErrProposalChanged
	}
	// A verdict on an entry holds only while the entry is where it was judged.
	// A chronicle entry reaches everybody who follows the repository: only a
	// person who may edit the chronicle accepts one (REQ-836).
	if r.Kind == ResultChronicle {
		if !st.Access(store.Principal{ID: fmt.Sprintf("person:%d", by)}).CanEditChronicle(run.Project) {
			return "", ErrProposalAuthorGone
		}
	}
	if isBranchKnowledgeKind(r.Kind) {
		if checkBranchKnowledge(st, run.Project, account, r) != "" {
			return "", ErrProposalChanged
		}
		// The person who accepts needs the rights over the entry, too.
		if ek, err := st.KnowledgeByID(r.KnowledgeID); err != nil || checkVerdictActor(st, run.Project, by, ek, r) != nil {
			return "", ErrProposalAuthorGone
		}
	}
	if isBranchKnowledgeKind(r.Kind) && !auto {
		// A verdict on an entry changes it in the name of the person who
		// accepted it, not of the account the run acts for.
		if acc, err := st.AccountByPrincipalID(fmt.Sprintf("person:%d", by)); err == nil {
			w.person = acc.Name
		}
	}
	if auto {
		// Nobody decided it.
		by = 0
	}
	// Claimed before anything is written: of a person's click and the automatic
	// application at the same moment only one gets here with the proposal.
	if err := st.ClaimWorkflowResult(res.ID, state, by); err != nil {
		return "", err
	}
	ref, err := w.apply(r, noteID)
	if err != nil {
		return "", errors.Join(err, st.UnclaimWorkflowResult(res.ID, state))
	}
	return ref, st.SettleWorkflowResult(res.ID, state, state, ref, by)
}

// undoIdeaLink removes the link of an idea to a feature that an automatic
// approval wrote, with the rights of the account the run acts for, as when it
// was written.
func undoIdeaLink(st *store.Store, res store.WorkflowResult) error {
	var r Result
	if json.Unmarshal([]byte(res.Payload), &r) != nil || r.IdeaID == 0 || r.FeatureID == 0 {
		return store.ErrWorkflowResult
	}
	run, _, err := st.WorkflowRunByID(res.RunID)
	if err != nil {
		return err
	}
	account := st.WorkflowRunAccount(run)
	pa := st.Access(store.Principal{ID: fmt.Sprintf("person:%d", account)})
	_, err = pa.UnlinkFeature(r.FeatureID, "idea", r.IdeaID, r.Relation)
	return err
}

// runAccess is the access of the account a run acts for, with which an idea or
// a pain of its own is taken back, as it was written.
func runAccess(st *store.Store, res store.WorkflowResult) (*store.ProjectAccess, int64, error) {
	run, _, err := st.WorkflowRunByID(res.RunID)
	if err != nil {
		return nil, 0, err
	}
	account := st.WorkflowRunAccount(run)
	return st.Access(store.Principal{ID: fmt.Sprintf("person:%d", account)}), account, nil
}

// UndoAuto takes back an automatic approval: the knowledge entry is retired,
// the issue dropped, the criterion waived, the relation removed; the other kinds
// go back to what they were (auto_apply.go). A proposal that was closed as
// outdated waits again. What somebody changed since is left alone and the undo is
// refused. Whoever may
// review the project's proposals may take one back (owner, lead, or a member
// with the right to review): the automatic approval stood in for exactly that
// review. The caller checks (the handler of /ui/workflows/undo).
func UndoAuto(st *store.Store, resultID, by int64, person string) error {
	res, err := st.WorkflowResultByID(resultID)
	if err == nil && res.ClosedAsOutdated() {
		return st.ReopenOutdatedProposal(res.NoteID, by, person)
	}
	// A verdict on an entry a person accepted can be taken back as well: it
	// changes only where an entry applies or whether it does.
	if err != nil || (res.State != store.ResultAuto && !(res.State == store.ResultAccepted && isBranchKnowledgeKind(res.Kind))) {
		return store.ErrWorkflowResult
	}
	reason := fmt.Sprintf("automatic approval of workflow run %d undone", res.RunID)
	// An entry of the chronicle reaches everyone who follows the repository: only a
	// person who may edit the chronicle takes it back (KN-5766).
	if res.Kind == ResultChronicle && !st.Access(store.Principal{ID: fmt.Sprintf("person:%d", by)}).CanEditChronicle(res.Project) {
		return store.ErrWorkflowResult
	}
	switch res.Kind {
	case ResultKnowledge:
		id, ok := knref.Parse(res.Ref)
		if !ok {
			return store.ErrWorkflowResult
		}
		err = st.UpdateKnowledgeFromWeb(id, map[string]string{"status": "deprecated"}, person)
	case ResultIssue, ResultFollowUp:
		id, perr := strconv.ParseInt(strings.TrimPrefix(res.Ref, "REQ-"), 10, 64)
		if perr != nil {
			return store.ErrWorkflowResult
		}
		err = st.DropRequest(id, reason, person)
	case ResultIdea:
		id, ok := idea.ParseRef(res.Ref)
		if !ok {
			return store.ErrWorkflowResult
		}
		var pa *store.ProjectAccess
		if pa, _, err = runAccess(st, res); err == nil {
			_, err = pa.SetIdeaState(id, idea.Dismissed, reason)
		}
	case ResultPain:
		id, perr := strconv.ParseInt(strings.TrimPrefix(res.Ref, "PAIN-"), 10, 64)
		if perr != nil {
			return store.ErrWorkflowResult
		}
		var pa *store.ProjectAccess
		var account int64
		if pa, account, err = runAccess(st, res); err == nil {
			_, err = pa.SetPainState(id, pain.Obsolete, "", pain.Evidence{}, reason, pain.Actor{AccountID: account, Person: person})
		}
	case ResultCriterion:
		_, c, ok := strings.Cut(res.Ref, "#")
		id, perr := strconv.ParseInt(c, 10, 64)
		if !ok || perr != nil {
			return store.ErrWorkflowResult
		}
		err = st.SetCriterionState(id, "waived", requestdomain.Evidence{Kind: "session", Ref: store.WorkflowRunRefPrefix + strconv.FormatInt(res.RunID, 10), Person: person})
	case ResultChronicle:
		id, perr := strconv.ParseInt(strings.TrimPrefix(res.Ref, ChronicleRefPrefix), 10, 64)
		if perr != nil {
			return store.ErrWorkflowResult
		}
		err = st.RetireChronicle(id)
	case ResultKnowledgeRetire, ResultKnowledgePromote:
		err = undoBranchKnowledge(st, res, by, person)
	case ResultCriterionMet, ResultPainClose, ResultRequirement, ResultComment, ResultDescription, ResultHint:
		err = undoApplied(st, res, by, reason, person)
	case ResultRelation:
		if strings.HasPrefix(res.Ref, "FEAT-") {
			err = undoIdeaLink(st, res)
			break
		}
		id, perr := strconv.ParseInt(strings.TrimPrefix(res.Ref, "relation:"), 10, 64)
		if perr != nil {
			return store.ErrWorkflowResult
		}
		err = st.RemoveRequestRelation(id, person, reason)
	default:
		return store.ErrWorkflowResult
	}
	if err != nil {
		return err
	}
	return st.SettleWorkflowResult(resultID, res.State, store.ResultUndone, "", by)
}
