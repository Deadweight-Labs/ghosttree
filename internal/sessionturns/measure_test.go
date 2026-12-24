package sessionturns

import (
	"bufio"
	"os"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/chunktext"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// LoadClaudeTranscript reads a Claude Code JSONL file into chunks the way the
// collector stores them (role and text from chunktext, the raw line).
func loadClaudeTranscript(t *testing.T, path string) []store.Chunk {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	var out []store.Chunk
	for sc.Scan() {
		line := sc.Text()
		p := chunktext.ParseClaudeLine([]byte(line))
		role := p.Role
		if role == "" {
			role = "other"
		}
		out = append(out, store.Chunk{Seq: len(out), Role: role, Text: p.Text, Raw: line})
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// A measurement on a real transcript, run by hand (REQ-881, KN-5900):
//
//	GHOSTTREE_TURNS_TRANSCRIPT=~/.claude/projects/<dir>/<session>.jsonl go test -run TestMeasureTurns -v ./internal/sessionturns/
//
// It prints how many messages were typed, how many characters they hold and how
// many turns each kind of evidence assigns.
func TestMeasureTurns(t *testing.T) {
	path := os.Getenv("GHOSTTREE_TURNS_TRANSCRIPT")
	if path == "" {
		t.Skip("set GHOSTTREE_TURNS_TRANSCRIPT to a Claude Code transcript")
	}
	turns := Segment("claude-code", project, loadClaudeTranscript(t, path))
	typed, chars, one, several, none := 0, 0, 0, 0, 0
	kinds := map[string]int{}
	for _, x := range turns {
		if x.N == 0 {
			continue
		}
		typed++
		chars += len([]rune(x.Message))
		switch n := len(x.PRs()); {
		case n == 1:
			one++
		case n > 1:
			several++
		case len(x.Requests())+len(x.Packages()) == 0:
			none++
		}
		seen := map[string]bool{}
		for _, s := range x.Signals {
			if !seen[s.Kind] {
				seen[s.Kind] = true
				kinds[s.Kind]++
			}
		}
		t.Logf("[%d] prs=%v reqs=%v pkgs=%v %s", x.N, x.PRs(), x.Requests(), x.Packages(), strings.ReplaceAll(cutRunes(x.Message, 70), "\n", " "))
	}
	t.Logf("typed messages %d, %d characters; one PR %d, several %d, only issues/packages %d, nothing %d", typed, chars, one, several, typed-one-several-none, none)
	t.Logf("turns per kind of evidence (git events need the server): %v", kinds)
}

func cutRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
