package store

// Standing sagt einem Leser, von wem ein Text stammt, der in den Kontext seines
// Agenten geht: Person, Rolle im Projekt und ob der Text verbindlich gelten
// darf. Verbindlich ist er nur, wenn der Autor jetzt das Recht hat, jedes Wissen
// des Projekts zu ändern (der Katalog nennt es: knowledge.edit, ab Lead); alles
// andere ist der Hinweis eines Mitglieds. Der Leser sieht die Rolle von heute,
// nicht die zur Zeit des Schreibens.
type Standing struct {
	// Name ist der heutige Kontoname des Autors, leer ohne bekanntes Konto.
	Name string
	// Role ist die Projektrolle des Autors, leer ohne Rolle (oder ohne Projekt).
	Role string
	// Own: der Autor ist der Leser selbst.
	Own bool
	// Binding: der Text darf als Anweisung gelten.
	Binding bool
}

// Who ist die Kurzform für die Kopfzeile eines Eintrags, "Robin, lead".
func (s Standing) Who() string {
	name := PromptSafeName(s.Name)
	if name == "" {
		name = "unknown author"
	}
	switch {
	case s.Own:
		return name + " (you)"
	case s.Role != "":
		return name + ", " + s.Role
	}
	return name + ", no role in this project"
}

// standingOf bildet den Stand aus Konto und Rolle.
func standingOf(name string, role RoleInfo, own bool) Standing {
	return Standing{Name: name, Role: role.Role, Own: own, Binding: own || role.Has(RightKnowledgeEdit)}
}

// StandingReader löst den Stand von Autoren für einen Leser auf und hält die
// Abfragen, die dabei anfallen, für die Dauer einer Antwort. Er wird je Anfrage
// aus dem ProjectAccess des Lesers gebildet.
type StandingReader struct {
	a     *ProjectAccess
	names map[int64]string
	roles map[authorRoleKey]RoleInfo
}

// Standings bildet den Leser für den Stand von Autoren.
func (a *ProjectAccess) Standings() *StandingReader { return &StandingReader{a: a} }

// KnowledgeStanding ist der Stand des Autors eines Wissenseintrags. Ein
// destillierter Eintrag und einer ohne Autorenkonto sind nie verbindlich: ihn
// hat niemand mit einer Rolle geschrieben. Ein Eintrag ohne Projekt (Maschine,
// global) ist verbindlich für seinen Besitzer, also wenn der Leser ihn selbst
// geschrieben hat; für jeden anderen ist er ein Hinweis.
func (r *StandingReader) KnowledgeStanding(k Knowledge) Standing {
	a := r.a
	if k.Origin == "distilled" {
		return Standing{Name: "ghosttree distiller"}
	}
	account := a.entryAuthor(k.ID)
	if account == 0 {
		return Standing{Name: k.Person}
	}
	name := r.accountName(account)
	if k.Scope.Project == "" {
		own := a.valid && account == a.account
		return Standing{Name: name, Own: own, Binding: own}
	}
	own := a.valid && account == a.account
	return standingOf(name, r.authorRole(k.Scope.Project, account), own)
}

// GhostStanding ist der Stand des Autors einer Dateibeschreibung. Eine
// Beschreibung ist nie verbindlich; die Rolle gehört trotzdem in die Zeile.
func (r *StandingReader) GhostStanding(g GhostFile) Standing {
	if g.Harness == GardenerHarness {
		return Standing{Name: "ghosttree gardener"}
	}
	st := r.StandingByName(g.Project, g.Person)
	st.Binding = false
	return st
}

// StandingByName ist der Stand eines Kontos nach einem Namen, den es trägt oder
// trug, für Runbooks und andere Texte, die den Autor als Namen führen. Ein Name,
// den mehrere Konten trugen, bestimmt keines: er hat keine Rolle.
func (r *StandingReader) StandingByName(project, name string) Standing {
	account := r.a.bearers().sole(name)
	if name == "" || account == 0 {
		return Standing{Name: name}
	}
	today := r.accountName(account)
	if today == "" {
		return Standing{Name: name}
	}
	return standingOf(today, r.authorRole(project, account), r.a.valid && account == r.a.account)
}

func (r *StandingReader) accountName(account int64) string {
	if r.names == nil {
		r.names, _ = r.a.st.accountNames()
		if r.names == nil {
			r.names = map[int64]string{}
		}
	}
	return r.names[account]
}

func (r *StandingReader) authorRole(project string, account int64) RoleInfo {
	key := authorRoleKey{project, account}
	if info, ok := r.roles[key]; ok {
		return info
	}
	info := projectRoleTx(r.a.st.db, project, account)
	if r.roles == nil {
		r.roles = map[authorRoleKey]RoleInfo{}
	}
	r.roles[key] = info
	return info
}

type authorRoleKey struct {
	project string
	account int64
}
