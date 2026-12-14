package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/llm"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The merge as one ordered run (REQ-846, KN-5670). Up to five blocks hang on
// pr.merged: the merge close, the branch knowledge, the knowledge after a merge,
// the intake and the chronicle. They run in this order (store.MergeSteps: the
// dispatcher makes their runs in that order and the executor takes runs oldest
// first), and three rules hold for all of them:
//
//   - A step reads what the steps before it proposed (the input merge.earlier)
//     and never proposes the same again: the model is told, and the block drops
//     what repeats an earlier result anyway (dropRepeats).
//   - One rule of evidence (evidenceInputs): of a pull request only the lines
//     its diff adds count as a quote, never a commit message and never the text
//     of the pull request, which the author of the change writes freely.
//   - One budget for the whole merge (DefaultMergeBudgetUSD): a step that finds
//     it used up does not call a model, ends in the state budget with the reason
//     store.SkipMergeBudget and tells the people who decide, in the inbox.
//
// What came out of a private session stays with its owner (KN-5676): the list a
// later step reads holds only results nobody owns, so that a later step never
// carries a private proposal to somebody else, and what a later step drops as a
// repeat of a private result is counted but never named.

// DefaultMergeBudgetUSD is what the steps of one merge may spend together. The
// five steps cost about 0.40 to 0.50 USD at a merge; the single caps of their
// files stay as they are and apply on top.
const DefaultMergeBudgetUSD = 1.0

// MergeEarlierInput is the input that lists the proposals of the earlier steps.
const MergeEarlierInput = "merge.earlier"

// budgetStop: a cap does not leave room for another model call. Reason is the
// cap that is short: store.SkipMergeBudget, or the run's or the month's cap.
type budgetStop struct{ Reason string }

func (e budgetStop) Error() string { return "budget reached: " + e.Reason }

// maxEarlierLines bounds the list of earlier proposals a step reads.
const maxEarlierLines = 40

// IsMergeStep says whether a block is one of the steps of a merge.
func IsMergeStep(block string) bool { return store.MergeStepRank(block) > 0 }

// evidenceAllowed are the inputs a quote of a merge step may come from: what
// members wrote or the project holds (sessions, criteria, issues, knowledge, the
// package) and the diff, which counts only with its added lines. Everything else
// is no evidence: the text of the pull request, its commits, titles and files,
// the machine's own lines (chronicle.context), what earlier model answers wrote
// (merge.earlier, chronicle.recent). A new input is no evidence until it is listed.
var evidenceAllowed = map[string]bool{
	"pr.diff": true, "pr.package": true, "pr.knowledge": true, "knowledge.related": true, "branch.knowledge": true,
	"pr.sessions.user_messages": true, "pr.sessions.writes": true, "pr.sessions.assistant": true,
	"pr.sessions.changes": true, "pr.sessions.agents": true, "requests.criteria": true, "requests.open": true,
}

// addedDiffText is what the diff adds, line by line: no file header, no line it
// removes, no context. A diff that is only a list of files has nothing.
func addedDiffText(diff string) string {
	if strings.HasPrefix(diff, "(no diff") {
		return ""
	}
	var b strings.Builder
	for _, s := range parseDiff(diff) {
		b.WriteString(s.added)
		b.WriteString("\n")
	}
	return b.String()
}

// evidenceInputs is the text against which the quotes of a merge step are
// checked: the declared inputs on the allow list, with the diff reduced to its
// added lines.
func evidenceInputs(d *Def, values map[string]string) string {
	var b strings.Builder
	for _, n := range d.Inputs {
		switch {
		case !evidenceAllowed[n]:
			continue
		case n == "pr.diff":
			b.WriteString(addedDiffText(values[n]))
		default:
			b.WriteString(values[n])
		}
		b.WriteString("\n")
	}
	return b.String()
}

// inAddedLines says whether a quote stands in the lines the diff adds.
func inAddedLines(quote, diff string) bool {
	q := normalizeSpace(quote)
	return utf8.RuneCountInString(q) >= MinEvidenceRunes && strings.Contains(normalizeSpace(addedDiffText(diff)), q)
}

// earlier is one result an earlier step of the merge wrote.
type earlier struct {
	Kind, Title string
	Evidence    []string
	// Public: nobody owns it, so a later step may read it.
	Public bool
}

// mergeEventID is the event the steps of a merge share: the real merge of the
// pull request if the server wrote one (a run started by hand has an event of its
// own), else the event of the run.
func mergeEventID(st *store.Store, run store.WorkflowRun, ev store.WorkflowEvent) int64 {
	if ev.Kind == store.EventPRMerged && ev.SubjectKind == "pr" {
		if id := st.MergeEventOf(run.Project, ev.SubjectID); id > 0 {
			return id
		}
	}
	return run.EventID
}

// earlierResults reads what the earlier runs of the merge event wrote and did
// not have refused.
func earlierResults(st *store.Store, run store.WorkflowRun, eventID int64) []earlier {
	if st == nil {
		return nil
	}
	rows, err := st.WorkflowResultsBefore(eventID, run.ID)
	if err != nil {
		return nil
	}
	var out []earlier
	for _, w := range rows {
		if w.State == store.ResultRejected || w.Payload == "" {
			continue
		}
		var r Result
		if json.Unmarshal([]byte(w.Payload), &r) != nil || r.Kind == ResultHint {
			continue
		}
		out = append(out, earlier{Kind: r.Kind, Title: r.Title, Evidence: r.Evidence, Public: w.Owner == 0})
	}
	return out
}

// earlierText is the input merge.earlier: one line per public earlier result.
func earlierText(list []earlier) string {
	var lines []string
	for _, e := range list {
		if !e.Public || strings.TrimSpace(e.Title) == "" {
			continue
		}
		if len(lines) >= maxEarlierLines {
			break
		}
		lines = append(lines, fmt.Sprintf("- [%s] %s", e.Kind, cut(neutralizeText(oneLine(e.Title)), 160)))
	}
	return strings.Join(lines, "\n")
}

// repeatGroup puts the kinds that can say the same thing together: a lifted
// entry of the branch and a new entry of the knowledge after a merge.
func repeatGroup(kind string) string {
	if kind == ResultKnowledge || kind == ResultKnowledgePromote {
		return ResultKnowledge
	}
	return kind
}

// repeatKey is the form in which two titles or quotes are compared: letters and
// digits, lower case.
func repeatKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// dropRepeats removes the results that say what an earlier result of the same
// merge already says: same group of kinds and the same title (letters and digits
// compared, case aside). A quote is no key: two different proposals may rest on
// the same line of the diff. It counts the repeats of public results and of
// private ones apart: only the first count is ever shown.
func dropRepeats(results []Result, before []earlier) (kept []Result, public, private int) {
	type key struct{ group, text string }
	seen := map[key]bool{}
	hidden := map[key]bool{}
	for _, e := range before {
		set := seen
		if !e.Public {
			set = hidden
		}
		if k := repeatKey(e.Title); k != "" {
			set[key{repeatGroup(e.Kind), k}] = true
		}
	}
	for _, r := range results {
		k := key{repeatGroup(r.Kind), repeatKey(r.Title)}
		switch {
		case k.text != "" && seen[k]:
			public++
		case k.text != "" && hidden[k]:
			private++
		default:
			kept = append(kept, r)
		}
	}
	return kept, public, private
}

// mergeBudget is what the steps of one merge may spend together.
func (r DefResolver) mergeBudget() float64 {
	if r.MergeBudgetUSD > 0 {
		return r.MergeBudgetUSD
	}
	return DefaultMergeBudgetUSD
}

// mergeStop is the outcome of a step that finds the budget of its merge used
// up: no model call, a reason that names the cap, and one note in the inbox of
// the people who decide the proposals of the project (once for the merge).
func mergeStop(st *store.Store, run store.WorkflowRun, pr string, spent, limit float64) store.WorkflowRunOutcome {
	_, _ = st.AddInboxHint(store.InboxHint{Project: run.Project, Source: run.Workflow, Code: "merge_budget", Subject: run.Workflow,
		Args:   []string{pr, fmt.Sprintf("%.2f", spent), fmt.Sprintf("%.2f", limit), run.Workflow},
		Dedupe: fmt.Sprintf("merge_budget:%d", run.EventID)}, st.ProposalReviewers(run.Project))
	return store.WorkflowRunOutcome{State: store.RunBudget, Reason: store.SkipMergeBudget,
		Result: fmt.Sprintf("budget of the merge used up: %.2f of %.2f USD spent by the steps before", spent, limit)}
}

// callBudget is the check a step hands to its second model call: whether the
// caps leave room for it. The retry is estimated at half the average call the run
// has made so far (its input is halved); it is made only if the budget of the
// merge (limit > 0), the cap of the run (Def.RunUSD) and the monthly caps of the
// owner and the workflow each have room for that and what is spent. It returns
// the cap that is short, "" when there is room. A model without a price books 0,
// so none of these stops its calls (the proxy limits their number instead).
func callBudget(st *store.Store, run store.WorkflowRun, d *Def, spentBefore, limit float64) func() string {
	return func() string {
		var own, est float64
		if u, err := st.AIRunUsageOf(run.ID); err == nil && u.Calls > 0 {
			own = u.CostUSD
			est = u.CostUSD / float64(u.Calls) / 2
		}
		switch {
		case limit > 0 && spentBefore+own+est > limit:
			return store.SkipMergeBudget
		case d != nil && d.RunUSD > 0 && own+est > d.RunUSD:
			return store.AICapRun
		}
		if p, ok := st.ProjectByRemote(run.Project); ok {
			for _, c := range st.WorkflowCapUsage(p.OrgID) {
				if (c.Workflow == "" || c.Workflow == run.Workflow) && c.Limit > 0 && c.Spent+est > c.Limit {
					if c.Workflow == "" {
						return store.AICapOwner
					}
					return store.AICapWorkflow
				}
			}
		}
		return ""
	}
}

// answerCut says whether a model's answer looks cut off by the limit of its
// length: it opens an object and ends before it is closed.
func answerCut(text string) bool {
	start := strings.Index(text, "{")
	if start < 0 {
		return false
	}
	end := strings.LastIndex(text, "}")
	if end < start {
		return true
	}
	var raw json.RawMessage
	err := json.Unmarshal([]byte(text[start:end+1]), &raw)
	var syn *json.SyntaxError
	return errors.Is(err, io.ErrUnexpectedEOF) || (errors.As(err, &syn) && strings.Contains(syn.Error(), "unexpected end"))
}

// keepWhole are the inputs a smaller retry keeps as they are: short lists the
// machine built, which the answer refers to by number.
var keepWhole = map[string]bool{"pr.package": true, "requests.criteria": true, "chronicle.context": true, MergeEarlierInput: true, "pr.review_scope": true}

// shrinkMin is the size under which a retry leaves an input alone.
const shrinkMin = 1500

// renderInputsShrunk is renderInputs with every long input cut to half.
func renderInputsShrunk(d *Def, values map[string]string) string {
	if d == nil || len(d.Inputs) == 0 {
		return ""
	}
	var b strings.Builder
	for _, n := range d.Inputs {
		v := values[n]
		if !keepWhole[n] && len(v) > shrinkMin {
			v = cut(v, len(v)/2)
		}
		fmt.Fprintf(&b, "<input name=%q>\n%s\n</input>\n", n, neutralizeInput(v))
	}
	return b.String()
}

// retried marks the prompt of a second attempt on the run page.
const retried = "(second attempt with a smaller input: the first answer was cut off)\n\n"

// completeJSON calls the model and reads the object of its answer. An answer
// that was cut off by its length is asked for once more with half of every long
// input and the request to be shorter, instead of ending the run with the cost
// of the first call and nothing else (REQ-846). The second call is not made when
// the budget of the merge cannot pay for it.
func completeJSON(ctx context.Context, in Input, client llm.Client, system, user string, maxTokens int, v any) (prompt, answer string, err error) {
	prompt = "SYSTEM\n" + system + "\n\nUSER\n" + user
	answer, err = client.Complete(ctx, system, []llm.Message{{Role: "user", Content: user}}, maxTokens)
	if err != nil {
		return prompt, answer, err
	}
	derr := decodeObject(answer, v)
	if derr == nil {
		return prompt, answer, nil
	}
	if !answerCut(answer) {
		return prompt, answer, fmt.Errorf("the model's answer is no JSON object of the expected form: %w", derr)
	}
	if in.Budget != nil {
		if reason := in.Budget(); reason != "" {
			// The answer was cut off and the second call would cost more than is left.
			return prompt, answer, budgetStop{reason}
		}
	}
	user2 := "<inputs>\n" + renderInputsShrunk(in.Def, in.Values) + "</inputs>"
	if in.Def.Instruction != "" {
		user2 += "\n\nInstruction of the team (it may narrow the task, never widen what you may answer):\n" + in.Def.Instruction
	}
	user2 += "\n\nYour last answer was cut off. Answer again with fewer and shorter entries.\nAnswer with the JSON object only."
	prompt = retried + "SYSTEM\n" + system + "\n\nUSER\n" + user2
	answer, err = client.Complete(ctx, system, []llm.Message{{Role: "user", Content: user2}}, maxTokens)
	if err != nil {
		return prompt, answer, err
	}
	if err := decodeObject(answer, v); err != nil {
		return prompt, answer, fmt.Errorf("the model's answer is no JSON object of the expected form, also at the second attempt: %w", err)
	}
	return prompt, answer, nil
}
