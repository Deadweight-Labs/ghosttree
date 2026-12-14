package web

// Texts of REQ-847: the proposals of workflows in the inbox, the hints, the
// proposal queue and the figures in Insights.

func init() {
	for _, m := range [][3]string{
		{"inbox.filter.workflows", "Workflows", "Workflows"},
		{"inbox.props.run", "Run #%d", "Lauf #%d"},
		{"inbox.props.title", "%d proposals", "%d Vorschläge"},
		{"inbox.props.title_one", "1 proposal", "1 Vorschlag"},
		{"inbox.props.title_parked", "%d proposals set aside", "%d Vorschläge zurückgestellt"},
		{"inbox.props.title_parked_one", "1 proposal set aside", "1 Vorschlag zurückgestellt"},
		{"inbox.props.parked", "%d set aside", "%d zurückgestellt"},
		{"inbox.props.parked_one", "1 set aside", "1 zurückgestellt"},
		{"inbox.props.all", "All", "Alle"},
		{"inbox.props.approve", "Accept", "Annehmen"},
		{"inbox.props.reject", "Reject", "Ablehnen"},
		{"inbox.props.restore", "Bring back", "Zurückholen"},
		{"inbox.props.done_approve", "%d accepted.", "%d angenommen."},
		{"inbox.props.done_reject", "%d rejected.", "%d abgelehnt."},
		{"inbox.props.done_restore", "%d brought back.", "%d zurückgeholt."},
		{"inbox.props.left", "%d left as they were: changed since or decided meanwhile.", "%d blieben liegen: inzwischen geändert oder schon entschieden."},
		{"inbox.props.none", "Nothing changed.", "Nichts geändert."},
		{"inbox.props.why.issue_closed", "Issue closed", "Issue geschlossen"},
		{"inbox.props.why.pr_dropped", "Pull request dropped", "Pull Request verworfen"},
		{"inbox.props.why.file_gone", "File gone", "Datei weg"},
		{"inbox.props.why.entry_gone", "Entry gone", "Eintrag weg"},
		{"inbox.props.why.old", "Waited too long", "Zu lange gewartet"},
		{"inbox.hint.system", "ghosttree", "ghosttree"},
		{"inbox.hint.queue_parked", "%[1]s proposals set aside in %[2]s: evidence gone or waiting too long. They can be brought back.", "%[1]s Vorschläge in %[2]s zurückgestellt: Beleg weg oder zu lange gewartet. Sie lassen sich zurückholen."},
		{"inbox.hint.cap80", "%[1]s %% of the monthly cap used (%[2]s of %[3]s USD).", "%[1]s %% des Monatsdeckels verbraucht (%[2]s von %[3]s USD)."},
		{"inbox.hint.cap80_workflow", "Workflow %[1]s: %[2]s %% of its monthly cap used (%[3]s of %[4]s USD).", "Workflow %[1]s: %[2]s %% seines Monatsdeckels verbraucht (%[3]s von %[4]s USD)."},
		{"inbox.hint.rate_low", "Workflow %[1]s: only %[2]s %% of the proposals accepted (%[3]s of %[4]s). Pause it or sharpen its instruction?", "Workflow %[1]s: nur %[2]s %% der Vorschläge angenommen (%[3]s von %[4]s). Pausieren oder die Anweisung schärfen?"},
		{"inbox.hint.merge_budget", "Merge of PR #%[1]s: budget of %[3]s USD used up (%[2]s USD). The step %[4]s and those after it did not run.", "Merge von PR #%[1]s: Budget von %[3]s USD aufgebraucht (%[2]s USD). Der Schritt %[4]s und die danach liefen nicht."},
		{"wf.kind.hint", "Hint", "Hinweis"},
		{"wf.policy.release_knowledge", "Release knowledge with two accounts as evidence", "Wissen mit Belegen aus zwei Konten freigeben"},
		{"wf.tpl.wissens_freigabe", "Knowledge release", "Wissens-Freigabe"},
		{"wf.blk.knowledge_release", "Knowledge release: let corroborated findings out of quarantine", "Wissens-Freigabe: belegte Funde aus der Quarantäne lassen"},
		{"inbox.hint.release_done", "%[3]s: %[1]s findings released, %[2]s taken back. Nothing became verified.", "%[3]s: %[1]s Funde freigegeben, %[2]s zurückgenommen. Nichts wurde verifiziert."},
		{"wf.tpl.vorschlags_stau", "Proposal queue", "Vorschlags-Stau"},
		{"wf.blk.proposal_queue", "Proposal queue: bundle and set aside", "Vorschlags-Stau: bündeln und zurückstellen"},
		{"insights.props.workflow", "Workflow", "Workflow"},
		{"insights.props.accepted", "Accepted", "Angenommen"},
		{"insights.props.rejected", "Rejected", "Abgelehnt"},
		{"insights.props.unread", "Unread", "Ungelesen"},
		{"insights.props.rate", "Rate", "Quote"},
		{"insights.props.cost", "Cost per accepted", "Kosten je angenommen"},
		{"insights.props.too_few", "from %d runs with a verdict", "ab %d Läufen mit Urteil"},
		{"insights.props.too_few_one", "from 1 run with a verdict", "ab 1 Lauf mit Urteil"},
		{"insights.props.so_far", "%d so far", "bisher %d"},
		{"insights.props.parked", "%d set aside", "%d zurückgestellt"},
		{"insights.props.parked_one", "1 set aside", "1 zurückgestellt"},
		{"insights.props.low", "Pause or sharpen the instruction", "Pausieren oder Anweisung schärfen"},
	} {
		messages[m[0]] = m[1]
		messagesDE[m[0]] = m[2]
	}
}
