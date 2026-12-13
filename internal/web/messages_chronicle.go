package web

// Texte der Repo-Chronik und der Abos (REQ-836): Beschriftungen, kein Erklärtext.

var messagesChronicle = map[string]string{
	"repo.tab.chronicle":        "Chronicle",
	"repo.chron.branches_label": "Branch",
	"repo.chron.chapter":        "Chapter",
	"repo.chron.open_after":     "Still open",
	"repo.chron.auto":           "Automatic, unchecked",
	"repo.chron.confirm":        "Confirm",
	"repo.chron.run":            "Run #%d",
	"repo.chron.edited_by":      "Last edited by %s",
	"repo.chron.edit":           "Edit",
	"repo.chron.versions":       "History",
	"repo.chron.version":        "Version %d",
	"repo.chron.by_run":         "Workflow",
	"repo.chron.headline":       "Headline",
	"repo.chron.body":           "Text",
	"repo.chron.open_field":     "Still open, one point per line",
	"repo.chron.save":           "Save",
	"repo.chron.empty":          "Nothing on this branch yet.",
	"repo.chron.feed":           "Atom feed",
	"repo.chron.err.limits":     "Headline up to %[1]d chars, up to %[2]d sentences, up to %[3]d open points.",
	"repo.chron.start_chapter":  "Also write a chapter",
	"repo.watch.aria":           "Watch this repository",
	"repo.watch.button":         "Watch",
	"repo.watch.participating":  "Participating",
	"repo.watch.branches":       "Branches",
	"repo.watch.releases":       "Releases",
	"repo.watch.off":            "Off",
	"repo.watch.save":           "Save",
	"repo.watch.on":             "Subscribed",
	"repo.watch.not":            "Not subscribed",
	"repo.watch.sub":            "Subscribe",
	"repo.watch.unsub":          "Unsubscribe",
	"inbox.watch.lead":          "Subscription",
	"inbox.watch.open":          "Open",
	"inbox.act.seen":            "Mark as read",
	"inbox.short.seen":          "Read",
	"notify.watch":              "Subscriptions",
	"wf.kind.chronicle":         "Chronicle entry",
}

var messagesChronicleDE = map[string]string{
	"repo.tab.chronicle":        "Chronik",
	"repo.chron.branches_label": "Branch",
	"repo.chron.chapter":        "Kapitel",
	"repo.chron.open_after":     "Noch offen",
	"repo.chron.auto":           "Automatisch, ungeprüft",
	"repo.chron.confirm":        "Bestätigen",
	"repo.chron.run":            "Lauf #%d",
	"repo.chron.edited_by":      "Zuletzt bearbeitet von %s",
	"repo.chron.edit":           "Bearbeiten",
	"repo.chron.versions":       "Verlauf",
	"repo.chron.version":        "Fassung %d",
	"repo.chron.by_run":         "Workflow",
	"repo.chron.headline":       "Schlagzeile",
	"repo.chron.body":           "Text",
	"repo.chron.open_field":     "Noch offen, ein Punkt je Zeile",
	"repo.chron.save":           "Speichern",
	"repo.chron.empty":          "Auf diesem Branch steht noch nichts.",
	"repo.chron.feed":           "Atom-Feed",
	"repo.chron.err.limits":     "Schlagzeile bis %[1]d Zeichen, bis %[2]d Sätze, bis %[3]d offene Punkte.",
	"repo.chron.start_chapter":  "Auch ein Kapitel schreiben",
	"repo.watch.aria":           "Dieses Repo beobachten",
	"repo.watch.button":         "Beobachten",
	"repo.watch.participating":  "Teilnehmend",
	"repo.watch.branches":       "Branches",
	"repo.watch.releases":       "Releases",
	"repo.watch.off":            "Aus",
	"repo.watch.save":           "Speichern",
	"repo.watch.on":             "Abonniert",
	"repo.watch.not":            "Nicht abonniert",
	"repo.watch.sub":            "Abonnieren",
	"repo.watch.unsub":          "Abo beenden",
	"inbox.watch.lead":          "Abo",
	"inbox.watch.open":          "Öffnen",
	"inbox.act.seen":            "Als gelesen markieren",
	"inbox.short.seen":          "Gelesen",
	"notify.watch":              "Abos",
	"wf.kind.chronicle":         "Chronik-Eintrag",
}

func init() {
	for k, v := range messagesChronicle {
		messages[k] = v
	}
	for k, v := range messagesChronicleDE {
		messagesDE[k] = v
	}
}
