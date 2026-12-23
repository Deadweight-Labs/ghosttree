package store

import (
	"slices"
	"testing"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	"github.com/Deadweight-Labs/ghosttree/internal/query"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
)

func datesOf(t *testing.T, line string) query.Dates {
	t.Helper()
	q, err := query.Parse(line, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return q.Dates()
}

// The condition in SQL and query.Match are one rule: whatever the line and
// whatever the stored time, an empty one included, they agree.
func TestDatesInSQLAgreeWithMatch(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	times := []string{"", "2026-10-31T23:59:59Z", "2026-11-01T00:00:00Z", "2026-11-01T23:59:59Z", "2026-11-02T00:00:00Z", "2026-11-30T12:00:00Z"}
	for _, line := range []string{"created:2026-11-01", "created:>2026-11-01", "created:>=2026-11-01", "created:<2026-11-01", "-created:2026-11-01",
		"updated:2026-10-31,2026-11-30", "created:>=2026-11-01 -updated:>2026-11-01", "updated:2026-11-01..2026-11-30", "created:7d"} {
		q, err := query.Parse(line, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		where, args := q.Dates().Where("c", "u")
		for _, c := range times {
			for _, u := range times {
				var got bool
				if err := st.db.QueryRow(`SELECT `+where+` FROM (SELECT ? AS c, ? AS u)`, append(slices.Clone(args), c, u)...).Scan(&got); err != nil {
					t.Fatalf("%q: %v", line, err)
				}
				if want := q.Match(query.Facts{Kind: query.KindIdea, Created: c, Updated: u}); got != want {
					t.Errorf("%q created=%q updated=%q: SQL %v, Match %v", line, c, u, got, want)
				}
			}
		}
	}
}

func TestDatesReachTheRemainingKinds(t *testing.T) {
	past, future := datesOf(t, "created:<2020-01-01"), datesOf(t, "created:>=2020-01-01 updated:>=2020-01-01")
	none, some := datesOf(t, "updated:<2020-01-01"), datesOf(t, "updated:>=2020-01-01")

	w := newPainWorld(t)
	r := w.request(t, "work")
	if _, err := w.st.AddCriterion(r, "needle", "mia"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pa["mia"].OpenDecision(OpenDecisionInput{Subject: idea.SubjectRequest, SubjectID: r, Question: "needle?", Actor: w.actor("mia")}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.commitFeatureCreate(featureWrite{Project: roleProject, Content: feature.Content{Name: "needle"}, Actor: feature.Actor{AccountID: 3, Person: "mia"}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dates query.Dates
		want  int
	}{{past, 0}, {future, 1}} {
		if l, err := w.pa["mia"].SearchDecisions(DecisionFilter{Project: roleProject, State: "all", Dates: tc.dates}); err != nil || len(l) != tc.want {
			t.Errorf("decisions = %d %v, want %d", len(l), err, tc.want)
		}
		if l, err := w.pa["mia"].SearchFeatures(feature.Filter{Project: roleProject, State: "all", Dates: tc.dates}); err != nil || len(l) != tc.want {
			t.Errorf("features = %d %v, want %d", len(l), err, tc.want)
		}
	}
	for _, tc := range []struct {
		dates query.Dates
		want  int
	}{{none, 0}, {some, 1}, {future, 0}} {
		if l, err := w.pa["mia"].SearchCriteria(roleProject, "all", "needle", 0, tc.dates); err != nil || len(l) != tc.want {
			t.Errorf("criteria = %d %v, want %d", len(l), err, tc.want)
		}
	}
}

// Sessions: the period is settled before either ranking, by words and by meaning.
func TestDatesBoundSessionsInBothRankings(t *testing.T) {
	st, _ := searchWorld(t, 0)
	sqlExec(t, st, `UPDATE sessions SET started_at='2026-11-05T10:00:00Z', last_seen_at='2026-11-05T11:00:00Z'`)
	sqlExec(t, st, `UPDATE sessions SET started_at='2020-05-05T10:00:00Z' WHERE external_id='V3'`)
	pa := st.Access(Principal{ID: "person:5", Label: "gus"})
	for _, mode := range []SearchMode{SearchFullTextOnly, SearchHybridStrict} {
		hits, err := st.SearchSessionsWith("s1 s2", SessionSearch{Filter: scope.Axes{}, Limit: 10, Prefilter: pa.TranscriptPrefilter(), Mode: mode, Dates: datesOf(t, "created:<2021-01-01")})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || hits[0].Session.ExternalID != "V3" {
			t.Errorf("mode %d: %s, want V3 alone", mode, sessionHitNames(hits))
		}
	}
}
