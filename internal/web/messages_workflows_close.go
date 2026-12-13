package web

// Texts of the merge close (REQ-834): the block, its results, the verdicts on
// the run page and the state it gives a package.

func init() {
	for _, m := range [][3]string{
		{"wf.blk.package_close", "Merge close: every open criterion of the package judged", "Merge-Abschluss: jedes offene Kriterium des Pakets beurteilt"},
		{"wf.tpl.merge_abschluss", "Merge close", "Merge-Abschluss"},
		{"wf.in.pr.package", "Work package with criteria", "Arbeitspaket mit Kriterien"},
		{"wf.kind.followup", "Follow-up issue", "Folgeauftrag"},
		{"wf.kind.criterion_met", "Criterion met", "Kriterium erfüllt"},
		{"wf.verdicts", "Verdicts on the open criteria", "Urteile über die offenen Kriterien"},
		{"wf.verdict.met", "Met", "Erfüllt"},
		{"wf.verdict.not_met", "Not met", "Nicht erfüllt"},
		{"wf.verdict.uncertain", "Uncertain", "Ungewiss"},
		{"wf.verdict.optional", "optional", "optional"},
		{"packages.close.unchecked", "Merged, not checked", "Gemergt, ungeprüft"},
		{"packages.close.complete", "Complete", "Abgeschlossen"},
		{"packages.close.remainder", "Merged with rest", "Gemergt mit Rest"},
		{"packages.close.followup", "Follow-up REQ-%d", "Folgeauftrag REQ-%d"},
		{"packages.close.waiting", "The follow-up waits for a confirmation", "Der Folgeauftrag wartet auf Bestätigung"},
		{"packages.close.run", "Run %d", "Lauf %d"},
		{"packages.side.close", "After the merge", "Nach dem Merge"},
	} {
		messages[m[0]] = m[1]
		messagesDE[m[0]] = m[2]
	}
}
