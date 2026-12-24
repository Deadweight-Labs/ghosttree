package store

import (
	"strings"
	"time"
	"unicode"
)

// The third gate of relevance delivery. The first two ask how often a word
// occurs, and a word of everyday language passes both when nobody files entries
// about it and the reader says it only now and then: "sekundär", "verbietet".
// What gives it away is how it is spread. An everyday word turns up once in a
// session and is gone; the name of a thing is said again and again while the
// session is about it. So the gate reads the newest sessions of the reader that
// contain the word and asks how often it is said in one of them on average.
//
// A word found in fewer than everydaySessions of the reader's sessions is rare
// and passes. A word with a digit (a commit, a number, a version) is never
// everyday language. The count covers the reader's own sessions only, for the
// reason given at languageGate.
//
// The measure has one known miss: a name the reader mentions everywhere in
// passing looks like an everyday word. It still brings an entry when a second
// word of the sentence is in the same title (see relevance).
const (
	// everydaySessions is how many of the reader's sessions must have the word
	// before its spread says anything.
	everydaySessions = 30
	// everydayPerSession is the mean number of chunks per session under which a
	// word counts as everyday language. Measured on the words of archived prompts:
	// most everyday words lie under it, most names above, and between 2 and 3 the
	// two overlap.
	everydayPerSession = 2.4
)

// everydayKey marks the verdicts of this gate in the cache of the language gate.
const everydayKey = "\x00everyday"

// everyday says whether the word is everyday language for the reader. There is no
// time limit in it on purpose: how long the reading takes depends on how often
// other accounts use the word, and a verdict that changed when time ran out would
// tell the reader so. What remains is the duration, as in languageGate.
func (g *languageGate) everyday(term string) (bool, error) {
	if g.account == 0 || strings.IndexFunc(term, unicode.IsDigit) >= 0 {
		return false, nil
	}
	cache := &g.s.embedShared().language
	if v, ok := cache.verdict(g.account, term+everydayKey, time.Now()); ok {
		return v, nil
	}
	defer g.phase.begin("rel_gate_everyday")()
	v, err := g.spread(term)
	if err != nil {
		if missingTable(err) {
			return false, nil
		}
		return false, err
	}
	cache.storeVerdict(g.account, term+everydayKey, time.Now(), v)
	return v, nil
}

// spread is the verdict itself: newest chunks first, until enough sessions are
// seen, or so many chunks that the mean can no longer fall under the limit. An
// account with fewer sessions than that has no answer to look for.
//
// LIMIT -1 is no limit, but it keeps the order: without it SQLite drops the ORDER
// BY of a subquery that is joined, and the oldest sessions would decide.
func (g *languageGate) spread(term string) (bool, error) {
	var own int
	if err := g.s.queryRow(`SELECT COUNT(*) FROM (SELECT 1 FROM sessions
		WHERE account_id = ? OR (account_id = 0 AND ? = ?) LIMIT ?)`,
		g.account, g.account, g.owner, everydaySessions).Scan(&own); err != nil || own < everydaySessions {
		return false, err
	}
	rows, err := g.s.db.QueryContext(g.s.ctx(), `SELECT ci.session_id FROM (`+wordHits("")+` ORDER BY 1 DESC LIMIT -1) h
		CROSS JOIN chunk_index ci ON ci.chunk_id = h.rid CROSS JOIN sessions se ON se.id = ci.session_id
		WHERE se.account_id = ? OR (se.account_id = 0 AND ? = ?)`,
		append(wordArgs(`"`+term+`"`), g.account, g.account, g.owner)...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	sessions, chunks := map[int64]bool{}, 0
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return false, err
		}
		chunks++
		sessions[id] = true
		if float64(chunks) >= everydayPerSession*everydaySessions {
			return false, nil
		}
		if len(sessions) >= everydaySessions {
			return true, nil
		}
	}
	return false, rows.Err()
}
