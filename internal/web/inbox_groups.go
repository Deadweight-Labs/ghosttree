package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/humantask"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The inbox is read by age and cleared in bulk (REQ-839): what came in today
// stands first, then this week, then what is older; what is older than two
// weeks is folded away and can be finished in one step. The bell counts the
// same rows the page lists, so a bulk "done" lowers both at once.

const (
	// inboxFreshFor is how long a row counts as "today".
	inboxFreshFor = 24 * time.Hour
	// inboxWeek is the span of "this week".
	inboxWeek = 7 * 24 * time.Hour
	// inboxStaleAfter is the age after which a row is folded and can be finished in bulk.
	inboxStaleAfter = inboxMentionDays * 24 * time.Hour
)

// inboxGroup is a stretch of the waiting rows by age: Title is a catalog key.
// Stale rows (older than two weeks) are the folded part of the last group, and
// Pickable is how many rows of the group can be finished with a tick.
type inboxGroup struct {
	Key, Title string
	Rows       []inboxRow
	Stale      []inboxRow
}

// Total is the number of rows in the group, the folded ones included.
func (g inboxGroup) Total() int { return len(g.Rows) + len(g.Stale) }

// Pickable counts the rows of the group (folded ones too) that carry a tick.
func (g inboxGroup) Pickable() int {
	n := 0
	for _, rows := range [][]inboxRow{g.Rows, g.Stale} {
		for _, row := range rows {
			if row.Pick != "" {
				n++
			}
		}
	}
	return n
}

// StalePickable counts the folded rows that carry a tick.
func (g inboxGroup) StalePickable() int {
	n := 0
	for _, row := range g.Stale {
		if row.Pick != "" {
			n++
		}
	}
	return n
}

// groupInbox sorts the rows into Today, This week and Older by their time; a row
// without a time counts as today. Within a group the order of rows stays.
func groupInbox(rows []inboxRow, now time.Time) []inboxGroup {
	today := inboxGroup{Key: "today", Title: "inbox.grp.today"}
	week := inboxGroup{Key: "week", Title: "inbox.grp.week"}
	older := inboxGroup{Key: "older", Title: "inbox.grp.older"}
	for _, row := range rows {
		age := now.Sub(row.at)
		switch {
		case row.at.IsZero() || age < inboxFreshFor:
			today.Rows = append(today.Rows, row)
		case age < inboxWeek:
			week.Rows = append(week.Rows, row)
		case age > inboxStaleAfter:
			older.Stale = append(older.Stale, row)
		default:
			older.Rows = append(older.Rows, row)
		}
	}
	var out []inboxGroup
	for _, g := range []inboxGroup{today, week, older} {
		if len(g.Rows)+len(g.Stale) > 0 {
			out = append(out, g)
		}
	}
	return out
}

// inboxPick is the value of the tick of a row that can be finished: the task or
// the open question behind it. Decisions, proposals and the like need an answer,
// not a tick, and have none.
func inboxPick(f forYouRow) string {
	switch {
	case f.taskID != 0:
		return "task:" + strconv.FormatInt(f.taskID, 10)
	case f.attentionID != 0:
		return "attention:" + strconv.FormatInt(f.attentionID, 10)
	}
	return ""
}

// inboxBulk finishes many rows of the inbox at once: op "selected" the ticked
// ones, op "old" everything older than two weeks. It acts only on rows that are
// in the viewer's own inbox right now (inboxFor reads them through the rights
// of the lists), whatever the form says; a value that is not there is ignored.
func (a *app) inboxBulk(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	project := r.FormValue("project")
	data := a.inboxFor(r, project)
	now := overviewNow().UTC()
	op := r.FormValue("op")
	wanted := map[string]bool{}
	for _, v := range r.Form["item"] {
		wanted[v] = true
	}
	var tasks, attention []int64
	for _, row := range data.Waiting {
		pick := inboxPick(row)
		if pick == "" {
			continue
		}
		take := false
		switch op {
		case "old":
			take = !row.at.IsZero() && now.Sub(row.at) > inboxStaleAfter
		case "selected":
			take = wanted[pick]
		}
		if !take {
			continue
		}
		if row.taskID != 0 {
			tasks = append(tasks, row.taskID)
		} else {
			attention = append(attention, row.attentionID)
		}
	}
	done := 0
	if len(tasks) > 0 {
		pa := a.access(r)
		accountID, _ := store.AccountNumericID(browserPrincipal(r).ID)
		actor := humantask.Actor{AccountID: accountID, Person: personOf(r), Web: fromSignIn(r)}
		// One by one: a task that cannot be ticked (it was done elsewhere in the
		// meantime) must not hold back the others.
		for _, id := range tasks {
			if _, err := pa.MarkTasksDone([]int64{id}, "", actor); err == nil {
				done++
			}
		}
	}
	access := a.browserCoord(r)
	for _, id := range attention {
		if err := access.ResolveAttention(id, store.AttentionActionDismiss); err == nil {
			done++
		}
	}
	q := url.Values{"bulk": {strconv.Itoa(done)}}
	if project != "" {
		q.Set("project", project)
	}
	if f := r.FormValue("f"); f != "" && inboxFilterKnown(f) {
		q.Set("f", f)
	}
	http.Redirect(w, r, "/ui/inbox?"+q.Encode(), http.StatusSeeOther)
}

// inboxFilterKnown says whether f names a chip of the inbox.
func inboxFilterKnown(f string) bool {
	for _, k := range inboxFilters {
		if k == f {
			return true
		}
	}
	return false
}

// inboxBulkResult is the line after a bulk "done": how many rows were finished.
func inboxBulkResult(l lang, raw string) *requestResult {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return nil
	}
	return &requestResult{Text: l.msg("inbox.bulk.done", n), Kind: "done"}
}
