package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/knref"
)

// What the automatic application of proposals (KN-6055, REQ-910) needs beside
// the calls a person's click uses: the open notes of the gardener, the reason a
// proposal could not be applied, and the way back of each effect. Every undo
// checks that the object still is what the application left; what somebody
// changed since is left alone.

// ErrApplyUndo: the object is no longer what the automatic application left.
var ErrApplyUndo = errors.New("the object changed since it was applied")

const openGardenerNotesMax = 2000

// OpenGardenerNotes lists the staged, active notes of the gardener in a project,
// the oldest first.
func (s *Store) OpenGardenerNotes(project string) ([]Knowledge, error) {
	if s.reader != nil {
		return s.reader.OpenGardenerNotes(project)
	}
	rows, err := s.db.Query(`SELECT `+knowledgeCols+` FROM knowledge
		WHERE project=? AND harness=? AND status='active' AND confidence='staged' ORDER BY id LIMIT ?`, scopeNormalize(project), GardenerHarness, openGardenerNotesMax)
	if err != nil {
		return nil, err
	}
	return s.scanKnowledge(rows)
}

// RecordApplyFailure notes why the proposal behind a staged entry could not be
// applied; the latest reason stands. It changes nothing about the proposal.
func (s *Store) RecordApplyFailure(noteID int64, project, reason string) error {
	if s.writer != nil {
		return queueWrite(s, []any{noteID, project, reason}, func(d *Store, p []any) error {
			return d.RecordApplyFailure(p[0].(int64), p[1].(string), p[2].(string))
		})
	}
	_, err := s.db.Exec(`INSERT INTO proposal_apply_failures(note_id,project,reason,created_at) VALUES(?,?,?,?)
		ON CONFLICT(note_id) DO UPDATE SET reason=excluded.reason, created_at=excluded.created_at WHERE reason<>excluded.reason`, noteID, scopeNormalize(project), cutRunes(reason, 100), now())
	return err
}

// ClearApplyFailure drops the reason once the proposal was applied.
func (s *Store) ClearApplyFailure(noteID int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{noteID}, func(d *Store, p []any) error { return d.ClearApplyFailure(p[0].(int64)) })
	}
	_, err := s.db.Exec(`DELETE FROM proposal_apply_failures WHERE note_id=?`, noteID)
	return err
}

// ApplyFailure is the reason noted for a proposal, "" when there is none.
func (s *Store) ApplyFailure(noteID int64) string {
	if s.reader != nil {
		return s.reader.ApplyFailure(noteID)
	}
	var reason string
	_ = s.db.QueryRow(`SELECT reason FROM proposal_apply_failures WHERE note_id=?`, noteID).Scan(&reason)
	return reason
}

// UndoMetCriterion opens a criterion again that an automatic application met,
// as long as it is still met by exactly that proof.
func (s *Store) UndoMetCriterion(id int64, evidenceRef, reason, person string) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, evidenceRef, reason, person}, func(d *Store, p []any) error {
			return d.UndoMetCriterion(p[0].(int64), p[1].(string), p[2].(string), p[3].(string))
		})
	}
	var state, ref string
	if err := s.db.QueryRow(`SELECT c.state, COALESCE((SELECT e.ref FROM request_evidence e WHERE e.criterion_id=c.id ORDER BY e.id DESC LIMIT 1),'')
		FROM request_criteria c WHERE c.id=?`, id).Scan(&state, &ref); err != nil {
		return err
	}
	if state != "met" || ref != evidenceRef {
		return ErrApplyUndo
	}
	return s.ReopenCriterion(id, reason, person, nil)
}

// RestoreGardenGhost puts back the description an automatic application
// replaced, as long as the one it wrote (sessionRef) still stands.
func (s *Store) RestoreGardenGhost(old GhostFile, sessionRef string) error {
	if s.writer != nil {
		return queueWrite(s, []any{old, sessionRef}, func(d *Store, p []any) error { return d.RestoreGardenGhost(p[0].(GhostFile), p[1].(string)) })
	}
	cur, err := s.GhostFileByPath(old.Project, old.Path)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && cur.SessionRef != sessionRef) {
		return ErrApplyUndo
	}
	if err != nil {
		return err
	}
	_, err = s.PutGhostFile(old)
	return err
}

// CorrectKnowledge gives an entry a corrected text as its new version, by the
// path of an edit: the old version is archived and the confidence stays what it
// is. It returns the number of the archived version, for the way back. The entry
// has to be active, not verified by a person, and still carry the text the
// correction was written for (was).
func (s *Store) CorrectKnowledge(id int64, was, body, editor string) (int64, error) {
	if s.writer != nil {
		return queueValue(s, []any{id, was, body, editor}, func(d *Store, p []any) (int64, error) {
			return d.CorrectKnowledge(p[0].(int64), p[1].(string), p[2].(string), p[3].(string))
		})
	}
	patch := map[string]string{"body": body}
	if err := s.refuseChangedKnowledgeText(id, patch); err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var text, status, confidence string
	if err := tx.QueryRow(`SELECT body, status, confidence FROM knowledge WHERE id=?`, id).Scan(&text, &status, &confidence); err != nil {
		return 0, err
	}
	if status != "active" || confidence == "verified" || text != was {
		return 0, ErrNotCurrent
	}
	sets, args := patchColumns(patch)
	if err := updateKnowledgeTx(tx, id, patch, sets, args, editor, false); err != nil {
		return 0, err
	}
	var version int64
	if err := tx.QueryRow(`SELECT MAX(id) FROM knowledge_versions WHERE knowledge_id=?`, id).Scan(&version); err != nil {
		return 0, err
	}
	return version, tx.Commit()
}

// RestoreKnowledgeVersion puts an entry back to the version an automatic
// correction replaced: its title, text and anchor. It refuses once anything
// about the entry was changed after that (every change archives a version, so
// the replaced one is then no longer the latest). The corrected text stays in the
// history.
func (s *Store) RestoreKnowledgeVersion(id, version int64, editor string) error {
	if s.writer != nil {
		return queueWrite(s, []any{id, version, editor}, func(d *Store, p []any) error {
			return d.RestoreKnowledgeVersion(p[0].(int64), p[1].(int64), p[2].(string))
		})
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	var latest int64
	if err := tx.QueryRow(`SELECT status, (SELECT COALESCE(MAX(v.id),0) FROM knowledge_versions v WHERE v.knowledge_id=k.id) FROM knowledge k WHERE k.id=?`, id).Scan(&status, &latest); err != nil {
		return err
	}
	if version <= 0 || latest != version || !currentStatus(status) {
		return ErrApplyUndo
	}
	ts := now()
	if err := archiveKnowledgeTx(tx, id, editor, ts); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE knowledge SET title=v.title, body=v.body, anchor_id=v.anchor_id, origin_id=v.origin_id, updated_at=?, last_modified_by=?
		FROM knowledge_versions v WHERE v.id=? AND v.knowledge_id=knowledge.id AND knowledge.id=?`, ts, editor, version, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE search_documents SET title=k.title, body=k.body FROM knowledge k
		WHERE search_documents.kind='knowledge' AND search_documents.domain_id=k.id AND k.id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// KnowledgeLink is where an entry stood before it was superseded.
type KnowledgeLink struct {
	ID           int64  `json:"id"`
	Status       string `json:"status"`
	SupersededBy int64  `json:"superseded_by,omitempty"`
}

// SupersededLinks reads what a supersession of the entries is about to change:
// the entries themselves and all that they supersede.
func (s *Store) SupersededLinks(ids []int64) ([]KnowledgeLink, error) {
	if s.reader != nil {
		return s.reader.SupersededLinks(ids)
	}
	var out []KnowledgeLink
	seen := map[int64]bool{}
	for _, id := range ids {
		rows, err := s.db.Query(`WITH RECURSIVE ancestors(id) AS (
			SELECT ? UNION SELECT k.id FROM knowledge k JOIN ancestors a ON k.superseded_by=a.id
		) SELECT id, status, superseded_by FROM knowledge WHERE id IN (SELECT id FROM ancestors) ORDER BY id`, id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var l KnowledgeLink
			if err := rows.Scan(&l.ID, &l.Status, &l.SupersededBy); err != nil {
				rows.Close()
				return nil, err
			}
			if !seen[l.ID] {
				seen[l.ID] = true
				out = append(out, l)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// UndoSupersede takes a supersession by keep back: every entry of links returns
// to what it was and the relation is revoked, not deleted. It changes nothing
// unless every one of them is still superseded by keep.
func (s *Store) UndoSupersede(keep int64, links []KnowledgeLink, reason string, actor RelationActor) error {
	if s.writer != nil {
		return queueWrite(s, []any{keep, links, reason, actor}, func(d *Store, p []any) error {
			return d.UndoSupersede(p[0].(int64), p[1].([]KnowledgeLink), p[2].(string), p[3].(RelationActor))
		})
	}
	if err := actor.valid(); err != nil {
		return err
	}
	if len(links) == 0 {
		return ErrApplyUndo
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := now()
	for _, l := range links {
		var status string
		var by int64
		if err := tx.QueryRow(`SELECT status, superseded_by FROM knowledge WHERE id=?`, l.ID).Scan(&status, &by); err != nil {
			return fmt.Errorf("%s: %w", knref.Format(l.ID), err)
		}
		if status != "superseded" || by != keep {
			return ErrApplyUndo
		}
		if err := archiveKnowledgeTx(tx, l.ID, actor.Name, ts); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE knowledge SET status=?, superseded_by=?, updated_at=?, last_modified_by=? WHERE id=?`, l.Status, l.SupersededBy, ts, actor.Name, l.ID); err != nil {
			return err
		}
		if !currentStatus(l.Status) {
			continue
		}
		var relID int64
		var project string
		err := tx.QueryRow(`SELECT id, project FROM knowledge_relations WHERE from_id=? AND to_id=? AND kind=? AND state=? ORDER BY id DESC LIMIT 1`, keep, l.ID, RelSupersedes, RelActive).Scan(&relID, &project)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE knowledge_relations SET state='revoked',decided_by=?,decided_by_account=?,decided_at=? WHERE id=?`, actor.Name, actor.AccountID, ts, relID); err != nil {
			return err
		}
		if err := insertRelationEvent(tx, project, relID, 0, "revoked", actor, strings.TrimSpace(reason)); err != nil {
			return err
		}
	}
	// keep loses what it only had from the entries that are on their own again.
	if err := refreshCarriedTx(tx, keep, ts); err != nil {
		return err
	}
	return tx.Commit()
}

// GardenMergeOf is the logged merge, still in effect, by which a rule of the
// gardener replaced an entry; ErrGardenAutoGone when there is none.
func (s *Store) GardenMergeOf(knowledgeID int64) (GardenAuto, error) {
	if s.reader != nil {
		return s.reader.GardenMergeOf(knowledgeID)
	}
	g, err := scanGardenAuto(s.db.QueryRow(`SELECT `+gardenAutoCols+` FROM garden_auto_log
		WHERE target_kind='merge' AND undone_at='' AND ', '||before||',' LIKE '%, '||?||',%' ORDER BY id DESC LIMIT 1`, knref.Format(knowledgeID)))
	if errors.Is(err, sql.ErrNoRows) {
		return GardenAuto{}, ErrGardenAutoGone
	}
	return g, err
}

// RevertGardenMerge takes the effect of a logged merge back: the replaced entries
// are what they were before, the entry that stayed is not touched. It changes
// nothing when one of them moved on since. It returns the entries it put back.
func (s *Store) RevertGardenMerge(e GardenAuto, actor RelationActor) ([]int64, error) {
	if s.writer != nil {
		return queueValue(s, []any{e, actor}, func(d *Store, p []any) ([]int64, error) {
			return d.RevertGardenMerge(p[0].(GardenAuto), p[1].(RelationActor))
		})
	}
	var undo struct {
		Links []KnowledgeLink `json:"links"`
	}
	keep, ok := knref.Parse(e.TargetID)
	if !ok || json.Unmarshal([]byte(e.Undo), &undo) != nil {
		return nil, ErrGardenAutoGone
	}
	// The right to undo is one in the project of the log line; an entry that was
	// moved elsewhere since is not covered by it.
	for _, l := range undo.Links {
		if k, err := s.KnowledgeByID(l.ID); err != nil {
			return nil, err
		} else if k.Scope.Project != e.Project {
			return nil, ErrApplyUndo
		}
	}
	if err := s.UndoSupersede(keep, undo.Links, fmt.Sprintf("automatische Freigabe von %s zurückgenommen", knref.Format(e.NoteID)), actor); err != nil {
		return nil, err
	}
	var back []int64
	for _, l := range undo.Links {
		back = append(back, l.ID)
	}
	return back, nil
}

// FinishGardenUndo closes an automatic approval whose effect the caller has taken
// back: the log names who did it, and the note of the proposal leaves with the
// effect, unless a person confirmed or changed it since.
func (s *Store) FinishGardenUndo(e GardenAuto, account int64, name string) error {
	if s.writer != nil {
		return queueWrite(s, []any{e, account, name}, func(d *Store, p []any) error {
			return d.FinishGardenUndo(p[0].(GardenAuto), p[1].(int64), p[2].(string))
		})
	}
	if err := s.MarkGardenAutoUndone(e.ID, fmt.Sprintf("person:%d", account)); err != nil {
		return err
	}
	if k, err := s.KnowledgeByID(e.NoteID); err == nil && k.Status == "active" && k.Confidence == "trusted" && k.ConfirmedBy == "" {
		if err := s.UpdateKnowledgeBy(k.ID, map[string]string{"status": "deprecated"}, name); err != nil {
			return err
		}
	}
	_ = s.SettleSystemResultOfNote(e.NoteID, ResultAuto, ResultUndone, account)
	return nil
}

// WithdrawInboxHints takes a hint out of every inbox that has not read it.
func (s *Store) WithdrawInboxHints(project, dedupe string) error {
	if s.writer != nil {
		return queueWrite(s, []any{project, dedupe}, func(d *Store, p []any) error { return d.WithdrawInboxHints(p[0].(string), p[1].(string)) })
	}
	if dedupe == "" {
		return ErrInboxHint
	}
	_, err := s.db.Exec(`UPDATE inbox_hints SET read_at=? WHERE project=? AND dedupe=? AND read_at=''`, now(), scopeNormalize(project), dedupe)
	return err
}
