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
		{"wf.sys.garden.desc", "Keeps the knowledge in order: describes files, checks entries against the code, looks after the ledger and finds what has lain idle. The switch, schedule and budget in the settings govern the runs that ctx garden run-due starts.", "Hält das Wissen in Ordnung: beschreibt Dateien, prüft Einträge gegen den Code, pflegt das Ledger und findet Liegengebliebenes. Schalter, Zeitplan und Budget in den Einstellungen steuern die Läufe, die ctx garden run-due startet."},
		{"wf.sys.distill", "Distiller", "Destillierer"},
		{"wf.sys.distill.desc", "Turns finished sessions into knowledge entries that wait on the review page. Off until an owner switches it on in the settings; a job on the server runs it. It leaves out what an open proposal of the merge already says.", "Macht aus beendeten Sessions Wissenseinträge, die auf der Prüfseite warten. Aus, bis ein Owner ihn in den Einstellungen einschaltet; ein Job auf dem Server führt ihn aus. Was ein offener Vorschlag des Merges schon sagt, lässt er weg."},
		{"wf.sys.job.sessions", "Knowledge from finished sessions", "Wissen aus beendeten Sessions"},
		{"wf.sys.job.ghosts", "Descriptions of files", "Beschreibungen von Dateien"},
		{"wf.sys.job.check", "Checking knowledge", "Wissen prüfen"},
		{"wf.sys.job.ledger", "Ledger", "Ledger"},
		{"wf.sys.job.idle", "What has lain idle", "Liegengebliebenes"},
		{"wf.sys.state.on", "Running", "Läuft"},
		{"wf.sys.state.off", "Off", "Aus"},
		{"wf.sys.state.blocked", "On, but cannot run", "An, kann aber nicht laufen"},
		{"wf.sys.state.idle", "On, no run in the last 48 hours", "An, kein Lauf in den letzten 48 Stunden"},
		{"wf.sys.state.outside", "Runs outside the settings", "Läuft außerhalb der Einstellungen"},
		{"wf.sys.outside_note", "The gardener wrote %d entries that no recorded run covers. It runs by a path that the switch, the schedule and the budget do not govern.", "Der Gärtner hat %d Einträge geschrieben, die kein aufgezeichneter Lauf abdeckt. Er läuft über einen Weg, den Schalter, Zeitplan und Budget nicht steuern."},
		{"wf.sys.outside_note_one", "The gardener wrote 1 entry that no recorded run covers. It runs by a path that the switch, the schedule and the budget do not govern.", "Der Gärtner hat 1 Eintrag geschrieben, den kein aufgezeichneter Lauf abdeckt. Er läuft über einen Weg, den Schalter, Zeitplan und Budget nicht steuern."},
		{"wf.reach.neutral", "Not runnable: no model can be reached. An owner of the namespace can fix it.", "Nicht lauffähig: Kein Modell ist erreichbar. Ein Owner des Namensraums kann das beheben."},
		{"wf.branches.unknown", "Default branch unknown: the trigger fires only on the GitHub default branch. Name the branches in the file.", "Standardbranch unbekannt: Der Trigger feuert nur auf dem GitHub-Standardbranch. Nenne die Branches in der Datei."},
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
