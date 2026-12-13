package web

import (
	"html"
	"html/template"
	"time"
)

// One place for the time of a page (REQ-842). A time is written in one of two
// lengths and always as a <time datetime> whose tooltip carries the full date
// with the year:
//
//	short  "44 Min.", "5 Tg.", "3 Mon."     in lists, beside a title or a person
//	long   "vor 3 Wochen", "in 2 Tagen"     in heads and sentences
//
// The words come from the catalog; a unit that has a singular ("1 Woche") has it
// under key+"_one" (lang.singular), so no page reads "1 Monaten".

// shortAge writes an age short: now, 5 min, 3 h, 2 d, 4 mo, 2 y.
func shortAge(l lang, now, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return l.msg("age.now")
	case d < time.Hour:
		return l.msg("age.short.min", int(d/time.Minute))
	case d < 48*time.Hour:
		return l.msg("age.short.hours", int(d/time.Hour))
	case d < 60*day:
		return l.msg("age.short.days", int(d/day))
	case d < year:
		return l.msg("age.short.months", int(d/month))
	}
	return l.msg("age.short.years", int(d/year))
}

// longAge writes an age for a head or a sentence: "just now", "3 weeks ago",
// "in 2 days".
func longAge(l lang, now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d >= time.Minute:
		return l.msg("time.ago", spanText(l, d, false))
	case d <= -time.Minute:
		return l.msg("time.in", spanText(l, -d, true))
	}
	return l.msg("age.now")
}

// fullStamp is the date and the time with the year, for a tooltip: "2026-12-13
// 09:41 UTC". The script (localtime.js) replaces it with the reader's own zone.
func fullStamp(_ lang, t time.Time) string { return t.UTC().Format("2006-01-02 15:04") + " UTC" }

// rfcStamp is a time as RFC 3339 in UTC, the value of datetime.
func rfcStamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// clockText is an absolute time for a line of text: the time of day for today,
// the date and the time within this year, with the year for any other year.
func clockText(l lang, t, now time.Time) string {
	t, now = t.In(time.Local), now.In(time.Local)
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	return l.date(t, t.Year() != now.Year()) + " " + t.Format("15:04")
}

// ageParts are what a list row needs of a time: the short text, the tooltip and
// the stamp of the <time> element; a zero time has none of them.
func ageParts(l lang, now, t time.Time) (text, title, stamp string) {
	if t.IsZero() {
		return "", "", ""
	}
	return shortAge(l, now, t), fullStamp(l, t), rfcStamp(t)
}

// setAge writes the time of a row.
func (r *uiRow) setAge(l lang, now, t time.Time) {
	r.Age, r.AgeTitle, r.AgeStamp = ageParts(l, now, t)
}

// timeElem writes the <time> element of one time. Long is the sentence form;
// class may be empty. The tooltip is the full date with the year, in the zone of
// the reader once the script has run (data-local="title").
func timeElem(l lang, t time.Time, long bool, class string) template.HTML {
	if t.IsZero() {
		return ""
	}
	now := overviewNow().UTC()
	text := shortAge(l, now, t)
	if long {
		text = longAge(l, now, t)
	}
	c := ""
	if class != "" {
		c = ` class="` + html.EscapeString(class) + `"`
	}
	return template.HTML(`<time` + c + ` datetime="` + html.EscapeString(rfcStamp(t)) + `" data-local="title" title="` + html.EscapeString(fullStamp(l, t)) + `">` + html.EscapeString(text) + `</time>`)
}

// dayHeading is the heading of a day in a list that is grouped by date: Today,
// Yesterday, the weekday and date within the year, with the year for any other
// year ("13. Dec 2025").
func dayHeading(l lang, t, now time.Time) string {
	t, now = t.In(time.Local), now.In(time.Local)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	switch {
	case d.Equal(today):
		return l.msg("sessions.today")
	case d.Equal(today.AddDate(0, 0, -1)):
		return l.msg("sessions.yesterday")
	case t.Year() == now.Year():
		return l.weekdayDate(t)
	}
	return l.weekdayYearDate(t)
}
