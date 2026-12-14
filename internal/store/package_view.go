package store

import (
	"fmt"

	"github.com/Deadweight-Labs/ghosttree/internal/humantask"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

// PackageNameView zeigt einem Betrachter ohne alle Branches des Projekts den
// Namen eines Pakets nur, wenn er nichts über einen Branch verrät: ist der Name
// der Branch (so heißt ein Paket ohne eigenen Namen) oder liegt das Paket auf
// einem anderen als dem Standard-Branch, steht „Package #n“ da und NameHidden ist
// gesetzt, damit die Oberfläche ihr Wort in ihrer Sprache einsetzt. Auch der
// Branch selbst folgt der Regel von BranchView.
func (a *ProjectAccess) PackageNameView(p requestdomain.Package) requestdomain.Package {
	if a.SeesAllBranches(p.Project) {
		return p
	}
	if p.Name == p.Branch || p.Branch != a.DefaultBranch(p.Project) {
		p.Name, p.NameHidden = fmt.Sprintf("Package #%d", p.ID), true
	}
	p.Branch = a.BranchView(p.Project, p.Branch)
	return p
}

// PackageView füllt die Mitglieder eines Pakets mit dem, was der Betrachter vom
// jeweiligen Request lesen darf: Titel, Stand, Kriterien-Zahlen und die
// Human-Tasks, die noch nicht bestätigt sind. Mit full kommen die Kriterien mit
// Nachweisen und Git-Ankern dazu (Prüfansicht).
//
// Einen Request, den der Betrachter nicht lesen darf (fremde, noch gehaltene
// Distillation), lässt die Ansicht weg, ohne Platzhalter und ohne Zahl: ein
// Platzhalter ließe sich mitzählen. Nachweise und Tasks laufen durch dieselbe
// Sichtprüfung wie request_get, es entsteht kein zweiter Weg um sie herum.
func (a *ProjectAccess) PackageView(d requestdomain.PackageDetail, full bool) requestdomain.PackageDetail {
	members := make([]requestdomain.PackageMemberView, 0, len(d.Members))
	var viewed []int64
	for _, m := range d.Members {
		ref, err := a.st.RequestRef(RefRequest, m.RequestID)
		if err != nil || !requestReadable(a, ref) {
			continue
		}
		detail, err := a.st.RequestByID(m.RequestID)
		if err != nil {
			continue
		}
		v := a.RequestDetailView(detail)
		m.Title, m.Type, m.State, m.Priority = v.Request.Title, v.Request.Type, v.Request.State, v.Request.Priority
		for _, c := range v.Criteria {
			switch c.State {
			case "open":
				m.Open++
			case "met":
				m.Met++
			case "waived":
				m.Waived++
			}
		}
		for _, t := range v.Tasks {
			if t.State == humantask.Open || t.State == humantask.Done {
				m.Tasks = append(m.Tasks, t)
			}
		}
		if full {
			m.Criteria = v.Criteria
		}
		members = append(members, m)
		viewed = append(viewed, m.RequestID)
	}
	d.Members = members
	if d.InheritedFrom != "" {
		d.InheritedFrom = a.BranchView(d.Project, d.InheritedFrom)
	}
	d.Package = a.PackageNameView(d.Package)
	// Die Punkte „Feature X: Beschreibung angepasst?“ für den PR des Pakets
	// (REQ-612).
	d.Features = a.packageFeatureChecks(d.Project, d.PR)
	if full {
		// Anforderungen der Ideen, aus denen die Requests stammen und die noch
		// kein erfülltes Kriterium haben (REQ-611).
		d.Uncovered = a.uncoveredForMembers(viewed)
		// Successful CI runs at the head of the pull request, offered to the open
		// criteria as a suggestion of evidence (REQ-613); the viewer already may read
		// the criteria, and the runs say nothing more than a green check.
		a.ciSuggestions(d.Project, d.PR, d.Members)
	}
	return d
}
