package store

import (
	"fmt"
	"strings"
	"testing"
)

// spreadWord writes n sessions of the account that each say the word in per
// chunks.
func spreadWord(t *testing.T, s *Store, account int64, prefix, word string, n, per int) {
	t.Helper()
	for i := range n {
		seedChunks(t, s, fmt.Sprintf("%s-%d-%d", prefix, account, i), account, per, func(j int) string {
			return fmt.Sprintf("satz %d mit %s darin", j, word)
		})
	}
}

// The triggers found in archived prompts (REQ-929): none of them is a subject,
// for any account, however little it has written.
func TestEverydayWordsFromPromptsFireNothing(t *testing.T) {
	s := openTest(t)
	for _, w := range []string{"meines", "selbe", "interesse", "eight", "zusammenarbeit", "sekundär", "halte", "verbietet", "restliche", "gehts"} {
		addEntry(t, s, Knowledge{Type: "pitfall", Title: "Eintrag über " + w, Body: "b"})
		if res := relevantFor(t, s, "wie ist das mit "+w, "person:7", ""); len(res.Hits) != 0 || len(res.Hints) != 0 {
			t.Errorf("%q fired: %v %v", w, hitTitles(res), res.Hints)
		}
	}
}

// What the list does not know, the spread over the reader's sessions tells: once
// in each of many sessions is everyday language, many times in each is a subject,
// and a word of few sessions is rare.
func TestSpreadTellsEverydayWordsFromSubjects(t *testing.T) {
	s := openTest(t)
	spreadWord(t, s, 7, "alltag", "gemächlich", everydaySessions, 1)
	spreadWord(t, s, 7, "thema", "zorbulax", everydaySessions, 4)
	spreadWord(t, s, 7, "selten", "quibbert", everydaySessions-1, 1)
	spreadWord(t, s, 7, "commit", "a1b2c3d", everydaySessions, 1)
	for _, w := range []string{"gemächlich", "zorbulax", "quibbert", "a1b2c3d"} {
		addEntry(t, s, Knowledge{Type: "pitfall", Title: "Falle mit " + w, Body: "b"})
	}
	for w, want := range map[string]int{"gemächlich": 0, "zorbulax": 1, "quibbert": 1, "a1b2c3d": 1} {
		res := relevantFor(t, s, "was ist mit "+w, "person:7", "")
		if len(res.Hits) != want || len(res.Hints) != want {
			t.Errorf("%q: %d entries and %d hint words, want %d", w, len(res.Hits), len(res.Hints), want)
		}
	}
	// The spread is the reader's own: for an account that never said it the word
	// is rare, whatever others say.
	if res := relevantFor(t, s, "was ist mit gemächlich", "person:8", ""); len(res.Hits) != 1 {
		t.Errorf("another account's sessions decided: %v", hitTitles(res))
	}
}

// An everyday word brings an entry together with a second rare word of the
// sentence, if both are in its title.
func TestEverydayWordNeedsASecondWordInTheTitle(t *testing.T) {
	s := openTest(t)
	spreadWord(t, s, 7, "alltag", "gemächlich", everydaySessions, 1)
	spreadWord(t, s, 7, "alltag2", "vergnügt", everydaySessions, 1)
	for i := range 40 { // so that two entries are few
		addEntry(t, s, Knowledge{Type: "note", Title: fmt.Sprintf("Notiz %d", i), Body: "b"})
	}
	addEntry(t, s, Knowledge{Type: "pitfall", Title: "gemächlich und vergnügt starten", Body: "b"})
	addEntry(t, s, Knowledge{Type: "pitfall", Title: "gemächlich starten", Body: "vergnügt"})
	res := relevantFor(t, s, "bitte gemächlich und vergnügt", "person:7", "")
	if got := strings.Join(hitTitles(res), "|"); got != "gemächlich und vergnügt starten" {
		t.Errorf("hits = %q", got)
	}
	if len(res.Hints) != 0 {
		t.Errorf("hints = %v", res.Hints)
	}
}

// The verdict follows the reader's own sessions alone, however often others say
// the word and wherever their chunks lie.
func TestEverydayVerdictDependsOnOwnSessionsAlone(t *testing.T) {
	s := openTest(t)
	for i := range everydaySessions {
		spreadWord(t, s, 8, fmt.Sprintf("fremd-a%d", i), "gemächlich", 1, 20)
		spreadWord(t, s, 7, fmt.Sprintf("eigen-a%d", i), "gemächlich", 1, 1)
		spreadWord(t, s, 8, fmt.Sprintf("fremd-b%d", i), "zorbulax", 1, 1)
		spreadWord(t, s, 7, fmt.Sprintf("eigen-b%d", i), "zorbulax", 1, 5)
	}
	for account, want := range map[string]map[string]bool{
		"person:7": {"gemächlich": true, "zorbulax": false},
		"person:8": {"gemächlich": false, "zorbulax": true},
		"person:9": {"gemächlich": false, "zorbulax": false},
	} {
		for w, everyday := range want {
			if v, err := s.newLanguageGate(account).everyday(w); err != nil || v != everyday {
				t.Errorf("%s %q: everyday = %v %v, want %v", account, w, v, err, everyday)
			}
		}
	}
}

// The newest sessions decide, not the oldest: a word that became a subject is one,
// and a subject that is only mentioned by now is not.
func TestEverydayVerdictFollowsTheNewestSessions(t *testing.T) {
	s := openTest(t)
	spreadWord(t, s, 7, "neu-a", "zorbulax", everydaySessions, 1)
	spreadWord(t, s, 7, "neu-b", "zorbulax", everydaySessions, 5)
	spreadWord(t, s, 7, "alt-a", "quibbert", everydaySessions, 5)
	spreadWord(t, s, 7, "alt-b", "quibbert", everydaySessions, 1)
	for w, want := range map[string]bool{"zorbulax": false, "quibbert": true} {
		if v, err := s.newLanguageGate("person:7").everyday(w); err != nil || v != want {
			t.Errorf("%q: everyday = %v %v, want %v", w, v, err, want)
		}
	}
}
