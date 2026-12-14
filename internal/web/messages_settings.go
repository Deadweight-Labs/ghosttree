package web

// Texte der Einstellungen (REQ-844): die Kontoseite /ui/settings und die vier
// Gruppen der Organisations-Einstellungen. Sie kommen beim Start in beide Kataloge.

var messagesSettings = map[string]string{
	"settings.connections":        "Connections",
	"settings.connections.none":   "Nothing to connect on this server.",
	"profile.sessions.none":       "No repositories yet.",
	"settings.group.general":      "General",
	"settings.group.rights":       "Members and permissions",
	"settings.group.automation":   "AI and automation",
	"settings.group.integrations": "Integrations",
	"adm.general.org":             "Organization",
}

var messagesSettingsDE = map[string]string{
	"settings.connections":        "Verknüpfungen",
	"settings.connections.none":   "Auf diesem Server gibt es nichts zu verknüpfen.",
	"profile.sessions.none":       "Noch keine Repositories.",
	"settings.group.general":      "Allgemein",
	"settings.group.rights":       "Mitglieder und Rechte",
	"settings.group.automation":   "KI und Automatisierung",
	"settings.group.integrations": "Integrationen",
	"adm.general.org":             "Organisation",
}

func init() {
	for k, v := range messagesSettings {
		messages[k] = v
	}
	for k, v := range messagesSettingsDE {
		messagesDE[k] = v
	}
}
