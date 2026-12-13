package web

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

// countedNouns are the words that follow a number in the catalog and have a
// singular. A text "%d <noun>" without a key+"_one" reads "1 Issues" or "vor 1
// Monaten" at one: the test fails for it. Words that do not change ("Treffer",
// "Zeichen", "min", "KB") are not in the lists.
var countedNouns = map[lang][]string{
	langEN: {"repos", "days", "hours", "weeks", "months", "seconds", "commits", "proposals", "characters", "results", "matches",
		"tool calls", "commands", "edits", "reads", "searches", "lines", "prompts", "decisions", "cards", "sessions", "files",
		"descriptions", "tasks", "issues", "criteria", "entries", "secrets", "ghosttree calls", "projects", "packages", "ideas", "pains"},
	langDE: {"Repos", "Tagen", "Monaten", "Wochen", "Sekunden", "Stunden", "Commits", "Vorschläge", "Zeilen", "Prompts", "Befehle",
		"Änderungen", "Lesezugriffe", "Suchen", "Werkzeugaufrufe", "Entscheidungen", "Karten", "Beschreibungen", "Sessions", "Dateien",
		"ghosttree-Aufrufe", "Projekte", "Issues", "Kriterien", "Einträge", "Aufgaben", "Secrets", "Pakete", "Ideen", "Pains"},
}

func TestCountedNounsHaveASingular(t *testing.T) {
	for lg, nouns := range countedNouns {
		cat := catalogs[lg]
		re := regexp.MustCompile(`%(?:\[1\])?d (?:[\p{L}-]+ ){0,2}?(?:` + strings.Join(nouns, "|") + `)\b`)
		for key, text := range cat {
			if strings.HasSuffix(key, "_one") || !re.MatchString(text) {
				continue
			}
			if _, ok := cat[key+"_one"]; !ok {
				t.Errorf("%v: %q = %q has no %q for one", lg, key, text, key+"_one")
			}
		}
		for key, text := range cat {
			if !strings.HasSuffix(key, "_one") {
				continue
			}
			for _, n := range nouns {
				if regexp.MustCompile(`\b1 (?:[\p{L}-]+ )?` + n + `\b`).MatchString(text) {
					t.Errorf("%v: %q = %q still has the plural %q", lg, key, text, n)
				}
			}
		}
	}
}

// The spans of time are the place the mistake was seen: "vor 1 Monaten".
func TestAgeSpansReadCorrectlyAtOne(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		lg   lang
		back time.Duration
		long string
	}{
		{langDE, 56 * day, "vor 1 Monat"},
		{langDE, 70 * day, "vor 2 Monaten"},
		{langDE, 8 * day, "vor 8 Tagen"},
		{langDE, 2 * week, "vor 2 Wochen"},
		{langDE, 400 * day, "vor 1 Jahr"},
		{langEN, 56 * day, "1 month ago"},
		{langEN, 70 * day, "2 months ago"},
		{langEN, 400 * day, "1 year ago"},
		{langEN, 3 * time.Hour, "3h ago"},
	} {
		got := longAge(c.lg, now, now.Add(-c.back))
		if got != c.long {
			t.Errorf("%v %v: longAge = %q, want %q", c.lg, c.back, got, c.long)
		}
	}
	// One week, one month and one year exist in both languages as singular.
	for _, c := range []struct {
		lg   lang
		back time.Duration
		want string
	}{
		{langDE, 5 * time.Minute, "vor 5 Min."},
		{langDE, 56 * day, "vor 1 Monat"},
	} {
		if got := longAge(c.lg, now, now.Add(-c.back)); got != c.want {
			t.Errorf("%v: %q, want %q", c.lg, got, c.want)
		}
	}
	for _, c := range []struct {
		lg   lang
		back time.Duration
		want string
	}{
		{langDE, 44 * time.Minute, "44 Min."},
		{langDE, 5 * day, "5 Tg."},
		{langDE, 3 * month, "3 Mon."},
		{langDE, 2 * year, "2 J."},
		{langEN, 44 * time.Minute, "44m"},
		{langEN, 5 * day, "5d"},
	} {
		if got := shortAge(c.lg, now, now.Add(-c.back)); got != c.want {
			t.Errorf("%v: shortAge = %q, want %q", c.lg, got, c.want)
		}
	}
}

func TestSingularPluralOfCountedKeys(t *testing.T) {
	for _, c := range []struct {
		lg        lang
		key       string
		one, many string
	}{
		{langDE, "packages.n_issues", "1 Issue", "2 Issues"},
		{langEN, "packages.n_issues", "1 issue", "2 issues"},
		{langDE, "packages.n_criteria", "1 offenes Kriterium", "3 offene Kriterien"},
		{langDE, "pulls.n_commits", "1 Commit", "4 Commits"},
		{langEN, "sessions.matches_many", "1 match", "4 matches"},
	} {
		n := int(c.many[0] - '0')
		if got := c.lg.msg(c.key, 1); got != c.one {
			t.Errorf("%v %s(1) = %q, want %q", c.lg, c.key, got, c.one)
		}
		if got := c.lg.msg(c.key, n); got != c.many {
			t.Errorf("%v %s(%d) = %q, want %q", c.lg, c.key, n, got, c.many)
		}
	}
}

// A time is a <time datetime> whose tooltip carries the full date with the year.
func TestTimeElementCarriesYearInTooltip(t *testing.T) {
	at := time.Date(2025, 3, 4, 9, 5, 0, 0, time.UTC)
	for _, lg := range []lang{langDE, langEN} {
		out := string(timeElem(lg, at, false, "age"))
		for _, want := range []string{`<time class="age" datetime="2025-03-04T09:05:00Z"`, `2025`, `09:05 UTC`, `data-local="title"`} {
			if !strings.Contains(out, want) {
				t.Errorf("%v: %s lacks %q", lg, out, want)
			}
		}
	}
	if got := string(timeElem(langDE, time.Time{}, false, "")); got != "" {
		t.Errorf("a zero time wrote %q", got)
	}
}

// A date group carries the year when it is not the current one.
func TestDayHeadingHasYearOutsideThisYear(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.Local)
	same := dayHeading(langDE, time.Date(2026, 11, 18, 10, 0, 0, 0, time.Local), now)
	if strings.Contains(same, "2026") {
		t.Errorf("this year has no year: %q", same)
	}
	for _, lg := range []lang{langDE, langEN} {
		old := dayHeading(lg, time.Date(2025, 11, 18, 10, 0, 0, 0, time.Local), now)
		if !strings.Contains(old, "2025") {
			t.Errorf("%v: another year needs the year: %q", lg, old)
		}
	}
	if got := dayHeading(langEN, now, now); got != langEN.msg("sessions.today") {
		t.Errorf("today: %q", got)
	}
}
