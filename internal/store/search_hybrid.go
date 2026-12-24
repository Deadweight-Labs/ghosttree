package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/embed"
	"github.com/Deadweight-Labs/ghosttree/internal/originctx"
	"github.com/Deadweight-Labs/ghosttree/internal/query"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

// MatchSemantic marks a search hit that only the embedding found: its words do
// not match the query, its meaning does. A hit the full-text index found has no
// marker.
const MatchSemantic = "semantic"

// SearchMode picks the rankings a knowledge search uses. Production is always
// SearchAuto; the other modes exist for the quality measurement, which has to
// call the production code on one ranking at a time and must never be answered
// by the fallback.
type SearchMode int

const (
	// SearchAuto fuses the full-text and the embedding ranking when an embedding
	// server is configured and answers in time, and uses the full-text ranking
	// alone otherwise. Without configuration it is exactly the search of
	// ghosttree without embeddings.
	SearchAuto SearchMode = iota
	// SearchFullTextOnly is the full-text ranking alone.
	SearchFullTextOnly
	// SearchVectorOnly is the embedding ranking alone; an unavailable server is
	// an error.
	SearchVectorOnly
	// SearchHybridStrict is SearchAuto without the fallback: an unavailable
	// server is an error.
	SearchHybridStrict
)

func (m SearchMode) strict() bool { return m == SearchVectorOnly || m == SearchHybridStrict }

// KnowledgeSearch describes one search over knowledge entries. SearchKnowledge,
// SearchKnowledgeForContext and SearchAllKnowledge are its three common shapes.
type KnowledgeSearch struct {
	Axes scope.Axes
	// Union matches the axes the way a session reads them (global, machine,
	// project and their combinations) instead of exactly as given.
	Union bool
	// Operator is the operator view: quarantined and inactive entries are not
	// left out of the full-text ranking, and no use is counted.
	Operator bool
	// ActiveOnly restricts the operator view to active entries.
	ActiveOnly bool
	// NoRecord keeps the agent view from counting its hits as use.
	NoRecord bool
	Limit    int
	Viewer   SessionViewer
	// Keep is the row-level rule a caller applies to the answer on top of the
	// query (what the reader may see, what may be delivered, filters of a page).
	// Hybrid search applies it to both rankings before it fuses them, so a row
	// the reader may not see can neither appear nor move another row. It must be
	// the same rule the caller applies afterwards. The full-text search alone
	// ignores it, as it always did.
	Keep func(Knowledge) bool
	// Prefilter is a condition in SQL that every row Keep lets through satisfies.
	// Hybrid search adds it to the query of both rankings, so what a reader has no
	// access to at all is neither compared nor handed to Keep. It must never be
	// narrower than Keep; Keep stays the exact rule.
	Prefilter KnowledgePrefilter
	Mode      SearchMode
	// Anchor filtert nach dem Git-Anker der aktuellen Fassung (REQ-597). Er
	// steht in der Abfrage beider Rankings, nicht erst in Keep: ein Filter auf
	// einen Commit darf nicht an den ersten Treffern der Rangfolge hängen.
	Anchor AnchorFilter
	// Origin filtert nach Zeitpunkt und Bereich des Entstehungskontexts der
	// aktuellen Fassung (REQ-600); ohne Kontext zählt created_at.
	Origin originctx.Filter
	// Dates begrenzt auf created: und updated: der Suchzeile.
	Dates query.Dates
	// Settled leaves out what is not settled knowledge: staged and quarantined
	// entries and every note of the gardener. It is the agent view of search,
	// the same rule delivery applies (see deliverable), so a proposal nobody has
	// decided on cannot crowd out the entry it is about. It is part of the query
	// of every ranking, not of Keep, because the full-text ranking ignores Keep.
	Settled bool
	// NoGardener leaves out the gardener's notes and nothing else. The web search
	// uses it: a person may see a staged entry, but the gardener's suggestions
	// belong to the review queue unless the search line asks for them.
	NoGardener bool
}

// KnowledgePrefilter is a Prefilter on the table alias k of knowledge.
type KnowledgePrefilter = Prefilter

const (
	// hybridPool is how many entries each ranking contributes to the fusion.
	hybridPool = 100
	// keepScanCap bounds how deep the full-text ranking is read to find enough
	// rows that pass Keep.
	keepScanCap = 1000
	// loadChunk is how many rows are loaded at a time while rows are being kept.
	loadChunk = 64
)

var errNoEmbedder = errors.New("no embedding server is configured")

// SearchKnowledgeWith runs a knowledge search, hybrid when an embedding server
// is configured. See KnowledgeSearch.
func (s *Store) SearchKnowledgeWith(q string, o KnowledgeSearch) ([]Knowledge, error) {
	if s.reader != nil {
		return s.reader.SearchKnowledgeWith(q, o)
	}
	return s.searchKnowledgeWith(q, o)
}

func firstViewer(v []SessionViewer) SessionViewer {
	if len(v) == 0 {
		return SessionViewer{}
	}
	return v[0]
}

func (s *Store) searchKnowledgeWith(q string, o KnowledgeSearch) ([]Knowledge, error) {
	var where string
	var args []any
	if o.Union {
		where, args = o.Axes.UnionWhere()
	} else {
		where, args = o.Axes.FilterWhere()
	}
	where, args = withGlobalScope(where, args, "k", []SessionViewer{o.Viewer})
	if af, afArgs := o.Anchor.Where("k.anchor_id"); af != "" {
		where = "(" + where + ") AND " + af
		args = append(slices.Clone(args), afArgs...)
	}
	if of, ofArgs := originWhere(o.Origin, "k.origin_id", "k.created_at"); of != "" {
		where = "(" + where + ") AND " + of
		args = append(slices.Clone(args), ofArgs...)
	}
	if d, dArgs := o.Dates.Where("k.created_at", "k.updated_at"); d != "" {
		where = "(" + where + ") AND " + d
		args = append(slices.Clone(args), dArgs...)
	}
	switch {
	case o.Settled:
		where = "(" + where + ") AND " + settled
	case o.NoGardener:
		where = "(" + where + ") AND " + notGardener
	}
	limit := o.Limit
	if limit <= 0 {
		limit = 20
		if o.Operator {
			limit = 50
		}
	}

	if strings.TrimSpace(q) == "" {
		// Ohne Suchwörter (nur Qualifier der Suchsprache, REQ-600) gibt es keine
		// Rangfolge: die jüngsten Einträge, die Filter und Sichtbarkeit lassen.
		return s.listKnowledgeFiltered(where, args, limit, o)
	}

	sh := s.embedShared()
	qvec, cfg, err := s.queryVector(q, o.Mode, KindKnowledge)
	if err != nil {
		return nil, err
	}

	var ks []Knowledge
	if qvec != nil {
		hwhere, hargs := where, args
		if o.Prefilter.SQL != "" {
			hwhere = "(" + where + ") AND (" + o.Prefilter.SQL + ")"
			hargs = append(slices.Clone(args), o.Prefilter.Args...)
		}
		ks, err = s.hybridKnowledge(q, hwhere, hargs, limit, qvec, cfg, o)
		switch {
		case err == nil:
			sh.hybrid.Add(1)
		case !o.Mode.strict():
			// The vectors are an addition; whatever goes wrong with them, the
			// caller gets the answer the full-text search gives. A failure of the
			// full-text part itself comes back from that search.
			sh.logFallback(cfg, err)
			qvec = nil
		}
	}
	if qvec == nil {
		ks, err = s.ftsKnowledge(q, where, args, limit, o)
	}
	if err != nil {
		return nil, err
	}
	if !o.Operator && !o.NoRecord {
		s.recordKnowledgeSearchHit(ks)
	}
	return ks, nil
}

// ftsConditions are the status rules of the two views.
func ftsConditions(o KnowledgeSearch) string {
	switch {
	case !o.Operator:
		return ` AND k.status = 'active' AND k.confidence != 'quarantined'`
	case o.ActiveOnly:
		return ` AND k.status = 'active'`
	}
	return ""
}

// ftsKnowledge is the full-text ranking as it has always been answered.
func (s *Store) ftsKnowledge(q, where string, args []any, limit int, o KnowledgeSearch) ([]Knowledge, error) {
	return andThenOr(q, limit, limit, func(k Knowledge) int64 { return k.ID }, func(expr string) ([]Knowledge, error) {
		args := append([]any{expr}, args...)
		args = append(args, limit)
		rows, err := s.db.QueryContext(s.ctx(), `SELECT `+prefix(knowledgeCols, "k.")+`
		FROM knowledge_fts f JOIN knowledge k ON k.id = f.rowid
		WHERE knowledge_fts MATCH ? AND `+where+ftsConditions(o)+`
		ORDER BY f.rank LIMIT ?`, args...)
		if err != nil {
			return nil, err
		}
		return s.scanKnowledge(rows)
	})
}

func (s *Store) hybridKnowledge(q, where string, args []any, limit int, qvec []float32, cfg *EmbedSearchConfig, o KnowledgeSearch) ([]Knowledge, error) {
	pool := max(hybridPool, limit)
	var text, vec []Knowledge
	var err error
	if o.Mode != SearchVectorOnly {
		if text, err = s.textRanking(q, where, args, pool, o); err != nil {
			return nil, err
		}
	}
	if vec, err = s.vectorRanking(qvec, cfg, where, args, pool, o); err != nil {
		return nil, err
	}
	byID := make(map[int64]Knowledge, len(text)+len(vec))
	idsOf := func(ks []Knowledge) []int64 {
		ids := make([]int64, len(ks))
		for i, k := range ks {
			ids[i], byID[k.ID] = k.ID, k
		}
		return ids
	}
	textIDs, vecIDs := idsOf(text), idsOf(vec)
	// Hits that only the embedding found are neighbours, not matches: show a few
	// of them, so that a search that finds two entries by their words does not
	// come back padded to the limit. The ranking alone (the measurement) is not
	// capped.
	room := maxSemanticOnly(limit)
	if o.Mode == SearchVectorOnly {
		room = limit
	}
	out := []Knowledge{}
	for _, f := range fuseRankings(textIDs, vecIDs, limit, room) {
		k := byID[f.ID]
		if f.Semantic {
			k.Match = MatchSemantic
		}
		out = append(out, k)
	}
	return out, nil
}

// maxSemanticHits is the most entries one search shows that only the embedding
// found.
const maxSemanticHits = 5

// maxSemanticOnly is the share of a result of the given size that may be
// semantic-only hits: five, or half of a short result.
func maxSemanticOnly(limit int) int { return min(maxSemanticHits, (limit+1)/2) }

// fusedHit is one entry of a fused ranking; Semantic says that only the
// embedding ranking had it.
type fusedHit struct {
	ID       int64
	Semantic bool
}

// fuseRankings fuses the full-text and the embedding ranking by reciprocal rank
// and returns the first depth entries, of which at most room are semantic-only. A
// semantic-only entry that does not fit under room is skipped and the next one is
// looked at, so the first n entries of a deeper fusion are the same as the n of a
// shallower one: pages of one result add up.
func fuseRankings(text, vec []int64, depth, room int) []fusedHit {
	return fuseRankingsWeighted(text, vec, depth, room, 1)
}

// fuseRankingsWeighted is fuseRankings with a weight for the embedding ranking
// against 1 for the full-text ranking (see EmbedSearchConfig.VectorWeights).
func fuseRankingsWeighted(text, vec []int64, depth, room int, vecWeight float64) []fusedHit {
	var out []fusedHit
	for _, f := range embed.FuseWeighted([]float64{1, vecWeight}, text, vec) {
		if len(out) >= depth {
			break
		}
		semantic := f.Ranks[0] == 0
		if semantic {
			if room <= 0 {
				continue
			}
			room--
		}
		out = append(out, fusedHit{ID: f.ID, Semantic: semantic})
	}
	return out
}

// queryVector embeds the query of a hybrid search of the given kind. It returns
// a nil vector when the search is to answer from full text alone: the mode says
// so, no embedding server is configured, the kind is not switched on for search,
// the query asks for a list, or the server failed (which is logged, at most once
// a minute). In the strict modes of the quality measurement, where an answer from
// full text would be a wrong measurement, each of those is an error instead.
func (s *Store) queryVector(q string, mode SearchMode, kind string) ([]float32, *EmbedSearchConfig, error) {
	return s.queryVectorCtx(s.ctx(), q, mode, kind)
}

// queryVectorCtx is queryVector that stops waiting for the vector when ctx ends;
// the search then answers from full text, as after a timeout.
func (s *Store) queryVectorCtx(ctx context.Context, q string, mode SearchMode, kind string) ([]float32, *EmbedSearchConfig, error) {
	sh := s.embedShared()
	cfg := sh.cfg.Load()
	switch {
	case mode == SearchFullTextOnly:
		return nil, cfg, nil
	case cfg == nil:
		if mode.strict() {
			return nil, nil, errNoEmbedder
		}
		return nil, nil, nil
	case !cfg.searches(kind):
		if mode.strict() {
			return nil, cfg, fmt.Errorf("the search of %s does not use embeddings: %s is not among the configured search kinds", kind, kind)
		}
		return nil, cfg, nil
	case mode == SearchAuto && isListingQuery(q):
		// A question made of ordinary words asks for a list, which no ranking
		// answers; the full-text search says so by finding nothing.
		return nil, cfg, nil
	}
	var v []float32
	var err error
	if cfg.Ready != nil {
		err = cfg.Ready()
	}
	if err == nil {
		v, err = sh.queries.vector(ctx, cfg, q)
	}
	switch {
	case err == nil:
		return v, cfg, nil
	case mode.strict():
		return nil, cfg, fmt.Errorf("embedding the query: %w", err)
	}
	if ctx.Err() == nil {
		sh.logFallback(cfg, err)
	}
	return nil, cfg, nil
}

// rankByCosine reads rows of (id, scale, vec), scores each stored vector against
// the query vector and returns the ids best first (ties by id), leaving out what
// is below the minimum similarity. A vector of another length is not compared; it
// is counted and said once a minute, since it means that the model behind a model
// id was exchanged. It closes rows.
func (s *Store) rankByCosine(rows *sql.Rows, qvec []float32, cfg *EmbedSearchConfig) ([]int64, error) {
	defer rows.Close()
	type scored struct {
		id    int64
		score float32
	}
	var all []scored
	mismatched := 0
	for rows.Next() {
		var id int64
		var scale float64
		var raw sql.RawBytes
		if err := rows.Scan(&id, &scale, &raw); err != nil {
			return nil, err
		}
		if len(raw) != len(qvec) {
			mismatched++
			continue
		}
		if score := embed.Cosine(qvec, raw, float32(scale)); cfg.MinSimilarity <= 0 || score >= cfg.MinSimilarity {
			all = append(all, scored{id, score})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if mismatched > 0 {
		s.embedShared().warnDimension(cfg, mismatched, len(qvec))
	}
	slices.SortFunc(all, func(a, b scored) int {
		switch {
		case a.score > b.score:
			return -1
		case a.score < b.score:
			return 1
		case a.id < b.id:
			return -1
		case a.id > b.id:
			return 1
		}
		return 0
	})
	ids := make([]int64, len(all))
	for i, a := range all {
		ids[i] = a.id
	}
	return ids, nil
}

// textRanking is the full-text ranking, cut to the rows Keep allows.
func (s *Store) textRanking(q, where string, args []any, pool int, o KnowledgeSearch) ([]Knowledge, error) {
	scan := pool
	if o.Keep != nil {
		scan = keepScanCap
	}
	ids, err := andThenOr(q, scan, scan, idKey, func(expr string) ([]int64, error) {
		args := append([]any{expr}, args...)
		args = append(args, scan)
		rows, err := s.db.QueryContext(s.ctx(), `SELECT k.id FROM knowledge_fts f JOIN knowledge k ON k.id = f.rowid
		WHERE knowledge_fts MATCH ? AND `+where+ftsConditions(o)+`
		ORDER BY f.rank LIMIT ?`, args...)
		if err != nil {
			return nil, err
		}
		return scanIDs(rows)
	})
	if err != nil {
		return nil, err
	}
	return s.keptRows(ids, pool, o.Keep)
}

// vectorRanking ranks the active entries the reader may reach by the cosine of
// their stored vector and the query vector. The scope and the global-entry rule
// are part of the query, exactly as in the full-text ranking, so nothing outside
// them is even compared; Keep then removes what the row-level rule hides before
// a rank is given.
func (s *Store) vectorRanking(qvec []float32, cfg *EmbedSearchConfig, where string, args []any, pool int, o KnowledgeSearch) ([]Knowledge, error) {
	query := `SELECT e.knowledge_id, e.scale, e.vec FROM knowledge_embeddings e
		JOIN knowledge k ON k.id = e.knowledge_id
		WHERE e.model = ? AND e.prefix_version = ? AND k.status = 'active'`
	if !o.Operator {
		query += ` AND k.confidence != 'quarantined'`
	}
	rows, err := s.db.QueryContext(s.ctx(), query+` AND `+where, append([]any{cfg.Embedder.Model(), cfg.Embedder.PrefixVersion()}, args...)...)
	if err != nil {
		return nil, err
	}
	ids, err := s.rankByCosine(rows, qvec, cfg)
	if err != nil {
		return nil, err
	}
	// The row rule is the expensive part: read only as deep as the full-text
	// ranking is read, so a reader with little to see does not make every search
	// check the whole stock.
	if o.Keep != nil && len(ids) > keepScanCap {
		ids = ids[:keepScanCap]
	}
	return s.keptRows(ids, pool, o.Keep)
}

func scanIDs(rows *sql.Rows) ([]int64, error) {
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// keptRows loads the entries for ids in the given order and returns the first
// want of those that pass keep. Without keep only the first want are loaded;
// with it the rest are loaded in chunks until enough have passed.
func (s *Store) keptRows(ids []int64, want int, keep func(Knowledge) bool) ([]Knowledge, error) {
	var out []Knowledge
	chunk := loadChunk
	if keep == nil {
		chunk = want
	}
	for start := 0; start < len(ids) && len(out) < want; start += chunk {
		part := ids[start:min(start+chunk, len(ids))]
		args := make([]any, len(part))
		for i, id := range part {
			args[i] = id
		}
		rows, err := s.db.QueryContext(s.ctx(), `SELECT `+knowledgeCols+` FROM knowledge WHERE id IN (`+placeholders(len(part))+`)`, args...)
		if err != nil {
			return nil, err
		}
		loaded, err := s.scanKnowledge(rows)
		if err != nil {
			return nil, err
		}
		byID := make(map[int64]Knowledge, len(loaded))
		for _, k := range loaded {
			byID[k.ID] = k
		}
		for _, id := range part {
			k, ok := byID[id]
			if !ok || (keep != nil && !keep(k)) {
				continue
			}
			out = append(out, k)
			if len(out) >= want {
				break
			}
		}
	}
	return out, nil
}

// listKnowledgeFiltered ist die Antwort auf eine Suche ohne Wörter: dieselben
// Filter und Statusregeln wie die Volltextsuche, die jüngsten zuerst.
func (s *Store) listKnowledgeFiltered(where string, args []any, limit int, o KnowledgeSearch) ([]Knowledge, error) {
	if o.Prefilter.SQL != "" {
		where = "(" + where + ") AND (" + o.Prefilter.SQL + ")"
		args = append(slices.Clone(args), o.Prefilter.Args...)
	}
	args = append(slices.Clone(args), limit)
	rows, err := s.db.QueryContext(s.ctx(), `SELECT `+prefix(knowledgeCols, "k.")+` FROM knowledge k
		WHERE `+where+ftsConditions(o)+` ORDER BY k.updated_at DESC, k.id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	return s.scanKnowledge(rows)
}
