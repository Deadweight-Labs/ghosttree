package sessiondistill

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The requests mode reads what a person asked for, not what the work produced.
//
// It exists because wishes are voiced in passing and then lost. Somebody says
// "eigentlich hätte ich da gern auch noch X" while the session is about
// something else; the agent finishes the something else, and X is gone with the
// context window. Nobody wrote it down because at that moment it was an aside.
//
// This mode reads only what a person typed. Not the agent's suggestions, not
// what it decided to do next: an assistant proposing work and a person asking
// for it look identical once both are in a transcript, and only one of them is
// a requirement.
const requestSystem = `Read a person's messages to a coding agent and return the things they asked
for that are not yet in the backlog. Return JSON {"items":[]}. Each item has
type (feature, change, bug, or investigation), title, body, chunk_seq, quote,
and optionally same_as. The quote must be an exact contiguous substring of that
single chunk.

Take wishes, feature ideas, complaints about how something behaves, and
constraints stated as expectations. Take them even when they were said in
passing and the session went on to do something else — that is the case this
exists for.

Do NOT take: instructions for the task at hand ("run the tests now", "commit
this"), questions, corrections of the agent's last answer, or anything the
agent proposed rather than the person. Steering the current work is not a
requirement about the product.

The title is what the person wants, in their words where possible, not a
restatement of the whole message. The body says what was asked for and any
condition attached to it. Do not invent acceptance criteria, scope or priority:
that is a commitment, and the person did not make it.

If the backlog already covers a wish, do not restate it. Return the item with
"same_as" set to that entry's number and a quote from this transcript. Saying a
thing a second time is the strongest evidence there is that it was meant, and an
entry marked [done] or [dropped] being asked for again is worth knowing.

Return at most 4 items. Prefer no item over a weak one; an empty list is a
correct answer and the usual one.`

// RequestPromptVersion is versioned separately from the knowledge prompt: the
// two modes read different inputs for different purposes and their generations
// have no reason to move together.
//
// req-v1 — the original rules.
const RequestPromptVersion = "req-v1"

// MaxRequestItems bounds one transcript's yield. A session is a conversation,
// not a requirements workshop; a reply naming ten wishes has started
// paraphrasing the work rather than reading the asks.
const MaxRequestItems = 4

type requestWire struct {
	Items []store.DistilledRequest `json:"items"`
}

// UserChunks keeps only what a person typed. Everything else in a transcript is
// the agent's own voice, and mining it would turn the agent's suggestions into
// the person's requirements. ClassifyUserTurn says what each user turn is; the
// text of a kept turn is what is left of it once the blocks of harnesses and
// hooks are cut out.
func UserChunks(chunks []store.Chunk) []store.Chunk {
	launched := commandLaunches(chunks)
	out := make([]store.Chunk, 0, len(chunks))
	for _, c := range chunks {
		kind, text := ClassifyUserTurn(c, launched)
		if kind != TurnTyped {
			continue
		}
		c.Text = text
		out = append(out, c)
	}
	return out
}

// TurnKind is what a user turn of a transcript is: typed by a person, or one of
// the kinds of text a harness, a hook or another agent puts in the user's role.
// The label is safe to print: a fixed word, never content.
type TurnKind string

// Kinds of user turns (REQ-881, AC-881.1). Only TurnTyped is a person's word.
const (
	TurnTyped TurnKind = "typed"
	// TurnNotUser: the line is no user turn (the agent, a tool result).
	TurnNotUser TurnKind = "not-user"
	// TurnPRWatch: the notice a client sends when a watched pull request
	// changes ("Update on pull request #N ..."). It arrives as a plain user
	// turn with no marker but its wording.
	TurnPRWatch TurnKind = "pr-watch"
	// TurnTaskNotification: a background agent or job reports back.
	TurnTaskNotification TurnKind = "task-notification"
	// TurnCompaction: the summary a continued conversation starts with.
	TurnCompaction TurnKind = "compaction-summary"
	// TurnSkill: the body of a skill or another text the harness loads into
	// the conversation (isMeta).
	TurnSkill TurnKind = "skill-body"
	// TurnCommand: the echo of a slash command, or the text a command expands to.
	TurnCommand TurnKind = "command"
	// TurnSubagent: the task an agent wrote for a sub-agent, in the sub-agent's
	// own thread (isSidechain).
	TurnSubagent TurnKind = "subagent-prompt"
	// TurnPeer: a message another agent session sent to this one.
	TurnPeer TurnKind = "peer-message"
	// TurnHarness: everything else a harness or a hook injects (system
	// reminders, hook feedback, the notice of an interrupted turn).
	TurnHarness TurnKind = "harness"
)

// userLineMeta is what a harness writes beside the text of a user line that
// tells who wrote it.
type userLineMeta struct {
	ParentUUID       string `json:"parentUuid"`
	IsSidechain      bool   `json:"isSidechain"`
	IsMeta           bool   `json:"isMeta"`
	IsCompactSummary bool   `json:"isCompactSummary"`
	PromptSource     string `json:"promptSource"`
	Origin           *struct {
		Kind string `json:"kind"`
	} `json:"origin"`
}

// ClassifyUserTurn says what a user turn is and, for a typed one, what the
// person typed. launched are the turns that started a command or a skill
// (commandLaunches); nil when the caller has none. The marks of the line come
// first (they are what the harness itself says), the wording second (a pull
// request notice and a peer message carry no mark).
func ClassifyUserTurn(c store.Chunk, launched map[string]bool) (TurnKind, string) {
	if c.Role != "user" {
		return TurnNotUser, ""
	}
	var meta userLineMeta
	if strings.HasPrefix(strings.TrimSpace(c.Raw), "{") {
		_ = json.Unmarshal([]byte(c.Raw), &meta)
	}
	// A command or skill expands into a plain user turn with no marker of
	// its own. REQ-128 was filed as a person's wish from the /init
	// boilerplate — "Please analyze this codebase and create a CLAUDE.md
	// file" — which nobody typed. The turn is recognisable by its parent:
	// it hangs off the tool result that launched the command.
	if meta.ParentUUID != "" && launched[meta.ParentUUID] {
		return TurnCommand, ""
	}
	switch {
	case meta.IsSidechain:
		// A turn of a sub-agent's own thread is an agent's task from another
		// agent: the orchestrator wrote it, nobody typed it (REQ-833: the
		// wishes of a person stand in the session they typed in).
		return TurnSubagent, ""
	case meta.IsCompactSummary:
		return TurnCompaction, ""
	case meta.Origin != nil && meta.Origin.Kind == "task-notification":
		return TurnTaskNotification, ""
	case meta.Origin != nil && meta.Origin.Kind == "peer":
		return TurnPeer, ""
	}
	if kind := injectedKind(c.Text); kind != "" {
		return kind, ""
	}
	if meta.IsMeta {
		// isMeta: the harness loaded the text (a skill, a caveat, a reminder).
		return TurnSkill, ""
	}
	if meta.PromptSource == "system" {
		return TurnHarness, ""
	}
	// Harness plumbing arrives as a user turn but nobody typed it: task
	// notifications, plugin listings, the echo of a slash command, the
	// text a skill expands to.
	text, ok := HumanText(c.Text)
	if !ok {
		return TurnHarness, ""
	}
	return TurnTyped, text
}

// injectedKind names the kind of an injected turn from its wording alone; ""
// when the wording says nothing. A text that holds typed words beside an
// injected block is left to HumanText, which cuts the block out.
func injectedKind(text string) TurnKind {
	t := strings.TrimSpace(text)
	switch {
	case t == "":
		return ""
	case strings.HasPrefix(t, prWatchOpening):
		return TurnPRWatch
	case strings.HasPrefix(t, peerOpening), strings.HasPrefix(t, "<cross-session-message"):
		return TurnPeer
	case strings.HasPrefix(t, "<task-notification"):
		if rest := strings.TrimSpace(injectedBlock.ReplaceAllString(t, "")); rest == "" || strings.HasPrefix(rest, "<") {
			return TurnTaskNotification
		}
	case strings.HasPrefix(t, "This session is being continued from a previous conversation"):
		return TurnCompaction
	case strings.HasPrefix(t, "Base directory for this skill:"):
		return TurnSkill
	case strings.HasPrefix(t, "<command-name>"), strings.HasPrefix(t, "<command-message>"), strings.HasPrefix(t, "<local-command-"):
		return TurnCommand
	}
	return ""
}

// prWatchOpening and peerOpening are how a pull request notice and a message of
// another agent session begin. Both are plain user turns without a mark.
const (
	prWatchOpening = "Update on pull request #"
	peerOpening    = "Another Claude session sent a message"
)

var (
	// injectedBlock: a block a harness or a hook puts into a user turn. It is
	// cut out of a turn that also holds typed words.
	injectedBlock     = regexp.MustCompile(`(?s)<(system-reminder|task-notification|command-name|command-message|command-args|local-command-stdout|local-command-caveat|user-prompt-submit-hook)[^>]*>.*?</(system-reminder|task-notification|command-name|command-message|command-args|local-command-stdout|local-command-caveat|user-prompt-submit-hook)>`)
	openInjectedBlock = regexp.MustCompile(`(?s)<(system-reminder|task-notification|local-command-stdout|user-prompt-submit-hook)[^>]*>.*$`)
	// quoteLink: the quote of an agent's answer that the T3 client turns into
	// a link; the person's own words are its comment parameter.
	quoteLink = regexp.MustCompile(`^\[[^\]]*\]\(t3-citation://[^?)]*\?([^)]*)\)`)
)

// harnessOpenings are the beginnings of user turns that nobody typed: the
// text a skill expands to, the notice of an interrupted turn, the summary a
// continued conversation starts with.
var harnessOpenings = []string{
	"Base directory for this skill:",
	"Caveat: The messages below were generated by the user while running local commands",
	"[Request interrupted by user",
	"This session is being continued from a previous conversation",
	"Stop hook feedback:",
	prWatchOpening,
	peerOpening,
}

// HumanText says what a person typed in a user turn: the text without the
// blocks of harnesses and hooks, and whether anything of it is left. Skill
// texts, hook contexts, system reminders, task notifications and the
// summaries of a continued conversation are no wishes.
func HumanText(raw string) (string, bool) {
	text := strings.TrimSpace(raw)
	if m := quoteLink.FindStringSubmatch(text); m != nil {
		comment := ""
		if q, err := url.ParseQuery(m[1]); err == nil {
			comment = q.Get("comment")
		}
		text = strings.TrimSpace(comment + "\n" + strings.TrimSpace(strings.TrimPrefix(text, m[0])))
	}
	text = injectedBlock.ReplaceAllString(text, "")
	// A block that is never closed (cut off, or typed as it stands) runs to the end.
	text = strings.TrimSpace(openInjectedBlock.ReplaceAllString(text, ""))
	if text == "" || strings.HasPrefix(text, "<") {
		return "", false
	}
	for _, p := range harnessOpenings {
		if strings.HasPrefix(text, p) {
			return "", false
		}
	}
	return text, true
}

// CommandLaunches is commandLaunches for a caller that classifies turns itself
// (ClassifyUserTurn).
func CommandLaunches(chunks []store.Chunk) map[string]bool { return commandLaunches(chunks) }

// commandLaunches collects the turns that started a command or a skill. Their
// own text is empty, so they never reach the prompt themselves; what matters is
// that everything hanging off them is machine-written.
func commandLaunches(chunks []store.Chunk) map[string]bool {
	launched := map[string]bool{}
	for _, c := range chunks {
		var turn struct {
			UUID          string `json:"uuid"`
			ToolUseResult struct {
				CommandName string `json:"commandName"`
			} `json:"toolUseResult"`
		}
		// A transcript line that does not parse, or whose toolUseResult is a
		// bare string rather than an object, simply launches nothing.
		if json.Unmarshal([]byte(c.Raw), &turn) != nil {
			continue
		}
		if turn.UUID != "" && turn.ToolUseResult.CommandName != "" {
			launched[turn.UUID] = true
		}
	}
	return launched
}

func RequestSystemPrompt() string { return requestSystem }

// RequestPrompt renders the user message for one session.
func RequestPrompt(chunks []store.Chunk, backlog []string) string {
	var transcript strings.Builder
	for _, c := range chunks {
		fmt.Fprintf(&transcript, "[chunk %d]\n%s\n\n", c.Seq, c.Text)
	}
	known := "(the backlog is empty)"
	if len(backlog) > 0 {
		known = "- " + strings.Join(backlog, "\n- ")
	}
	return "Backlog already recorded for this project:\n" + known +
		"\n\nWhat the person said:\n" + transcript.String()
}

// ParseRequests validates a reply against the transcript it came from. An item
// that cannot quote its chunk is dropped; a wish nobody voiced would become a
// task somebody works on.
func ParseRequests(raw string, quoted []store.Chunk) ([]store.DistilledRequest, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(strings.TrimSpace(raw), "```")
	var result requestWire
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return nil, fmt.Errorf("decode request distillation: %w", err)
	}
	bySeq := map[int]string{}
	for _, c := range quoted {
		bySeq[c.Seq] = c.Text
	}
	kept := make([]store.DistilledRequest, 0, len(result.Items))
	for i, item := range result.Items {
		if strings.TrimSpace(item.Title) == "" || item.Quote == "" {
			return nil, fmt.Errorf("invalid distilled request %d", i)
		}
		if !strings.Contains(bySeq[item.ChunkSeq], item.Quote) {
			continue
		}
		if len(kept) >= MaxRequestItems {
			continue
		}
		kept = append(kept, item)
	}
	if len(kept) == 0 && len(result.Items) > 0 {
		return nil, fmt.Errorf("none of the %d wishes quote their chunk; first was chunk %d %q",
			len(result.Items), result.Items[0].ChunkSeq, ellipsis(result.Items[0].Quote, 120))
	}
	return kept, nil
}
