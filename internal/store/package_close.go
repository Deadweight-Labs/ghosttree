package store

import (
	"database/sql"
	"fmt"
	"strings"

	requestdomain "github.com/Deadweight-Labs/ghosttree/internal/request"
)

// Der Merge-Abschluss eines Pakets (REQ-834). Beim Merge eines PRs mit Paket
// steht das Paket auf "unchecked": gemergt, nichts bewertet. Der Workflow
// ghosttree/package-close setzt danach den Stand, den er festgestellt hat
// (SetPackageClose); ein Lauf, der aus ist, scheitert oder übersprungen wird,
// lässt "unchecked" stehen, und genau das zeigt das Paket-Board. Der Stand ist
// eine eigene Spalte, kein dritter Wert von state: der Merge schließt das Paket
// ohnehin (pullrequest.go), "geschlossen" sagt also nichts darüber, ob alles
// erfüllt ist.

// markPackagesMergedTx stellt die Pakete des gemergten PRs auf "unchecked", wenn
// sie noch keinen Stand haben. Ein Paket, das schon einen hat (ein zweites
// Ereignis für denselben Merge), behält ihn.
func markPackagesMergedTx(tx *sql.Tx, project string, pr int64) error {
	_, err := tx.Exec(`UPDATE work_packages SET close_state=? WHERE project=? AND pr=? AND close_state=''`, requestdomain.CloseUnchecked, project, pr)
	return err
}

// SetPackageClose hält den Stand fest, den ein Lauf festgestellt hat; remainder
// nennt einen früher angelegten, noch offenen Folgeauftrag (followUp, sonst null).
// Offen oder geschlossen (state) rührt es nicht an: der Merge schließt das
// Paket, und was eine Person danach wieder geöffnet hat, bleibt offen.
func (s *Store) SetPackageClose(packageID int64, state string, followUp, run int64) error {
	switch state {
	case requestdomain.CloseUnchecked, requestdomain.CloseComplete, requestdomain.CloseRemainder:
	default:
		return requestdomain.NewRuleError("invalid_close_state", "the state after the merge is unchecked, complete or remainder", "use one of the three", nil)
	}
	if s.writer != nil {
		return queueWrite(s, []any{packageID, state, followUp, run}, func(d *Store, p []any) error {
			return d.SetPackageClose(p[0].(int64), p[1].(string), p[2].(int64), p[3].(int64))
		})
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := now()
	res, err := tx.Exec(`UPDATE work_packages SET close_state=?, close_followup=?, close_run=?, updated_at=? WHERE id=?`, state, followUp, run, ts, packageID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return packageNotFound(packageID)
	}
	rows, err := tx.Query(`SELECT request_id FROM work_package_requests WHERE package_id=?`, packageID)
	if err != nil {
		return err
	}
	var members []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		members = append(members, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	note := fmt.Sprintf("PKG-%d: %s", packageID, state)
	if followUp > 0 {
		note += fmt.Sprintf(" REQ-%d", followUp)
	}
	for _, id := range members {
		if err := linkActivity(tx, id, "package.close", note, "workflow", 0, ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PackageCloseFollowUpOpen sagt, ob das Paket noch einen offenen Folgeauftrag
// hat, den eine frühere Fassung angelegt hat (seit REQ-926 entstehen keine mehr).
func (s *Store) PackageCloseFollowUpOpen(packageID int64) (int64, bool) {
	if s.reader != nil {
		return s.reader.PackageCloseFollowUpOpen(packageID)
	}
	var id int64
	err := s.db.QueryRow(`SELECT r.id FROM work_packages p JOIN requests r ON r.id=p.close_followup WHERE p.id=? AND r.state='open'`, packageID).Scan(&id)
	return id, err == nil
}

// CriterionRef nennt ein Kriterium als Issue und Nummer.
type CriterionRef struct {
	RequestID int64
	Number    int
}

// OpenRequiredCriteria sind die offenen Kriterien der Pflicht-Requests des
// Pakets, soweit der Request selbst offen ist. Sie entscheiden, ob das Paket
// erfüllt ist: sie werden im Store gelesen, nicht aus Urteilen geschlossen.
func (s *Store) OpenRequiredCriteria(packageID int64) ([]CriterionRef, error) {
	if s.reader != nil {
		return s.reader.OpenRequiredCriteria(packageID)
	}
	rows, err := s.db.Query(`SELECT c.request_id, c.number FROM work_package_requests m
		JOIN requests r ON r.id=m.request_id AND r.state='open'
		JOIN request_criteria c ON c.request_id=m.request_id AND c.state='open'
		WHERE m.package_id=? AND m.role='pflicht' ORDER BY c.request_id, c.number`, packageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CriterionRef
	for rows.Next() {
		var c CriterionRef
		if err := rows.Scan(&c.RequestID, &c.Number); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// -------- Urteile je Kriterium

const workflowVerdictSchema = `
CREATE TABLE IF NOT EXISTS workflow_run_verdicts(
  run_id INTEGER NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
  request_id INTEGER NOT NULL,
  number INTEGER NOT NULL,
  role TEXT NOT NULL DEFAULT 'pflicht',
  verdict TEXT NOT NULL,
  proof TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(run_id, request_id, number));
`

// Urteile des Merge-Abschlusses über ein offenes Kriterium.
const (
	VerdictMet       = "met"
	VerdictNotMet    = "not_met"
	VerdictUncertain = "uncertain"
)

// WorkflowVerdict ist das Urteil eines Laufs über ein offenes Kriterium. Proof
// ist der Beleg (Commit oder Datei), den der Lauf gegen die Änderung geprüft
// hat; Reason der Grund des Modells, der mit dem Volltext des Laufs vergeht
// (Aufbewahrung), nicht mit dem Lauf.
type WorkflowVerdict struct {
	RunID     int64  `json:"run_id,omitempty"`
	RequestID int64  `json:"request_id"`
	Number    int    `json:"number"`
	Role      string `json:"role"`
	Verdict   string `json:"verdict"`
	Proof     string `json:"proof,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// Ref ist das Kriterium als AC-n.m.
func (v WorkflowVerdict) Ref() string { return fmt.Sprintf("AC-%d.%d", v.RequestID, v.Number) }

// SetWorkflowVerdicts hält die Urteile eines Laufs fest und ersetzt frühere. Sie
// sind Daten des Laufs und stehen auch bei einem Trockenlauf da: sie ändern
// nichts im Projekt.
func (s *Store) SetWorkflowVerdicts(runID int64, rows []WorkflowVerdict) error {
	if s.writer != nil {
		return queueWrite(s, []any{runID, rows}, func(d *Store, p []any) error {
			return d.SetWorkflowVerdicts(p[0].(int64), p[1].([]WorkflowVerdict))
		})
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM workflow_run_verdicts WHERE run_id=?`, runID); err != nil {
		return err
	}
	for _, v := range rows {
		if _, err := tx.Exec(`INSERT INTO workflow_run_verdicts(run_id,request_id,number,role,verdict,proof,reason)
			SELECT id,?,?,?,?,?,? FROM workflow_runs WHERE id=?`, v.RequestID, v.Number, v.Role, v.Verdict, v.Proof, v.Reason, runID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// WorkflowVerdictsOf liest die Urteile eines Laufs in der Reihenfolge der Kriterien.
func (s *Store) WorkflowVerdictsOf(runID int64) ([]WorkflowVerdict, error) {
	if s.reader != nil {
		return s.reader.WorkflowVerdictsOf(runID)
	}
	rows, err := s.db.QueryContext(s.ctx(), `SELECT run_id,request_id,number,role,verdict,proof,reason FROM workflow_run_verdicts WHERE run_id=? ORDER BY request_id, number`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkflowVerdict
	for rows.Next() {
		var v WorkflowVerdict
		if err := rows.Scan(&v.RunID, &v.RequestID, &v.Number, &v.Role, &v.Verdict, &v.Proof, &v.Reason); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// CriterionIDOf übersetzt AC-n.m in die Nummer der Zeile, mit der ein Kriterium
// angesprochen wird; ok ist false, wenn es das Kriterium nicht gibt.
func (s *Store) CriterionIDOf(requestID int64, number int) (id int64, state string, err error) {
	if s.reader != nil {
		return s.reader.CriterionIDOf(requestID, number)
	}
	err = s.db.QueryRow(`SELECT id, state FROM request_criteria WHERE request_id=? AND number=?`, requestID, number).Scan(&id, &state)
	return id, strings.TrimSpace(state), err
}
