package web

// Texts of REQ-837: the tab Workflows built like Actions, the system
// workflows (the gardener and the distiller) and the warnings before a
// workflow is switched on.

func init() {
	for _, m := range [][3]string{
		{"wf.runs", "Runs", "Läufe"},
		{"wf.manual", "By hand", "Von Hand"},
		{"wf.side.all", "All runs", "Alle Läufe"},
		{"wf.side.system", "System", "System"},
		{"wf.sys.badge", "System", "System"},
		{"wf.sys.settings", "Settings", "Einstellungen"},
		{"wf.sys.owner_only", "Only an owner of the namespace changes the settings", "Nur ein Owner des Namensraums ändert die Einstellungen"},
		{"wf.sys.next", "Next run: %s", "Nächster Lauf: %s"},
		{"wf.sys.garden", "Gardener", "Gärtner"},
		{"wf.sys.garden.desc", "Keeps the knowledge in order: describes files, checks entries against the code, looks after the ledger and finds what has lain idle. One switch in the settings covers all of it.", "Hält das Wissen in Ordnung: beschreibt Dateien, prüft Einträge gegen den Code, pflegt das Ledger und findet Liegengebliebenes. Ein Schalter in den Einstellungen gilt für alles davon."},
		{"wf.sys.distill", "Distiller", "Destillierer"},
		{"wf.sys.distill.desc", "Turns finished sessions into knowledge and wishes. It runs as a service of its own with its own timer; its runs are not recorded here yet and the gardener's switch does not cover it.", "Macht aus beendeten Sessions Wissen und Wünsche. Er läuft als eigener Dienst mit eigenem Zeitgeber; seine Läufe stehen hier noch nicht, und der Schalter des Gärtners gilt nicht für ihn."},
		{"wf.sys.job.ghosts", "Descriptions of files", "Beschreibungen von Dateien"},
		{"wf.sys.job.check", "Checking knowledge", "Wissen prüfen"},
		{"wf.sys.job.ledger", "Ledger", "Ledger"},
		{"wf.sys.job.idle", "What has lain idle", "Liegengebliebenes"},
		{"wf.sys.state.on", "Running", "Läuft"},
		{"wf.sys.state.off", "Off", "Aus"},
		{"wf.sys.state.blocked", "On, but cannot run", "An, kann aber nicht laufen"},
		{"wf.sys.state.own", "Own service", "Eigener Dienst"},
		{"wf.head.file", "File and versions", "Datei und Versionen"},
		{"wf.filter.search", "Search the runs", "Läufe durchsuchen"},
		{"wf.filter.workflow", "Workflow", "Workflow"},
		{"wf.filter.state", "Status", "Status"},
		{"wf.filter.event", "Trigger", "Auslöser"},
		{"wf.filter.branch", "Branch", "Branch"},
		{"wf.filter.all_workflows", "All workflows", "Alle Workflows"},
		{"wf.filter.all_states", "Any status", "Jeder Status"},
		{"wf.filter.all_events", "Any trigger", "Jeder Auslöser"},
		{"wf.filter.all_branches", "Any branch", "Jeder Branch"},
		{"wf.filter.apply", "Filter", "Filtern"},
		{"wf.filter.clear", "Clear the filter", "Filter zurücksetzen"},
		{"wf.filter.none", "No run matches the filter.", "Kein Lauf passt zum Filter."},
		{"wf.filter.none_q", "No run matches “{q}”.", "Kein Lauf passt zu „{q}“."},
		{"wf.reach.fix", "Set up a connection", "Anbindung einrichten"},
		{"wf.reach.no_connection", "No AI connection reaches this namespace: it has none of its own and the server's is not released to it. Runs would fail.", "Keine KI-Anbindung erreicht diesen Namensraum: Er hat keine eigene, und die des Servers ist ihm nicht freigegeben. Läufe würden scheitern."},
		{"wf.reach.no_alias", "The model alias %s does not exist. Runs would fail.", "Den Modell-Alias %s gibt es nicht. Läufe würden scheitern."},
		{"wf.reach.not_usable", "The model alias %s points at a connection this namespace may not use. Runs would fail.", "Der Modell-Alias %s zeigt auf eine Anbindung, die dieser Namensraum nicht nutzen darf. Läufe würden scheitern."},
		{"wf.reach.budget", "No budget is left for the alias %s. Runs would stop.", "Für den Alias %s ist kein Budget übrig. Läufe würden anhalten."},
	} {
		messages[m[0]] = m[1]
		messagesDE[m[0]] = m[2]
	}
}
