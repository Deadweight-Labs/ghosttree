package store

import "database/sql"

// ensureRequestClosure legt die Abschlusszeiten an (REQ-835): done_at und
// dropped_at am Request, met_at und waived_at am Kriterium. updated_at taugt
// dafür nicht, es wandert mit jeder späteren Korrektur. Die Spalten sind
// additiv; die Nachfüllung läuft bei jedem Start und fasst nur Zeilen an, die
// einen Abschluss ohne Zeitpunkt haben, ist also beliebig oft wiederholbar.
func ensureRequestClosure(db *sql.DB) error {
	for _, c := range []struct{ table, column string }{
		{"requests", "done_at"}, {"requests", "dropped_at"},
		{"request_criteria", "met_at"}, {"request_criteria", "waived_at"},
	} {
		if err := addColumnIfMissing(db, c.table, c.column, "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	return backfillRequestClosure(db)
}

// backfillRequestClosure setzt den Zeitpunkt aus request_activity: der jüngste
// Eintrag der passenden Art. Ein Kriterium trägt in data "AC-<Kriterium-Id>".
// Ohne Eintrag (Requests aus der Wissensmigration) bleibt updated_at als
// bester Rest, damit ein Abschluss nie ohne Zeitpunkt dasteht.
func backfillRequestClosure(db *sql.DB) error {
	steps := []string{
		`UPDATE requests SET done_at=COALESCE((SELECT MAX(a.created_at) FROM request_activity a WHERE a.request_id=requests.id AND a.kind='request.done'), updated_at)
		 WHERE state='done' AND done_at=''`,
		`UPDATE requests SET dropped_at=COALESCE((SELECT MAX(a.created_at) FROM request_activity a WHERE a.request_id=requests.id AND a.kind='request.dropped'), updated_at)
		 WHERE state='dropped' AND dropped_at=''`,
		`UPDATE request_criteria SET met_at=COALESCE((SELECT MAX(a.created_at) FROM request_activity a WHERE a.request_id=request_criteria.request_id AND a.kind='criterion.met' AND a.data='AC-'||request_criteria.id), updated_at)
		 WHERE state='met' AND met_at=''`,
		`UPDATE request_criteria SET waived_at=COALESCE((SELECT MAX(a.created_at) FROM request_activity a WHERE a.request_id=request_criteria.request_id AND a.kind='criterion.waived' AND a.data='AC-'||request_criteria.id), updated_at)
		 WHERE state='waived' AND waived_at=''`,
	}
	for _, q := range steps {
		if _, err := db.Exec(q); err != nil {
			return err
		}
	}
	return nil
}
