package web

// The column of facts every detail page shares, and the Checks tab and the status
// line of a pull request (REQ-843).
func init() {
	for key, text := range map[string][2]string{
		"issue.side.assignees":    {"Assignees", "Zuständig"},
		"issue.side.labels":       {"Labels", "Labels"},
		"issue.side.package":      {"Work package", "Arbeitspaket"},
		"issue.side.features":     {"Features", "Features"},
		"issue.side.development":  {"Development", "Entwicklung"},
		"issue.side.watch":        {"Subscription", "Abo"},
		"issue.side.none":         {"None", "Keine"},
		"issue.dev.inherited":     {"inherited from %s", "geerbt von %s"},
		"issue.dev.github":        {"On GitHub", "Auf GitHub"},
		"pulls.tab.checks":        {"Checks", "Checks"},
		"pulls.stat.checks_ok":    {"All checks passed", "Alle Checks bestanden"},
		"pulls.stat.checks_bad":   {"Checks failed", "Checks fehlgeschlagen"},
		"pulls.stat.checks_wait":  {"Checks are running", "Checks laufen"},
		"pulls.stat.checks_none":  {"No checks reported", "Keine Checks gemeldet"},
		"pulls.stat.open_req":     {"%d required criteria still open", "%d Pflichtkriterien noch offen"},
		"pulls.stat.open_req_one": {"1 required criterion still open", "1 Pflichtkriterium noch offen"},
		"pulls.stat.req_done":     {"All required criteria met", "Alle Pflichtkriterien erfüllt"},
		"pulls.stat.merge":        {"Merge on GitHub", "Auf GitHub mergen"},
		"pulls.stat.merged":       {"Merged", "Gemergt"},
		"pulls.stat.closed":       {"Closed without merging", "Ohne Merge geschlossen"},
		"pulls.checks.head":       {"Latest commit", "Letzter Commit"},
		"pulls.checks.ci":         {"Checks on GitHub", "Checks auf GitHub"},
		"pulls.checks.ghosttree":  {"ghosttree", "ghosttree"},
		"pulls.checks.empty":      {"No checks reported for the latest commit.", "Für den letzten Commit wurden keine Checks gemeldet."},
		"pulls.checks.no_commit":  {"No commit known yet.", "Noch kein Commit bekannt."},
	} {
		messages[key] = text[0]
		messagesDE[key] = text[1]
	}
}
