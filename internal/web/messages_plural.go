package web

// Time units of the short form and the singular of every counted noun that
// stood only in the plural (REQ-842): "1 Monat", "vor 1 Woche", "1 Commit".
// lang.msg picks key+"_one" when the first argument is 1. The catalog test
// (plural_test.go) fails for a counted noun that has no singular.

var messagesPlural = map[string]string{
	"list.problem":     "Not understood, not applied:",
	"age.short.months": "%dmo",
	"age.short.years":  "%dy",

	"adm.source.imported_one":       "1 as project",
	"garden.admin.checked_one":      "1 entry checked so far, the oldest look is from %[2]s",
	"context.size_one":              "1 line · %[2]s characters",
	"adm.transcripts.summary_one":   "At most 1 line; a sample of %[2]d. Stored: %[3]s of the text, after ctx db slim-sessions: %[4]s.",
	"adm.source.repos_one":          "1 repo",
	"age.days_ago_one":              "1 day ago",
	"age.months_ago_one":            "1 month ago",
	"age.weeks_ago_one":             "1 week ago",
	"age.span.months_one":           "1 month",
	"age.span.weeks_one":            "1 week",
	"ai.test.rate_limit_one":        "Too many tests. Try again in 1 second.",
	"commit.changed_more_one":       "1 more file not listed",
	"gardener.proposals_one":        "1 proposal",
	"inbox.bulk.confirm_text_one":   "1 card will leave your inbox. Tasks are dropped, not counted as done; questions are closed without an answer.",
	"join.expires_days_one":         "Expires in 1 day",
	"join.expires_hours_one":        "Expires in 1 hour",
	"mail.error_pw_short_one":       "Use at least 1 character.",
	"nav.tasks_open_one":            "1 open task for you",
	"packages.n_issues":             "%d issues",
	"packages.n_issues_one":         "1 issue",
	"packages.n_criteria":           "%d open criteria",
	"packages.n_criteria_one":       "1 open criterion",
	"packages.line":                 "%[1]s, %[2]s",
	"pulls.chk.features_open_one":   "1 description not looked at yet",
	"pulls.ev.commits_one":          "committed 1 commit",
	"pulls.meta.proposed_one":       "proposed a merge of 1 commit from",
	"pulls.meta.wants_one":          "wants to merge 1 commit from",
	"pulls.n_commits_one":           "1 commit",
	"search.min_chars_one":          "Type at least 1 character.",
	"sessions.ev.more_files_one":    "1 more file",
	"sessions.ev.tools_one":         "made 1 tool call",
	"sessions.find_count_one":       "1 result",
	"sessions.in_sessions_many_one": "in 1 session",
	"sessions.matches_many_one":     "1 match",
	"sessions.secrets_many_one":     "1 possible secret in this session. Share anyway?",
	"sessions.show_all_lines_one":   "Show the 1 line",
	"sessions.show_all_prompts_one": "Show the 1 prompt",
	"sessions.tools.commands_one":   "1 command",
	"sessions.tools.edits_one":      "1 edit",
	"sessions.tools.ghost_one":      "1 ghosttree call",
	"sessions.tools.reads_one":      "1 read",
	"sessions.tools.searches_one":   "1 search",
	"workshop.ask.close_one":        "1 decision is still open. Close the discussion anyway?",
}

var messagesPluralDE = map[string]string{
	"list.problem":     "Nicht verstanden, wird nicht angewendet:",
	"age.short.months": "%d Mon.",
	"age.short.years":  "%d J.",

	"adm.source.imported_one":       "1 als Projekt",
	"sessions.matches_many_one":     "1 Treffer",
	"sessions.find_count_one":       "1 Treffer",
	"garden.admin.checked_one":      "1 Eintrag bisher geprüft, die älteste Prüfung ist vom %[2]s",
	"context.size_one":              "1 Zeile · %[2]s Zeichen",
	"adm.transcripts.summary_one":   "Höchstens 1 Zeile; Stichprobe von %[2]d. Gespeichert: %[3]s des Texts, nach ctx db slim-sessions: %[4]s.",
	"adm.source.repos_one":          "1 Repo",
	"age.days_ago_one":              "vor 1 Tag",
	"age.months_ago_one":            "vor 1 Monat",
	"age.weeks_ago_one":             "vor 1 Woche",
	"age.span.months_one":           "1 Monat",
	"age.span.weeks_one":            "1 Woche",
	"ai.test.rate_limit_one":        "Zu viele Tests. Versuche es in 1 Sekunde noch einmal.",
	"commit.changed_more_one":       "1 weitere Datei nicht aufgeführt",
	"gardener.proposals_one":        "1 Vorschlag",
	"inbox.bulk.confirm_text_one":   "1 Karte verlässt deinen Posteingang. Aufgaben werden verworfen, nicht als erledigt gezählt; Fragen werden ohne Antwort geschlossen.",
	"join.expires_days_one":         "Läuft ab in 1 Tag",
	"join.expires_hours_one":        "Läuft ab in 1 Stunde",
	"mail.error_pw_short_one":       "Nimm mindestens 1 Zeichen.",
	"nav.tasks_open_one":            "1 offene Aufgabe für dich",
	"packages.n_issues":             "%d Issues",
	"packages.n_issues_one":         "1 Issue",
	"packages.n_criteria":           "%d offene Kriterien",
	"packages.n_criteria_one":       "1 offenes Kriterium",
	"packages.line":                 "%[1]s, %[2]s",
	"pulls.chk.features_open_one":   "1 Beschreibung noch nicht angesehen",
	"pulls.ev.commits_one":          "hat 1 Commit committet",
	"pulls.meta.proposed_one":       "bat um die Übernahme von 1 Commit aus",
	"pulls.meta.wants_one":          "bittet um die Übernahme von 1 Commit aus",
	"pulls.n_commits_one":           "1 Commit",
	"search.min_chars_one":          "Mindestens 1 Zeichen eingeben.",
	"sessions.ev.more_files_one":    "1 weitere Datei",
	"sessions.ev.tools_one":         "hat 1 Werkzeugaufruf gemacht",
	"sessions.in_sessions_many_one": "in 1 Session",
	"sessions.secrets_many_one":     "1 mögliches Secret in dieser Session. Trotzdem teilen?",
	"sessions.show_all_lines_one":   "Die eine Zeile zeigen",
	"sessions.show_all_prompts_one": "Den einen Prompt zeigen",
	"sessions.tools.commands_one":   "1 Befehl",
	"sessions.tools.edits_one":      "1 Änderung",
	"sessions.tools.ghost_one":      "1 ghosttree-Aufruf",
	"sessions.tools.reads_one":      "1 Lesezugriff",
	"sessions.tools.searches_one":   "1 Suche",
	"workshop.ask.close_one":        "1 Entscheidung ist noch offen. Diskussion trotzdem beenden?",
}

func init() {
	for k, v := range messagesPlural {
		messages[k] = v
	}
	for k, v := range messagesPluralDE {
		messagesDE[k] = v
	}
}
