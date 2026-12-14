package web

// Texts of REQ-848: the events of sessions, the four workflows between the
// merges (watchdog, handover, tidier, resubmission) and the hints they write.
// The hints are written by the server with a code; the page puts them in the
// reader's language.

func init() {
	for _, m := range [][3]string{
		{"wf.event.session.ended", "Session ended", "Session beendet"},
		{"wf.event.session.idle", "Session quiet", "Session ruhig"},
		{"wf.in.session.id", "Session", "Session"},
		{"wf.tpl.festhaenger_waechter", "Watchdog", "Festhänger-Wächter"},
		{"wf.tpl.uebergabe_bei_session_ende", "Handover at the end of a session", "Übergabe bei Session-Ende"},
		{"wf.tpl.aufraeumer", "Tidier", "Aufräumer"},
		{"wf.tpl.wiedervorlage", "Resubmission of deferred decisions", "Wiedervorlage vertagter Entscheidungen"},
		{"wf.blk.watchdog", "Watchdog: tell when work waits for a person", "Wächter: melden, wenn Arbeit auf einen Menschen wartet"},
		{"wf.blk.handover", "Handover when a session ends", "Übergabe, wenn eine Session endet"},
		{"wf.blk.tidy", "Tidier: packages, tasks, status lines", "Aufräumer: Pakete, Aufgaben, Statuszeilen"},
		{"wf.blk.resurface", "Resubmission of deferred decisions", "Wiedervorlage vertagter Entscheidungen"},
		{"inbox.hint.watch_question", "%[1]s has waited %[2]s for your answer in the room of %[3]s.", "%[1]s wartet seit %[2]s im Raum von %[3]s auf deine Antwort."},
		{"inbox.hint.watch_task", "Task “%[1]s” has waited %[2]s for you; %[3]s hangs on it.", "Aufgabe „%[1]s“ wartet seit %[2]s auf dich; %[3]s hängt daran."},
		{"inbox.hint.watch_stuck", "%[1]s has been silent for %[2]s in the middle of its work on %[3]s: limit reached or gone?", "%[1]s ist seit %[2]s mitten in der Arbeit an %[3]s still: Limit erreicht oder weg?"},
		{"inbox.hint.tidy_package_dropped", "Package %[1]s (%[2]s): pull request #%[3]s was closed without a merge. Close the package?", "Paket %[1]s (%[2]s): Pull Request #%[3]s wurde ohne Merge geschlossen. Paket schließen?"},
		{"inbox.hint.tidy_package_merged", "Package %[1]s (%[2]s): pull request #%[3]s is merged, the package is still open. Close it?", "Paket %[1]s (%[2]s): Pull Request #%[3]s ist gemergt, das Paket ist noch offen. Schließen?"},
		{"inbox.hint.tidy_task", "Task %[1]s “%[2]s” is marked done but not confirmed: confirm it or reopen it.", "Aufgabe %[1]s „%[2]s“ ist als erledigt markiert, aber nicht bestätigt: bestätigen oder wieder öffnen."},
		{"inbox.hint.resurface_date", "Decision %[1]s (%[2]s) was deferred until %[3]s, the date has come. Reopen it?", "Entscheidung %[1]s (%[2]s) war bis %[3]s vertagt, das Datum ist erreicht. Wieder öffnen?"},
		{"inbox.hint.resurface_words", "Decision %[1]s (%[2]s) may be due: %[3]s says “%[4]s”. Reopen it?", "Entscheidung %[1]s (%[2]s) ist womöglich dran: %[3]s sagt „%[4]s“. Wieder öffnen?"},
	} {
		messages[m[0]] = m[1]
		messagesDE[m[0]] = m[2]
	}
}
