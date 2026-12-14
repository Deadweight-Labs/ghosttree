package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The review of a pull request (REQ-838): at its opening and at every head
// commit the block judges each criterion of the requests the pull request
// touches as proven, open or contradicted by the diff. The model proposes; this
// block checks what it can before anything is stored: a verdict of proven or
// contradicted stands only on a passage that is in the diff word for word (for
// proven: in what the diff ADDS), never in a commit message or in the text of
// the pull request, and the place it names is the file of the diff that holds
// the passage, not the file the model says. A commit counts only if it is one
// of the commits of the pull request as the server knows them, not if a message
// claims it. The outcome is a review of its own kind: it is stored by the
// engine as the verdict of the head commit and never meets a criterion.

// PRReviewName is the block of the review.
const PRReviewName = "ghosttree/pr-review"

// ReviewOutcome is what the block concluded, for the engine to store.
type ReviewOutcome struct {
	Items []store.ReviewItem
	// State is store.ReviewPass, ReviewBlock, ReviewEmpty or ReviewFailed (then
	// Reason says why there is no verdict).
	State, Reason string
	// HeadSHA is the commit the review is about.
	HeadSHA string
	// Notes are the findings that need no model (prreview_memory.go).
	Notes []store.ReviewNote
}

// Counts says how many criteria stand in each verdict.
func (o ReviewOutcome) Counts() (proven, open, contradicted, blocking int) {
	for _, i := range o.Items {
		switch i.Verdict {
		case store.VerdictProven:
			proven++
		case store.VerdictContradicted:
			contradicted++
		case store.VerdictDone:
			// Settled in the ledger before: counted nowhere.
		default:
			open++
		}
		if i.Blocks() {
			blocking++
		}
	}
	return
}

type reviewAnswerItem struct {
	Ref     string `json:"ref"`
	Verdict string `json:"verdict"`
	Where   string `json:"where"`
	Quote   string `json:"quote"`
	Commit  string `json:"commit"`
	Note    string `json:"note"`
}

// quoteLines makes a quote comparable: whitespace made single, and a leading
// + of a line that the model copied with its marker removed.
func quoteLines(q string) string {
	var lines []string
	for _, l := range strings.Split(q, "\n") {
		lines = append(lines, strings.TrimPrefix(l, "+"))
	}
	return normalizeSpace(strings.Join(lines, "\n"))
}

// findInDiff returns the file whose added lines (or, with anyLine, all touched
// lines) hold the quote word for word.
func findInDiff(sections []diffSection, quote string, anyLine bool) (string, bool) {
	q := quoteLines(quote)
	if len([]rune(q)) < MinEvidenceRunes {
		return "", false
	}
	for _, s := range sections {
		// Proof stands on code that is added, not on a comment (which may say
		// anything) and not on a line the change removes.
		text := s.code
		if anyLine {
			text = s.all
		}
		if strings.Contains(normalizeSpace(text), q) {
			return s.path, true
		}
	}
	return "", false
}

// commitOf names the commit of the pull request a short SHA stands for, from
// the commits the server knows, never from a commit message.
//
// The commit is one that touches the file the quoted line is in: the model's own
// answer is taken if it names such a commit; otherwise the commit is named only
// when exactly one commit of the pull request touches that file. The patch the
// server holds is the whole pull request's, so with several commits on the file
// no commit can be told from the others, and none is named.
func commitOf(pr *store.WorkflowPR, said, where string) string {
	if pr == nil || where == "" {
		return ""
	}
	var touching []string
	for _, c := range pr.Commits {
		for _, f := range c.Files {
			if f == where {
				touching = append(touching, strings.ToLower(c.SHA))
				break
			}
		}
	}
	said = strings.ToLower(strings.Trim(strings.TrimSpace(said), ".,;:()[]\"'`"))
	if len(said) >= 7 && hexToken.MatchString(said) {
		for _, sha := range touching {
			if strings.HasPrefix(sha, said) {
				return short(sha)
			}
		}
	}
	if len(touching) == 1 {
		return short(touching[0])
	}
	return ""
}

// judgeReview turns the answer of the model into the verdicts that stand: one
// per criterion of the scope, in its order.
func judgeReview(scope []store.ReviewItem, answer []reviewAnswerItem, diff string, pr *store.WorkflowPR) []store.ReviewItem {
	noDiff := strings.HasPrefix(strings.TrimSpace(diff), "(no diff")
	sections := parseDiff(diff)
	byRef := map[string]reviewAnswerItem{}
	for _, a := range answer {
		ref := strings.ToUpper(strings.TrimSpace(a.Ref))
		if _, dup := byRef[ref]; !dup {
			byRef[ref] = a
		}
	}
	out := make([]store.ReviewItem, 0, len(scope))
	for _, it := range scope {
		a, ok := byRef[strings.ToUpper(it.Ref)]
		if settled(it) {
			// Met or waived in the ledger already, by an earlier pull request or a
			// person. It stays as context, so that a change that undoes it shows:
			// the one verdict that can stand is "contradicted", on a passage of the
			// diff. Anything else leaves it done, never open and never proven.
			it.Verdict, it.Note = store.VerdictDone, "already "+it.State+" in the ledger"
			if ok && !noDiff && strings.EqualFold(strings.TrimSpace(a.Verdict), store.VerdictContradicted) {
				if where, found := findInDiff(sections, a.Quote, true); found {
					it.Verdict, it.Where, it.Quote = store.VerdictContradicted, where, cut(quoteLines(a.Quote), 300)
					it.Note = cut(oneLine(a.Note), 300)
					it.Commit = commitOf(pr, a.Commit, where)
				}
			}
			out = append(out, it)
			continue
		}
		it.Verdict = store.VerdictOpen
		if !ok {
			it.Note = "no verdict"
			out = append(out, it)
			continue
		}
		it.Note = cut(oneLine(a.Note), 300)
		switch strings.ToLower(strings.TrimSpace(a.Verdict)) {
		case store.VerdictProven, store.VerdictContradicted:
			v := strings.ToLower(strings.TrimSpace(a.Verdict))
			where, found := "", false
			if !noDiff {
				where, found = findInDiff(sections, a.Quote, v == store.VerdictContradicted)
			}
			switch {
			case noDiff:
				it.Note = "no diff was available, nothing can be proven"
			case !found:
				// A passage that is not in the diff (a commit message, the text of
				// the pull request, the model's own words) proves nothing.
				it.Note = "no passage of the diff backs the verdict"
			default:
				it.Verdict, it.Where, it.Quote = v, where, cut(quoteLines(a.Quote), 300)
				it.Commit = commitOf(pr, a.Commit, where)
			}
		}
		out = append(out, it)
	}
	return out
}

func allSettled(scope []store.ReviewItem) bool {
	for _, i := range scope {
		if !settled(i) {
			return false
		}
	}
	return true
}

// settled says the ledger has the criterion met or waived.
func settled(i store.ReviewItem) bool { return i.State == "met" || i.State == "waived" }

// reviewAsker makes the one model call of the review: it decodes the answer into
// v and returns the prompt and the answer for the run's full text. A test
// brings a recorded answer instead of a model.
type reviewAsker func(ctx context.Context, in Input, v any) (prompt, answer string, err error)

// PRReview is the block "review of a pull request".
var PRReview = newPRReview(func(ctx context.Context, in Input, v any) (string, string, error) {
	return callJSONTokens(ctx, in, promptPRReview, v, maxIntakeTokens)
})

func newPRReview(ask reviewAsker) Block {
	return BlockFunc(func(ctx context.Context, in Input) (store.WorkflowRunOutcome, error) {
		return prReview(ctx, in, ask)
	})
}

func prReview(ctx context.Context, in Input, ask reviewAsker) (store.WorkflowRunOutcome, error) {
	if in.Data == nil || in.Data.PR == nil {
		return store.WorkflowRunOutcome{}, errNoDefinition
	}
	pr := in.Data.PR
	if !pr.Known || pr.HeadSHA == "" {
		return done("", "", "the pull request or its head commit is not known to ghosttree; nothing reviewed"), nil
	}
	if _, ok := in.Values["pr.review_scope"]; !ok {
		// Without the scope the block cannot tell "nothing touched" from "nothing
		// read": that is a failure of the run, never an empty review.
		return store.WorkflowRunOutcome{}, errors.New("the input pr.review_scope was not assembled")
	}
	if in.Data.ScopeErr != "" {
		// An error is not "touches nothing": the run fails, and the review ends
		// without a verdict instead of passing as empty.
		return store.WorkflowRunOutcome{}, errors.New("the touched requests could not be read: " + in.Data.ScopeErr)
	}
	scope := in.Data.ReviewScope
	var items []store.ReviewItem
	prompt, answer := "", ""
	// A release pull request whose scope holds nothing but criteria the ledger has settled
	// already has nothing to prove: no model call, and its (large) diff is not looked at.
	releaseSettled := in.Data.ReleaseCarriesOnlyMerged && isReleaseBranch(pr.Head) && len(scope) > 0 && allSettled(scope)
	switch {
	case len(scope) == 0:
		// Nothing to judge: no call, no cost.
		items = []store.ReviewItem{}
	case releaseSettled:
		items = judgeReview(scope, nil, "", pr)
	default:
		var ans struct {
			Criteria []reviewAnswerItem `json:"criteria"`
		}
		var err error
		prompt, answer, err = ask(ctx, in, &ans)
		if err != nil {
			return store.WorkflowRunOutcome{Inputs: prompt, Output: answer}, err
		}
		items = judgeReview(scope, ans.Criteria, in.Values["pr.diff"], pr)
	}
	o := &ReviewOutcome{Items: items, HeadSHA: pr.HeadSHA, State: store.ReviewPass}
	proven, open, contradicted, blocking := o.Counts()
	settledCount := len(items) - proven - open - contradicted
	required := false
	for _, i := range items {
		required = required || i.Required
	}
	diff := in.Values["pr.diff"]
	verdict := "releases the merge"
	switch {
	case len(items) == 0:
		// Nothing was touched, so nothing was reviewed: no approval, only a note.
		o.State, verdict = store.ReviewEmpty, "touches no request; nothing reviewed"
		// Every pull request needs a request, except those the exemptions name (KN-5766).
		if reviewExempt(pr) {
			o.Reason = store.ReviewReasonExempt
		} else {
			o.Reason, verdict = store.ReviewReasonNoRequest, "names no request; action required"
		}
	case releaseSettled:
		verdict = "releases the merge: every criterion of the release is already done"
	case blocking > 0:
		o.State, verdict = store.ReviewBlock, fmt.Sprintf("blocks the merge (%d)", blocking)
	case diffIncomplete(diff, parseDiff(diff)):
		// What was read is not the whole change (cut, or a file without a patch): a
		// contradiction or a missing criterion may lie in the rest, so nothing passes.
		o.State, o.Reason = store.ReviewFailed, "the diff is incomplete (cut, or a file without a patch), so no verdict can pass"
		verdict = "no verdict: the diff is incomplete"
	case !required && proven == 0:
		// No mandatory request and not one criterion proven: nothing was shown.
		o.State, verdict = store.ReviewEmpty, "no mandatory request and nothing proven; nothing holds the merge"
	}
	in.Data.Review = o
	settledNote := ""
	if settledCount > 0 {
		settledNote = fmt.Sprintf(", %d already done", settledCount)
	}
	return done(prompt, answer, fmt.Sprintf("%d criteria: %d proven, %d open, %d contradicted%s; %s", len(items), proven, open, contradicted, settledNote, verdict)), nil
}
