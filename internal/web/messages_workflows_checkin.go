package web

// Texts of the owners of private sessions, the check-ins of the intake and the
// organization's setting for sharing sessions (REQ-833).

func init() {
	for _, m := range [][3]string{
		{"wf.private", "The text of this run holds words from private sessions of other members. Only their owners read it.", "Der Text dieses Laufs enthält Worte aus privaten Sessions anderer Mitglieder. Nur deren Owner lesen ihn."},
		{"wf.tpl.wunsch_checkin", "Wish check-in on every push", "Wunsch-Check-in bei jedem Push"},
		{"wf.tpl.wunsch_taeglich", "Wish check-in every day", "Wunsch-Check-in jeden Tag"},
		{"wf.in.pr.sessions.changes", "Files and commands of the agents", "Dateien und Befehle der Agenten"},
		{"wf.in.pr.sessions.agents", "Reports of sub-agents", "Berichte der Unter-Agenten"},
		{"pulls.chk.intake", "Wishes", "Wünsche"},
		{"pulls.chk.intake_n", "recorded %[1]d, open %[2]d (check-in %[3]d)", "erfasst %[1]d, offen %[2]d (Check-in %[3]d)"},
		{"pulls.chk.intake_link", "Run", "Lauf"},
		{"orgs.sessions.title", "Share sessions", "Sessions teilen"},
		{"orgs.sessions.line", "Share the sessions of all projects of this organization with its members by default.", "Sessions aller Projekte dieser Organisation standardmäßig mit den Mitgliedern teilen."},
		{"orgs.sessions.on", "Shared with members", "Mit Mitgliedern geteilt"},
		{"orgs.sessions.off", "Not switched on", "Nicht eingeschaltet"},
		{"orgs.sessions.enable", "Switch on and share %d private sessions", "Einschalten und %d private Sessions teilen"},
		{"orgs.sessions.enable_one", "Switch on and share %d private session", "Einschalten und %d private Session teilen"},
		{"orgs.sessions.confirm", "This makes %d private sessions of members with transcript rights readable for the members of the organization. Switching off later does not take it back.", "Dadurch werden %d private Sessions aller Mitglieder für die Mitglieder der Organisation lesbar. Ausschalten nimmt das nicht zurück."},
		{"orgs.sessions.confirm_one", "This makes %d private session of a member readable for the members of the organization. Switching off later does not take it back.", "Dadurch wird %d private Session eines Mitglieds für die Mitglieder der Organisation lesbar. Ausschalten nimmt das nicht zurück."},
		{"orgs.sessions.disable", "Switch off (shared sessions stay shared)", "Ausschalten (geteilte Sessions bleiben geteilt)"},
	} {
		messages[m[0]] = m[1]
		messagesDE[m[0]] = m[2]
	}
}
