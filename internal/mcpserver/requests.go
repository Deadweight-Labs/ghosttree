package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/knref"
	"github.com/Deadweight-Labs/ghosttree/internal/links"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type RequestSearchInput struct {
	Query  string `json:"query" jsonschema:"the current task or outcome to match against the request ledger"`
	State  string `json:"state,omitempty" jsonschema:"open, done, or dropped; defaults to open"`
	Type   string `json:"type,omitempty" jsonschema:"feature, change, bug, or investigation"`
	Cursor string `json:"cursor,omitempty" jsonschema:"opaque cursor from a previous result"`
	Limit  int    `json:"limit,omitempty" jsonschema:"maximum results, default 10 and maximum 25"`
}

// RequestSearchOutput is a list to choose from, not the backlog itself.
//
// It used to carry every hit in full. Twenty-four requests came to 64,462
// characters and exceeded what a tool result may return, so the first thing a
// fresh agent does — see what is open — failed outright. The descriptions are
// long because they carry problem, evidence, trade-off and approach, which is
// what makes them worth having; the fix is not to write less but to send the
// list and let request_get answer for one entry. Same reasoning as REQ-83,
// which fixed the mutation replies and left the search path alone.
type RequestSearchOutput struct {
	Results        []RequestListItem `json:"results"`
	Interpretation string            `json:"interpretation"`
	NextCursor     string            `json:"next_cursor,omitempty"`
	// Truncated says the list was cut. A shortened answer that looks complete
	// is worse than a short one.
	Truncated bool `json:"truncated,omitempty"`
}

// RequestListItem carries what it takes to pick one and nothing else.
type RequestListItem struct {
	ID           int64  `json:"id"`
	Type         string `json:"type"`
	Title        string `json:"title"`
	State        string `json:"state"`
	Priority     string `json:"priority,omitempty"`
	OpenCriteria int    `json:"open_criteria"`
	// Handoff is the last thing somebody said when they stopped working on it.
	// One line, because "where did this get to" is the question that decides
	// whether to pick it up.
	Handoff string `json:"handoff,omitempty"`
	// Sightings counts the independent sessions that voiced this wish. Absent
	// for anything a person wrote by hand, where the description is the source.
	Sightings int `json:"sightings,omitempty"`
	// Match is "semantic" for a request that a search found by its meaning alone:
	// its words do not match the query. Absent for a hit of the words.
	Match string `json:"match,omitempty"`
	// URL is the web address of the issue: a hit carries nothing but the link.
	URL string `json:"url,omitempty"`
}

// maxListChars bounds the whole answer. It is enforced while building the list
// rather than checked afterwards, because a check that fires after serialising
// has already produced the thing it was meant to prevent.
const maxListChars = 6000

func listFromPage(page requestdomain.SearchPage, b links.Builder) RequestSearchOutput {
	// A ranked search that was cut at its depth says so on its last page: more
	// requests match than any cursor reaches.
	out := RequestSearchOutput{Results: []RequestListItem{}, NextCursor: page.NextCursor, Truncated: page.Truncated}
	size := 0
	for _, hit := range page.Results {
		item := RequestListItem{
			ID: hit.Request.ID, Type: hit.Request.Type, Title: hit.Request.Title,
			State: hit.Request.State, Priority: hit.Request.Priority,
			OpenCriteria: hit.OpenCriteria, Handoff: firstLine(hit.LatestHandoff, 160),
			Sightings: hit.Sightings, Match: hit.Match,
			URL: b.WithProject(hit.Request.Scope.Project).Issue(hit.Request.ID),
		}
		size += len(item.Title) + len(item.Handoff) + len(item.URL) + 64
		if size > maxListChars && len(out.Results) > 0 {
			out.Truncated = true
			break
		}
		out.Results = append(out.Results, item)
	}
	return out
}

// firstLine keeps a handoff to one readable line, cut on a rune boundary.
func firstLine(s string, max int) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

type RequestGetInput struct {
	RequestID      int64  `json:"request_id" jsonschema:"numeric request identifier"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise or detailed; defaults to concise"`
}

type RequestDetailOutput struct {
	Detail requestdomain.Detail `json:"detail"`
}

// CriterionRef is a criterion reduced to what an agent acts on: the id it will
// pass back, the number it reads in prose, and the state it is in now. The
// description is already in the request the agent just read.
type CriterionRef struct {
	State  string `json:"state"`
	ID     int64  `json:"id"`
	Number int    `json:"number"`
}

// RequestChangeOutput is what a mutation answers with. Returning the whole
// request instead — description, every criterion, every piece of evidence, the
// entire activity list — charges the agent for each status update out of the
// context it needs for the work itself. That makes neglecting the ledger the
// cheaper option, which is the opposite of what the ledger is for. Anyone who
// wants the full picture calls request_get, which exists for exactly that.
type RequestChangeOutput struct {
	State        string         `json:"state"`
	Changed      string         `json:"changed"`
	Criterion    *CriterionRef  `json:"criterion,omitempty"`
	Criteria     []CriterionRef `json:"criteria,omitempty"`
	RequestID    int64          `json:"request_id"`
	OpenCriteria int            `json:"open_criteria"`
}

func changeOutput(detail requestdomain.Detail, changed string, criterionID int64) RequestChangeOutput {
	out := RequestChangeOutput{RequestID: detail.Request.ID, State: detail.Request.State, Changed: changed}
	for _, c := range detail.Criteria {
		if c.State == "open" {
			out.OpenCriteria++
		}
		if c.ID == criterionID {
			ref := CriterionRef{ID: c.ID, Number: c.Number, State: c.State}
			out.Criterion = &ref
		}
	}
	return out
}

type RequestCreateInput struct {
	Type           string   `json:"type" jsonschema:"feature, change, bug, or investigation"`
	Title          string   `json:"title" jsonschema:"concise desired outcome"`
	Description    string   `json:"description" jsonschema:"requirements and context for the work"`
	Priority       string   `json:"priority,omitempty" jsonschema:"optional project priority"`
	Criteria       []string `json:"criteria" jsonschema:"observable acceptance criteria"`
	IdempotencyKey string   `json:"idempotency_key,omitempty" jsonschema:"stable retry key for this creation attempt"`
	Project        string   `json:"project,omitempty" jsonschema:"the project this request belongs to when it is not the session's own: a remote like github.com/owner/repo or a short name that is unique among the projects you can write to"`
	Explanation    string   `json:"explanation,omitempty" jsonschema:"optional \"Kurz erklärt\" for the people who review it: two to four plain sentences in their language, in everyday words: what it is about, why it matters, what has to be done or decided, your recommendation. No markdown or links, never a secret; without it the server writes one later from the text alone"`
	Parent         string   `json:"parent,omitempty" jsonschema:"optional parent issue, REQ-n of the same project, that you can read. This request becomes its child"`
	DerivedFrom    []string `json:"derived_from,omitempty" jsonschema:"optional sources this request came out of, in the same project and readable by you: IDEA-n, PAIN-n, REQ-n or thread:n. Set at creation, in one step. An idea you may edit is accepted by it; a pain is linked as motivating this request"`
}

type RequestStartWorkInput struct {
	RequestID int64  `json:"request_id" jsonschema:"request to work on"`
	SessionID int64  `json:"session_id,omitempty" jsonschema:"current Ghosttree session identifier; omit to associate the newest matching active session"`
	Role      string `json:"role,omitempty" jsonschema:"primary or related; defaults to primary"`
}

type RequestWorkOutput struct {
	Work     requestdomain.Work `json:"work"`
	Warnings []string           `json:"warnings,omitempty"`
	// IdeaBriefing is set when the request came out of an idea: the summary of
	// its concept, the decisions already made and the open questions. Ask what is
	// unclear as an open decision on the idea instead of in the chat.
	IdeaBriefing string `json:"idea_briefing,omitempty"`
}

type RequestFinishWorkInput struct {
	WorkID  int64  `json:"work_id" jsonschema:"work association to finish"`
	State   string `json:"state" jsonschema:"paused, completed, or abandoned"`
	Summary string `json:"summary" jsonschema:"handoff covering achieved work, remaining work, and next step"`
}

type RequestProgressInput struct {
	RequestID      int64  `json:"request_id" jsonschema:"request being updated"`
	Action         string `json:"action" jsonschema:"criterion_add, criterion_met, criterion_waive, criterion_reopen, complete, drop, relation_add, relation_remove, or correct"`
	CriterionID    int64  `json:"criterion_id,omitempty" jsonschema:"criterion for met, waive or reopen"`
	Description    string `json:"description,omitempty" jsonschema:"new criterion description for criterion_add; the replacement description for correct"`
	EvidenceKind   string `json:"evidence_kind,omitempty" jsonschema:"commit, test, file, decision, session, or url"`
	EvidenceRef    string `json:"evidence_ref,omitempty" jsonschema:"concrete evidence reference"`
	Reason         string `json:"reason,omitempty" jsonschema:"why: required for drop, for correct, for criterion_reopen and for relation_remove"`
	Title          string `json:"title,omitempty" jsonschema:"replacement title for correct"`
	Type           string `json:"type,omitempty" jsonschema:"replacement type for correct: feature, change, bug, or investigation"`
	Priority       string `json:"priority,omitempty" jsonschema:"replacement priority for correct"`
	RelationID     int64  `json:"relation_id,omitempty" jsonschema:"relation to remove; request action=get lists every relation with its id. Pass request_id alongside it — that is the request the edge hangs off"`
	RelationKind   string `json:"relation_kind,omitempty" jsonschema:"parent, related, blocks, duplicates, supersedes, derived, knowledge, or external. The edge is read subject first: request_id <kind> other_request_id. \"blocks\" therefore means request_id blocks other_request_id — the one named in request_id is the one that has to be finished first. Same for parent: request_id is the child, other_request_id is the parent. derived: request_id came out of other_request_id."`
	OtherRequestID int64  `json:"other_request_id,omitempty" jsonschema:"the object of the relation, read after the kind: request_id <kind> other_request_id"`
	KnowledgeID    int64  `json:"knowledge_id,omitempty"`
	ExternalRef    string `json:"external_ref,omitempty"`
	Project        string `json:"project,omitempty" jsonschema:"with correct: move the request to this project (a remote or a short name that is unique among the projects you can write to); needs a reason"`
}

// correctionPatch collects the replacement values a correct action carries.
// Only the fields actually given are sent, so naming one does not blank the
// others.
func (in RequestProgressInput) correctionPatch() map[string]string {
	patch := map[string]string{}
	for field, value := range map[string]string{
		"title": in.Title, "description": in.Description, "type": in.Type, "priority": in.Priority,
	} {
		if value != "" {
			patch[field] = value
		}
	}
	return patch
}

func requestResult(v any) *mcp.CallToolResult {
	raw, _ := json.Marshal(v)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}
}

func requestDetailResult(detail requestdomain.Detail, concise bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: renderRequestDetail(detail, concise)}}}
}

// maxRequestSessionLines: so viele Sessions nennt request_get mit Adresse; der
// Rest steht als Zahl da. Der Agent liest gezielt nach, er braucht keine Liste von
// hundert.
const maxRequestSessionLines = 5

// renderRequestSessions beschreibt die Sessions, die über die PRs im Paket und über
// Commit-Nachweise zu einem Request gehören (IDEA-31 P4). Eine Adresse steht nur
// da, wo der Server sie dem Aufrufer gegeben hat (Transkriptrecht); mit ihr liest
// der Agent mit context_search action=sessions session_ref=… nach.
func renderRequestSessions(links store.GitSessionLinks) string {
	if len(links.Items) == 0 && links.Hidden == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nSessions behind the work (from the pull requests in the package and from commit evidence; read one with context_search action=sessions session_ref=<ref>)\n")
	shown := 0
	for _, it := range links.Items {
		if shown == maxRequestSessionLines {
			break
		}
		shown++
		if it.SessionRef != "" {
			fmt.Fprintf(&b, "- @%s", it.SessionRef)
			if it.Title != "" {
				fmt.Fprintf(&b, " %q", firstLine(it.Title, 80))
			}
		} else {
			fmt.Fprintf(&b, "- session of %s", firstNonEmptyText(it.Person, "someone"))
			if it.Date != "" {
				fmt.Fprintf(&b, " on %s", it.Date)
			}
			b.WriteString(" (transcript not shared with you)")
		}
		var how []string
		for _, o := range it.Origins {
			switch o {
			case store.RequestOriginPR:
				if it.PR > 0 {
					how = append(how, fmt.Sprintf("PR #%d", it.PR))
				} else {
					how = append(how, "PR")
				}
			case store.RequestOriginEvidence:
				how = append(how, "commit evidence")
			}
		}
		if it.Commits > 0 {
			how = append(how, fmt.Sprintf("%d commits", it.Commits))
		}
		how = append(how, it.Sources...)
		if len(how) > 0 {
			fmt.Fprintf(&b, " — %s", strings.Join(how, ", "))
		}
		if it.Weak {
			b.WriteString(" [weak: the author could not be checked, a candidate and no proof]")
		}
		b.WriteByte('\n')
	}
	if more := len(links.Items) - shown + links.More; more > 0 {
		fmt.Fprintf(&b, "- %d more sessions you may see\n", more)
	}
	if links.Hidden > 0 {
		fmt.Fprintf(&b, "- %d more sessions not shared with you\n", links.Hidden)
	}
	return b.String()
}

func firstNonEmptyText(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// countSessions zählt die unabhängigen Sitzungen, nicht die Zitate: zwei Sätze
// aus derselben Sitzung sind ein Mal geäussert, nicht zwei.
func countSessions(sightings []requestdomain.Sighting) int {
	seen := map[string]bool{}
	for _, sighting := range sightings {
		seen[sightingSession(sighting)] = true
	}
	return len(seen)
}

// sightingSession nennt die Session einer Fundstelle: die Adresse, wenn der
// Betrachter die Nummer nicht kennen darf, sonst die Nummer.
func sightingSession(s requestdomain.Sighting) string {
	if s.SessionPublicID != "" {
		return "@" + s.SessionPublicID
	}
	return strconv.FormatInt(s.SessionID, 10)
}

func pluralSessions(n int) string {
	if n == 1 {
		return "1 session"
	}
	return fmt.Sprintf("%d separate sessions", n)
}

func renderRequestDetail(detail requestdomain.Detail, concise bool) string {
	return renderRequestDetailWith(detail, concise, "")
}

// renderRequestDetailWith setzt dazu den Abschnitt der Sessions (leer lässt ihn weg).
func renderRequestDetailWith(detail requestdomain.Detail, concise bool, sessions string) string {
	var b strings.Builder
	r := detail.Request
	fmt.Fprintf(&b, "# %s — %s\n", r.HumanID(), r.Title)
	fmt.Fprintf(&b, "type:%s state:%s", r.Type, r.State)
	if r.Priority != "" {
		fmt.Fprintf(&b, " priority:%s", r.Priority)
	}
	b.WriteString("\n\nDescription\n\n")
	b.WriteString(r.Description)
	// Direkt unter der Beschreibung, weil das der Punkt ist, an dem sie beurteilt
	// wird: bei einem destillierten Eintrag ist sie Modelltext, und erst der
	// Wortlaut daneben trennt "die KI behauptet das" von "das wurde gesagt". Auch
	// in der knappen Form — sie sind kurz, und ohne sie kostet jede Beurteilung
	// einen Griff ins Transkript. Handgeschriebene Einträge haben keine.
	if len(detail.Sightings) > 0 {
		fmt.Fprintf(&b, "\n\nVoiced in %s\n", pluralSessions(countSessions(detail.Sightings)))
		for _, sighting := range detail.Sightings {
			fmt.Fprintf(&b, "- session %s", sightingSession(sighting))
			if sighting.At != "" {
				fmt.Fprintf(&b, " (%s)", sighting.At)
			}
			fmt.Fprintf(&b, ": %q\n", sighting.Quote)
		}
	}
	b.WriteString("\nCriteria\n")
	for _, criterion := range detail.Criteria {
		fmt.Fprintf(&b, "- %s (criterion_id %d) [%s] %s\n", criterion.HumanID(), criterion.ID, criterion.State, criterion.Description)
		if concise {
			continue
		}
		for _, evidence := range criterion.Evidence {
			fmt.Fprintf(&b, "  - evidence %s: %s\n", evidence.Kind, evidence.Ref)
		}
	}
	if len(detail.Relations) > 0 {
		b.WriteString("\nRelations\n")
		for _, relation := range detail.Relations {
			fmt.Fprintf(&b, "- #%d %s", relation.ID, relation.Kind)
			if relation.OtherRequestID != 0 {
				fmt.Fprintf(&b, " REQ-%d", relation.OtherRequestID)
			}
			if relation.KnowledgeID != 0 {
				fmt.Fprintf(&b, " knowledge %s", knref.Format(relation.KnowledgeID))
			}
			if relation.ExternalRef != "" {
				fmt.Fprintf(&b, " %s", relation.ExternalRef)
			}
			b.WriteByte('\n')
		}
	}
	if len(detail.Pains) > 0 {
		b.WriteString("\nMotivated by\n")
		for _, p := range detail.Pains {
			fmt.Fprintf(&b, "- PAIN-%d [%s] %s", p.ID, p.State, p.Title)
			if p.Remaining != "" {
				fmt.Fprintf(&b, " (remaining: %s)", p.Remaining)
			}
			b.WriteByte('\n')
		}
	}
	if len(detail.MentionedBy) > 0 {
		b.WriteString("\nMentioned by\n")
		for _, k := range detail.MentionedBy {
			fmt.Fprintf(&b, "- %s [%s] %s\n", knref.Format(k.ID), k.Type, firstLine(k.Title, 160))
		}
		if detail.MentionedByMore > 0 {
			fmt.Fprintf(&b, "- and %d more (context_search query \"%s\")\n", detail.MentionedByMore, r.HumanID())
		}
	}
	if len(detail.Tasks) > 0 {
		b.WriteString("\nHuman tasks\n")
		for _, t := range detail.Tasks {
			fmt.Fprintf(&b, "- TASK-%d [%s|%s] %s", t.ID, t.Kind, t.State, t.Title)
			if t.Location != "" {
				fmt.Fprintf(&b, " -> %s", t.Location)
			}
			b.WriteByte('\n')
		}
	}
	if len(detail.Work) > 0 {
		b.WriteString("\nWork\n")
		for _, work := range detail.Work {
			fmt.Fprintf(&b, "- #%d %s %s", work.ID, work.Role, work.State)
			if work.Summary != "" {
				fmt.Fprintf(&b, " — %s", work.Summary)
			}
			b.WriteByte('\n')
		}
	}
	b.WriteString(sessions)
	if concise {
		b.WriteString("\nconcise omits activity, older work, and criterion evidence; use response_format=detailed for the full history.\n")
		return b.String()
	}
	if len(detail.Activity) > 0 {
		b.WriteString("\nActivity\n")
		for _, activity := range detail.Activity {
			fmt.Fprintf(&b, "- %s %s", activity.Kind, activity.Data)
			if activity.Person != "" {
				fmt.Fprintf(&b, " (%s)", activity.Person)
			}
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func (s *Server) handleRequestSearch(_ context.Context, _ *mcp.CallToolRequest, in RequestSearchInput) (*mcp.CallToolResult, RequestSearchOutput, error) {
	state := in.State
	if state == "" {
		state = "open"
	}
	intent := store.ClassifySearch(in.Query)
	if intent == store.SearchInterrupted {
		threads, err := s.client.InterruptedWork(scope.Axes{Project: s.ctxAxes.Project}, s.sessionRef)
		out := RequestSearchOutput{Results: []RequestListItem{}, Interpretation: string(store.SearchInterrupted)}
		for _, thread := range threads {
			out.Results = append(out.Results, RequestListItem{ID: thread.RequestID, Type: thread.Type,
				Title: thread.Title, State: "open", Priority: thread.Priority,
				OpenCriteria: thread.OpenCriteria, Handoff: firstLine(thread.Handoff, 160), URL: s.builder().Issue(thread.RequestID)})
		}
		return requestResult(out), out, err
	}
	query := in.Query
	interpretation := "full_text_search"
	if intent == store.SearchInventory {
		query = ""
		interpretation = "open_request_inventory"
	}
	page, err := s.client.SearchRequests(requestdomain.SearchFilter{Scope: scope.Axes{Project: s.ctxAxes.Project}, Query: query, State: state, Type: in.Type, Cursor: in.Cursor, Limit: in.Limit})
	out := listFromPage(page, s.builder())
	out.Interpretation = interpretation
	return requestResult(out), out, err
}

func (s *Server) handleRequestGet(_ context.Context, _ *mcp.CallToolRequest, in RequestGetInput) (*mcp.CallToolResult, RequestDetailOutput, error) {
	detail, err := s.client.GetRequest(in.RequestID)
	concise := in.ResponseFormat != "detailed"
	if concise {
		detail.Activity = nil
		if len(detail.Work) > 1 {
			detail.Work = detail.Work[:1]
		}
		for i := range detail.Criteria {
			detail.Criteria[i].Evidence = nil
		}
	}
	out := RequestDetailOutput{Detail: detail}
	res := requestDetailResult(detail, concise)
	if err == nil {
		// Eine Lücke hier ist keine Fehlermeldung wert: ein älterer Server kennt die
		// Route nicht, und der Auftrag selbst ist vollständig.
		if links, lerr := s.client.SessionsForRequest(in.RequestID); lerr == nil {
			res = &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: renderRequestDetailWith(detail, concise, renderRequestSessions(links))}}}
		}
		res = s.withCard(res, s.builder().RequestCard(detail))
	}
	return res, out, err
}

func (s *Server) handleRequestCreate(_ context.Context, _ *mcp.CallToolRequest, in RequestCreateInput) (*mcp.CallToolResult, RequestChangeOutput, error) {
	// Project only: a backlog entry belongs to the repository, not to the
	// branch or machine that happened to file it. And it always has one: a
	// request without a project used to be filed globally and turned up in every
	// project's ledger.
	project, err := s.writeTarget(in.Project)
	if err != nil {
		return nil, RequestChangeOutput{}, err
	}
	ax := scope.Axes{Project: project}
	ref := s.sessionRef
	if ref == "" {
		ref = "mcp"
	}
	detail, err := s.client.CreateRequest(requestdomain.CreateInput{Request: requestdomain.Request{
		Type: in.Type, Title: in.Title, Description: in.Description, Priority: in.Priority, Scope: ax, Origin: "agent", SessionRef: ref,
	}, Criteria: in.Criteria, IdempotencyKey: in.IdempotencyKey, Explanation: in.Explanation, Parent: in.Parent, DerivedFrom: in.DerivedFrom})
	out := changeOutput(detail, "created", 0)
	// Creation is the one mutation that has to list its criteria: their ids
	// exist nowhere else yet, and without them the next step is a request_get
	// that this reply just saved.
	for _, c := range detail.Criteria {
		out.Criteria = append(out.Criteria, CriterionRef{ID: c.ID, Number: c.Number, State: c.State})
	}
	res := requestResult(out)
	if err == nil {
		res = s.withCard(res, s.builder().RequestCard(detail))
	}
	return res, out, err
}

func (s *Server) handleRequestStartWork(_ context.Context, _ *mcp.CallToolRequest, in RequestStartWorkInput) (*mcp.CallToolResult, RequestWorkOutput, error) {
	role := in.Role
	if role == "" {
		role = "primary"
	}
	sessionID := in.SessionID
	var ownNote string
	if sessionID == 0 {
		found, note, err := s.ownSession()
		if err != nil {
			return nil, RequestWorkOutput{}, err
		}
		sessionID, ownNote = found, note
	}
	work, warnings, briefing, err := s.client.StartRequestWorkBriefing(in.RequestID, sessionID, role)
	if ownNote != "" {
		warnings = append(warnings, ownNote)
	}
	out := RequestWorkOutput{Work: work, Warnings: warnings, IdeaBriefing: briefing}
	return s.withRequestLink(requestResult(out), work.RequestID, err), out, err
}

func (s *Server) handleRequestFinishWork(_ context.Context, _ *mcp.CallToolRequest, in RequestFinishWorkInput) (*mcp.CallToolResult, RequestWorkOutput, error) {
	work, err := s.client.FinishRequestWork(in.WorkID, in.State, in.Summary)
	out := RequestWorkOutput{Work: work}
	return s.withRequestLink(requestResult(out), work.RequestID, err), out, err
}

func (s *Server) handleRequestProgress(_ context.Context, _ *mcp.CallToolRequest, in RequestProgressInput) (*mcp.CallToolResult, RequestChangeOutput, error) {
	evidence := requestdomain.Evidence{Kind: in.EvidenceKind, Ref: in.EvidenceRef}
	if in.Action == "relation_remove" && in.RelationID == 0 {
		return nil, RequestChangeOutput{}, fmt.Errorf("relation_remove needs relation_id; request action=get lists each relation with its id")
	}
	var err error
	var retried bool
	switch in.Action {
	case "criterion_add":
		_, err = s.client.AddRequestCriterion(in.RequestID, in.Description)
	case "criterion_met":
		retried, err = s.setCriterion(in.RequestID, in.CriterionID, "met", evidence)
	case "criterion_waive":
		retried, err = s.setCriterion(in.RequestID, in.CriterionID, "waived", evidence)
	case "criterion_reopen":
		// Der Rückweg des Prüfmodus: das Kriterium war erfüllt oder verzichtet,
		// der Nachweis hält gegen den Code nicht. Die Begründung prüft der Server.
		err = s.client.ReopenCriterion(in.CriterionID, in.Reason)
	case "complete":
		err = s.client.CompleteRequest(in.RequestID, evidence)
	case "drop":
		err = s.client.DropRequest(in.RequestID, in.Reason)
	case "relation_add":
		_, err = s.client.AddRequestRelation(in.RequestID, requestdomain.Relation{Kind: in.RelationKind, OtherRequestID: in.OtherRequestID, KnowledgeID: in.KnowledgeID, ExternalRef: in.ExternalRef})
	case "relation_remove":
		err = s.client.RemoveRequestRelation(in.RelationID, in.Reason)
	case "correct":
		if in.Project != "" {
			if strings.TrimSpace(in.Reason) == "" {
				return nil, RequestChangeOutput{}, fmt.Errorf("moving a request has to say why: pass reason")
			}
			var project string
			if project, err = s.writeTarget(in.Project); err != nil {
				return nil, RequestChangeOutput{}, err
			}
			if _, err = s.client.MoveRequest(in.RequestID, project, in.Reason); err != nil {
				return nil, RequestChangeOutput{}, err
			}
		}
		if patch := in.correctionPatch(); len(patch) > 0 || in.Project == "" {
			err = s.client.CorrectRequest(in.RequestID, patch, in.Reason)
		}
	default:
		err = fmt.Errorf("unknown request progress action %q; use criterion_add, criterion_met, criterion_waive, criterion_reopen, complete, drop, relation_add, relation_remove, or correct", in.Action)
	}
	if err != nil {
		return nil, RequestChangeOutput{}, err
	}
	detail, err := s.client.GetRequest(in.RequestID)
	out := changeOutput(detail, in.Action, in.CriterionID)
	res := requestResult(out)
	if err == nil && detail.Request.State == "done" && (in.Action == "criterion_met" || in.Action == "criterion_waive") {
		res.Content = append(res.Content, &mcp.TextContent{Text: detail.Request.HumanID() + " closed by itself: no criterion is open and its pull request is merged. Do not call complete; criterion_reopen opens it again."})
	}
	if retried {
		res.Content = append(res.Content, &mcp.TextContent{Text: "The server answered slowly; the change was repeated or checked and is saved."})
	}
	if err == nil {
		res = s.withCard(res, s.builder().RequestCard(detail))
	}
	return res, out, err
}

// ownSessionScan is how many of the newest sessions of the project ownSession
// looks through.
const ownSessionScan = 200

// ownSessionRecent: so jung muss eine Session sein, damit ownSession sie ohne
// Harness-Kennung für die eigene hält.
const ownSessionRecent = 30 * time.Minute

// ownSession findet die Session dieses MCP-Prozesses, wenn der Agent ihre Nummer
// nicht nennt (PAIN-57). Die zweite Rückgabe ist ein Hinweis, wenn die Wahl nicht
// sicher war und der Agent sie prüfen soll.
//
// Der Branch der Session-Zeile ist der vom Sessionstart: der Sammler liest ihn
// einmal aus den ersten Zeilen des Transkripts. Der Agent legt mitten in der
// Arbeit einen Branch an (der Ablauf aus REQ-601), und dann stimmt der Branch
// weder der Zeile noch dem MCP-Prozess, der ihn beim Start gelesen hat, mit dem
// des Arbeitsverzeichnisses überein. Wer nach dem Branch sucht, findet die
// eigene Session genau dann nicht mehr, wenn er sie braucht. Deshalb, in dieser
// Reihenfolge: die Harness-Session-ID dieses Prozesses (sicher, wo gesetzt),
// dann das Arbeitsverzeichnis (ein Branchwechsel ändert es nicht), dann der
// Branch von früher, zuletzt die neueste Session dieser Maschine.
//
// Nach dem Alter geordnet liegen die Sessions eines Projekts, in dem viele
// Agenten zugleich arbeiten (ein Orchestrator mit Workern in Worktrees),
// schnell weiter hinten als die ersten zwanzig: die eigene wurde dann nicht
// mehr gefunden, obwohl sie passte (REQ-436 AC-5). Deshalb wird bis
// ownSessionScan Zeilen weit gesucht.
//
// Die Harness-Kennung ist bei einem frisch gestarteten claude -p früher da als die
// Session auf dem Server: der Sammler lädt sie erst beim nächsten Durchlauf hoch
// (alle 30 Sekunden), und der Agent ruft start_work meist in den ersten Sekunden
// auf (REQ-690). Kennt der Server die Session noch nicht, legt ownSession sie an;
// der Sammler füllt dieselbe Zeile später (gleicher Harness, gleiche Adresse).
func (s *Server) ownSession() (int64, string, error) {
	sessions, err := s.client.Sessions(scope.Axes{Project: s.ctxAxes.Project}, ownSessionScan)
	if err != nil {
		return 0, "", err
	}
	if s.sessionRef != "" {
		for _, candidate := range sessions {
			if candidate.ExternalID == s.sessionRef {
				return candidate.ID, "", nil
			}
		}
	}
	cutoff := time.Now().Add(-ownSessionRecent)
	var cwd, liveBranch string
	branches := map[string]bool{}
	if s.ctxAxes.Branch != "" {
		branches[s.ctxAxes.Branch] = true
	}
	if s.live != nil {
		l := s.live()
		cwd, liveBranch = l.CWD, l.Branch
		if l.Branch != "" {
			branches[l.Branch] = true
		}
	}
	// Nur für Claude Code: dort ist die Kennung des Prozesses nachweislich die
	// Adresse, unter der der Sammler die Session führt. Bei Codex und OpenCode ist
	// das nicht gesichert, eine zweite Zeile derselben Session wäre schlimmer als
	// der Rückfall unten.
	if s.sessionRef != "" && (s.sessionHarness == "" || s.sessionHarness == "claude-code") {
		id, err := s.announceOwnSession(cwd, liveBranch)
		return id, "", err
	}
	recent := func(candidate store.Session) bool {
		seen, err := time.Parse(time.RFC3339Nano, candidate.LastSeenAt)
		return err == nil && seen.After(cutoff) && (s.ctxAxes.Machine == "" || candidate.Scope.Machine == s.ctxAxes.Machine)
	}
	if cwd != "" {
		for _, candidate := range sessions {
			if recent(candidate) && candidate.CWD == cwd {
				return candidate.ID, "", nil
			}
		}
	}
	for _, candidate := range sessions {
		if recent(candidate) && (len(branches) == 0 || branches[candidate.Scope.Branch]) {
			return candidate.ID, "", nil
		}
	}
	// Zuletzt die neueste Session dieser Maschine, gleich in welchem Projekt: der
	// Agent weiß seine Nummer nicht, und ohne diese Bindung bliebe die Arbeit ohne
	// Session. Wer mehrere Agenten auf einer Maschine hat, prüft sie am Hinweis.
	if s.ctxAxes.Machine != "" {
		all, err := s.client.Sessions(scope.Axes{Machine: s.ctxAxes.Machine}, ownSessionScan)
		if err != nil {
			return 0, "", err
		}
		for _, candidate := range all {
			if recent(candidate) {
				title := candidate.Title
				if title == "" {
					title = candidate.ExternalID
				}
				return candidate.ID, fmt.Sprintf("this process does not know its harness session, so the work is attached to the newest session of machine %s: %q (session %d). If that is not yours, finish the work and start it again with session_id.", s.ctxAxes.Machine, title, candidate.ID), nil
			}
		}
	}
	return 0, "", fmt.Errorf("start_work does not know which session you are: this process has no harness session id and no session of machine %q was active in the last %d minutes. Start it again with session_id (context_search action=sessions lists the sessions), or make sure the collector runs (ctx watch, ctx status) and try again in half a minute", s.ctxAxes.Machine, int(ownSessionRecent/time.Minute))
}

// announceOwnSession legt die Session dieses Prozesses auf dem Server an, bevor
// der Sammler sie hochgeladen hat. Der Upsert ist derselbe wie der des Sammlers
// (Harness plus Adresse); Konto und Maschine prüft der Server.
func (s *Server) announceOwnSession(cwd, branch string) (int64, error) {
	if !store.ValidExternalID(s.sessionRef) {
		return 0, fmt.Errorf("start_work cannot use the harness session id %q; pass session_id", s.sessionRef)
	}
	harness := s.sessionHarness
	if harness == "" {
		harness = "claude-code"
	}
	if branch == "" {
		branch = s.ctxAxes.Branch
	}
	ref, err := s.client.UpsertSessionRef(store.Session{
		Harness: harness, ExternalID: s.sessionRef, CWD: cwd,
		Scope: scope.Axes{Project: s.ctxAxes.Project, Branch: branch, Machine: s.ctxAxes.Machine},
	})
	if err != nil {
		return 0, fmt.Errorf("start_work could not register session %s on the server: %w; pass session_id or start it again once the collector has uploaded the session (ctx status)", s.sessionRef, err)
	}
	if ref.ID == 0 {
		return 0, fmt.Errorf("start_work: this token may not attach work to a session; use a member token")
	}
	return ref.ID, nil
}
