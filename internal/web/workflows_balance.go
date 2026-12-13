package web

import (
	"net/url"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// wfBalanceRow is one line of the balance of an intake run (REQ-833): what the
// run found in one session, or, as the last line, in all of them.
type wfBalanceRow struct {
	Session                                    string
	Href                                       string
	Total                                      bool
	Wishes, Captured, Partial, Done, Discarded int
	New                                        int
	NewDetail                                  string
}

// wfBalanceRows are the tally of a run per session and, when there are several
// sessions, their sum. A run without a tally (every other block) has none.
func (a *app) wfBalanceRows(l lang, pa *store.ProjectAccess, runID int64) []wfBalanceRow {
	list, err := a.store.WorkflowBalanceOf(runID)
	if err != nil || len(list) == 0 {
		return nil
	}
	row := func(b store.WorkflowBalance) wfBalanceRow {
		return wfBalanceRow{Wishes: b.Wishes, Captured: b.Captured, Partial: b.Partial, Done: b.Done, Discarded: b.Discarded, New: b.New(),
			NewDetail: l.msg("wf.balance.new_detail", b.NewIdea, b.NewPain, b.NewRequest, b.NewCriterion)}
	}
	var out []wfBalanceRow
	var sum store.WorkflowBalance
	var shown []store.WorkflowBalance
	for _, b := range list {
		if !pa.SeesOwned(b.Owner) {
			// A private session of somebody else: its row names it, so it is theirs (REQ-833).
			continue
		}
		shown = append(shown, b)
		r := row(b)
		r.Session = b.Session
		if b.Session != "-" {
			r.Href = "/ui/sessions/" + url.PathEscape(b.Session)
		}
		out = append(out, r)
		sum.Add(b)
	}
	if len(shown) > 1 {
		r := row(sum)
		r.Session, r.Total = l.msg("wf.balance.total"), true
		out = append(out, r)
	}
	return out
}
