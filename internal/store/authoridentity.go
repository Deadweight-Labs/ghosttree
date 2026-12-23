package store

import (
	"cmp"
	"slices"
)

// Wer hat einen Text geschrieben, der in den Kontext von Agenten geht? Die
// Antwort ist immer ein Konto, nie ein Name: ein Konto kann sich umbenennen, und
// ein Platzhaltername ("user") ist danach wieder frei (accountNameTakenByOtherTx
// sperrt alle anderen). Wissen und Features tragen die Konto-Id. Dateibeschreibungen,
// Feature-Fassungen, Dokumente und Bestätigungen tragen nur den Namen von
// damals; ihn löst nameBearers über die nur anfügende Namenshistorie auf.

// bearing ist ein Zeitraum, in dem ein Konto einen Namen trug; leere Grenzen sind offen.
type bearing struct {
	account  int64
	from, to string
}

// nameBearers nennt zu jedem Namen, zeichengenau, wer ihn trägt oder trug.
type nameBearers map[string][]bearing

// nameBearers liest Konten und Namenshistorie, zwei kleine Tabellen.
func (s *Store) nameBearers() (nameBearers, error) {
	if s.reader != nil {
		return s.reader.nameBearers()
	}
	// Jede Umbenennung schließt einen Zeitraum; der letzte je Konto ist der des
	// heutigen Namens. Einem gelöschten Konto bleiben die Zeiträume der Historie.
	rows, err := s.db.QueryContext(s.ctx(), `SELECT h.person_id, h.old_name, h.created_at, h.id, COALESCE(p.created_at,'')
			FROM person_name_history h LEFT JOIN persons p ON p.id=h.person_id
		UNION ALL SELECT id, name, '', 0, created_at FROM persons`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type step struct {
		account, seq     int64
		name, until, own string
	}
	var steps []step
	for rows.Next() {
		var st step
		if err := rows.Scan(&st.account, &st.name, &st.until, &st.seq, &st.own); err != nil {
			return nil, err
		}
		steps = append(steps, st)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(steps, func(a, b step) int {
		if c := cmp.Compare(a.account, b.account); c != 0 {
			return c
		}
		if (a.seq == 0) != (b.seq == 0) { // der heutige Name zuletzt
			return cmp.Compare(b.seq, a.seq)
		}
		return cmp.Compare(a.seq, b.seq)
	})
	out := nameBearers{}
	for i, st := range steps {
		from := st.own
		if i > 0 && steps[i-1].account == st.account {
			from = steps[i-1].until
		}
		out[st.name] = append(out[st.name], bearing{st.account, from, st.until})
	}
	return out, nil
}

// all: mindestens ein Konto trug den Namen, und jedes davon besteht trust. Trugen
// ihn mehrere, ist der Schreiber nicht zu bestimmen; dann genügt einer nicht.
func (b nameBearers) all(name string, trust func(int64) bool) bool {
	for _, x := range b[name] {
		if !trust(x.account) {
			return false
		}
	}
	return len(b[name]) > 0
}

// sole ist das einzige Konto, das den Namen je trug, sonst 0.
func (b nameBearers) sole(name string) int64 {
	var id int64
	for _, x := range b[name] {
		if id != 0 && x.account != id {
			return 0
		}
		id = x.account
	}
	return id
}

// boreAt: das Konto trug den Namen zum Zeitpunkt at.
func (b nameBearers) boreAt(account int64, name, at string) bool {
	return at != "" && slices.ContainsFunc(b[name], func(x bearing) bool {
		return x.account == account && at >= x.from && (x.to == "" || at <= x.to)
	})
}

// namesOf sind alle Namen, die das Konto trägt oder trug.
func (b nameBearers) namesOf(account int64) []string {
	var out []string
	for name, xs := range b {
		if slices.ContainsFunc(xs, func(x bearing) bool { return x.account == account }) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// bearers lädt die Namensträger einmal je Anfrage. Ein Fehler lässt die Liste
// leer: dann ist kein Name bekannt und nichts gilt als vertraut.
func (a *ProjectAccess) bearers() nameBearers {
	a.bearersOnce.Do(func() { a.nameBearers, _ = a.st.nameBearers() })
	return a.nameBearers
}

// authorTrusted: der Text (Konto-Id, Name und Zeitpunkt des Schreibens) stammt von
// einem Konto, das trust besteht. Die Id allein genügt nicht: die einmalige
// Rückfüllung (backfillAuthors) gab Einträge unter einem unbekannten Namen dem
// Instanz-Owner und richtete sich bei einem weitergegebenen Namen nach dem
// heutigen Träger. Sie zählt darum für sich, wenn das Konto als Einziges oder zur
// Zeit des Schreibens so hieß; sonst muss den Namen damals überhaupt ein Konto
// getragen haben und jeder Träger trust bestehen. Ein erst später angenommener Name
// bürgt nicht für ältere Texte, die nur zufällig so gezeichnet sind.
func (a *ProjectAccess) authorTrusted(account int64, name, at string, trust func(int64) bool) bool {
	b := a.bearers()
	if account > 0 {
		if !trust(account) {
			return false
		}
		if b.sole(name) == account || b.boreAt(account, name, at) {
			return true
		}
		if !slices.ContainsFunc(b[name], func(x bearing) bool { return b.boreAt(x.account, name, at) }) {
			return false
		}
	}
	return b.all(name, trust)
}
