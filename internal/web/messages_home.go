package web

// Texte von "Zuhause" (REQ-839): das Dashboard als Startseite, die Seite der
// Person, der Posteingang nach Alter und das Sammel-Erledigen. Sie kommen beim
// Start in beide Kataloge.

var messagesHome = map[string]string{
	"nav.home":                  "Home",
	"shell.your_repos":          "Your repositories",
	"shell.account_settings":    "Account settings",
	"ui.org.tab.overview":       "Overview",
	"profile.recent":            "Recently active",
	"profile.all_n":             "All %d",
	"home.dash.title":           "Home",
	"home.dash.repos":           "Repositories",
	"home.dash.repos_find":      "Find a repository",
	"home.dash.repos_all":       "All %d",
	"home.dash.waiting":         "Waiting for you",
	"home.dash.waiting_all":     "All %d",
	"home.dash.waiting_none":    "Nothing is waiting for you.",
	"home.dash.packages":        "Open packages",
	"home.dash.merges":          "Recently merged",
	"home.dash.package_pct":     "%[1]d of %[2]d requirements met",
	"home.dash.no_repos_search": "No repository matches.",
	"inbox.grp.today":           "Today",
	"inbox.grp.week":            "This week",
	"inbox.grp.older":           "Older",
	"inbox.grp.stale":           "Older than 14 days",
	"inbox.bulk.pick":           "Select",
	"inbox.bulk.selected":       "Mark selected as done",
	"inbox.bulk.old":            "Mark notices older than 14 days as done",
	"inbox.bulk.confirm_title":  "Discard the selected cards?",
	"inbox.bulk.confirm_text":   "%d cards will leave your inbox. Your own tasks are dropped, not counted as done; tasks of others or of everyone only disappear from your inbox; questions are closed without an answer.",
	"inbox.bulk.confirm_do":     "Discard %d",
	"inbox.bulk.confirm_cancel": "Cancel",
	"inbox.bulk.done":           "%d marked as done",
}

var messagesHomeDE = map[string]string{
	"nav.home":                  "Startseite",
	"shell.your_repos":          "Deine Repositories",
	"shell.account_settings":    "Konto-Einstellungen",
	"ui.org.tab.overview":       "Übersicht",
	"profile.recent":            "Zuletzt aktiv",
	"profile.all_n":             "Alle %d",
	"home.dash.title":           "Startseite",
	"home.dash.repos":           "Repositories",
	"home.dash.repos_find":      "Repository suchen",
	"home.dash.repos_all":       "Alle %d",
	"home.dash.waiting":         "Wartet auf dich",
	"home.dash.waiting_all":     "Alle %d",
	"home.dash.waiting_none":    "Nichts wartet auf dich.",
	"home.dash.packages":        "Offene Pakete",
	"home.dash.merges":          "Zuletzt gemergt",
	"home.dash.package_pct":     "%[1]d von %[2]d Anforderungen erfüllt",
	"home.dash.no_repos_search": "Kein Repository passt.",
	"inbox.grp.today":           "Heute",
	"inbox.grp.week":            "Diese Woche",
	"inbox.grp.older":           "Älter",
	"inbox.grp.stale":           "Älter als 14 Tage",
	"inbox.bulk.pick":           "Auswählen",
	"inbox.bulk.selected":       "Auswahl erledigen",
	"inbox.bulk.old":            "Hinweise älter als 14 Tage erledigen",
	"inbox.bulk.confirm_title":  "Ausgewählte Karten verwerfen?",
	"inbox.bulk.confirm_text":   "%d Karten verlassen deinen Posteingang. Eigene Aufgaben werden verworfen, nicht als erledigt gezählt; Aufgaben anderer oder für alle verschwinden nur aus deinem Posteingang; Fragen werden ohne Antwort geschlossen.",
	"inbox.bulk.confirm_do":     "%d verwerfen",
	"inbox.bulk.confirm_cancel": "Abbrechen",
	"inbox.bulk.done":           "%d erledigt",
}

func init() {
	for k, v := range messagesHome {
		messages[k] = v
	}
	for k, v := range messagesHomeDE {
		messagesDE[k] = v
	}
}
