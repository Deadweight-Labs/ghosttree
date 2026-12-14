package web

// Texte der Befehlspalette und des „Neu“-Menüs (REQ-840). Sie kommen beim
// Start in beide Kataloge.

var messagesPalette = map[string]string{
	"shell.pal_title":    "Search or jump to",
	"shell.pal_close":    "Close",
	"shell.pal_results":  "Results",
	"shell.pal_recent":   "Recent",
	"shell.pal_objects":  "Objects",
	"shell.pal_pages":    "Pages",
	"shell.pal_repos":    "Repositories",
	"shell.pal_commands": "Commands",
	"shell.pal_all":      "All repositories",
	"newpick.none":       "There is no repository you can create this in yet.",
}

var messagesPaletteDE = map[string]string{
	"shell.pal_title":    "Suchen oder springen zu",
	"shell.pal_close":    "Schließen",
	"shell.pal_results":  "Ergebnisse",
	"shell.pal_recent":   "Zuletzt besucht",
	"shell.pal_objects":  "Objekte",
	"shell.pal_pages":    "Seiten",
	"shell.pal_repos":    "Repositories",
	"shell.pal_commands": "Befehle",
	"shell.pal_all":      "Alle Repositories",
	"newpick.none":       "Es gibt noch kein Repository, in dem du das anlegen darfst.",
}

func init() {
	for k, v := range messagesPalette {
		messages[k] = v
	}
	for k, v := range messagesPaletteDE {
		messagesDE[k] = v
	}
}
