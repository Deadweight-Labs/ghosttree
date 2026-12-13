package workflow

import (
	"context"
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
	// State is store.ReviewPass or store.ReviewBlock.
	State string
	// HeadSHA is the commit the review is about.
	HeadSHA string
}

// Counts says how many criteria stand in each verdict.
func (o ReviewOutcome) Counts() (proven, open, contradicted, blocking int) {
	for _, i := range o.Items {
		switch i.Verdict {
		case store.VerdictProven:
			proven++
		case store.VerdictContradicted:
			contradicted++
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

// diffSection is the part of a diff that belongs to one file: the lines it
// adds and all the lines it touches, without their markers.
type diffSection struct {
	path       string
	added, all string
}

// parseDiff splits a unified diff into its files. Only lines inside a hunk
// count as content: a line "+++ b/x" in a hunk is an added line, and a header
// line cannot be forged by content, since content lines start with +, - or a
// space.
func parseDiff(diff string) []diffSection {
	var out []diffSection
	var added, all []string
	path, inHunk := "", false
	flush := func() {
		if path != "" {
			out = append(out, diffSection{path: path, added: strings.Join(added, "\n"), all: strings.Join(all, "\n")})
		}
		added, all = nil, nil
	}
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flush()
			path, inHunk = "", false
			if i := strings.LastIndex(line, " b/"); i >= 0 {
				path = strings.TrimSpace(line[i+3:])
			}
		case strings.HasPrefix(line, "@@"):
			inHunk = true
		case !inHunk:
		case strings.HasPrefix(line, "+"):
			added = append(added, line[1:])
			all = append(all, line[1:])
		case strings.HasPrefix(line, "-"):
			all = append(all, line[1:])
		}
	}
	flush()
	return out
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
		text := s.added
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
func commitOf(pr *store.WorkflowPR, short string) string {
	short = strings.ToLower(strings.Trim(strings.TrimSpace(short), ".,;:()[]\"'`"))
	if len(short) < 7 || !hexToken.MatchString(short) || pr == nil {
		return ""
	}
	for _, c := range pr.Commits {
		if strings.HasPrefix(strings.ToLower(c.SHA), short) {
			return short
		}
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
				it.Commit = commitOf(pr, a.Commit)
			}
		}
		out = append(out, it)
	}
	return out
}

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
	scope := in.Data.ReviewScope
	var items []store.ReviewItem
	prompt, answer := "", ""
	if len(scope) == 0 {
		// Nothing to judge: no call, no cost.
		items = []store.ReviewItem{}
	} else {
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
	if blocking > 0 {
		o.State = store.ReviewBlock
	}
	in.Data.Review = o
	verdict := "releases the merge"
	if o.State == store.ReviewBlock {
		verdict = fmt.Sprintf("blocks the merge (%d)", blocking)
	}
	return done(prompt, answer, fmt.Sprintf("%d criteria: %d proven, %d open, %d contradicted; %s", len(items), proven, open, contradicted, verdict)), nil
}
