package store

import (
	"database/sql"
	"slices"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/knref"
)

// The two marks an entry carries beside its text.
const (
	MarkEverywhere = "everywhere"
	MarkRegression = "regression"
)

// CarriedMarks says what became of the marks of superseded entries: the flag
// "applies everywhere" and the regression state. They are judgements about an
// entry, not part of its text, so a replacement would lose them without a word.
type CarriedMarks struct {
	// Everywhere: the replacement took the flag over.
	Everywhere bool `json:"everywhere,omitempty"`
	// Regression and Test are the state the replacement took over, From the
	// entries it comes from.
	Regression string  `json:"regression,omitempty"`
	Test       string  `json:"test,omitempty"`
	From       []int64 `json:"from,omitempty"`
	// Left is what the replacement did not take over, and why.
	Left []LeftMark `json:"left,omitempty"`
}

// LeftMark is a mark that stayed with the superseded entry.
type LeftMark struct {
	Mark string `json:"mark"`
	From int64  `json:"from"`
	// State and Test are the regression state that stayed behind.
	State string `json:"state,omitempty"`
	Test  string `json:"test,omitempty"`
	Why   string `json:"why"`
}

// Empty: there was nothing to take over and nothing was left behind.
func (m CarriedMarks) Empty() bool {
	return !m.Everywhere && m.Regression == "" && len(m.Left) == 0
}

// Lines are the marks as an answer tells them, one line each; id is the
// replacement. A state that was taken over names the way to correct it: whether
// it still fits the new text is for the writer to say.
func (m CarriedMarks) Lines(id int64) []string {
	var out []string
	if m.Everywhere {
		out = append(out, `kept: applies everywhere`)
	}
	if m.Regression != "" {
		out = append(out, "kept: regression state "+regressionLabel(m.Regression, m.Test)+" from "+knref.List(m.From)+
			"; if "+knref.Format(id)+" describes something else now, correct it (regression_cover, ctx regression)")
	}
	for _, l := range m.Left {
		what := `"applies everywhere"`
		if l.Mark == MarkRegression {
			what = "regression state " + regressionLabel(l.State, l.Test)
		}
		out = append(out, "not kept: "+what+" of "+knref.Format(l.From)+", "+l.Why)
	}
	return out
}

func regressionLabel(state, test string) string {
	if test == "" {
		return state
	}
	return state + " (" + test + ")"
}

// markedEntry is an entry with its marks, as the carrying reads it.
type markedEntry struct {
	id                        int64
	typ, project, state, test string
	everywhere                bool
}

func markedEntryTx(tx *sql.Tx, id int64) (markedEntry, error) {
	e := markedEntry{id: id}
	err := tx.QueryRow(`SELECT type, project, regression_state, regression_test, everywhere FROM knowledge WHERE id=?`, id).
		Scan(&e.typ, &e.project, &e.state, &e.test, &e.everywhere)
	return e, err
}

const (
	whyRight      = "you may not set it (it takes the right to verify knowledge)"
	whyOwn        = "the replacement has a judgement of its own"
	whyType       = "the replacement is of another type"
	whyNoTest     = "it names no test"
	whyUnjudged   = "another superseded entry was never judged"
	whyUncovered  = "another superseded entry has no test"
	whyOtherCover = "another superseded entry is covered by a test"
)

// planMarks decides what the replacement takes over from the entries it
// supersedes. It never claims more than the old entries said together: with one
// uncovered fix among them the replacement is uncovered, and next to one nobody
// judged it stays unjudged. What the replacement already says about itself wins.
func planMarks(next markedEntry, olds []markedEntry, mayJudge bool) CarriedMarks {
	var m CarriedMarks
	leave := func(e markedEntry, why string) {
		m.Left = append(m.Left, LeftMark{Mark: MarkRegression, From: e.id, State: e.state, Test: e.test, Why: why})
	}
	var judged []markedEntry
	unjudged := false
	for _, e := range olds {
		// The flag means something only for an entry without a project.
		if e.everywhere && !next.everywhere && next.project == "" {
			if mayJudge {
				m.Everywhere = true
			} else {
				m.Left = append(m.Left, LeftMark{Mark: MarkEverywhere, From: e.id, Why: whyRight})
			}
		}
		switch {
		case e.state == "":
			unjudged = unjudged || e.typ == next.typ
		case e.state == next.state && e.test == next.test:
		case next.state != "":
			leave(e, whyOwn)
		case !mayJudge:
			leave(e, whyRight)
		case e.typ != next.typ:
			leave(e, whyType)
		case e.state == "covered" && strings.TrimSpace(e.test) == "":
			leave(e, whyNoTest)
			unjudged = true
		default:
			judged = append(judged, e)
		}
	}
	has := func(state string) bool {
		return slices.ContainsFunc(judged, func(e markedEntry) bool { return e.state == state })
	}
	why := ""
	switch {
	case has("uncovered"):
		m.Regression, why = "uncovered", whyUncovered
	case unjudged:
		why = whyUnjudged
	case has("covered"):
		m.Regression, why = "covered", whyOtherCover
	case has("not_applicable"):
		m.Regression = "not_applicable"
	}
	var tests []string
	for _, e := range judged {
		if e.state != m.Regression {
			leave(e, why)
			continue
		}
		m.From = append(m.From, e.id)
		if e.test != "" && !slices.Contains(tests, e.test) {
			tests = append(tests, e.test)
		}
	}
	m.Test = strings.Join(tests, "; ")
	return m
}

// carryMarksTx gives the replacement the marks of the entries it supersedes and
// says which it took. Like the setters of the two marks it makes no new version.
func carryMarksTx(tx *sql.Tx, newID int64, oldIDs []int64, mayJudge bool, ts string) (CarriedMarks, error) {
	next, err := markedEntryTx(tx, newID)
	if err != nil {
		return CarriedMarks{}, err
	}
	var olds []markedEntry
	for _, id := range oldIDs {
		e, err := markedEntryTx(tx, id)
		if err != nil {
			return CarriedMarks{}, err
		}
		olds = append(olds, e)
	}
	m := planMarks(next, olds, mayJudge)
	if m.Everywhere {
		if _, err := tx.Exec(`UPDATE knowledge SET everywhere=1, updated_at=? WHERE id=?`, ts, newID); err != nil {
			return CarriedMarks{}, err
		}
	}
	if m.Regression != "" {
		if _, err := tx.Exec(`UPDATE knowledge SET regression_state=?, regression_test=?, updated_at=? WHERE id=?`, m.Regression, m.Test, ts, newID); err != nil {
			return CarriedMarks{}, err
		}
	}
	return m, nil
}
