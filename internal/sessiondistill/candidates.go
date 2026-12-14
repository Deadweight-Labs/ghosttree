package sessiondistill

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/knowdup"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The prompt used to carry the title of every active entry of the project, one
// line each: about 35k tokens per session on production (1220 entries), growing
// with the stock, and so long that it blurred what it was there for. It now
// carries the entries that resemble this session, and only those (REQ-88,
// KN-5746).
const (
	// DefaultCandidates is how many existing entries a prompt shows.
	DefaultCandidates = store.DefaultPromptCandidates

	// The session is asked about with a few windows of its text, not all of it:
	// the embedding model reads about a thousand characters. The opening says what
	// the person wanted, the end what came of it, and the longest answers carry the
	// findings.
	maxQueryTexts    = 5
	queryWindowRunes = 1000
	// maxWordRunes bounds the text the word filter reads.
	maxWordRunes = 30000
	// queryTimeout bounds one query vector. The first failure ends the
	// embedding: a server that is down is not asked five times.
	queryTimeout = 20 * time.Second
)

// How the candidates were chosen.
const (
	// ModeEmbedding: by the cosine of stored vectors and the session's query
	// vectors, completed by the word filter for entries that have no vector yet.
	ModeEmbedding = "embedding"
	// ModeWords: by the word filter alone, because no embedding was available. It
	// is a smaller list, never the full one.
	ModeWords = "words"
	// ModeNone: the project has no entry this session may be shown.
	ModeNone = "none"
)

// QueryEmbedder turns text into a unit vector; *embed.Client is the usual
// implementation, and the same interface hybrid search uses.
type QueryEmbedder interface {
	Model() string
	PrefixVersion() string
	Query(ctx context.Context, q string) ([]float32, error)
}

// CandidateSource is what the selection reads from the store.
type CandidateSource interface {
	KnowledgeVisibleToDistillation(project string, excludeSessions []int64, viewer store.DistillViewer) ([]store.PromptKnowledge, error)
	KnowledgeCosines(ids []int64, model, prefixVersion string, qvecs [][]float32) (map[int64]float32, error)
}

// Candidates chooses, for one session, the existing entries its prompt shows.
type Candidates struct {
	Source CandidateSource
	// Embedder is nil for a server without an embedding configuration; the word
	// filter then chooses.
	Embedder QueryEmbedder
	// K is how many entries a prompt shows; zero means DefaultCandidates.
	K int

	// down is the first failure of the embedding server. After it the server is
	// not asked again for the rest of the run: a batch of sessions would otherwise
	// wait for the timeout once each. A new run asks again.
	down string
}

// Selection is the answer: the finished lines for the prompt and what is known
// about how they were chosen.
type Selection struct {
	// Lines are "#id title | start of the text", most similar first.
	Lines []string
	IDs   []int64
	// Visible is how many entries this session could have been shown.
	Visible int
	Mode    string
	// Fallback says why the embedding was not used, when it was configured.
	Fallback string
}

// Chars is the length of the lines as they stand in the prompt.
func (s Selection) Chars() int {
	n := 0
	for _, l := range s.Lines {
		n += len(l) + len("\n- ")
	}
	return n
}

func (c *Candidates) k() int {
	if c.K > 0 {
		return c.K
	}
	return DefaultCandidates
}

// Select chooses the candidates for a session of a project. account is the
// account of that session (store.Session.AccountID); exclude are the sessions of
// the same submission, whose own entries are about to be archived.
func (c *Candidates) Select(ctx context.Context, project string, viewer store.DistillViewer, exclude []int64, chunks []store.Chunk) (Selection, error) {
	visible, err := c.Source.KnowledgeVisibleToDistillation(project, exclude, viewer)
	if err != nil {
		return Selection{}, err
	}
	sel := Selection{Visible: len(visible), Mode: ModeNone}
	if len(visible) == 0 {
		return sel, nil
	}
	byID := make(map[int64]store.PromptKnowledge, len(visible))
	for _, k := range visible {
		byID[k.ID] = k
	}
	queries, wordText := sessionTexts(chunks)
	k := c.k()

	var ranked []int64
	cosines := map[int64]float32{}
	switch {
	case c.Embedder == nil:
	case c.down != "":
		sel.Fallback = c.down
	default:
		var serverDown bool
		cosines, sel.Fallback, serverDown = c.cosines(ctx, visible, queries)
		if serverDown {
			c.down = sel.Fallback
		}
	}
	if len(cosines) == 0 {
		sel.Mode = ModeWords
		ranked = wordRank(wordText, visible, k)
	} else {
		sel.Mode = ModeEmbedding
		// An entry without a vector (written since the embedding job last ran, or
		// parked by it) cannot win on meaning; leaving it out would hide the newest
		// entries, which are the likeliest to be repeated. A third of the places is
		// the most the word filter may take.
		var unembedded []store.PromptKnowledge
		var embedded []int64
		for _, v := range visible {
			if _, ok := cosines[v.ID]; ok {
				embedded = append(embedded, v.ID)
			} else {
				unembedded = append(unembedded, v)
			}
		}
		byWords := wordRank(wordText, unembedded, max(1, k/3))
		slices.SortFunc(embedded, func(a, b int64) int {
			switch {
			case cosines[a] > cosines[b]:
				return -1
			case cosines[a] < cosines[b]:
				return 1
			}
			return int(a - b)
		})
		ranked = append(ranked, embedded[:min(len(embedded), k-len(byWords))]...)
		ranked = append(ranked, byWords...)
	}
	for _, id := range ranked[:min(len(ranked), k)] {
		sel.IDs = append(sel.IDs, id)
		sel.Lines = append(sel.Lines, byID[id].Line())
	}
	return sel, nil
}

// cosines embeds the query texts and scores the visible entries. A non-empty
// reason says why there are no scores.
func (c *Candidates) cosines(ctx context.Context, visible []store.PromptKnowledge, queries []string) (scores map[int64]float32, reason string, serverDown bool) {
	var vecs [][]float32
	for _, q := range queries {
		qctx, cancel := context.WithTimeout(ctx, queryTimeout)
		v, err := c.Embedder.Query(qctx, q)
		cancel()
		if err != nil {
			if len(vecs) == 0 {
				return nil, "embedding server: " + err.Error(), true
			}
			break
		}
		vecs = append(vecs, v)
	}
	if len(vecs) == 0 {
		return nil, "nothing to embed", false
	}
	ids := make([]int64, len(visible))
	for i, v := range visible {
		ids[i] = v.ID
	}
	scores, err := c.Source.KnowledgeCosines(ids, c.Embedder.Model(), c.Embedder.PrefixVersion(), vecs)
	if err != nil {
		return nil, "reading vectors: " + err.Error(), false
	}
	if len(scores) == 0 {
		return nil, "no entry has a vector of this model", false
	}
	return scores, "", false
}

func wordRank(text string, items []store.PromptKnowledge, k int) []int64 {
	if len(items) == 0 || strings.TrimSpace(text) == "" {
		return nil
	}
	in := make([]knowdup.Item, len(items))
	for i, it := range items {
		in[i] = knowdup.Item{ID: it.ID, Title: it.Title, Body: it.Body}
	}
	var ids []int64
	for _, m := range knowdup.Rank(text, in, k) {
		ids = append(ids, m.ID)
	}
	return ids
}

// sessionTexts is what a session is compared by: a few windows for the
// embedding, and a long text for the word filter. What people said comes first;
// a session without such text (an agent run on its own) is read from the
// assistant alone.
func sessionTexts(chunks []store.Chunk) (queries []string, words string) {
	var said, answers []store.Chunk
	for _, c := range chunks {
		if strings.TrimSpace(c.Text) == "" {
			continue
		}
		switch c.Role {
		case "user":
			said = append(said, c)
		case "assistant":
			answers = append(answers, c)
		}
	}
	if user := UserChunks(chunks); len(user) > 0 {
		said = user
	}
	var userText strings.Builder
	for _, c := range said {
		userText.WriteString(c.Text)
		userText.WriteByte('\n')
	}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !slices.Contains(queries, s) && len(queries) < maxQueryTexts {
			queries = append(queries, s)
		}
	}
	all := userText.String()
	add(headRunes(all, queryWindowRunes))
	add(tailRunes(all, queryWindowRunes))
	longest := slices.Clone(answers)
	sort.SliceStable(longest, func(i, j int) bool { return len(longest[i].Text) > len(longest[j].Text) })
	var answerText strings.Builder
	for i, c := range longest {
		if i < 3 {
			add(headRunes(c.Text, queryWindowRunes))
		}
		if answerText.Len() < maxWordRunes {
			answerText.WriteString(headRunes(c.Text, 4000))
			answerText.WriteByte('\n')
		}
	}
	return queries, headRunes(all+"\n"+answerText.String(), maxWordRunes)
}

func headRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func tailRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}
