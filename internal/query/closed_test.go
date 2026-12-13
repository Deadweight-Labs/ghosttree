package query

import (
	"testing"
	"time"
)

// closed: ist der Zeitpunkt des Abschlusses: bei Request und Kriterium der
// eigene Wert, bei Ideen und Pains der letzte Wechsel (updated), bei offenem
// Zustand nie ein Treffer.
func TestClosedQualifierReadsTheClosingTime(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	nov := "closed:2026-11-01..2026-11-30"
	req := func(state, updated, closed string) Facts {
		return Facts{Kind: KindRequest, State: state, Created: "2026-10-01T00:00:00Z", Updated: updated, Closed: closed}
	}
	for _, c := range []struct {
		line string
		f    Facts
		want bool
	}{
		{"is:done " + nov, req("done", "2026-12-05T00:00:00Z", "2026-11-12T10:00:00Z"), true},
		{"is:done " + nov, req("done", "2026-11-12T10:00:00Z", "2026-12-01T00:00:00Z"), false},
		{nov, req("open", "2026-11-12T10:00:00Z", ""), false},
		{"-" + nov, req("open", "2026-11-12T10:00:00Z", ""), true},
		{"is:dropped " + nov, req("dropped", "2026-11-30T23:59:59Z", "2026-11-30T23:59:59Z"), true},
		{"is:closed " + nov, req("done", "2026-11-02T00:00:00Z", "2026-11-02T00:00:00Z"), true},
		{"is:dropped " + nov, req("done", "2026-11-02T00:00:00Z", "2026-11-02T00:00:00Z"), false},
		{"closed:>=2026-11-15", req("done", "2026-12-05T00:00:00Z", "2026-11-12T10:00:00Z"), false},
		// Without a closing time of its own an idea or pain closes at its last change.
		{"is:idea is:dismissed " + nov, Facts{Kind: KindIdea, State: "dismissed", Updated: "2026-11-09T00:00:00Z"}, true},
		{"is:pain " + nov, Facts{Kind: KindPain, State: "active", Updated: "2026-11-09T00:00:00Z"}, false},
		{"is:pain is:accepted,obsolete " + nov, Facts{Kind: KindPain, State: "obsolete", Updated: "2026-11-09T00:00:00Z"}, true},
		{"is:knowledge is:superseded,deprecated,archived updated:2026-11-01..2026-11-30", Facts{Kind: KindKnowledge, State: "superseded", Updated: "2026-11-09T00:00:00Z"}, true},
		{"is:request created:..2026-11-08 -closed:..2026-11-08", req("done", "x", "2026-11-12T10:00:00Z"), false},
	} {
		q, err := Parse(c.line, now)
		if err != nil {
			t.Fatalf("%q: %v", c.line, err)
		}
		if c.line == "is:request created:..2026-11-08 -closed:..2026-11-08" {
			// Created in October, closed after the week: still open at its end.
			c.want = true
		}
		if got := q.Match(c.f); got != c.want {
			t.Errorf("%q on %+v = %v, want %v", c.line, c.f, got, c.want)
		}
	}
}
