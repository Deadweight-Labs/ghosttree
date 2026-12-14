package mcpserver

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/collector"
	"github.com/Deadweight-Labs/ghosttree/internal/ghost"
	"github.com/Deadweight-Labs/ghosttree/internal/gitsafe"
	"github.com/Deadweight-Labs/ghosttree/internal/originctx"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type DescribeInput struct {
	Path string `json:"path" jsonschema:"repository-relative path this describes, \".\" for the root; absolute when the file is in another worktree of this repo"`
	// omitempty ist hier keine Kosmetik. Ohne es steht das Feld als Pflichtfeld
	// im generierten Schema, und der nothing_to_say-Aufruf, den die
	// Werkzeugbeschreibung verspricht, würde vom SDK abgewiesen, bevor der
	// Handler ihn sieht — derselbe Fehler, der context_search einmal vier grüne
	// Tests und ein für Agenten unbenutzbares Werkzeug bescherte (#846). Dass
	// eins von beiden dasein muss, prüft deshalb der Handler.
	Description  string `json:"description,omitempty" jsonschema:"what this file or directory does — purpose, invariants, what went wrong here before, what it hangs together with. No length limit; this is the text that would otherwise become a header comment"`
	NothingToSay bool   `json:"nothing_to_say,omitempty" jsonschema:"set this instead of description when you have read the path and there is nothing to record that is not already in the code. It notes that the path was looked at, bound to the current contents, so later passes skip it until the file changes. Preferable to a description that restates the source: an empty entry costs nothing, a restatement costs trust in every other description"`
}

// normalizeGhostPath nimmt entgegen, was ein Agent tippt, und lässt nur zu, was
// im Repo liegt. Dieselbe Prüfung wie activation.normalizeRel, plus das
// Verbot, in den Ghost-Baum selbst zu schreiben.
func normalizeGhostPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || p == "." {
		return "", nil
	}
	if strings.HasPrefix(p, "/") || strings.Contains(p, `\`) {
		return "", fmt.Errorf("path must be repository-relative and slash-normalized: %q", p)
	}
	clean := path.Clean(p)
	if clean == "." {
		return "", nil
	}
	for _, part := range strings.Split(clean, "/") {
		if part == ".." {
			return "", fmt.Errorf("path escapes the repository: %q", p)
		}
	}
	if clean == ".ghosttree" || strings.HasPrefix(clean, ".ghosttree/") {
		return "", fmt.Errorf("%q is the ghost tree itself, not something to describe", p)
	}
	return clean, nil
}

func (s *Server) handleDescribe(ctx context.Context, _ *mcp.CallToolRequest, in DescribeInput) (*mcp.CallToolResult, any, error) {
	hasText := strings.TrimSpace(in.Description) != ""
	switch {
	case !hasText && !in.NothingToSay:
		return nil, nil, fmt.Errorf("either description or nothing_to_say is required — " +
			"the description is the text that would otherwise become a comment")
	case hasText && in.NothingToSay:
		// Beides zugleich meint zwei verschiedene Dinge. Stillschweigend eins zu
		// wählen hiesse, entweder eine Beschreibung zu verwerfen oder einen
		// Review zu erfinden.
		return nil, nil, fmt.Errorf("description and nothing_to_say are mutually exclusive")
	}
	root, rel, branch, err := s.describeTarget(ctx, in.Path)
	if err != nil {
		return nil, nil, err
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) && !filepath.IsAbs(strings.TrimSpace(in.Path)) {
			return nil, nil, fmt.Errorf("cannot describe %q: there is no such path under %s, the checkout this session started in. "+
				"If you work in another worktree of this repository, pass the absolute path", in.Path, root)
		}
		return nil, nil, fmt.Errorf("cannot describe %q: %w", in.Path, err)
	}
	if !info.IsDir() {
		if err := trackedInRepo(root, rel); err != nil {
			return nil, nil, err
		}
	}

	if in.NothingToSay {
		// Nur für Dateien. Ein Verzeichnis hat keinen Blob, an den die
		// Entscheidung sich binden liesse, und "nichts zu sagen" ist dort auch
		// selten wahr: was ein Verzeichnis zusammenhält, steht in keiner seiner
		// Dateien.
		if info.IsDir() {
			return nil, nil, fmt.Errorf("nothing_to_say is for files; a directory has no blob to bind the decision to, " +
				"and what holds a directory together is in none of its files")
		}
		_, blob, _, err := ghost.HashFile(full)
		if err != nil {
			return nil, nil, err
		}
		if err := s.client.PutGhostReview(store.GhostReview{
			Project: s.ctxAxes.Project, Path: rel, GitBlob: blob}); err != nil {
			return nil, nil, err
		}
		if s.afterWrite != nil {
			s.afterWrite()
		}
		return textResult(fmt.Sprintf("vermerkt: %s — angesehen, nichts zu sagen", rel)), nil, nil
	}

	g := store.GhostFile{Project: s.ctxAxes.Project, Path: rel, Description: in.Description, Harness: "mcp", Branch: branch}
	if info.IsDir() {
		names, err := ghost.ChildNames(full)
		if err != nil {
			return nil, nil, err
		}
		g.Kind, g.ContentSHA = "dir", ghost.HashDir(names)
	} else {
		if binary, err := looksBinary(full); err != nil {
			return nil, nil, err
		} else if binary {
			return nil, nil, fmt.Errorf("%q is a binary file; a description would have nothing to describe", in.Path)
		}
		sha, blob, lines, err := ghost.HashFile(full)
		if err != nil {
			return nil, nil, err
		}
		g.Kind, g.ContentSHA, g.GitBlob, g.LineCount = "file", sha, blob, lines
	}

	if _, err := s.client.PutGhost(g); err != nil {
		return nil, nil, err
	}
	msg := fmt.Sprintf("beschrieben: %s [%s]", rel, g.Kind)
	if hint := undescribedAncestor(s, rel); hint != "" {
		msg += "\n" + hint
	}
	if s.afterWrite != nil {
		s.afterWrite()
	}
	return textResult(msg), nil, nil
}

// describeTarget finds the checkout a path to describe lies in, the path
// relative to it, and the branch level the description goes to.
//
// A relative path is meant against the checkout this server started in. An
// agent that was sent into another worktree of the same repository knows
// nothing of that: its file exists, the server looks for it in the first
// checkout and reports it missing. An absolute path names the checkout itself,
// and with it the branch the description belongs to. Another project is
// refused, the description would be filed under the wrong one.
func (s *Server) describeTarget(ctx context.Context, given string) (root, rel, branch string, err error) {
	given = strings.TrimSpace(given)
	if !filepath.IsAbs(given) {
		if rel, err = normalizeGhostPath(given); err != nil {
			return "", "", "", err
		}
		if s.repoRoot == "" {
			return "", "", "", fmt.Errorf("this session is not inside a repository, so there is no path to attach a description to")
		}
		return s.repoRoot, rel, s.ghostBranch(), nil
	}
	abs := filepath.Clean(given)
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	dir := abs
	if info, err := os.Stat(abs); err != nil || !info.IsDir() {
		dir = filepath.Dir(abs)
	}
	g := collector.ResolveGitContext(dir)
	if g.Root == "" {
		return "", "", "", fmt.Errorf("cannot describe %q: it is not inside a git checkout", given)
	}
	if g.Project == "" || g.Project != s.ctxAxes.Project {
		return "", "", "", fmt.Errorf("cannot describe %q: it belongs to %s, this session to %s", given, orUnknown(g.Project), orUnknown(s.ctxAxes.Project))
	}
	top := g.Root
	if real, err := filepath.EvalSymlinks(top); err == nil {
		top = real
	}
	inside, err := filepath.Rel(top, abs)
	if err != nil {
		return "", "", "", fmt.Errorf("cannot describe %q: %w", given, err)
	}
	if rel, err = normalizeGhostPath(filepath.ToSlash(inside)); err != nil {
		return "", "", "", err
	}
	if top == s.repoRoot {
		return top, rel, s.ghostBranch(), nil
	}
	if g.Branch != "" && !collector.IsDefaultBranch(ctx, top, g.Branch) {
		branch = g.Branch
	}
	return top, rel, branch, nil
}

func orUnknown(project string) string {
	if project == "" {
		return "no project"
	}
	return project
}

// trackedInRepo weist ab, was `git ls-files` nicht kennt.
//
// Der Baum wird aus genau dieser Liste gebaut. Eine Beschreibung für etwas, das
// dort nicht vorkommt, landet in der Datenbank, wird vom Hook ausgeliefert und
// ist im Baum nirgends zu finden — jemand hätte sie geschrieben und nie
// wiedergefunden. Beim Schreiben nein zu sagen ist ehrlicher als still zu
// verlieren.
//
// Verzeichnisse sind ausgenommen: git führt keine Verzeichnisse, und der Baum
// leitet sie aus den Pfaden ihrer Dateien ab.
func trackedInRepo(repoRoot, rel string) error {
	if rel == "" {
		return nil
	}
	err := gitsafe.Command("-C", repoRoot, "ls-files", "--error-unmatch", "--", rel).Run()
	if err == nil {
		return nil
	}
	return fmt.Errorf("%q ist nicht versioniert — der Ghost-Baum hat die Form von `git ls-files`, "+
		"eine Beschreibung dafür wäre nirgends wiederzufinden. Beschreibe den Pfad, sobald er im Repo ist", rel)
}

// firstMentionOf sagt, ob dieser Pfad in dieser Sitzung schon genannt wurde,
// und merkt ihn dabei vor.
//
// Der Zustand liegt im Prozess und nicht in der Datenbank, weil der MCP-Server
// die Sitzung IST: er startet mit ihr und endet mit ihr. Der PreToolUse-Hook
// braucht dafür ghost_deliveries, weil dort je Werkzeugaufruf ein eigener,
// kurzlebiger Prozess läuft — hier wäre dieselbe Runde über den Server nur
// Netzverkehr für eine Frage, die dieser Prozess selbst beantworten kann.
//
// Unter dem Schloss, weil das go-sdk Werkzeugaufrufe asynchron behandelt
// (jsonrpc2.Async in server.go): zwei handleDescribe können gleichzeitig
// laufen, und eine ungeschützte Map darunter ist kein theoretisches Rennen,
// sondern ein "concurrent map writes"-Absturz mitten in einer Sitzung.
func (s *Server) firstMentionOf(path string) bool {
	s.mentionedMu.Lock()
	defer s.mentionedMu.Unlock()
	if s.mentioned == nil {
		s.mentioned = map[string]bool{}
	}
	if s.mentioned[path] {
		return false
	}
	s.mentioned[path] = true
	return true
}

// undescribedAncestor stupst den Baum von unten nach oben voll. Wer gerade eine
// Datei beschrieben hat, weiss meistens auch, was ihr Verzeichnis tut.
//
// Jeder Pfad wird höchstens einmal je Sitzung genannt. Ohne das antwortete beim
// Beschreiben von fünfzehn Dateien am Stück jede einzelne mit demselben Satz —
// genau das Rauschen, gegen das die Auslieferung mit ihrer Einmal-je-Sitzung-
// Regel antritt.
func undescribedAncestor(s *Server, rel string) string {
	tree, err := s.client.GhostTreeAt(s.ctxAxes.Project, "", s.currentAxes())
	if err != nil {
		return ""
	}
	have := map[string]bool{}
	for _, g := range tree {
		have[g.Path] = true
	}
	parents := store.ParentPaths(rel)
	for i := len(parents) - 1; i >= 0; i-- {
		if !have[parents[i]] {
			if !s.firstMentionOf(parents[i]) {
				return ""
			}
			name := parents[i]
			if name == "" {
				name = "die Repo-Wurzel"
			}
			return fmt.Sprintf("hinweis: %s hat noch keine Beschreibung", name)
		}
	}
	return ""
}

// looksBinary prüft die ersten 8 KB auf ein Nullbyte — dasselbe grobe Kriterium,
// das git benutzt. Gut genug, um Bilder und Binärdateien abzuweisen.
func looksBinary(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	buf := make([]byte, 8000)
	n, _ := f.Read(buf)
	for _, b := range buf[:n] {
		if b == 0 {
			return true, nil
		}
	}
	return false, nil
}

type HistoryInput struct {
	Path  string `json:"path" jsonschema:"repository-relative path whose earlier descriptions to read; \".\" for the repository root"`
	Limit int    `json:"limit,omitempty" jsonschema:"how many earlier versions to consider, newest first; omit for all"`
	Full  bool   `json:"full,omitempty" jsonschema:"return each earlier version in full instead of what changed between them; costs far more context, so ask for it only when the wording of an old version is the point"`
}

func (s *Server) handleFileHistory(ctx context.Context, _ *mcp.CallToolRequest, in HistoryInput) (*mcp.CallToolResult, any, error) {
	rel, err := normalizeGhostPath(in.Path)
	if err != nil {
		return nil, nil, err
	}
	// Die Kette statt der blossen Historie: der Nachfolger der neuesten
	// abgelösten Fassung ist die Beschreibung, die heute gilt, und ohne sie
	// gäbe es bei genau einer Vorfassung nichts zu vergleichen.
	chain, err := s.client.GhostChain(s.ctxAxes.Project, rel, in.Limit)
	if err != nil {
		return nil, nil, err
	}
	return textResult(renderHistory(rel, chain, in.Full)), nil, nil
}

func shortDate(ts string) string {
	if len(ts) >= 10 {
		return ts[:10]
	}
	return ts
}

// renderGhostHit ist eine Zeile je Treffer, wie bei den übrigen Trefferarten.
// oneLine plättet den Body: zwanzig mehrzeilige Beschreibungen in einer
// Trefferliste sind keine Liste mehr.
func renderGhostHit(g store.GhostFile) string {
	body := oneLine(g.Description)
	if len([]rune(body)) > snippetChars {
		body = string([]rune(body)[:snippetChars]) + "…"
	}
	name := g.Path
	if name == "" {
		name = "(Repo-Wurzel)"
	}
	label := g.Kind
	if g.Match != "" {
		// Found by meaning, not by the words of the query: say so, the reader
		// should weigh it differently from an exact word hit.
		label += "|match:" + g.Match
	}
	return fmt.Sprintf("- %s [%s%s%s] — %s\n", name, label, anchorLabel(g.GitAnchor), originctx.Label(g.OriginContext, g.DescribedAt), body)
}

// ghostBranch ist die Ebene, auf die eine Beschreibung jetzt geschrieben wird:
// auf einem Feature-Branch dessen Name (sie gilt dort und in abgezweigten
// Branches und geht beim Merge auf den Base-Branch), auf dem Default-Branch
// oder ohne Git-Stand die Projektebene (leer).
func (s *Server) ghostBranch() string {
	if s.live == nil {
		return ""
	}
	if l := s.live(); l.Branch != "" && !l.Trunk {
		return l.Branch
	}
	return ""
}

// ExemptInput is the call that says a path or a pattern needs no description,
// and why (REQ-433).
type ExemptInput struct {
	Path      string `json:"path" jsonschema:"repository-relative file, directory or glob (* within one segment, ** across segments; a pattern without a slash matches the name anywhere). Temporary exemptions take one file"`
	Reason    string `json:"reason" jsonschema:"why this path needs no description, in a sentence the next agent can judge (for example: generated by protoc, fixtures only)"`
	Temporary bool   `json:"temporary,omitempty" jsonschema:"set it for a decision about one file that should be made again later: it ends when the file changes markedly, at until, or when request_id is done. Without it the exemption is permanent for the path or pattern until someone takes it back"`
	Until     string `json:"until,omitempty" jsonschema:"temporary only: expiry date, YYYY-MM-DD"`
	RequestID int64  `json:"request_id,omitempty" jsonschema:"temporary only: the number of a request (REQ-n as n); the exemption ends when it is done"`
}

func (s *Server) handleExempt(ctx context.Context, _ *mcp.CallToolRequest, in ExemptInput) (*mcp.CallToolResult, any, error) {
	pattern, err := ghost.CleanPath(in.Path, ghost.MaxPatternLen)
	if err != nil {
		return nil, nil, fmt.Errorf("path must be a repository-relative file, directory or pattern of at most 256 characters, without .. segments")
	}
	if in.Temporary && ghost.HasGlob(pattern) {
		return nil, nil, fmt.Errorf("a temporary exemption is for one file, not a pattern")
	}
	if strings.TrimSpace(in.Reason) == "" {
		return nil, nil, fmt.Errorf("a reason is required: the next agent that meets this path reads it")
	}
	req := ghost.ExemptionRequest{Project: s.ctxAxes.Project, Pattern: pattern, Kind: store.ExemptPermanent, Reason: in.Reason}
	if in.Temporary {
		req.Kind = store.ExemptTemporary
		if s.repoRoot == "" {
			return nil, nil, fmt.Errorf("this session is not inside a repository")
		}
		_, blob, _, err := ghost.HashFile(filepath.Join(s.repoRoot, filepath.FromSlash(pattern)))
		if err != nil {
			return nil, nil, fmt.Errorf("a temporary exemption is for one file of this checkout: %w", err)
		}
		req.GitBlob, req.RequestID = blob, in.RequestID
		if in.Until != "" {
			day, err := time.Parse("2006-01-02", in.Until)
			if err != nil {
				return nil, nil, fmt.Errorf("until is YYYY-MM-DD")
			}
			req.ExpiresAt = day.UTC().Format(time.RFC3339)
		}
	} else if in.Until != "" || in.RequestID != 0 {
		return nil, nil, fmt.Errorf("until and request_id belong to a temporary exemption")
	}
	id, err := s.client.ExemptGhost(req)
	if err != nil {
		return nil, nil, err
	}
	if s.afterWrite != nil {
		s.afterWrite()
	}
	return textResult(fmt.Sprintf("ausgenommen (%s): %s — Nr. %d, zurücknehmen mit `ctx ghost unexempt %d`", req.Kind, pattern, id, id)), nil, nil
}
