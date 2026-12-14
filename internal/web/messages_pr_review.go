package web

// Texts of the review of a pull request (REQ-838): the merge line on the page of a
// pull request, the section on the page of a run, and the word for the new event.
func init() {
	for key, text := range map[string][2]string{
		"pulls.gate.pending":             {"ghosttree is reviewing", "ghosttree prüft noch"},
		"pulls.gate.released":            {"Released by ghosttree", "Freigegeben von ghosttree"},
		"pulls.gate.overridden":          {"Released by an owner", "Freigegeben, von einem Owner übersteuert"},
		"pulls.gate.blocked":             {"Blocked by ghosttree: %d criteria open", "Blockiert durch ghosttree: %d Kriterien offen"},
		"pulls.gate.blocked_one":         {"Blocked by ghosttree: 1 criterion open", "Blockiert durch ghosttree: 1 Kriterium offen"},
		"pulls.gate.blocked_none":        {"Blocked by ghosttree: no verdict yet", "Blockiert durch ghosttree: noch kein Urteil"},
		"pulls.gate.failed":              {"The review did not run to its end. Start the run again.", "Die Prüfung ist nicht zu Ende gelaufen. Den Lauf neu starten."},
		"pulls.gate.override_line":       {"Overridden by %[1]s: %[2]s", "Übersteuert von %[1]s: %[2]s"},
		"pulls.gate.reason":              {"Reason for the release", "Begründung für die Freigabe"},
		"pulls.gate.override":            {"Release anyway", "Trotzdem freigeben"},
		"pulls.gate.v.proven":            {"proven", "belegt"},
		"pulls.gate.v.open":              {"open", "offen"},
		"pulls.gate.v.contradicted":      {"contradicted", "widersprochen"},
		"pulls.gate.v.done":              {"already done", "schon erledigt"},
		"pulls.gate.note.no_app":         {"Not shown on GitHub: no GitHub App is set up.", "Nicht auf GitHub zu sehen: keine GitHub-App eingerichtet."},
		"pulls.gate.note.no_permission":  {"Not shown on GitHub: the App lacks the right Checks: write.", "Nicht auf GitHub zu sehen: der App fehlt das Recht Checks: write."},
		"pulls.gate.note.commit_gone":    {"Not shown on GitHub: GitHub does not know the commit any more.", "Nicht auf GitHub zu sehen: GitHub kennt den Commit nicht mehr."},
		"pulls.gate.note.error":          {"Not shown on GitHub yet: writing the check run failed, ghosttree tries again.", "Noch nicht auf GitHub zu sehen: das Schreiben des Check-Runs schlug fehl, ghosttree versucht es erneut."},
		"wf.tpl.pr_review":               {"Review at every push", "Prüfung bei jedem Push"},
		"wf.tpl.pr_review_opened":        {"Review when opened", "Prüfung beim Öffnen"},
		"wf.event.pr.opened":             {"Opened", "Geöffnet"},
		"wf.kind.review":                 {"Review", "Prüfung"},
		"wf.review":                      {"Review of the pull request", "Prüfung des Pull Requests"},
		"wf.review.running":              {"Running", "Läuft"},
		"wf.review.pass":                 {"Releases the merge", "Gibt den Merge frei"},
		"wf.review.block":                {"Blocks the merge", "Blockiert den Merge"},
		"wf.review.failed":               {"No verdict", "Kein Urteil"},
		"wf.review.skipped":              {"Skipped", "Übersprungen"},
		"wf.review.empty":                {"Nothing to review", "Nichts zu prüfen"},
		"wf.review.norequest":            {"Names no issue: action required", "Nennt kein Issue: Handlung nötig"},
		"wf.review.check_neutral":        {"Neutral", "Neutral"},
		"wf.review.check_action":         {"Action required", "Handlung nötig"},
		"wf.review.counts":               {"%[1]d proven, %[2]d open, %[3]d contradicted; %[4]d hold the merge", "%[1]d belegt, %[2]d offen, %[3]d widersprochen; %[4]d halten den Merge an"},
		"wf.review.pull":                 {"Pull request", "Pull Request"},
		"wf.review.check":                {"Check run ghosttree Review on GitHub", "Prüf-Check von ghosttree auf GitHub"},
		"wf.review.check_running":        {"Running", "Läuft"},
		"wf.review.check_success":        {"Success", "Erfolg"},
		"wf.review.check_failure":        {"Failure", "Fehlschlag"},
		"wf.review.holds":                {"holds the merge", "hält den Merge an"},
		"issue.ev.review_overridden":     {"released a pull request that ghosttree blocked", "gab einen Pull Request frei, den ghosttree angehalten hatte"},
		"requests.act.review_overridden": {"Review overridden", "Prüfung übersteuert"},
	} {
		messages[key] = text[0]
		messagesDE[key] = text[1]
	}
}
