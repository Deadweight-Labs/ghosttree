package workflow

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The intake (REQ-833) judges every wish a person typed in the sessions of a
// pull request, once: already recorded (captured, with the criterion or entry
// that carries it), partly recorded (with the named gap), delivered by the
// change (done, with the commit or file), or new (an idea, a pain, an issue or
// a criterion of an issue that exists). The model proposes; this block checks
// what it can before the gate does: a verdict without a quote that a person
// typed in the named session is thrown away, and so is one that points at an
// entry no input mentions. Only the judgements that stand are counted in the
// balance of the session.

// maxIntakeTokens bounds the answer of the intake: one entry per wish.
const maxIntakeTokens = 8000

// Verdicts of the intake.
const (
	VerdictCaptured = "captured"
	VerdictPartial  = "partial"
	VerdictDone     = "done"
	VerdictNew      = "new"
)

// ProposedKey is how an earlier proposal and a new wish are compared: the
// quote, in lower case, with its whitespace made single.
func ProposedKey(quote string) string { return strings.ToLower(normalizeSpace(quote)) }

// ProposedSet reads earlier results (store.WorkflowProposedWishes) as the set
// of wishes a check-in must not propose again.
func ProposedSet(earlier []store.ProposedWish) map[string]bool {
	out := map[string]bool{}
	for _, w := range earlier {
		for _, q := range w.Quotes {
			out[ProposedKey(q)] = true
		}
	}
	return out
}

// intakeWish is one entry of the model's answer. The old answer of pr-wishes
// (done, same_as) is understood as well: Verdict stays empty then.
type intakeWish struct {
	Title   string    `json:"title"`
	Body    string    `json:"body"`
	Session string    `json:"session"`
	Quote   string    `json:"quote"`
	Verdict string    `json:"verdict"`
	Ref     string    `json:"ref"`
	Gap     string    `json:"gap"`
	Kind    string    `json:"kind"`
	Request refNumber `json:"request"`
	Done    bool      `json:"done"`
	SameAs  refNumber `json:"same_as"`
}

// intakeRefPattern are the entries a captured or partial verdict may point at.
var intakeRefPattern = regexp.MustCompile(`^(AC-(\d+)\.\d+|REQ-(\d+)|IDEA-\d+|PAIN-\d+|KN-\d+)$`)

// mentions says whether a text names the reference as a whole: REQ-1 is not
// found in REQ-12, AC-1.2 not in AC-1.23.
func mentions(text, ref string) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], ref)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(ref)
		before := start == 0 || !isRefByte(text[start-1])
		after := end == len(text) || !(text[end] >= '0' && text[end] <= '9')
		if before && after {
			return true
		}
		from = end
	}
}

func isRefByte(b byte) bool {
	return b == '-' || b == '.' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// refOf normalises a reference of the answer; ok is false when it is none of
// the forms an entry has or when no input names it.
func refOf(ref, known string) (string, bool) {
	ref = strings.ToUpper(strings.TrimSpace(ref))
	if !intakeRefPattern.MatchString(ref) || !mentions(strings.ToUpper(known), ref) {
		return "", false
	}
	return ref, true
}

// requestOf is the number of the issue a reference stands for: AC-12.3 and
// REQ-12 are the issue 12.
func requestOf(ref string) int64 {
	m := intakeRefPattern.FindStringSubmatch(ref)
	if m == nil {
		return 0
	}
	for _, g := range m[2:4] {
		if g != "" {
			var n int64
			fmt.Sscan(g, &n)
			return n
		}
	}
	return 0
}

// deliveredBy says whether a reference names something the change shows: a
// commit or file that stands in the commits, the files or the diff, or an
// entry the session recorded.
func deliveredBy(ref, changes, known string) bool {
	if _, ok := refOf(ref, known); ok {
		return true
	}
	changes = strings.ToLower(changes)
	for _, tok := range strings.Fields(strings.ToLower(ref)) {
		tok = strings.Trim(tok, ".,;:()[]\"'`")
		if len(tok) >= 6 && strings.Contains(changes, tok) {
			return true
		}
	}
	return false
}

// Intake is the block "wish intake".
var Intake = BlockFunc(func(ctx context.Context, in Input) (store.WorkflowRunOutcome, error) {
	if in.Data == nil {
		return store.WorkflowRunOutcome{}, errNoDefinition
	}
	if len(in.Data.Sessions) == 0 {
		// Nothing typed by a person: no call, no cost.
		return done("", "", "no typed messages in the sessions of the pull request"), nil
	}
	var ans struct {
		Wishes []intakeWish `json:"wishes"`
	}
	prompt, answer, err := callJSONTokens(ctx, in, promptIntake, &ans, maxIntakeTokens)
	if err != nil {
		return store.WorkflowRunOutcome{Inputs: prompt, Output: answer}, err
	}
	known := inputsText(in.Def, in.Values)
	changes := in.Values["pr.commits"] + "\n" + in.Values["pr.diff"] + "\n" + in.Values["pr.files"]
	typed := map[string]string{}
	rows := map[string]*store.WorkflowBalance{}
	var order []string
	row := func(session string) *store.WorkflowBalance {
		if rows[session] == nil {
			rows[session] = &store.WorkflowBalance{Session: session}
			order = append(order, session)
		}
		return rows[session]
	}
	for _, s := range in.Data.Sessions {
		typed[s.Ref] = normalizeSpace(strings.Join(s.Messages, "\n"))
		row(s.Ref)
	}
	declared := func(kind string) bool { return in.Def.MaxOf(kind) > 0 }
	seen := map[string]bool{}
	propose := func(r Result) {
		if declared(r.Kind) {
			in.Propose(r)
		}
	}
	for _, w := range ans.Wishes {
		session := strings.TrimSpace(w.Session)
		quote := strings.TrimSpace(w.Quote)
		title := strings.TrimSpace(w.Title)
		verdict := strings.ToLower(strings.TrimSpace(w.Verdict))
		legacy := verdict == ""
		if legacy {
			switch {
			case w.Done:
				verdict = VerdictDone
			case w.SameAs > 0:
				verdict = VerdictCaptured
			default:
				verdict, w.Kind = VerdictNew, "request"
			}
		}
		// A verdict stands on a quote that a person typed in the session it
		// names; without it the wish is thrown away. A new wish whose quote
		// fails is still handed over, so that the gate refuses it where the
		// run page shows it.
		quoteOK := session != "" && utf8.RuneCountInString(quote) >= MinEvidenceRunes && strings.Contains(typed[session], normalizeSpace(quote))
		b := rows["-"]
		if typed[session] != "" {
			b = rows[session]
		}
		if b == nil {
			b = row("-")
		}
		if !quoteOK {
			b.Discarded++
			if verdict == VerdictNew && title != "" {
				kind := kindOfNew(w.Kind)
				if session == "" {
					session = "-"
				}
				propose(Result{Kind: kind, Title: title, Body: strings.TrimSpace(w.Body), Evidence: []string{quote}, Session: session})
			}
			continue
		}
		key := ProposedKey(quote)
		if in.Data.Proposed[key] || seen[key] {
			// Already proposed by an earlier check-in, or the same passage
			// twice in this answer: one wish, one verdict.
			if seen[key] {
				b.Discarded++
			} else {
				b.Wishes++
				b.Captured++
			}
			continue
		}
		seen[key] = true
		// A judgement that is thrown away frees the quote for a later, valid one.
		discard := func() {
			b.Discarded++
			delete(seen, key)
		}
		switch verdict {
		case VerdictCaptured:
			if legacy {
				b.Wishes++
				b.Captured++
				if w.SameAs > 0 {
					propose(Result{Kind: ResultIssue, Title: title, Evidence: []string{quote}, Session: session, SameAs: int64(w.SameAs)})
				}
				continue
			}
			ref, ok := refOf(w.Ref, known)
			if !ok || strings.HasPrefix(ref, "REQ-") {
				// The criterion that carries the wish is named, not only its
				// issue (AC-833.8): a title match hides what is missing.
				discard()
				continue
			}
			b.Wishes++
			b.Captured++
		case VerdictPartial:
			ref, ok := refOf(w.Ref, known)
			gap := strings.TrimSpace(w.Gap)
			if !ok || gap == "" {
				discard()
				continue
			}
			b.Wishes++
			b.Partial++
			if req := requestOf(ref); req > 0 {
				propose(Result{Kind: ResultCriterion, Title: gap, Body: strings.TrimSpace(w.Body), Evidence: []string{quote}, Session: session, RequestID: req})
			}
		case VerdictDone:
			if !legacy && !deliveredBy(w.Ref, changes, known) {
				discard()
				continue
			}
			b.Wishes++
			b.Done++
		case VerdictNew:
			kind := kindOfNew(w.Kind)
			if title == "" || kind == "" {
				discard()
				continue
			}
			r := Result{Kind: kind, Title: title, Body: strings.TrimSpace(w.Body), Evidence: []string{quote}, Session: session}
			switch kind {
			case ResultCriterion:
				req, ok := refOf(fmt.Sprintf("REQ-%d", int64(w.Request)), known)
				if !ok {
					discard()
					continue
				}
				r.RequestID = requestOf(req)
				b.NewCriterion++
			case ResultIdea:
				b.NewIdea++
			case ResultPain:
				b.NewPain++
			default:
				b.NewRequest++
			}
			b.Wishes++
			propose(r)
		default:
			discard()
		}
	}
	var total store.WorkflowBalance
	for _, s := range order {
		in.Data.Balances = append(in.Data.Balances, *rows[s])
		total.Add(*rows[s])
	}
	return done(prompt, answer, fmt.Sprintf("%d sessions read, %d wishes: %d captured, %d partly, %d done, %d new, %d discarded",
		len(in.Data.Sessions), total.Wishes, total.Captured, total.Partial, total.Done, total.New(), total.Discarded)), nil
})

// kindOfNew maps the kind the model names for a new wish to a kind of result;
// empty for a kind that does not exist.
func kindOfNew(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "idea":
		return ResultIdea
	case "pain":
		return ResultPain
	case "request", "issue", "req":
		return ResultIssue
	case "criterion":
		return ResultCriterion
	}
	return ""
}
