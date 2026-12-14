package web

// Texts of the merge distiller (REQ-101): its template, block, input and the
// two kinds of result it creates.

func init() {
	for _, m := range [][3]string{
		{"wf.tpl.branch_wissen_nach_merge", "Branch knowledge after a merge", "Branch-Wissen nach Merge"},
		{"wf.blk.branch_knowledge", "Branch knowledge: archive or lift", "Branch-Wissen: archivieren oder heben"},
		{"wf.in.branch.knowledge", "Knowledge of the merged branch", "Wissen des gemergten Branches"},
		{"wf.kind.knowledge_retire", "Archive an entry", "Eintrag archivieren"},
		{"wf.kind.knowledge_promote", "Lift an entry", "Eintrag heben"},
	} {
		messages[m[0]] = m[1]
		messagesDE[m[0]] = m[2]
	}
}
