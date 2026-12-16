// Package sessionturns cuts an agent session into turns and says which pull
// requests and issues each turn worked on (REQ-881).
//
// A session is often days long and works on many pull requests; a workflow
// about one pull request must not read all of it. A turn is one message a
// person typed plus everything until the next one: the agent's answers, its
// tool calls and their results, notices that arrived meanwhile. What a turn
// worked on is read from evidence inside it, never from what the line says
// about its surroundings:
//
//   - the git events of the session (commit, push, gh pr create/merge), which
//     the store maps to pull requests and which carry the line number of their
//     call (AddGit);
//   - gh pr commands with a number right after the verb (view, merge, checks,
//     ...) and gh api calls on /pulls/N in shell commands, unless the command
//     names another repository (-R) or changes into another directory (cd,
//     pushd, git -C) without naming this one; addresses of pull requests of the
//     project in shell output, the answers of delegated agents and task
//     notifications (a worker's closing "PR <url>"). The output of a gh command
//     about a numbered pull request adds nothing (its body links other pull
//     requests), and addresses in the input of other tools (a file written, a
//     note recorded, a pull request watched) are no evidence;
//   - issues the turn created or worked on and packages it created or changed
//     through the ghosttree tools (request create, start_work, criterion_met,
//     package create/add/set), which the caller resolves to pull requests over
//     the work package.
//
// Not evidence: the pr-link lines of a client (the list of pull requests linked
// to a thread, which stays long after the work moved on) and the cwd or git
// branch of a line (wrong whenever an agent works in another worktree through
// cd or git -C). A turn without evidence stays unassigned.
package sessionturns

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/sessiondistill"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/transcript"
)

// Kinds of evidence a turn carries.
const (
	SignalGit            = "git"              // a git event of the session (AddGit)
	SignalGHCommand      = "gh-command"       // gh pr <verb> N, gh api .../pulls/N
	SignalPRURL          = "pr-url"           // the address of a pull request
	SignalRequestCreated = "request-created"  // request create
	SignalRequestStarted = "request-started"  // request start_work
	SignalRequestWorked  = "request-worked"   // criterion_met, criterion_add, complete
	SignalPackage        = "package"          // package create, add, set
	SignalPackagePR      = "package-pr"       // a package bound to a pull request
	maxPreviousRunes     = 600                // the agent's answer before a message
	maxURLsPerText       = 3                  // more addresses in one text are a listing
	maxSignalsPerTurn    = 200                // bound of the evidence one turn keeps
	unboundedEnd         = int(^uint(0) >> 1) // End of the last turn
)

// Signal is one piece of evidence of a turn: a pull request, an issue or a
// package, and how it was found.
type Signal struct {
	Kind    string
	PR      int64
	Request int64
	Package int64
}

// Turn is a typed message and everything until the next one.
type Turn struct {
	// N is the number of the typed message, from 1; 0 is what came before the
	// first one (no message).
	N int
	// Seq is the line of the typed message (of the first line for N=0), End the
	// first line after the turn.
	Seq, End int
	// At is the time of the typed message, zero when the line has none.
	At time.Time
	// Message is what the person typed; Previous the last text the agent wrote
	// before it, shortened: a short confirmation ("machen") means nothing
	// without the proposal it confirms.
	Message, Previous string
	Signals           []Signal
}

// PRs are the pull requests the turn's evidence names, in order, without repeats.
func (t Turn) PRs() []int64 {
	return t.collect(func(s Signal) int64 { return s.PR })
}

// Requests are the issues the turn created or worked on.
func (t Turn) Requests() []int64 {
	return t.collect(func(s Signal) int64 { return s.Request })
}

// Packages are the work packages the turn created or changed.
func (t Turn) Packages() []int64 {
	return t.collect(func(s Signal) int64 { return s.Package })
}

func (t Turn) collect(of func(Signal) int64) []int64 {
	var out []int64
	for _, s := range t.Signals {
		if n := of(s); n > 0 && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// Unassigned says that nothing in the turn names a pull request, an issue or a
// package.
func (t Turn) Unassigned() bool { return len(t.Signals) == 0 }

// HasSignal says whether the turn carries evidence of a kind.
func (t Turn) HasSignal(kind string) bool {
	return slices.ContainsFunc(t.Signals, func(s Signal) bool { return s.Kind == kind })
}

func (t *Turn) add(s Signal) {
	if len(t.Signals) >= maxSignalsPerTurn || slices.Contains(t.Signals, s) {
		return
	}
	t.Signals = append(t.Signals, s)
}

// Contains says whether a line of the transcript lies inside the turn.
func (t Turn) Contains(seq int) bool { return seq >= t.Seq && seq < t.End }

// Segment cuts the lines of one session (in any order) into turns and reads
// the evidence inside each. project is the normalized remote of the session's
// project (github.com/owner/repo): addresses of other repositories are no
// evidence. The first turn (N=0) holds what came before the first typed
// message and is left out when there was nothing.
func Segment(harness, project string, chunks []store.Chunk) []Turn {
	chunks = slices.Clone(chunks)
	slices.SortStableFunc(chunks, func(a, b store.Chunk) int { return a.Seq - b.Seq })
	launched := sessiondistill.CommandLaunches(chunks)
	project = strings.ToLower(strings.TrimSpace(project))
	turns := []Turn{{N: 0, Seq: 0}}
	if len(chunks) > 0 {
		turns[0].Seq = chunks[0].Seq
	}
	type call struct {
		turn  int
		tool  string
		input string
	}
	calls := map[string]call{}
	lastAnswer := ""
	for _, c := range chunks {
		kind, typed := sessiondistill.ClassifyUserTurn(c, launched)
		if kind == sessiondistill.TurnTyped {
			turns[len(turns)-1].End = c.Seq
			turns = append(turns, Turn{N: len(turns), Seq: c.Seq, At: lineTime(c.Raw), Message: typed, Previous: shorten(lastAnswer, maxPreviousRunes)})
			continue
		}
		cur := &turns[len(turns)-1]
		if kind == sessiondistill.TurnTaskNotification {
			// What a background agent reports: its closing "PR <url>" is evidence.
			addURLs(cur, project, c.Text)
			continue
		}
		if kind != sessiondistill.TurnNotUser {
			// A pull request notice, a summary, a skill text: no evidence of work.
			continue
		}
		for _, b := range transcript.Parse(harness, c.Seq, c.Raw).Blocks {
			switch b.Kind {
			case transcript.KindAssistant:
				if t := strings.TrimSpace(b.Text); t != "" {
					lastAnswer = t
				}
			case transcript.KindTool:
				readCall(cur, project, b.Tool, b.Input+"\n"+b.Detail)
				if b.CallID != "" {
					calls[b.CallID] = call{turn: len(turns) - 1, tool: b.Tool, input: b.Input}
				}
				if b.HasOutput && !b.Failed {
					// A Codex command carries its output in the same block.
					readResult(cur, project, b.Tool, b.Input, b.Output)
				}
			case transcript.KindResult:
				k, ok := calls[b.CallID]
				if !ok || b.Failed {
					continue
				}
				readResult(&turns[k.turn], project, k.tool, k.input, b.Output)
			}
		}
	}
	turns[len(turns)-1].End = unboundedEnd
	if len(turns) > 1 && turns[0].Seq == turns[1].Seq {
		turns = turns[1:]
	}
	return turns
}

// GitSignal is a git event of a session that the store mapped to a pull request,
// with the line of its call.
type GitSignal struct {
	Seq int
	PR  int64
}

// AddGit puts the git events of a session into the turns that hold their lines.
func AddGit(turns []Turn, events []GitSignal) {
	for _, e := range events {
		if e.PR <= 0 {
			continue
		}
		for i := range turns {
			if turns[i].Contains(e.Seq) {
				turns[i].add(Signal{Kind: SignalGit, PR: e.PR})
				break
			}
		}
	}
}

var (
	prURL = regexp.MustCompile(`(?i)https?://(?:www\.)?github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/pull/(\d{1,9})\b`)
	// ghPR: gh pr <verb> with what follows on the same simple command.
	ghPR   = regexp.MustCompile(`\bgh\s+pr\s+(view|merge|checks|edit|comment|review|diff|ready|close|reopen|checkout|update-branch)\b([^\n;&|)]*)`)
	ghNr   = regexp.MustCompile(`^#?(\d{1,9})$`)
	ghRepo = regexp.MustCompile(`(?:-R|--repo)[\s=]+([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)`)
	ghAPI  = regexp.MustCompile(`\bgh\s+api\s+[^\n;&|]*?repos/([^/\s'"]+)/([^/\s'"]+)/pulls/(\d{1,9})\b`)
	// changeDir: a command that changes into a directory before what follows.
	changeDir = regexp.MustCompile(`(?:^|[\s;&|(])(?:cd|pushd|git\s+-C)\s+("[^"]*"|'[^']*'|[^\s;&|)]+)`)
	quoted    = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'[^']*'`)
	// resultID: the number of an issue or package a ghosttree tool answered with.
	resultRequestID = regexp.MustCompile(`"request_id"\s*:\s*(\d{1,9})`)
	resultPackageID = regexp.MustCompile(`"package_id"\s*:\s*(\d{1,9})`)
)

// shellTool says whether a tool runs shell commands.
func shellTool(name string) bool {
	switch name {
	case "Bash", "shell", "exec_command", "local_shell", "container.exec":
		return true
	}
	return false
}

// agentTool says whether a tool hands work to another agent, whose answer is its
// closing report.
func agentTool(name string) bool {
	if name == "Task" || name == "Agent" {
		return true
	}
	n := strings.ToLower(name)
	for _, s := range []string{"delegate_task", "task_status", "spawn_agent", "t3_thread_wait", "t3_background_wait"} {
		if strings.HasSuffix(n, s) {
			return true
		}
	}
	return false
}

// readCall reads the evidence of a tool call's input.
func readCall(t *Turn, project, tool, input string) {
	if shellTool(tool) {
		for _, n := range ghNumbers(project, input) {
			t.add(Signal{Kind: SignalGHCommand, PR: n})
		}
	}
	if gt, action := ghosttreeTool(tool, input); gt != "" {
		readGhosttreeCall(t, gt, action, input)
	}
}

// ghNumbers are the pull requests of the project that the gh commands of a shell
// command name: the number (or address) right after the verb of gh pr, and the
// number of gh api .../pulls/N. A command that names another repository counts
// for nothing, and so does one without a repository when the same command
// changes into another directory first: gh takes the repository from there.
func ghNumbers(project, input string) []int64 {
	input = strings.ReplaceAll(input, `\"`, `"`)
	elsewhere := foreignDir(project, input)
	var out []int64
	add := func(n int64) {
		if n > 0 && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	for _, m := range ghPR.FindAllStringSubmatch(input, -1) {
		n, repo := ghPositional(project, m[2])
		if r := ghRepo.FindStringSubmatch(m[2]); r != nil {
			repo = r[1]
		}
		switch {
		case n == 0:
		case repo != "" && !sameRepo(project, repo):
		case repo == "" && elsewhere:
		default:
			add(n)
		}
	}
	for _, m := range ghAPI.FindAllStringSubmatch(input, -1) {
		if (placeholder(m[1]) && !elsewhere) || sameRepo(project, m[1]+"/"+m[2]) {
			add(atoi(m[3]))
		}
	}
	return out
}

// ghPositional reads the pull request a gh pr command names: the first argument
// after the verb (after -R owner/repo when that comes first), a number or the
// address of a pull request. repo is the repository an address names. Quoted
// arguments are no number: gh pr merge --subject "fix 3 bugs" names none.
func ghPositional(project, args string) (n int64, repo string) {
	tokens := strings.Fields(quoted.ReplaceAllStringFunc(args, keepQuotedRef))
	i := 0
	for i < len(tokens) {
		switch tok := tokens[i]; {
		case tok == "-R" || tok == "--repo":
			i += 2
			continue
		case strings.HasPrefix(tok, "--repo="):
			i++
			continue
		}
		break
	}
	if i >= len(tokens) {
		return 0, ""
	}
	tok := strings.TrimRight(tokens[i], `"']}`)
	if m := ghNr.FindStringSubmatch(tok); m != nil {
		return atoi(m[1]), ""
	}
	if m := prURL.FindStringSubmatch(tok); m != nil && m[0] == strings.TrimSuffix(tok, "/") {
		return atoi(m[3]), m[1] + "/" + m[2]
	}
	return 0, ""
}

// keepQuotedRef blanks a quoted argument unless it is only a number or the
// address of a pull request (gh pr view "377").
func keepQuotedRef(q string) string {
	inner := strings.TrimSpace(q[1 : len(q)-1])
	if ghNr.MatchString(inner) || (prURL.MatchString(inner) && !strings.ContainsAny(inner, " \t")) {
		return inner
	}
	return "_"
}

// foreignDir says whether a shell command changes into a directory that is not
// the project's checkout: an absolute or parent path that does not carry the
// repository's name. A path below the current one (cd internal/store) and one
// with a variable stay in the repository.
func foreignDir(project, input string) bool {
	name := strings.ToLower(project[strings.LastIndexByte(project, '/')+1:])
	name = strings.TrimSuffix(name, ".git")
	for _, m := range changeDir.FindAllStringSubmatch(input, -1) {
		dir := strings.Trim(m[1], `"'`)
		switch {
		case dir == "" || strings.Contains(dir, "$"):
			continue
		case name != "" && strings.Contains(strings.ToLower(dir), name):
			continue
		case strings.HasPrefix(dir, "/") || strings.HasPrefix(dir, "~") || dir == "-" || dir == ".." || strings.HasPrefix(dir, "../"):
			return true
		}
	}
	return false
}

// readResult reads the evidence of a tool's answer: the addresses a shell command
// or a delegated agent printed, and what a ghosttree tool created. The output of
// a gh command about a numbered pull request adds nothing: gh pr view 377 prints
// the body, which links other pull requests; gh pr view without a number prints
// the pull request of the branch first, and only that one counts.
func readResult(t *Turn, project, tool, input, output string) {
	switch {
	case agentTool(tool):
		addURLs(t, project, output)
	case shellTool(tool):
		switch {
		case len(ghNumbers(project, input)) > 0:
		case ghPRView.MatchString(input):
			addURLs(t, project, firstURL(output))
		default:
			addURLs(t, project, output)
		}
	}
	gt, action := ghosttreeTool(tool, input)
	switch {
	case gt == "request" && action == "create":
		if m := resultRequestID.FindStringSubmatch(output); m != nil {
			t.add(Signal{Kind: SignalRequestCreated, Request: atoi(m[1])})
		}
	case gt == "package" && (action == "create" || action == "add" || action == "set"):
		if m := resultPackageID.FindStringSubmatch(output); m != nil {
			t.add(Signal{Kind: SignalPackage, Package: atoi(m[1])})
		}
	}
}

// ghPRView: gh pr view (or diff, checks) without a number reads the pull request
// of the current branch.
var ghPRView = regexp.MustCompile(`\bgh\s+pr\s+(?:view|diff|checks)\b`)

// firstURL is the first address of a pull request in a text.
func firstURL(text string) string {
	if loc := prURL.FindStringIndex(text); loc != nil {
		return text[loc[0]:loc[1]]
	}
	return ""
}

// readGhosttreeCall reads what a call of a ghosttree tool says by its input: the
// issue it works on, the package it changes and the pull request it binds.
func readGhosttreeCall(t *Turn, tool, action, input string) {
	var in struct {
		RequestID refNumber `json:"request_id"`
		PackageID refNumber `json:"package_id"`
		PR        refNumber `json:"pr"`
		Requests  []struct {
			RequestID refNumber `json:"request_id"`
		} `json:"requests"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(input)), &in) != nil {
		return
	}
	switch tool {
	case "request":
		switch action {
		case "start_work":
			t.add(Signal{Kind: SignalRequestStarted, Request: int64(in.RequestID)})
		case "criterion_met", "criterion_add", "complete":
			t.add(Signal{Kind: SignalRequestWorked, Request: int64(in.RequestID)})
		}
	case "package":
		if action != "create" && action != "add" && action != "set" {
			return
		}
		if in.PackageID > 0 {
			t.add(Signal{Kind: SignalPackage, Package: int64(in.PackageID)})
		}
		for _, r := range in.Requests {
			t.add(Signal{Kind: SignalPackage, Request: int64(r.RequestID)})
		}
		if in.PR > 0 {
			t.add(Signal{Kind: SignalPackagePR, PR: int64(in.PR), Package: int64(in.PackageID)})
		}
	}
}

// ghosttreeTool names the ghosttree tool a call reaches and its action: "request"
// and "create" for mcp__ghosttree__request {"action":"create"} as well as for the
// older mcp__ghosttree__request_create.
func ghosttreeTool(name, input string) (tool, action string) {
	n := strings.ToLower(name)
	i := strings.LastIndex(n, "ghosttree")
	if i < 0 {
		return "", ""
	}
	rest := strings.TrimLeft(n[i+len("ghosttree"):], "_.:")
	for _, base := range []string{"request", "package"} {
		if rest == base {
			var in struct {
				Action string `json:"action"`
			}
			_ = json.Unmarshal([]byte(strings.TrimSpace(input)), &in)
			return base, in.Action
		}
		if a, ok := strings.CutPrefix(rest, base+"_"); ok {
			if base == "package" && a == "update" {
				// package_update was the old name of every change of a package.
				var in struct {
					Action string `json:"action"`
				}
				_ = json.Unmarshal([]byte(strings.TrimSpace(input)), &in)
				return base, in.Action
			}
			return base, a
		}
	}
	return "", ""
}

// addURLs adds the pull requests of the project a text links to. A text with
// more than a few of them is a listing (gh pr list --json url), not the work of
// the turn.
func addURLs(t *Turn, project, text string) {
	var found []int64
	for _, m := range prURL.FindAllStringSubmatch(text, -1) {
		if !sameRepo(project, m[1]+"/"+m[2]) {
			continue
		}
		if n := atoi(m[3]); !slices.Contains(found, n) {
			found = append(found, n)
		}
	}
	if len(found) > maxURLsPerText {
		return
	}
	for _, n := range found {
		t.add(Signal{Kind: SignalPRURL, PR: n})
	}
}

// sameRepo says whether owner/repo is the project's repository.
func sameRepo(project, ownerRepo string) bool {
	if project == "" {
		return false
	}
	return strings.EqualFold(strings.TrimSuffix(project, ".git"), "github.com/"+strings.TrimSuffix(ownerRepo, ".git"))
}

// placeholder: gh api fills {owner} and :owner from the repository at hand.
func placeholder(s string) bool { return s == "{owner}" || s == ":owner" }

func atoi(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

// lineTime is the timestamp of a transcript line.
func lineTime(raw string) time.Time {
	var line struct {
		Timestamp string `json:"timestamp"`
	}
	if json.Unmarshal([]byte(raw), &line) != nil {
		return time.Time{}
	}
	at, _ := time.Parse(time.RFC3339Nano, line.Timestamp)
	return at
}

// shorten keeps the start and the end of a long answer: a proposal usually ends
// with the question the person answers.
func shorten(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	head := max / 3
	return string(r[:head]) + " … " + string(r[len(r)-(max-head-3):])
}

// refNumber reads 12, "12", "REQ-12" or "PKG-12" as 12.
type refNumber int64

func (n *refNumber) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if i := strings.LastIndexByte(s, '-'); i >= 0 {
		s = s[i+1:]
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		*n = 0
		return nil
	}
	*n = refNumber(v)
	return nil
}
