package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The balance of a session (REQ-167) and the outcome counts (REQ-85).
//
//	GET /api/sessions/{id}/balance   what the session changed, each number with its rows
//	GET /api/session-outcomes        sessions that are over, by harness and derived outcome
//
// A session the viewer may not see answers 404 like any other session route.
func init() {
	accessRoutes["GET /api/sessions/{id}/balance"] = classProject
	accessRoutes["GET /api/session-outcomes"] = classProject
}

func (a *api) registerSessionBalanceRoutes(mux *http.ServeMux) {
	a.routeFunc(mux, "GET /api/sessions/{id}/balance", a.sessionBalance)
	a.routeFunc(mux, "GET /api/session-outcomes", a.sessionOutcomes)
}

type balanceRef struct {
	Ref string `json:"ref"`
	At  string `json:"at,omitempty"`
}

type balanceJSON struct {
	Outcome string `json:"outcome"`
	Empty   bool   `json:"empty"`
	// Counts holds one number per list; each is the length of the list of the same name.
	Counts    map[string]int     `json:"counts"`
	Knowledge []balanceRef       `json:"knowledge"`
	Criteria  []balanceRef       `json:"criteria"`
	Requests  []balanceRef       `json:"requests"`
	Ideas     []balanceRef       `json:"ideas"`
	Pains     []balanceRef       `json:"pains"`
	Commits   []balanceRef       `json:"commits"`
	Work      []balanceWorkJSON  `json:"work"`
	Activity  []balanceActivityJ `json:"activity"`
	// ActivityCut: the list of ledger rows keeps the newest visible ones only.
	ActivityCut bool `json:"truncated"`
	// Narrative is the only told part: at most one short sentence per work assignment.
	Narrative []balanceNarrativeJSON `json:"narrative"`
}

type balanceWorkJSON struct {
	ID      int64  `json:"id"`
	Request string `json:"request"`
	Role    string `json:"role"`
	State   string `json:"state"`
}

type balanceActivityJ struct {
	ID      int64  `json:"id"`
	Request string `json:"request"`
	Kind    string `json:"kind"`
	At      string `json:"at"`
}

type balanceNarrativeJSON struct {
	Request string `json:"request"`
	Text    string `json:"text"`
	// Derived: a workflow wrote it from facts, with a small model; not the agent.
	Derived bool `json:"derived"`
}

func (a *api) sessionBalance(w http.ResponseWriter, r *http.Request) {
	id, ok := a.sessionPathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad session id")
		return
	}
	sess, err := a.st.SessionByID(id)
	pa := a.access(r)
	switch {
	case errors.Is(err, sql.ErrNoRows) || (err == nil && !pa.CanSeeSessionMeta(sess)):
		writeErr(w, http.StatusNotFound, "no such session")
		return
	case err != nil:
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	b, err := pa.SessionBalance(sess)
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	out := balanceJSON{
		Outcome: pa.Outcome(sess, b), Empty: b.Empty(), ActivityCut: b.ActivityCut,
		Knowledge: []balanceRef{}, Criteria: []balanceRef{}, Requests: []balanceRef{}, Ideas: []balanceRef{}, Pains: []balanceRef{}, Commits: []balanceRef{},
		Work: []balanceWorkJSON{}, Activity: []balanceActivityJ{}, Narrative: []balanceNarrativeJSON{},
	}
	for _, k := range b.Knowledge {
		out.Knowledge = append(out.Knowledge, balanceRef{Ref: "KN-" + balID(k.ID), At: k.At})
	}
	for _, c := range b.Criteria {
		out.Criteria = append(out.Criteria, balanceRef{Ref: "AC-" + balID(c.RequestID) + "." + balID(int64(c.Number)), At: c.At})
	}
	for _, q := range b.Requests {
		out.Requests = append(out.Requests, balanceRef{Ref: "REQ-" + balID(q.ID), At: q.At})
	}
	for _, q := range b.Ideas {
		out.Ideas = append(out.Ideas, balanceRef{Ref: "IDEA-" + balID(q.ID), At: q.At})
	}
	for _, q := range b.Pains {
		out.Pains = append(out.Pains, balanceRef{Ref: "PAIN-" + balID(q.ID), At: q.At})
	}
	for _, c := range b.Commits {
		out.Commits = append(out.Commits, balanceRef{Ref: c.SHA, At: c.CommittedAt})
	}
	for _, wk := range b.Work {
		out.Work = append(out.Work, balanceWorkJSON{ID: wk.WorkID, Request: "REQ-" + balID(wk.RequestID), Role: wk.Role, State: wk.State})
	}
	for _, act := range b.Activity {
		out.Activity = append(out.Activity, balanceActivityJ{ID: act.ID, Request: "REQ-" + balID(act.RequestID), Kind: act.Kind, At: act.At})
	}
	for _, n := range b.Narrative {
		out.Narrative = append(out.Narrative, balanceNarrativeJSON{Request: "REQ-" + balID(n.RequestID), Text: n.Text, Derived: n.Derived})
	}
	out.Counts = map[string]int{
		"knowledge": len(out.Knowledge), "criteria": len(out.Criteria), "requests": len(out.Requests),
		"ideas": len(out.Ideas), "pains": len(out.Pains), "commits": len(out.Commits),
		"work": len(out.Work), "activity": len(out.Activity),
	}
	writeJSON(w, http.StatusOK, out)
}

type outcomeCountJSON struct {
	Harness string `json:"harness"`
	Outcome string `json:"outcome"`
	Count   int    `json:"count"`
}

type outcomesJSON struct {
	Counts []outcomeCountJSON `json:"counts"`
	// Truncated: more sessions matched than the call looks at (the newest come first).
	Truncated bool `json:"truncated"`
	Days      int  `json:"days"`
	Limit     int  `json:"limit"`
}

const (
	outcomeDaysDefault, outcomeDaysMax   = 30, 365
	outcomeLimitDefault, outcomeLimitMax = 200, 500
)

// sessionOutcomes answers how many finished sessions ended with which derived
// outcome, grouped by harness. The outcome is a signal over rows, not a verdict.
// It looks at the sessions of the last days only (days, default 30) and at most
// limit of them (default 200), newest first; name the project when you can.
func (a *api) sessionOutcomes(w http.ResponseWriter, r *http.Request) {
	project := scope.NormalizeRemote(r.URL.Query().Get("project"))
	pa := a.access(r)
	// The access is asked on every path, an error included.
	defer pa.Filtered()
	days := min(max(intParam(r, "days", outcomeDaysDefault), 1), outcomeDaysMax)
	limit := min(max(intParam(r, "limit", outcomeLimitDefault), 1), outcomeLimitMax)
	counts, cut, err := a.st.SessionOutcomeCounts(pa, store.SessionFilter{
		Project: project, Harness: r.URL.Query().Get("harness"), LiveWithin: 30 * time.Minute,
		Since: time.Now().UTC().AddDate(0, 0, -days),
	}, limit)
	if err != nil {
		writeStoreError(w, http.StatusInternalServerError, err)
		return
	}
	out := outcomesJSON{Counts: make([]outcomeCountJSON, 0, len(counts)), Truncated: cut, Days: days, Limit: limit}
	for _, c := range counts {
		out.Counts = append(out.Counts, outcomeCountJSON{Harness: c.Harness, Outcome: c.Outcome, Count: c.Count})
	}
	writeJSON(w, http.StatusOK, out)
}

func balID(n int64) string { return strconv.FormatInt(n, 10) }
