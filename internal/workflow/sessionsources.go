package workflow

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/redact"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/Deadweight-Labs/ghosttree/internal/transcript"
)

// What a session did beside what its person typed (REQ-833, AC-833.8): the
// files its agent edited and the commands it ran, read from the tool calls of
// the transcript, and what sub-agents reported back. They are evidence that
// something was done where no commit shows it (local directories), and context
// for the model. They are the agent's word: the inputs that carry them are
// marked Foreign, so they never lead to an automatic approval, and a wish is
// never taken from them.

// Limits of the lines a session contributes.
const (
	maxChangeLines = 80
	maxChangeChars = 200
	// maxRunLines and maxRunChars bound the commands among the changes: the
	// files show the work, a command line is mostly how it was checked (REQ-881).
	maxRunLines      = 20
	maxRunChars      = 120
	maxAgentReports  = 12
	maxAgentChars    = 600
	changeEditPrefix = "edit "
	changeRunPrefix  = "run "
)

// sessionChanges lists, without repeats, the files the agent wrote or edited
// ("edit <path>") in the order they happened, then the first commands it ran
// ("run <command>").
func sessionChanges(harness string, chunks []store.Chunk) []string {
	var edits, runs []string
	seen := map[string]bool{}
	add := func(line string) {
		if line == "" || seen[line] {
			return
		}
		seen[line] = true
		if strings.HasPrefix(line, changeRunPrefix) {
			if len(runs) < maxRunLines {
				runs = append(runs, line)
			}
			return
		}
		if len(edits) < maxChangeLines-maxRunLines {
			edits = append(edits, line)
		}
	}
	for _, c := range chunks {
		if c.Role == "user" || !strings.Contains(c.Raw, "tool_use") && !strings.Contains(c.Raw, "function_call") && !strings.Contains(c.Raw, "CommandExecution") && !strings.Contains(c.Raw, "custom_tool_call") {
			continue
		}
		for _, b := range transcript.Parse(harness, c.Seq, c.Raw).Blocks {
			if b.Kind != transcript.KindTool {
				continue
			}
			switch {
			case len(b.Diff) > 0:
				for _, d := range b.Diff {
					add(changeEditPrefix + cut(oneLine(d.Path), maxChangeChars))
				}
			case b.Tool == "Bash" || b.Tool == "shell" || b.Tool == "exec_command" || b.Tool == "local_shell":
				add(changeRunPrefix + cut(oneLine(redact.Redact(b.Input)), maxRunChars))
			}
		}
	}
	return append(edits, runs...)
}

var (
	taskNotification = regexp.MustCompile(`(?s)<task-notification[^>]*>(.*?)</task-notification>`)
	taskSummary      = regexp.MustCompile(`(?s)<summary>(.*?)</summary>`)
	taskResult       = regexp.MustCompile(`(?s)<result>(.*?)</result>`)
)

// subAgentReports are the results sub-agents handed back, from the task
// notifications of the transcript: the summary line and the start of the
// result. A task notification is no wish, and the filter for what a person
// typed leaves it out; here it is context only.
func subAgentReports(chunks []store.Chunk) []string {
	var out []string
	for _, c := range chunks {
		if c.Role != "user" || !strings.Contains(c.Text, "<task-notification") {
			continue
		}
		for _, m := range taskNotification.FindAllStringSubmatch(c.Text, -1) {
			summary, result := "", ""
			if s := taskSummary.FindStringSubmatch(m[1]); s != nil {
				summary = oneLine(s[1])
			}
			if r := taskResult.FindStringSubmatch(m[1]); r != nil {
				result = cut(oneLine(r[1]), maxAgentChars)
			}
			if summary == "" && result == "" {
				continue
			}
			line := summary
			if result != "" {
				line = strings.TrimSpace(fmt.Sprintf("%s: %s", summary, result))
			}
			out = append(out, line)
			if len(out) >= maxAgentReports {
				return out
			}
		}
	}
	return out
}

// changedFiles are the paths of the "edit" lines of a session's changes.
func changedFiles(changes []string) []string {
	var out []string
	for _, l := range changes {
		if p, ok := strings.CutPrefix(l, changeEditPrefix); ok && p != "" {
			out = append(out, p)
		}
	}
	return out
}
