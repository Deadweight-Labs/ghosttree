package web

// Texts of the runs started by hand (REQ-832): the button and its form on the
// page of a workflow, and the marks of a dry run on the page of a run.

func init() {
	for _, m := range [][3]string{
		{"wf.start", "Start run", "Lauf starten"},
		{"wf.start.go", "Start", "Starten"},
		{"wf.start.pr", "Merged pull request", "Gemergter Pull Request"},
		{"wf.start.idea", "Idea", "Idee"},
		{"wf.start.no_pr", "No merged pull requests yet.", "Noch kein gemergter Pull Request."},
		{"wf.start.rate", "This workflow already ran 30 times in the last hour. Try again later.", "Dieser Workflow lief in der letzten Stunde schon 30-mal. Später noch einmal versuchen."},
		{"wf.start.subject", "That pull request or idea does not exist in this repository.", "Diesen Pull Request oder diese Idee gibt es in diesem Repo nicht."},
		{"wf.start.off", "This workflow is switched off. Switch it on to start a run.", "Dieser Workflow ist abgeschaltet. Zum Starten erst anschalten."},
		{"wf.started_by", "Started by %s", "Gestartet von %s"},
		{"wf.dry", "Dry run", "Trockenlauf"},
		{"wf.dry.would_propose", "Would be proposed", "Würde vorgeschlagen"},
		{"wf.dry.would_apply", "Would be applied", "Würde übernommen"},
		{"wf.dry.evidence_ok", "Quotes found", "Belege gefunden"},
		{"wf.dry.evidence_no", "Quotes not found", "Belege nicht gefunden"},
		{"wf.sum.would_propose", "%d would be proposed", "%d würden vorgeschlagen"},
		{"wf.sum.would_apply", "%d would be applied", "%d würden übernommen"},
	} {
		messages[m[0]] = m[1]
		messagesDE[m[0]] = m[2]
	}
}
