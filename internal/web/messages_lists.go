package web

// Texte der gemeinsamen Listen (REQ-842): die Zustände, die ein Umschalter
// "Offen / Geschlossen" je Art nennt, und die Filter, die erst mit der
// einheitlichen Suchzeile dazukamen. Sie kommen beim Start in beide Kataloge.

var messagesLists = map[string]string{
	"packages.no_match":          "No work package matches.",
	"packages.search_hint":       "Search packages, e.g. is:closed",
	"packages.search_label":      "Search work packages",
	"sessions.tab.open":          "Running",
	"sessions.tab.closed":        "Ended",
	"sessions.menu.machine":      "Machine",
	"sessions.menu.agent":        "Agent",
	"sessions.menu.period":       "Time",
	"sessions.menu.owner":        "Owner",
	"knowledge.state.open":       "Open",
	"knowledge.state.retired":    "Retired",
	"knowledge.state.superseded": "Superseded",
	"knowledge.state.archived":   "Archived",
	"knowledge.menu.type":        "Type",
	"knowledge.menu.any_type":    "Any type",
}

var messagesListsDE = map[string]string{
	"packages.no_match":          "Kein Arbeitspaket passt.",
	"packages.search_hint":       "Pakete suchen, z. B. is:closed",
	"packages.search_label":      "Arbeitspakete suchen",
	"sessions.tab.open":          "Laufend",
	"sessions.tab.closed":        "Beendet",
	"sessions.menu.machine":      "Maschine",
	"sessions.menu.agent":        "Agent",
	"sessions.menu.period":       "Zeitraum",
	"sessions.menu.owner":        "Besitzer",
	"knowledge.state.open":       "Offen",
	"knowledge.state.retired":    "Zurückgezogen",
	"knowledge.state.superseded": "Abgelöst",
	"knowledge.state.archived":   "Archiviert",
	"knowledge.menu.type":        "Art",
	"knowledge.menu.any_type":    "Jede Art",
}

func init() {
	for k, v := range messagesLists {
		messages[k] = v
	}
	for k, v := range messagesListsDE {
		messagesDE[k] = v
	}
}
