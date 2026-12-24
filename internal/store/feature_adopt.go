package store

import (
	"fmt"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

// FeatureAdoption: ein Konto steht für den Text einer Fassung ein, die andere
// geschrieben haben.
type FeatureAdoption struct {
	Revision  int
	AccountID int64
	Person    string
	CreatedAt string
}

// MayAdoptFeature: der Betrachter ist ein angemeldeter Mensch mit Schreibrecht, und
// das Feature wird Agenten vorenthalten. Ein Token übernimmt nie, sonst gäbe ein
// Agent sich fremden Text selbst frei.
func (a *ProjectAccess) MayAdoptFeature(f feature.Feature) bool {
	return a.checkAdopt(f) == nil && !a.CanDeliverFeature(f)
}

func (a *ProjectAccess) checkAdopt(f feature.Feature) error {
	if !a.valid || a.account == 0 || !a.principal.SignedIn() {
		return requestdomain.NewRuleError("web_session_required", "only a person signed in to the web interface takes over the text of a feature", "open the feature in the web interface", nil)
	}
	if err := a.Check(f.Project, ResFeature, ActWork, Object{}); err != nil {
		return err
	}
	// Ein Admin ohne Rolle im Projekt darf hier handeln, bürgt aber für nichts.
	if !a.writerRule(f.Project)(a.account) {
		return ErrAccessForbidden
	}
	return nil
}

// AdoptFeature übernimmt den Text der Fassung revision, die der Mensch vor sich
// hatte. Fassungen und Schreiber bleiben unverändert; die Übernahme trägt, solange
// das Konto im Projekt schreiben darf.
func (a *ProjectAccess) AdoptFeature(id int64, revision int) error {
	f, err := a.featureFor(id, ActWork)
	if err != nil {
		return err
	}
	if err := a.checkAdopt(f); err != nil {
		return err
	}
	if f.Revision == revision && a.featureDeliveredFrom(f) > 0 {
		return nil
	}
	return a.st.commitFeatureAdoption(id, revision, a.account, a.principal.Label)
}

func (s *Store) commitFeatureAdoption(id int64, revision int, account int64, person string) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, revision, account, person}, func(d *Store, p []any) error {
			return d.commitFeatureAdoption(p[0].(int64), p[1].(int), p[2].(int64), p[3].(string))
		})
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO feature_adoptions(feature_id,revision,account_id,person,created_at)
		SELECT ?1,?2,?3,?4,?5 WHERE ?2=(SELECT MAX(revision) FROM feature_versions WHERE feature_id=?1)`, id, revision, account, person, now())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// The same person took this version over a moment ago (a double click). With a
		// newer version since, it is not what agents would get: that is no success.
		var there bool
		if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM feature_adoptions WHERE feature_id=?1 AND revision=?2 AND account_id=?3)
			AND ?2=(SELECT MAX(revision) FROM feature_versions WHERE feature_id=?1)`, id, revision, account).Scan(&there); err != nil {
			return err
		}
		if there {
			return nil
		}
		return requestdomain.NewRuleError("version_changed", fmt.Sprintf("version %d of FEAT-%d is not the current one", revision, id), "read the current version first", nil)
	}
	return nil
}

// FeatureAdoptions nennt, wer den Text wann übernommen hat, die jüngste Fassung zuerst.
func (a *ProjectAccess) FeatureAdoptions(id int64) ([]FeatureAdoption, error) {
	if _, err := a.featureFor(id, ActRead); err != nil {
		return nil, err
	}
	list, _, err := a.st.featureAdoptions(id)
	return list, err
}

// featureAdoptions liefert die Übernahmen, jüngste Fassung zuerst, und, wenn es
// welche gibt, zu jedem Schreiber seine letzte Fassung.
func (s *Store) featureAdoptions(id int64) (list []FeatureAdoption, last map[string]int, err error) {
	if s.reader != nil {
		return s.reader.featureAdoptions(id)
	}
	rows, err := s.db.Query(`SELECT revision, account_id, person, created_at FROM feature_adoptions WHERE feature_id=? ORDER BY revision DESC, created_at DESC`, id)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var ad FeatureAdoption
		if err := rows.Scan(&ad.Revision, &ad.AccountID, &ad.Person, &ad.CreatedAt); err != nil {
			rows.Close()
			return nil, nil, err
		}
		list = append(list, ad)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(list) == 0 {
		return nil, nil, err
	}
	rows, err = s.db.Query(`SELECT person, MAX(revision) FROM feature_versions WHERE feature_id=? GROUP BY person`, id)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	last = map[string]int{}
	for rows.Next() {
		var person string
		var revision int
		if err := rows.Scan(&person, &revision); err != nil {
			return nil, nil, err
		}
		last[person] = revision
	}
	return list, last, rows.Err()
}
