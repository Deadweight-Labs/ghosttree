package web

// Texts of the editor for the blocks and inputs of the review and the
// chronicle (REQ-837): the palette showed their raw names.

func init() {
	for _, m := range [][3]string{
		{"wf.blk.pr_review", "Review: every criterion proven, open or contradicted", "Prüfer: jedes Kriterium belegt, offen oder widerlegt"},
		{"wf.blk.chronicle", "Chronicle entry for a merge", "Chronik-Eintrag zu einem Merge"},
		{"wf.in.pr.review_scope", "Criteria the pull request touches", "Kriterien, die der Pull Request berührt"},
		{"wf.in.chronicle.context", "Features and package of the merge", "Features und Paket des Merge"},
		{"wf.in.merge.earlier", "What the steps before proposed in this merge", "Was die Schritte davor in diesem Merge vorgeschlagen haben"},
		{"wf.in.chronicle.recent", "Chronicle entries since the last chapter", "Chronik-Einträge seit dem letzten Kapitel"},
	} {
		messages[m[0]] = m[1]
		messagesDE[m[0]] = m[2]
	}
}
