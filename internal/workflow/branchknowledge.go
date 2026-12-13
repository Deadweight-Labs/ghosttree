package workflow

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/knref"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The merge distiller (REQ-101). When a pull request is merged, the entries
// that applied to its head branch only are judged one by one: archived (retired
// with a reason, never deleted), lifted to the project, or lifted to the branch
// the change was merged into. The model proposes; the block checks what it can
// before the gate does (the entry is one that was offered, one outcome per
// entry, a quote from that entry's own text), and the gate checks the rest
// (rights, the branch the entry is on now). What changes in an entry is where
// it applies or whether it still applies, never its text (KN-4923).

// Names of the block and of the results it creates.
const (
	BranchKnowledgeName = "ghosttree/branch-knowledge"
	// ResultKnowledgeRetire retires an entry of the merged branch; the reason
	// written on the entry is a fixed sentence, the model's reason stays on
	// the result.
	ResultKnowledgeRetire = "knowledge_retire"
	// ResultKnowledgePromote lifts an entry of the merged branch to the project
	// (Target "project") or to the branch it was merged into (Target "branch").
	ResultKnowledgePromote = "knowledge_promote"

	TargetProject = "project"
	TargetBranch  = "branch"
)

//go:embed prompts/branch_knowledge.txt
var promptBranchKnowledge string

// Limits of the input branch.knowledge: the entries are context for a verdict,
// not the whole archive.
const (
	maxBranchEntries    = 60
	maxBranchEntryChars = 900
)

// isBranchKnowledgeKind says whether a kind of result is a verdict on an entry.
func isBranchKnowledgeKind(kind string) bool {
	return kind == ResultKnowledgeRetire || kind == ResultKnowledgePromote
}

// BranchEntry is an entry offered to the model: the text as it saw it, which a
// quote has to be found in.
type BranchEntry struct {
	ID    int64
	Type  string
	Title string
	Text  string
}

// BranchInput is what the resolver assembled for the merge distiller.
type BranchInput struct {
	// Head is the branch of the merged pull request, Base the branch it was
	// merged into. TargetIsProject: Base is the default branch, which is the
	// project itself, so there is no narrower place to lift an entry to.
	Head, Base      string
	TargetIsProject bool
	Entries         []BranchEntry
	// Waiting entries already have a proposal of an earlier run that nobody
	// decided yet; they are not offered again. Omitted entries did not fit in
	// one run; they stay on the branch for the next one.
	Waiting, Omitted int
	// Since is the lower bound of what is judged (the last merge of the same
	// head branch); Skip says why this merge judges nothing at all.
	Since, Skip string
}

// developmentBranches are heads that are no feature branch: merging one of them
// (dev into main) would sweep in everything ever written there.
var developmentBranches = []string{"main", "master", "dev", "develop", "development", "trunk"}

// branchKnowledge assembles the input branch.knowledge: the entries that apply
// to the head branch alone and that every member of the project may read (an
// entry held back, staged, bound to a machine or from a private session is
// never offered), minus the ones a waiting proposal already covers.
func (a *assembler) branchKnowledge() (string, bool) {
	if a.ev.SubjectKind != "pr" {
		return "", false
	}
	if a.loaded["branch"] {
		return a.branchText(), a.data.Branch != nil
	}
	a.loaded["branch"] = true
	bi := &BranchInput{Head: strings.TrimSpace(a.ev.Data["head"]), Base: strings.TrimSpace(a.ev.Data["base"]), TargetIsProject: a.ev.Data["default_branch"] == "1"}
	if pr := a.pr(); pr != nil {
		if bi.Head == "" {
			bi.Head = pr.Head
		}
		if bi.Base == "" {
			bi.Base = pr.Base
		}
	}
	a.data.Branch = bi
	if bi.Head == "" || a.pa == nil {
		return "", true
	}
	if slices.Contains(developmentBranches, bi.Head) {
		bi.Skip = fmt.Sprintf("%s is a default or development branch, not a feature branch; its knowledge is not judged at a merge", bi.Head)
		return "", true
	}
	n, _ := strconv.ParseInt(a.ev.SubjectID, 10, 64)
	bi.Since = a.st.LastMergeOfHead(a.run.Project, bi.Head, n)
	list, err := a.st.BranchKnowledge(a.run.Project, bi.Head, bi.Since)
	if err != nil {
		a.errs = append(a.errs, "branch knowledge: "+err.Error())
		return "", true
	}
	waiting, _ := a.st.WorkflowWaitingKnowledgeIDs(a.run.Project)
	for _, k := range list {
		if !a.membersReadKnowledge(k) {
			continue
		}
		if waiting[k.ID] {
			bi.Waiting++
			continue
		}
		if len(bi.Entries) == maxBranchEntries {
			bi.Omitted++
			continue
		}
		bi.Entries = append(bi.Entries, BranchEntry{ID: k.ID, Type: k.Type, Title: oneLine(k.Title), Text: cut(strings.TrimSpace(k.Body), maxBranchEntryChars)})
	}
	return a.branchText(), true
}

// branchText renders the entries as the model reads them.
func (a *assembler) branchText() string {
	bi := a.data.Branch
	if bi == nil || len(bi.Entries) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "merged branch: %s\n", bi.Head)
	if bi.TargetIsProject {
		fmt.Fprintf(&b, "target branch: none (%s is the default branch, the project itself; outcome target is not offered)\n\n", bi.Base)
	} else {
		fmt.Fprintf(&b, "target branch: %s\n\n", bi.Base)
	}
	for _, e := range bi.Entries {
		fmt.Fprintf(&b, "<entry id=%q type=%q>\n%s\n\n%s\n</entry>\n", knref.Format(e.ID), e.Type, e.Title, e.Text)
	}
	return strings.TrimSpace(b.String())
}

// BranchKnowledge is the block "branch knowledge after a merge".
var BranchKnowledge = BlockFunc(func(ctx context.Context, in Input) (store.WorkflowRunOutcome, error) {
	if in.Data == nil || in.Propose == nil {
		return store.WorkflowRunOutcome{}, errNoDefinition
	}
	bi := in.Data.Branch
	switch {
	case bi == nil || bi.Head == "":
		return done("", "", "the pull request has no known head branch (GitHub has not reported it to this server); start the run for a pull request that was synchronised"), nil
	case bi.Skip != "":
		return done("", "", bi.Skip), nil
	case len(bi.Entries) == 0:
		note := fmt.Sprintf("no knowledge bound to %s that members read", bi.Head)
		if bi.Since != "" {
			note += " and was written since the last merge of that branch"
		}
		if bi.Waiting > 0 {
			note += fmt.Sprintf("; %d already wait for a decision", bi.Waiting)
		}
		return done("", "", note), nil
	}
	var ans struct {
		Entries []struct {
			ID      refNumber `json:"id"`
			Outcome string    `json:"outcome"`
			Reason  string    `json:"reason"`
			Quote   string    `json:"quote"`
			Also    string    `json:"also"`
		} `json:"entries"`
	}
	prompt, answer, err := callJSONTokens(ctx, in, promptBranchKnowledge, &ans, maxAnswerTokens*2)
	if err != nil {
		return store.WorkflowRunOutcome{Inputs: prompt, Output: answer}, err
	}
	offered := map[int64]BranchEntry{}
	for _, e := range bi.Entries {
		offered[e.ID] = e
	}
	seen := map[int64]bool{}
	var archive, project, target, discarded, undeclared int
	for _, v := range ans.Entries {
		id := int64(v.ID)
		e, ok := offered[id]
		quote, reason := strings.TrimSpace(v.Quote), strings.TrimSpace(v.Reason)
		// One outcome per entry: an entry that was not offered, one judged a
		// second time, a verdict without a reason or without a quote from the
		// very entry it is about is thrown away, and the entry stays as it is.
		if !ok || seen[id] || reason == "" || utf8.RuneCountInString(quote) < MinEvidenceRunes || !strings.Contains(normalizeSpace(e.Title+"\n"+e.Text), normalizeSpace(quote)) {
			discarded++
			continue
		}
		r := Result{Title: e.Title, Body: reason, Evidence: []string{quote}, KnowledgeID: id, FromBranch: bi.Head}
		// The one rule of evidence of a merge (mergepipeline.go): a quote from the
		// change counts only from a line its diff adds. One that does not is left
		// out; the verdict stands on the quote from the entry.
		if also := strings.TrimSpace(v.Also); inAddedLines(also, in.Values["pr.diff"]) {
			r.Evidence = append(r.Evidence, also)
		}
		switch outcome := strings.ToLower(strings.TrimSpace(v.Outcome)); {
		case outcome == "archive":
			r.Kind = ResultKnowledgeRetire
		case outcome == "project" || (outcome == "target" && bi.TargetIsProject):
			// The default branch is the project: lifting to it is lifting to the project.
			r.Kind, r.Target = ResultKnowledgePromote, TargetProject
		case outcome == "target":
			r.Kind, r.Target, r.ToBranch = ResultKnowledgePromote, TargetBranch, bi.Base
		default:
			discarded++
			continue
		}
		if in.Def.MaxOf(r.Kind) == 0 {
			undeclared++
			continue
		}
		seen[id] = true
		switch {
		case r.Kind == ResultKnowledgeRetire:
			archive++
		case r.Target == TargetProject:
			project++
		default:
			target++
		}
		in.Propose(r)
	}
	kept := len(bi.Entries) - archive - project - target
	result := fmt.Sprintf("%d entries on %s: %d to archive, %d to the project, %d to %s, %d left as they are (%d verdicts discarded, %d of a kind the workflow does not declare)",
		len(bi.Entries), bi.Head, archive, project, target, orWord(bi.Base, "the target branch"), kept, discarded, undeclared)
	if bi.Omitted > 0 {
		result += fmt.Sprintf("; %d more did not fit in this run and stay on the branch, start the run again for them", bi.Omitted)
	}
	return done(prompt, answer, result), nil
})

func orWord(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// branchEvent reads head, base and whether base is the default branch from the
// event of a run.
func branchEvent(st *store.Store, run store.WorkflowRun) (head, base string, def bool) {
	ev, err := st.WorkflowEventByID(run.EventID)
	if err != nil {
		return "", "", false
	}
	return strings.TrimSpace(ev.Data["head"]), strings.TrimSpace(ev.Data["base"]), ev.Data["default_branch"] == "1"
}

// branchVerdict is the gate's part for a verdict on an entry: it is about the
// branch the pull request came from, the target is the branch it went into, and
// the entry is where the verdict says it is.
func (g Gate) branchVerdict(r Result, account int64) string {
	head, base, def := branchEvent(g.Store, g.Run)
	switch {
	case head == "" || r.FromBranch != head:
		return store.ResultBadTarget
	case r.Kind == ResultKnowledgePromote && r.Target == TargetBranch && (def || base == "" || r.ToBranch != base):
		return store.ResultBadTarget
	}
	return checkBranchKnowledge(g.Store, g.Run.Project, account, r)
}

// checkBranchKnowledge is what an entry must be for a verdict on it to be
// written, now: still on the branch the verdict names, active, readable by the
// members, and one the account the run acts for may edit.
func checkBranchKnowledge(st *store.Store, project string, account int64, r Result) string {
	if r.KnowledgeID <= 0 || r.FromBranch == "" || account <= 0 {
		return store.ResultBadTarget
	}
	switch {
	case r.Kind == ResultKnowledgePromote && r.Target == TargetProject && r.ToBranch != "":
		return store.ResultInvalid
	case r.Kind == ResultKnowledgePromote && r.Target == TargetBranch && (r.ToBranch == "" || r.ToBranch == r.FromBranch):
		return store.ResultInvalid
	case r.Kind == ResultKnowledgePromote && r.Target != TargetProject && r.Target != TargetBranch:
		return store.ResultInvalid
	}
	k, err := st.KnowledgeByID(r.KnowledgeID)
	if err != nil || k.Scope.Branch != r.FromBranch {
		return store.ResultBadTarget
	}
	pa := st.Access(store.Principal{ID: fmt.Sprintf("person:%d", account)})
	if !membersReadKnowledgeBy(st, pa, project, k) || pa.CheckKnowledge(k, store.ActEdit) != nil {
		return store.ResultBadTarget
	}
	return ""
}

// applyBranchKnowledge writes a verdict on an entry. The reason on the entry is
// a fixed sentence naming the branch and the run; what the model said stays on
// the result.
func (w writer) applyBranchKnowledge(r Result) (string, error) {
	by := w.actor()
	var err error
	if r.Kind == ResultKnowledgeRetire {
		err = w.st.RetireKnowledge(r.KnowledgeID, retireReason(r.FromBranch, w.run.ID), by)
	} else {
		err = w.st.RescopeBranchKnowledge(r.KnowledgeID, w.run.Project, r.FromBranch, r.ToBranch, by)
	}
	return knref.Format(r.KnowledgeID), err
}

// retireReason is the fixed sentence written on an entry a run retired; undo
// recognises the run's own retirement by it.
func retireReason(branch string, runID int64) string {
	return fmt.Sprintf("branch %s was merged (workflow run %d); judged a working note of that branch", branch, runID)
}

// checkVerdictActor is what the person who takes a verdict (accepts or undoes
// it) must meet for the entry: the right to edit it, an entry the members may
// know (not held back, not staged or quarantined). A lifted entry is read by
// everyone who reads the project, so lifting it to the project also needs the
// right to see the branches of the project: guests do not see branch entries.
func checkVerdictActor(st *store.Store, project string, by int64, k store.Knowledge, r Result) error {
	if by <= 0 {
		return store.ErrWorkflowResult
	}
	pa := st.Access(store.Principal{ID: fmt.Sprintf("person:%d", by)})
	if k.Confidence == "staged" || k.Confidence == "quarantined" || st.HeldFromMembers(store.HeldKnowledge, k.ID) ||
		k.Scope.Project != project || k.Scope.Machine != "" || pa.CheckKnowledge(k, store.ActEdit) != nil {
		return store.ErrWorkflowResult
	}
	if r.Kind == ResultKnowledgePromote && r.Target == TargetProject && !pa.Can(project, store.RightProjectInside) {
		return store.ErrWorkflowResult
	}
	return nil
}

// undoBranchKnowledge takes a verdict back: a retired entry is active again, a
// lifted one is where it was. It does so only if the person may edit the entry
// and the entry is still as the verdict left it.
func undoBranchKnowledge(st *store.Store, res store.WorkflowResult, by int64, person string) error {
	var r Result
	if json.Unmarshal([]byte(res.Payload), &r) != nil || r.KnowledgeID <= 0 || !isBranchKnowledgeKind(res.Kind) {
		return store.ErrWorkflowResult
	}
	k, err := st.KnowledgeByID(r.KnowledgeID)
	if err != nil {
		return store.ErrWorkflowResult
	}
	if err := checkVerdictActor(st, res.Project, by, k, r); err != nil {
		return err
	}
	if r.Kind == ResultKnowledgePromote {
		return st.RescopeBranchKnowledge(r.KnowledgeID, res.Project, r.ToBranch, r.FromBranch, person)
	}
	// Only this run's own retirement is taken back, not a later one by hand;
	// the store checks that against the newest line of the retirement log.
	if k.Status != "deprecated" || k.Scope.Branch != r.FromBranch {
		return store.ErrWorkflowResult
	}
	return st.ReactivateRetiredKnowledge(r.KnowledgeID, retireReason(r.FromBranch, res.RunID), person)
}

// branchNoteTitle is the title of the staged entry a person accepts.
func branchNoteTitle(r Result) string {
	switch {
	case r.Kind == ResultKnowledgeRetire:
		return fmt.Sprintf("%sArchivieren? %s: %s", ResultTitlePrefix, knref.Format(r.KnowledgeID), r.Title)
	case r.Target == TargetBranch:
		return fmt.Sprintf("%sAuf Branch %s heben? %s: %s", ResultTitlePrefix, r.ToBranch, knref.Format(r.KnowledgeID), r.Title)
	}
	return fmt.Sprintf("%sAufs Projekt heben? %s: %s", ResultTitlePrefix, knref.Format(r.KnowledgeID), r.Title)
}

// branchNoteNotice is the line a proposal to lift an entry to the project
// carries: who will read it afterwards.
func branchNoteNotice(r Result) string {
	if r.Kind == ResultKnowledgePromote && r.Target == TargetProject {
		return "\n\nHinweis: Nach dem Heben aufs Projekt sieht jede Person mit Leserecht im Projekt den Eintrag, auch Gäste, die Branch-Einträge sonst nicht sehen."
	}
	return ""
}
