package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/sessiondistill"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The inputs the machine assembles from the project (REQ-696, stage E3). A
// block never reads the database itself: the resolver assembles what the
// definition declares and what the block always reads (BlockSpec.Inputs), with
// the rights of the account the run acts for, and the gate checks evidence
// against exactly that text. What goes in is only what every member of the
// project may read (audience.go), since every member reads the run's page.
// Every input is bounded, so a large pull request costs at most a known amount.

// Limits of the assembled inputs, in characters.
const (
	maxDiffChars     = 60_000
	maxMessageChars  = 4_000
	maxMessagesChars = 40_000
	maxListLines     = 150
	// pr.commits (REQ-881, AC-881.7): up to commitsFullMax commits show their
	// whole message; above that only the subject line. In both cases the input
	// stops at maxCommitsChars and says how many commits it left out. A release
	// pull request carries hundreds of commits.
	commitsFullMax   = 20
	maxCommitsChars  = 8_000
	maxCommitSubject = 200
	maxCommitMessage = 2_000
)

// Data is what the resolver assembled for a block, typed, beside the text of
// the inputs: the pull request, the idea with its workshop, the sessions a
// person typed in. Blocks decide on it (are decisions open, which idea is it);
// the model only ever sees the text.
type Data struct {
	PR       *store.WorkflowPR
	Workshop *store.IdeaWorkshop
	IdeaID   int64
	// Sessions are the sessions of the pull request the run may read, with
	// what a person typed in each, in the order of the pull request.
	Sessions []SessionText
	// Branch is what the merge distiller judges: the entries of the merged
	// branch (branchknowledge.go).
	Branch *BranchInput
	// Research is what a research step found; empty without one.
	Research string
	// Proposed are the wishes earlier runs of the project already proposed or
	// applied, by session and quote (ProposedKey): a check-in does not propose
	// them a second time (REQ-833).
	Proposed map[string][]string
	// Balances is what an intake block tallied per session; the engine stores
	// it with the run.
	Balances []store.WorkflowBalance
	// ReviewScope are the criteria of the requests a pull request touches
	// (pr.review_scope), ScopeTitles the titles of those requests, and Review
	// what the review block concluded; the engine stores it (REQ-838).
	ReviewScope []store.ReviewItem
	ScopeTitles map[int64]string
	Review      *ReviewOutcome
	// ScopeErr is set when the touched requests could not be read.
	ScopeErr string
	// ReleaseCarriesOnlyMerged is true only for a release pull request that the shortcut for
	// settled criteria may cover: from the repository itself (no fork), into the default branch,
	// with a scope made only of the packages of the pull requests merged into dev that it carries,
	// and without a commit of its own (reviewScope).
	ReleaseCarriesOnlyMerged bool
	// Diff is the whole diff the server read for the pull request, before it was
	// cut to the budget of the model: the findings of the review that need no
	// model (prreview_memory.go) read all of it.
	Diff string
	// Chronicle is what the chronicle block decides on (REQ-836).
	Chronicle *ChronicleData
	// Package is the work package of the pull request as the merge close
	// reads it, Close what that block found, Verdicts its judgement per open
	// criterion (REQ-834).
	Package  *ClosePackage
	Close    *CloseOutcome
	Verdicts []store.WorkflowVerdict
}

// SessionText is what a person typed in one session.
type SessionText struct {
	Ref, Person, Date string
	Messages          []string
	// Writes are the entries the session recorded itself (IDEA, PAIN, REQ,
	// KN, met criteria), as one line each; Assistant is what the agent
	// answered, shortened, each line marked with the typed message it
	// follows. Neither is ever a wish: they are the context a wish is judged
	// in (REQ-833).
	Writes, Assistant []string
	// Owner is the account whose session this is and Private says that it was
	// not shared (REQ-833, KN-5650): workflows read every session of the
	// project, but what comes out of a private one belongs to its owner.
	Owner   int64
	Private bool
	// First is how many typed messages an earlier check-in already examined;
	// Messages holds the ones after them, numbered from First+1.
	First int
	// Changes are the files the session's agent edited and the commands it ran
	// (the tool calls of the transcript), Agents what sub-agents reported back
	// (task notifications). Both are the agent's word, never a person's and
	// never trusted evidence: they show that something was done, they carry no
	// automatic approval (AC-833.8).
	Changes, Agents []string
}

// Researcher searches the net for a short query and returns what it found as
// text. The server has one when its operator names a search service
// (ResearchURLEnv); a test brings its own.
type Researcher func(ctx context.Context, query string) (string, error)

// assembler puts the inputs of one run together.
type assembler struct {
	st     *store.Store
	run    store.WorkflowRun
	ev     store.WorkflowEvent
	pa     *store.ProjectAccess
	prDiff func(ctx context.Context, project string, pr int64) (string, error)
	data   Data
	loaded map[string]bool
	errs   []string
	// seen is, per session, how many typed messages earlier check-ins of the
	// same pull request examined; nil reads everything (a merge, a first look).
	seen map[string]int
	// pkg is the package whose sessions and branch stand in for a pull request
	// when the daily schedule looks at an open package (REQ-833).
	pkg *requestdomain.Package
	// indirect are the sessions that did not write a commit of the pull request
	// but worked on the issues of its package (an orchestrator that started the
	// workers). They are read inside a window, from the start of the package to
	// the merge, so that a long session does not carry its whole day into
	// every pull request (REQ-833, KN-5665).
	indirect    map[int64]bool
	from, until time.Time
}

func newAssembler(st *store.Store, run store.WorkflowRun, ev store.WorkflowEvent, account int64, prDiff func(context.Context, string, int64) (string, error)) *assembler {
	a := &assembler{st: st, run: run, ev: ev, prDiff: prDiff, loaded: map[string]bool{}}
	if account > 0 {
		label := ""
		if acc, err := st.AccountByPrincipalID(fmt.Sprintf("person:%d", account)); err == nil {
			label = acc.Name
		}
		a.pa = st.Access(store.Principal{ID: fmt.Sprintf("person:%d", account), Label: label})
	}
	if n, err := strconv.ParseInt(ev.SubjectID, 10, 64); err == nil && ev.SubjectKind == "idea" {
		a.data.IdeaID = n
	}
	return a
}

// sources are the texts a result may name as its source: what a person typed,
// by session.
func (a *assembler) sources() map[string]string {
	out := map[string]string{}
	for _, s := range a.data.Sessions {
		out[s.Ref] = strings.Join(s.Messages, "\n")
	}
	return out
}

func (a *assembler) pr() *store.WorkflowPR {
	if a.loaded["pr"] {
		return a.data.PR
	}
	a.loaded["pr"] = true
	var pr store.WorkflowPR
	if a.pkg != nil {
		// The daily look at an open package: its pull request when it has one, else
		// its branch, with the sessions of both.
		pr = store.WorkflowPR{Number: a.pkg.PR, Title: a.pkg.Name, Head: a.pkg.Branch}
		if a.pkg.PR > 0 {
			if got, err := a.st.WorkflowPRInput(a.run.Project, a.pkg.PR); err == nil {
				pr = got
			}
		}
		a.addPackageSessions(&pr, *a.pkg)
	} else {
		n, err := strconv.ParseInt(a.ev.SubjectID, 10, 64)
		if err != nil || a.ev.SubjectKind != "pr" {
			return nil
		}
		if pr, err = a.st.WorkflowPRInput(a.run.Project, n); err != nil {
			a.errs = append(a.errs, "pull request: "+err.Error())
			return nil
		}
		if p, ok := a.st.WorkPackageOfPR(a.run.Project, n); ok {
			a.addPackageSessions(&pr, p)
		}
	}
	// The entries written on it count only as far as the members read them,
	// also where a block merely counts them.
	readable := pr.Knowledge[:0]
	for _, pk := range pr.Knowledge {
		if _, ok := a.membersReadKnowledgeID(pk.ID); ok {
			readable = append(readable, pk)
		}
	}
	pr.Knowledge = readable
	a.data.PR = &pr
	return a.data.PR
}

// addPackageSessions adds to the sessions of a pull request those of its
// package: the ones that worked on its issues, and, for a package without a
// pull request, those on its branch. What they typed counts from the start of
// the package until the merge, when the run is about one.
func (a *assembler) addPackageSessions(pr *store.WorkflowPR, p requestdomain.Package) {
	a.indirect = map[int64]bool{}
	for _, id := range a.st.PackageSessionIDs(a.run.Project, p) {
		if !slices.Contains(pr.Sessions, id) {
			pr.Sessions = append(pr.Sessions, id)
			a.indirect[id] = true
		}
	}
	a.from = parseRFC3339(a.st.PackageEarliest(p.ID, p.CreatedAt))
	if a.ev.Kind == store.EventPRMerged {
		a.until = parseRFC3339(a.ev.CreatedAt)
	}
}

func parseRFC3339(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

// typedInWindow keeps the typed turns of a session that were written inside
// the window; a turn without a readable time is outside it.
func typedInWindow(typed []store.Chunk, from, until time.Time) []store.Chunk {
	out := typed[:0:0]
	for _, c := range typed {
		var line struct {
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal([]byte(c.Raw), &line) != nil {
			continue
		}
		at := parseRFC3339(line.Timestamp)
		if at.IsZero() || (!from.IsZero() && at.Before(from)) || (!until.IsZero() && at.After(until)) {
			continue
		}
		out = append(out, c)
	}
	return out
}

func (a *assembler) workshop() *store.IdeaWorkshop {
	if a.loaded["idea"] {
		return a.data.Workshop
	}
	a.loaded["idea"] = true
	if a.pa == nil || a.data.IdeaID == 0 {
		return nil
	}
	ws, err := a.pa.IdeaWorkshop(a.data.IdeaID)
	if err != nil {
		a.errs = append(a.errs, "idea: "+err.Error())
		return nil
	}
	if !a.membersReadIdea(ws.Idea) {
		a.errs = append(a.errs, "idea: "+errNotReadable.Error())
		return nil
	}
	a.data.Workshop = &ws
	return a.data.Workshop
}

// sessions reads what a person typed in the sessions of the pull request that
// the run's account may read; the agent's turns, tool output and what a harness
// put in a person's turn are left out (sessiondistill.UserChunks).
func (a *assembler) sessions() []SessionText {
	if a.loaded["sessions"] {
		return a.data.Sessions
	}
	a.loaded["sessions"] = true
	pr := a.pr()
	if pr == nil || a.pa == nil || len(pr.Sessions) == 0 {
		return nil
	}
	owners, err := a.st.SessionsWithOwners(pr.Sessions)
	if err != nil {
		a.errs = append(a.errs, "sessions: "+err.Error())
		return nil
	}
	total := 0
	for _, id := range pr.Sessions {
		sess, ok := owners[id]
		// Workflows read every session of the project, shared or not (REQ-833,
		// KN-5650): the account of the run needs the right to read the project's
		// transcripts, nothing more. What comes out of a private session is
		// marked with its owner, and only the owner reads it (Gate.Owners).
		if !ok || sess.Scope.Project != a.run.Project || !a.pa.Allow(sess.Scope.Project, store.ResTranscript, store.ActRead, store.Object{Shared: true}) {
			continue
		}
		chunks, err := a.st.ReadSession(id, 0, 5000)
		if err != nil {
			continue
		}
		st := SessionText{Ref: sess.PublicID, Person: sess.Owner, Private: !sharedWithProject(sess), Owner: a.st.SessionOwnerID(sess)}
		if st.Ref == "" {
			st.Ref = "s" + strconv.FormatInt(id, 10)
		}
		if len(sess.StartedAt) >= 10 {
			st.Date = sess.StartedAt[:10]
		}
		typed := sessiondistill.UserChunks(chunks)
		if a.indirect[id] {
			typed = typedInWindow(typed, a.from, a.until)
		}
		// A check-in looks at what came after the last one.
		st.First = a.seen[st.Ref]
		if st.First > len(typed) {
			st.First = len(typed)
		}
		for _, c := range typed[st.First:] {
			text := neutralizeText(cut(strings.TrimSpace(c.Text), maxMessageChars))
			if total+len(text) > maxMessagesChars {
				break
			}
			total += len(text)
			st.Messages = append(st.Messages, text)
		}
		if len(st.Messages) > 0 {
			st.Assistant = a.assistantLines(chunks, st.First)
			st.Writes = a.sessionWrites(sess)
			st.Changes = sessionChanges(sess.Harness, chunks)
			st.Agents = subAgentReports(chunks)
			a.data.Sessions = append(a.data.Sessions, st)
		}
	}
	return a.data.Sessions
}

// Limits of what the agents said, in characters: it is context, not input.
const (
	maxAssistantChars = 600
	maxAssistantTotal = 20_000
	maxSessionWrites  = 300
)

// assistantLines are the answers of the agent in a session, shortened, each
// marked with the number of the typed message it follows, so that the model
// sees whether a question was answered. The numbers are those of
// sessiondistill.UserChunks, which also drops the turns nobody typed.
func (a *assembler) assistantLines(chunks []store.Chunk, from int) []string {
	typed := map[int]bool{}
	for _, c := range sessiondistill.UserChunks(chunks) {
		typed[c.Seq] = true
	}
	var out []string
	n, total := 0, 0
	for _, c := range chunks {
		if typed[c.Seq] {
			n++
			continue
		}
		if c.Role != "assistant" {
			continue
		}
		text := neutralizeText(cut(oneLine(c.Text), maxAssistantChars))
		if text == "" {
			continue
		}
		if total+len(text) > maxAssistantTotal {
			break
		}
		total += len(text)
		if n < from {
			continue
		}
		out = append(out, fmt.Sprintf("(after [%d]) %s", n, text))
	}
	return out
}

// sessionWrites are the entries a session recorded, as far as every member of
// the project reads them (audience.go): the author stamps of the store say
// which session wrote what, so no transcript has to be parsed for it.
func (a *assembler) sessionWrites(sess store.Session) []string {
	res, err := a.st.SessionResults(sess)
	if err != nil {
		a.errs = append(a.errs, "session writes: "+err.Error())
		return nil
	}
	var out []string
	for _, i := range res.Ideas {
		if o, err := a.st.IdeaByID(i.ID); err == nil && a.membersReadIdea(o) {
			out = append(out, fmt.Sprintf("IDEA-%d %s", o.ID, cut(oneLine(o.Title), 200)))
		}
	}
	for _, p := range res.Pains {
		if o, err := a.st.PainByID(p.ID); err == nil && a.membersReadPain(o) {
			out = append(out, fmt.Sprintf("PAIN-%d %s", o.ID, cut(oneLine(o.Title), 200)))
		}
	}
	for _, r := range res.Requests {
		if a.membersReadRequest(r.ID) {
			out = append(out, fmt.Sprintf("REQ-%d %s", r.ID, cut(oneLine(r.Title), 200)))
		}
	}
	for _, k := range res.Knowledge {
		if a.membersReadKnowledge(k.Knowledge) {
			out = append(out, fmt.Sprintf("KN-%d [%s] %s", k.ID, k.Type, cut(oneLine(k.Title), 200)))
		}
	}
	for _, c := range res.Criteria {
		if a.membersReadRequest(c.RequestID) {
			out = append(out, fmt.Sprintf("AC-%d.%d %s: %s", c.RequestID, c.Number, c.State, cut(oneLine(c.Text), 200)))
		}
	}
	if len(out) > maxSessionWrites {
		out = out[:maxSessionWrites]
	}
	return out
}

// sharedWithProject says whether the owner of a session opened it to the
// members of its project (or to its guests as well).
func sharedWithProject(sess store.Session) bool {
	return sess.Visibility == store.VisProject || sess.Visibility == store.VisGuests
}

// value is the text of an assembled input; ok is false when the run has
// nothing for it (another event, no such pull request).
func (a *assembler) value(ctx context.Context, name string) (string, bool) {
	switch name {
	case "pr.text":
		if pr := a.pr(); pr != nil {
			return strings.TrimSpace(pr.Title + "\n\n" + pr.Body), true
		}
	case "pr.commits":
		if pr := a.pr(); pr != nil {
			return commitsText(pr.Commits), true
		}
	case MergeEarlierInput:
		// What the steps before this one proposed in the same merge (REQ-846):
		// only what nobody owns; a proposal from a private session is not shown.
		if a.ev.Kind != store.EventPRMerged {
			return "", false
		}
		return earlierText(earlierResults(a.st, a.run, mergeEventID(a.st, a.run, a.ev))), true
	case "pr.files":
		if pr := a.pr(); pr != nil {
			return strings.Join(prFiles(pr), "\n"), true
		}
	case "pr.diff":
		pr := a.pr()
		if pr == nil {
			return "", false
		}
		if a.prDiff != nil {
			if d, err := a.prDiff(ctx, a.run.Project, pr.Number); err == nil && strings.TrimSpace(d) != "" {
				a.data.Diff = d
				return budgetDiff(d, maxDiffChars, a.diffTerms()), true
			}
		}
		// Without a diff the changed files stand in; the commits are their own input.
		files := prFiles(pr)
		if len(files) == 0 {
			return "(no diff and no changed files known)", true
		}
		return "(no diff available; changed files)\n" + strings.Join(files, "\n"), true
	case "pr.knowledge":
		if pr := a.pr(); pr != nil {
			var lines []string
			for _, k := range pr.Knowledge {
				lines = append(lines, fmt.Sprintf("KN-%d [%s] %s", k.ID, k.Type, k.Title))
			}
			return strings.Join(lines, "\n"), true
		}
	case "pr.sessions.user_messages":
		if a.pr() == nil {
			return "", false
		}
		var b strings.Builder
		for _, s := range a.sessions() {
			fmt.Fprintf(&b, "<session ref=%q person=%q date=%q>\n", s.Ref, s.Person, s.Date)
			for n, m := range s.Messages {
				fmt.Fprintf(&b, "[%d] %s\n", s.First+n+1, m)
			}
			b.WriteString("</session>\n")
		}
		return strings.TrimSpace(b.String()), true
	case "pr.sessions.writes", "pr.sessions.assistant":
		if a.pr() == nil {
			return "", false
		}
		var b strings.Builder
		for _, s := range a.sessions() {
			lines := s.Writes
			if name == "pr.sessions.assistant" {
				lines = s.Assistant
			}
			fmt.Fprintf(&b, "<session ref=%q>\n", s.Ref)
			for _, l := range lines {
				b.WriteString(l + "\n")
			}
			b.WriteString("</session>\n")
		}
		return strings.TrimSpace(b.String()), true
	case "pr.sessions.changes", "pr.sessions.agents":
		if a.pr() == nil {
			return "", false
		}
		var b strings.Builder
		for _, s := range a.sessions() {
			lines := s.Changes
			if name == "pr.sessions.agents" {
				lines = s.Agents
			}
			fmt.Fprintf(&b, "<session ref=%q>\n", s.Ref)
			for _, l := range lines {
				b.WriteString(l + "\n")
			}
			b.WriteString("</session>\n")
		}
		return strings.TrimSpace(b.String()), true
	case "pr.review_scope":
		if a.pr() == nil {
			return "", false
		}
		return a.reviewScopeText(), true
	case "chronicle.context", "chronicle.recent":
		return a.chronicleValue(name)
	case "pr.package":
		if p := a.closePackage(); p != nil {
			return p.Text(), true
		}
		return "", a.pr() != nil
	case "requests.criteria":
		list, err := a.st.OpenRequestCriteria(a.run.Project, 4*maxListLines)
		if err != nil {
			return "", false
		}
		var lines []string
		for _, r := range list {
			if !a.membersReadRequest(r.ID) {
				continue
			}
			lines = append(lines, fmt.Sprintf("REQ-%d %s", r.ID, r.Title))
			for _, c := range r.Criteria {
				lines = append(lines, fmt.Sprintf("  AC-%d.%d [%s] %s", r.ID, c.Number, c.State, cut(oneLine(c.Text), 240)))
			}
			if len(lines) >= 3*maxListLines {
				break
			}
		}
		return strings.Join(lines, "\n"), true
	case "branch.knowledge":
		return a.branchKnowledge()
	case "knowledge.related":
		pr := a.pr()
		if pr == nil {
			return "", false
		}
		return a.relatedKnowledge(pr), true
	case "requests.open":
		list, err := a.st.OpenRequestTitles(a.run.Project, 4*maxListLines)
		if err != nil {
			return "", false
		}
		var lines []string
		for _, r := range list {
			if a.membersReadRequest(r.ID) {
				lines = append(lines, fmt.Sprintf("REQ-%d %s", r.ID, r.Title))
			}
			if len(lines) == maxListLines {
				break
			}
		}
		return strings.Join(lines, "\n"), true
	case "idea.text":
		if ws := a.workshop(); ws != nil {
			t := fmt.Sprintf("IDEA-%d %s\n\n%s", ws.Idea.ID, ws.Idea.Title, ws.Idea.Body)
			if ws.Summary != nil && strings.TrimSpace(ws.Summary.Body) != "" {
				t += "\n\nSummary:\n" + ws.Summary.Body
			}
			return strings.TrimSpace(t), true
		}
	case "idea.concept":
		if ws := a.workshop(); ws != nil {
			return conceptText(ws), true
		}
	case "idea.decisions":
		if ws := a.workshop(); ws != nil {
			return decisionsText(ws.Decisions), true
		}
	case "idea.related":
		if ws := a.workshop(); ws != nil {
			return a.relatedIdeas(ws.Idea), true
		}
	case "features.related":
		if ws := a.workshop(); ws != nil {
			return a.relatedFeatures(ws.Idea), true
		}
	case "research":
		return a.data.Research, a.data.Research != ""
	}
	return "", false
}

func prFiles(pr *store.WorkflowPR) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, p := range pr.Paths {
		add(p)
	}
	for _, c := range pr.Commits {
		for _, p := range c.Files {
			add(p)
		}
	}
	if len(out) > maxListLines {
		out = out[:maxListLines]
	}
	return out
}

// relatedKnowledge are the entries of the project the words of the pull
// request's title find, besides those written on it.
func (a *assembler) relatedKnowledge(pr *store.WorkflowPR) string {
	q := strings.Join(keywords(pr.Title, 6), " ")
	if q == "" {
		return ""
	}
	seen := map[int64]bool{}
	for _, k := range pr.Knowledge {
		seen[k.ID] = true
	}
	var lines []string
	for _, w := range keywords(pr.Title, 6) {
		list, err := a.st.SearchKnowledge(w, scope.Axes{Project: a.run.Project}, 5)
		if err != nil {
			continue
		}
		for _, k := range list {
			if seen[k.ID] || !a.membersReadKnowledge(k) {
				continue
			}
			seen[k.ID] = true
			lines = append(lines, fmt.Sprintf("KN-%d [%s] %s", k.ID, k.Type, k.Title))
		}
	}
	if len(lines) > 15 {
		lines = lines[:15]
	}
	return strings.Join(lines, "\n")
}

// relatedIdeas are the other ideas of the project that share words of the
// title, the ones sharing most first.
func (a *assembler) relatedIdeas(i idea.Idea) string {
	if a.pa == nil {
		return ""
	}
	hits := map[int64]int{}
	byID := map[int64]idea.Idea{}
	for _, w := range keywords(i.Title, 6) {
		list, err := a.pa.SearchIdeas(idea.Filter{Project: i.Project, State: "all", Query: w, Limit: 10})
		if err != nil {
			continue
		}
		for _, o := range list {
			if o.ID == i.ID || !a.membersReadIdea(o) {
				continue
			}
			hits[o.ID]++
			byID[o.ID] = o
		}
	}
	var lines []string
	for _, id := range rankedIDs(hits, 8) {
		o := byID[id]
		lines = append(lines, fmt.Sprintf("IDEA-%d [%s] %s — %s", o.ID, idea.EffectivePhase(o.State, o.Phase), o.Title, cut(oneLine(o.Body), 200)))
	}
	return strings.Join(lines, "\n")
}

// relatedFeatures are the active features of the project that share words of
// the title, and those the idea already affects.
func (a *assembler) relatedFeatures(i idea.Idea) string {
	if a.pa == nil {
		return ""
	}
	hits := map[int64]int{}
	byID := map[int64]feature.Feature{}
	for _, w := range keywords(i.Title, 6) {
		list, err := a.pa.SearchFeatures(feature.Filter{Project: i.Project, Query: w, Limit: 10})
		if err != nil {
			continue
		}
		for _, f := range list {
			hits[f.ID]++
			byID[f.ID] = f
		}
	}
	linked := map[int64]bool{}
	for _, f := range i.Features {
		linked[f.ID] = true
	}
	var lines []string
	for _, id := range rankedIDs(hits, 8) {
		f := byID[id]
		line := fmt.Sprintf("FEAT-%d %s — %s", f.ID, f.Name, cut(oneLine(f.Summary), 200))
		if linked[id] {
			line += " (already linked: the idea affects it)"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func rankedIDs(hits map[int64]int, max int) []int64 {
	ids := make([]int64, 0, len(hits))
	for id := range hits {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(x, y int) bool {
		if hits[ids[x]] != hits[ids[y]] {
			return hits[ids[x]] > hits[ids[y]]
		}
		return ids[x] > ids[y]
	})
	if len(ids) > max {
		ids = ids[:max]
	}
	return ids
}

func conceptText(ws *store.IdeaWorkshop) string {
	if ws.Concept == nil {
		return "(no concept)"
	}
	c := ws.Concept.Concept
	var b strings.Builder
	fmt.Fprintf(&b, "Concept, version %d\n", ws.Concept.Revision)
	for _, s := range []struct{ name, text string }{{"About", c.About}, {"What", c.What}, {"How", c.How}, {"Not", c.Not}, {"Open questions", c.Questions}} {
		if strings.TrimSpace(s.text) != "" {
			fmt.Fprintf(&b, "\n## %s\n%s\n", s.name, strings.TrimSpace(s.text))
		}
	}
	if len(c.Requirements) > 0 {
		b.WriteString("\n## Requirements\n")
		for n, r := range c.Requirements {
			fmt.Fprintf(&b, "%d. %s\n", n+1, r)
		}
	}
	return strings.TrimSpace(b.String())
}

func decisionsText(ds []idea.Decision) string {
	var b strings.Builder
	for _, d := range ds {
		fmt.Fprintf(&b, "%s [%s] %s\n", d.HumanID(), d.State, d.Question)
		for _, v := range d.Variants {
			if v.Label == d.ChosenVariant {
				fmt.Fprintf(&b, "  chosen: %s %s: %s\n", v.Label, v.Title, cut(oneLine(v.Text), 600))
			}
		}
		for _, s := range []struct{ k, v string }{{"answer", d.Answer}, {"reason", d.Reason}} {
			if strings.TrimSpace(s.v) != "" {
				fmt.Fprintf(&b, "  %s: %s\n", s.k, cut(oneLine(s.v), 600))
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// OpenDecisions are the decisions of a workshop that are still open, by their
// number.
func OpenDecisions(ws *store.IdeaWorkshop) []string {
	if ws == nil {
		return nil
	}
	var out []string
	for _, d := range ws.Decisions {
		if d.State == idea.DecisionOpen {
			out = append(out, d.HumanID())
		}
	}
	return out
}

// keywords are the longer words of a title, lower case, without repeats.
func keywords(s string, max int) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if utf8.RuneCountInString(w) < 4 || seen[w] || stopwords[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
		if len(out) == max {
			break
		}
	}
	return out
}

var stopwords = map[string]bool{"eine": true, "einen": true, "einer": true, "nicht": true, "oder": true, "auch": true, "wenn": true, "dass": true, "with": true,
	"that": true, "this": true, "from": true, "into": true, "feat": true, "beim": true, "nach": true, "über": true, "werden": true, "wird": true, "sind": true}

func cut(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + " …"
}

// commitsText is the input pr.commits: the commits of a pull request, one block
// each ("commit <sha>" and the message). With more than commitsFullMax commits
// only the subject line of each is kept. Either way the text ends at
// maxCommitsChars, at a whole commit, with a line that counts the commits left out.
func commitsText(commits []store.WorkflowPRCommit) string {
	subjectsOnly := len(commits) > commitsFullMax
	var b strings.Builder
	for i, c := range commits {
		msg := strings.TrimSpace(c.Message)
		if msg == "" {
			msg = c.Title
		}
		var block string
		if subjectsOnly {
			subject, _, _ := strings.Cut(msg, "\n")
			block = fmt.Sprintf("commit %s %s\n", short(c.SHA), cut(strings.TrimSpace(subject), maxCommitSubject))
		} else {
			block = fmt.Sprintf("commit %s\n%s\n\n", short(c.SHA), cut(msg, maxCommitMessage))
		}
		if b.Len()+len(block) > maxCommitsChars {
			fmt.Fprintf(&b, "… %d more commits", len(commits)-i)
			return strings.TrimSpace(b.String())
		}
		b.WriteString(block)
	}
	return strings.TrimSpace(b.String())
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
