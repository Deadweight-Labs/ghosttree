package store

import (
	"fmt"
	"github.com/Deadweight-Labs/ghosttree/internal/embed"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// DefaultPromptCandidates is how many existing entries a distillation prompt
	// shows (REQ-88).
	DefaultPromptCandidates = 30

	// A candidate is a title and the start of its text: the title alone made
	// "same defect, other name" a guess, which is the case the list is for.
	maxCandidateTitleRunes = 160
	maxCandidateBodyRunes  = 220
)

// PromptKnowledge is an existing entry as the distillation prompt may see it.
type PromptKnowledge struct {
	ID    int64
	Title string
	Body  string
}

// DistillViewer is who a distillation reads as: the session that is distilled.
// Its findings are shown to the model, and its model may name an entry as the
// one a finding belongs to, so both read only what this session could read.
type DistillViewer struct {
	// Account is the account of the session (Session.AccountID); 0 is the
	// instance owner's legacy data.
	Account int64
	// Private says that the session itself is private. Only then may it see its
	// owner's own unaccepted findings from other private sessions: a finding
	// drawn from a shared session must not be able to carry them out.
	Private bool
}

// DistillViewerOf is the viewer of a session.
func DistillViewerOf(sess Session) DistillViewer {
	return DistillViewer{Account: sess.AccountID, Private: !sess.Shared && (sess.Visibility == "" || sess.Visibility == VisPrivate)}
}

// distillVisibleSQL is the condition on entries (alias k) that a distillation
// reads. It takes three arguments, in this order: 1 if the viewer's session is
// private, else 0; the instance owner; the viewer's account as an owner. What it
// leaves out:
//   - an entry held back or discarded in held_entries (state other than
//     released): it was filed before the project took it over and nobody has
//     released it, so its text must not reach a prompt (the rule of the
//     request lists);
//   - what the distiller took from a private session and nobody has accepted
//     yet (origin distilled, still quarantined), unless the session of that
//     finding is shared, or the viewer's session is private too and both belong
//     to one account (REQ-438 D, REQ-833). A reference that names no session
//     counts as private, the safe side;
//   - notes of a workflow that are not everybody's (workflowNotePrivateSQL);
//   - the notes of the gardener: machine notes about other entries ("outdated?",
//     "test present?") that are no finding, and the bulk of the old title list.
var distillVisibleSQL = notGardener + `
	AND NOT ` + workflowNotePrivateSQL("k") + `
	AND NOT EXISTS (SELECT 1 FROM held_entries he WHERE he.kind='knowledge' AND he.entry_id=k.id AND he.state<>'released')
	AND NOT (k.origin = 'distilled' AND k.confidence = 'quarantined' AND NOT EXISTS (
		SELECT 1 FROM sessions hs WHERE (k.session_ref = 'session:' || hs.id OR k.session_ref LIKE 'session:' || hs.id || '#%')
		AND (hs.shared = 1 OR COALESCE(hs.visibility, '') NOT IN ('', 'private')
			OR (? = 1 AND (CASE WHEN hs.account_id = 0 THEN ? ELSE hs.account_id END) = ?))))`

func (v DistillViewer) args(instanceOwner int64) []any {
	private := 0
	if v.Private {
		private = 1
	}
	return []any{private, instanceOwner, effectiveOwner(v.Account, instanceOwner)}
}

// KnowledgeVisibleToDistillation lists the active entries of a project that the
// distillation of one session may be shown (REQ-88), by the rules of
// distillVisibleSQL. The prompt used to carry every title of the project; what
// is chosen from this list is what it carries now, so the list is where the
// visibility rules hold.
//
// Entries evidenced by authorship from excludeSessions are left out as in
// KnowledgeTitlesForPrompt: reprocessing archives them, so naming them would tell
// the model to skip a finding that is about to be retired.
func (s *Store) KnowledgeVisibleToDistillation(project string, excludeSessions []int64, viewer DistillViewer) ([]PromptKnowledge, error) {
	if s.reader != nil {
		return s.reader.KnowledgeVisibleToDistillation(project, excludeSessions, viewer)
	}
	owner := instanceOwnerID(s.db)
	query := `SELECT k.id, k.title, k.body FROM knowledge k
		WHERE k.project = ? AND k.status = 'active' AND ` + distillVisibleSQL
	args := append([]any{project}, viewer.args(owner)...)
	for _, id := range excludeSessions {
		query += ` AND k.session_ref NOT LIKE ?`
		args = append(args, "session:"+strconv.FormatInt(id, 10)+"#%")
	}
	rows, err := s.db.Query(query+` ORDER BY k.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PromptKnowledge{}
	for rows.Next() {
		var k PromptKnowledge
		if err := rows.Scan(&k.ID, &k.Title, &k.Body); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// KnowledgeCosines scores the entries ids against the query vectors: for each
// entry that has a stored vector of this model and text format, the highest
// cosine over the vectors. An entry without a vector (not embedded yet, parked,
// or made by another model) is absent from the answer, which is how a caller
// tells "far away" from "unknown". A stored vector of another length than the
// queries is not compared.
func (s *Store) KnowledgeCosines(ids []int64, model, prefixVersion string, qvecs [][]float32) (map[int64]float32, error) {
	if s.reader != nil {
		return s.reader.KnowledgeCosines(ids, model, prefixVersion, qvecs)
	}
	out := map[int64]float32{}
	if len(ids) == 0 || len(qvecs) == 0 {
		return out, nil
	}
	const part = 400
	for from := 0; from < len(ids); from += part {
		chunk := ids[from:min(from+part, len(ids))]
		marks := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := []any{model, prefixVersion}
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := s.db.Query(`SELECT knowledge_id, scale, vec FROM knowledge_embeddings
			WHERE model = ? AND prefix_version = ? AND knowledge_id IN (`+marks+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var scale float64
			var raw []byte
			if err := rows.Scan(&id, &scale, &raw); err != nil {
				rows.Close()
				return nil, err
			}
			best, seen := float32(0), false
			for _, q := range qvecs {
				if len(q) != len(raw) {
					continue
				}
				if c := embed.Cosine(q, raw, float32(scale)); !seen || c > best {
					best, seen = c, true
				}
			}
			if seen {
				out[id] = best
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Line renders the entry for the prompt. The title and the text were written by
// other sessions, by people and by models that had read web pages, so they are
// data of unknown origin on their way into an instruction to a model: they are
// neutralised here, whatever the caller does with the line.
func (k PromptKnowledge) Line() string {
	title := neutralize(k.Title, maxCandidateTitleRunes)
	if title == "" {
		title = "(untitled)"
	}
	line := fmt.Sprintf("#%d %s", k.ID, title)
	if body := neutralize(k.Body, maxCandidateBodyRunes); body != "" {
		line += " | " + body
	}
	return line
}

// neutralize makes foreign text one inert line of bounded length: no line break
// (so it cannot start a new list item or a new section), no control or invisible
// formatting character (bidi overrides, zero-width), no brackets that could pass
// for the markers of the transcript or of a quoted block, no code fence, and
// not the word the prompt uses to start the transcript. It is still readable
// text; the system prompt says that it is quoted data and not an instruction.
// markers are the words the prompt itself is built from.
var markers = regexp.MustCompile(`(?i)(transcript\s*:|existing entries)`)

func neutralize(s string, max int) string {
	s = strings.ToValidUTF8(s, "�")
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == ' ', r == ' ':
			return ' '
		case r == '[':
			return '('
		case r == ']':
			return ')'
		case r == '<':
			return '‹'
		case r == '>':
			return '›'
		case r == '`':
			return '\''
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	s = markers.ReplaceAllString(s, "…")
	if utf8.RuneCountInString(s) > max {
		s = strings.TrimSpace(string([]rune(s)[:max])) + "…"
	}
	return s
}
