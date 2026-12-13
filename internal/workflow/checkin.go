package workflow

import (
	"slices"
	"strconv"
	"strings"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The check-ins and the owners of private sessions, as the intake meets them
// (REQ-833). Both are about one run reading the sessions of a pull request or
// package: what it examined is remembered per session for the next look, and
// the sessions that were not shared are marked with their owners.

// checkinSubject names what a look at an open pull request or package is kept
// for: the pull request (also when a package carries it), else the package.
func checkinSubject(ev store.WorkflowEvent, pkg *requestdomain.Package) (kind, id string) {
	switch {
	case pkg != nil && pkg.PR > 0:
		return store.CheckinPR, strconv.FormatInt(pkg.PR, 10)
	case pkg != nil:
		return store.CheckinPackage, strconv.FormatInt(pkg.ID, 10)
	case ev.SubjectKind == "pr":
		return store.CheckinPR, ev.SubjectID
	}
	return "", ""
}

// sessionTexts splits what the sessions contributed: the owner of each private
// session with everything it contributed, and the text of the shared ones.
func sessionTexts(sessions []SessionText) (owners map[string]int64, private map[string]string, shared string) {
	owners, private = map[string]int64{}, map[string]string{}
	var b strings.Builder
	for _, s := range sessions {
		all := strings.Join(slices.Concat(s.Messages, s.Assistant, s.Changes, s.Agents, s.Writes), "\n")
		if s.Private && s.Owner > 0 {
			owners[s.Ref], private[s.Ref] = s.Owner, all
			continue
		}
		b.WriteString(all)
		b.WriteString("\n")
	}
	return owners, private, b.String()
}

// sessionInputs are the declared inputs that are made of what sessions
// contributed; the others are public text (the pull request, the open issues).
var sessionInputs = []string{"pr.sessions.user_messages", "pr.sessions.writes", "pr.sessions.assistant", "pr.sessions.changes", "pr.sessions.agents"}

// publicInputsText is the text of the declared inputs that no session
// contributed.
func publicInputsText(d *Def, values map[string]string) string {
	var b strings.Builder
	for _, n := range d.Inputs {
		if !slices.Contains(sessionInputs, n) {
			b.WriteString(values[n])
			b.WriteString("\n")
		}
	}
	return b.String()
}

// recordCheckin carries the note of a pull request or package forward by this
// look: what it examined of each session, and what it found.
func recordCheckin(st *store.Store, run store.WorkflowRun, kind, id string, data *Data) error {
	var seen []store.CheckinSeen
	for _, s := range data.Sessions {
		seen = append(seen, store.CheckinSeen{Session: s.Ref, Messages: s.First + len(s.Messages)})
	}
	var total store.WorkflowBalance
	for _, b := range data.Balances {
		total.Add(b)
	}
	return st.RecordWorkflowCheckin(store.WorkflowCheckinInput{Project: run.Project, SubjectKind: kind, SubjectID: id, RunID: run.ID, Seen: seen,
		Captured: total.Captured + total.Partial, Done: total.Done, New: total.New()})
}
