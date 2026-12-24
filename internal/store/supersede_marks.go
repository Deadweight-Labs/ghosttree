package store

import (
	"database/sql"
	"fmt"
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

// testSep joins the tests of several entries in one regression_test.
const testSep = "; "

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
	unjudged, gap := false, false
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
			gap = gap || e.state == "uncovered"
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
	case gap:
		why = whyUncovered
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
		for _, t := range strings.Split(e.test, testSep) {
			if t = strings.TrimSpace(t); t != "" && !slices.Contains(tests, t) {
				tests = append(tests, t)
			}
		}
	}
	m.Test = strings.Join(tests, testSep)
	return m
}

// marksToCarry is planMarks for an entry that may have superseded others before
// (prior). A state it only took over from those is no judgement of its own: it is
// worked out again over all of them, so that superseding one by one ends where
// superseding all at once does. A state that does not follow from them was set, or
// cleared, by somebody and stays; next to a cleared one nothing but a gap goes over.
// changed says whether the regression state is to be written.
func marksToCarry(next markedEntry, prior, olds []markedEntry, mayJudge bool) (m CarriedMarks, changed bool) {
	m = planMarks(next, olds, mayJudge)
	if len(prior) == 0 || !mayJudge {
		return m, m.Regression != ""
	}
	if !inherited(next, prior) {
		if next.state == "" {
			cleared := markedEntry{id: next.id, typ: next.typ, project: next.project}
			w := planMarks(next, append([]markedEntry{cleared}, olds...), mayJudge)
			w.Everywhere = m.Everywhere
			m = w
		}
		return m, m.Regression != ""
	}
	fresh := next
	fresh.state, fresh.test = "", ""
	all := planMarks(fresh, append(slices.Clone(prior), olds...), mayJudge)
	changed = all.Regression != next.state || all.Test != next.test
	left := all.Left
	all.Left = nil
	for _, l := range m.Left {
		if l.Mark != MarkRegression {
			all.Left = append(all.Left, l)
		}
	}
	for _, l := range left {
		// What stayed behind earlier was said then; it is news only when the
		// state it had given the replacement goes now.
		isOld := slices.ContainsFunc(olds, func(e markedEntry) bool { return e.id == l.From })
		if l.Mark == MarkRegression && (isOld || changed && l.State == next.state) {
			all.Left = append(all.Left, l)
		}
	}
	all.Everywhere = m.Everywhere
	if !changed {
		all.Regression, all.Test, all.From = "", "", nil
	}
	return all, changed
}

// inherited says whether the regression state of an entry is what the entries it
// superseded give it, and not a judgement about the entry itself.
func inherited(e markedEntry, prior []markedEntry) bool {
	fresh := e
	fresh.state, fresh.test = "", ""
	was := planMarks(fresh, prior, true)
	return was.Regression == e.state && was.Test == e.test
}

// markedByEdge reads the entries at the other end of the active supersedes edges:
// what id replaced (from is id), or what replaced it.
func markedByEdge(tx *sql.Tx, query string, id int64) ([]markedEntry, error) {
	rows, err := tx.Query(query, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []markedEntry
	for rows.Next() {
		var e markedEntry
		if err := rows.Scan(&e.id, &e.typ, &e.project, &e.state, &e.test, &e.everywhere); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

const (
	markedCols     = `SELECT k.id, k.type, k.project, k.regression_state, k.regression_test, k.everywhere FROM knowledge_relations r JOIN knowledge k `
	replacedByIt   = markedCols + `ON k.id = r.to_id WHERE r.from_id = ? AND r.kind = 'supersedes' AND r.state = 'active' ORDER BY k.id`
	replacementsOf = markedCols + `ON k.id = r.from_id WHERE r.to_id = ? AND r.kind = 'supersedes' AND r.state = 'active' ORDER BY k.id`
)

// carryMarksTx gives the replacement the marks of the entries it supersedes and
// says which it took. The edges to them are written already. Like the setters of
// the two marks it makes no new version.
func carryMarksTx(tx *sql.Tx, newID int64, oldIDs []int64, mayJudge bool, ts string) (CarriedMarks, error) {
	next, err := markedEntryTx(tx, newID)
	if err != nil {
		return CarriedMarks{}, err
	}
	replaced, err := markedByEdge(tx, replacedByIt, newID)
	if err != nil {
		return CarriedMarks{}, err
	}
	var prior, olds []markedEntry
	for _, e := range replaced {
		if slices.Contains(oldIDs, e.id) {
			olds = append(olds, e)
		} else {
			prior = append(prior, e)
		}
	}
	m, changed := marksToCarry(next, prior, olds, mayJudge)
	if m.Everywhere {
		if _, err := tx.Exec(`UPDATE knowledge SET everywhere=1, updated_at=? WHERE id=?`, ts, newID); err != nil {
			return CarriedMarks{}, err
		}
	}
	if changed {
		if err := writeRegressionTx(tx, newID, m.Regression, m.Test, ts); err != nil {
			return CarriedMarks{}, err
		}
	}
	return m, nil
}

func writeRegressionTx(tx *sql.Tx, id int64, state, test, ts string) error {
	_, err := tx.Exec(`UPDATE knowledge SET regression_state=?, regression_test=?, updated_at=? WHERE id=?`, state, test, ts, id)
	return err
}

// TakeBackRegressionCover sets the regression state of an entry back to what it
// was before a rule judged it. An entry that has replaced it since and only took
// the judgement over loses it too; what somebody set there stays.
func (s *Store) TakeBackRegressionCover(id int64, state, test string) error {
	if !validRegressionState(state) || state == "covered" && strings.TrimSpace(test) == "" {
		return fmt.Errorf("regression state %q (%q) cannot be restored", state, test)
	}
	if s.writer != nil {
		return queueWrite(s, []any{id, state, test}, func(d *Store, p []any) error {
			return d.TakeBackRegressionCover(p[0].(int64), p[1].(string), p[2].(string))
		})
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := takeBackRegressionTx(tx, id, state, test, now()); err != nil {
		return err
	}
	return tx.Commit()
}

// takeBackRegressionTx follows the replacements upwards; supersedes has no cycles.
func takeBackRegressionTx(tx *sql.Tx, id int64, state, test, ts string) error {
	above, err := markedByEdge(tx, replacementsOf, id)
	if err != nil {
		return err
	}
	var follow []markedEntry
	for _, e := range above {
		prior, err := markedByEdge(tx, replacedByIt, e.id)
		if err != nil {
			return err
		}
		if e.state != "" && inherited(e, prior) {
			follow = append(follow, e)
		}
	}
	if err := writeRegressionTx(tx, id, state, test, ts); err != nil {
		return err
	}
	for _, e := range follow {
		prior, err := markedByEdge(tx, replacedByIt, e.id)
		if err != nil {
			return err
		}
		fresh := e
		fresh.state, fresh.test = "", ""
		m := planMarks(fresh, prior, true)
		if m.Regression == e.state && m.Test == e.test {
			continue
		}
		if err := takeBackRegressionTx(tx, e.id, m.Regression, m.Test, ts); err != nil {
			return err
		}
	}
	return nil
}
