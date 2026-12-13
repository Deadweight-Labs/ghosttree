package web

// Texte des Blocks „Sessions“ im Profil; die Schlüssel sind in beiden Katalogen dieselben.

var messagesSessionShare = map[string]string{
	"profile.sessions.title":    "Sessions",
	"profile.sessions.who":      "When on, all members of the repo can read your sessions there, guests included. Turning it off leaves what is already shared shared.",
	"profile.sessions.aria":     "Share my sessions in %s",
	"profile.sessions.toggle":   "New sessions",
	"profile.sessions.existing": "Share existing (%d)",
	"profile.sessions.ask":      "Share your %[1]d private sessions in %[2]s with all members, guests included?",
	"profile.sessions.ask_one":  "Share your private session in %[2]s with all members, guests included?",
	"profile.sessions.do":       "Share",
	"profile.sessions.done":     "%s sessions shared.",
}

var messagesSessionShareDE = map[string]string{
	"profile.sessions.title":    "Sessions",
	"profile.sessions.who":      "Wenn an, lesen alle Mitglieder des Repos deine Sessions dort mit, auch Gäste. Ausschalten lässt schon Geteiltes geteilt.",
	"profile.sessions.aria":     "Meine Sessions in %s teilen",
	"profile.sessions.toggle":   "Neue Sessions",
	"profile.sessions.existing": "Vorhandene teilen (%d)",
	"profile.sessions.ask":      "Deine %[1]d privaten Sessions in %[2]s mit allen Mitgliedern teilen, auch Gästen?",
	"profile.sessions.ask_one":  "Deine private Session in %[2]s mit allen Mitgliedern teilen, auch Gästen?",
	"profile.sessions.do":       "Teilen",
	"profile.sessions.done":     "%s Sessions geteilt.",
}

func init() {
	for k, v := range messagesSessionShare {
		messages[k] = v
	}
	for k, v := range messagesSessionShareDE {
		messagesDE[k] = v
	}
}
