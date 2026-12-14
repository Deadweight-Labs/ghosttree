package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Deadweight-Labs/ghosttree/internal/activation"
)

func (s *Store) BeginMigration(project string, artifacts map[string]string) (int64, error) {
	if s.writer != nil {
		return queueValue(s, []any{project, artifacts}, func(d *Store, p []any) (int64, error) {
			return d.BeginMigration(p[0].(string), p[1].(map[string]string))
		})
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id FROM migration_runs WHERE project=? AND state='pending' ORDER BY id`, project)
	if err != nil {
		return 0, err
	}
	var pending []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		pending = append(pending, id)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	for _, id := range pending {
		stored, err := migrationArtifactsTx(tx, id)
		if err != nil {
			return 0, err
		}
		if equalArtifacts(stored, artifacts) {
			return id, nil
		}
	}
	res, err := tx.Exec(`INSERT INTO migration_runs(project,state,created_at) VALUES(?,'pending',?)`, project, now())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err := insertMigrationArtifactsTx(tx, id, artifacts); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

func insertMigrationArtifactsTx(tx *sql.Tx, id int64, artifacts map[string]string) error {
	if migrationArtifactsFitJSON(artifacts) {
		encoded, err := json.Marshal(artifacts)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO migration_artifacts(run_id,path,digest) SELECT ?,key,value FROM json_each(?)`, id, string(encoded))
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO migration_artifacts(run_id,path,digest) VALUES(?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for path, digest := range artifacts {
		if _, err := stmt.Exec(id, path, digest); err != nil {
			return err
		}
	}
	return nil
}

func migrationArtifactsFitJSON(artifacts map[string]string) bool {
	remaining := (4 << 20) - 2
	for path, digest := range artifacts {
		if remaining < 6 {
			return false
		}
		remaining -= 6
		if len(path) > remaining/6 {
			return false
		}
		remaining -= 6 * len(path)
		if len(digest) > remaining/6 {
			return false
		}
		remaining -= 6 * len(digest)
		if !utf8.ValidString(path) || !utf8.ValidString(digest) {
			return false
		}
	}
	return len(artifacts) != 0
}

func migrationArtifactsTx(tx *sql.Tx, runID int64) (map[string]string, error) {
	rows, err := tx.Query(`SELECT path,digest FROM migration_artifacts WHERE run_id=?`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var path, digest string
		if err := rows.Scan(&path, &digest); err != nil {
			return nil, err
		}
		out[path] = digest
	}
	return out, rows.Err()
}

func equalArtifacts(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for path, digest := range left {
		if right[path] != digest {
			return false
		}
	}
	return true
}

func (s *Store) CompleteMigration(id int64) error {
	if s.writer != nil {
		return queueWrite(s, []any{id}, func(d *Store, p []any) error { return d.CompleteMigration(p[0].(int64)) })
	}
	var missing int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM migration_artifacts a JOIN migration_runs r ON r.id=a.run_id
		WHERE a.run_id=? AND NOT EXISTS (
		 SELECT 1 FROM migration_evidence e
		 LEFT JOIN knowledge k ON k.id=e.knowledge_id
		 LEFT JOIN requests q ON q.id=e.request_id
		 LEFT JOIN documents d ON d.id=e.document_id
		 LEFT JOIN document_revisions dr ON dr.document_id=e.document_id AND dr.revision=e.revision
		 WHERE COALESCE(k.project,q.project,d.project)=r.project AND e.source=a.path AND e.digest=a.digest
		 AND (e.document_id IS NULL OR dr.digest=e.digest)
		)`, id).Scan(&missing); err != nil {
		return err
	}
	if missing != 0 {
		return fmt.Errorf("migration run %d has %d artifacts without persisted evidence", id, missing)
	}
	res, err := s.db.Exec(`UPDATE migration_runs SET state='complete', completed_at=? WHERE id=? AND state='pending'`, now(), id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return fmt.Errorf("pending migration run %d not found", id)
	}
	return nil
}

func (s *Store) InsertDocumentMigration(runID int64, source, digest string, documentID int64, revision int) error {
	if s.writer != nil {
		return queueWrite(s, []any{runID, source, digest, documentID, revision}, func(d *Store, p []any) error {
			return d.InsertDocumentMigration(p[0].(int64), p[1].(string), p[2].(string), p[3].(int64), p[4].(int))
		})
	}
	res, err := s.db.Exec(`INSERT INTO migration_evidence(document_id,revision,run_id,source,digest,item_key)
		SELECT d.id,dr.revision,r.id,a.path,a.digest,?
		FROM migration_runs r
		JOIN migration_artifacts a ON a.run_id=r.id AND a.path=? AND a.digest=?
		JOIN documents d ON d.id=? AND d.project=r.project
		JOIN document_revisions dr ON dr.document_id=d.id AND dr.revision=? AND dr.digest=a.digest
		WHERE r.id=? AND r.state='pending'`,
		fmt.Sprintf("document:%d:%d:%s", documentID, revision, digest), source, digest, documentID, revision, runID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("document migration evidence does not match the pending artifact and stored revision")
	}
	return nil
}

type MigratedDocument struct {
	Document Document `json:"document"`
	RunID    int64    `json:"run_id"`
	Source   string   `json:"source"`
	Digest   string   `json:"digest"`
	Body     string   `json:"body"`
	Message  string   `json:"message"`
}

// importOutcome carries both answers of ImportDocument through the write queue.
type importOutcome struct {
	doc     Document
	created bool
}

// ImportDocument stores an imported document as revision 1. Importing the same
// artifact again answers with the document of the first import and created
// false: nothing was written, so the caller has nothing to attribute.
func (s *Store) ImportDocument(in MigratedDocument) (Document, bool, error) {
	if Digest(in.Body) != in.Digest {
		return Document{}, false, fmt.Errorf("document body does not match migration digest")
	}
	if s.writer != nil {
		out, err := queueValue(s, []any{in}, func(d *Store, p []any) (importOutcome, error) {
			doc, created, err := d.ImportDocument(p[0].(MigratedDocument))
			return importOutcome{doc, created}, err
		})
		return out.doc, out.created, err
	}
	itemKey := "document-import:" + Digest(strings.Join([]string{in.Document.Project, in.Source, in.Digest}, "\x00"))
	tx, err := s.db.Begin()
	if err != nil {
		return Document{}, false, err
	}
	defer tx.Rollback()
	var existingID int64
	err = tx.QueryRow(`SELECT document_id FROM migration_evidence WHERE item_key=?`, itemKey).Scan(&existingID)
	if err == nil {
		d, err := scanDocument(tx.QueryRow(`SELECT `+documentColumns+` FROM documents WHERE id=?`, existingID))
		return d, false, err
	}
	if err != sql.ErrNoRows {
		return Document{}, false, err
	}
	var valid int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM migration_runs r JOIN migration_artifacts a ON a.run_id=r.id
		WHERE r.id=? AND r.project=? AND r.state='pending' AND a.path=? AND a.digest=?`,
		in.RunID, in.Document.Project, in.Source, in.Digest).Scan(&valid); err != nil {
		return Document{}, false, err
	}
	if valid != 1 {
		return Document{}, false, fmt.Errorf("document import does not match a pending migration artifact")
	}
	d := in.Document
	if d.Status == "" {
		d.Status = "active"
	}
	ts := now()
	res, err := tx.Exec(`INSERT INTO documents(project,slug,kind,title,head_revision,status,person,created_at,updated_at)
		VALUES(?,?,?,?,1,?,?,?,?)`, d.Project, d.Slug, d.Kind, d.Title, d.Status, d.Person, ts, ts)
	if err != nil {
		return Document{}, false, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Document{}, false, err
	}
	if err := insertRevisionTx(tx, id, 1, in.Body, in.Message, d.Person, ts); err != nil {
		return Document{}, false, err
	}
	if _, err := tx.Exec(`INSERT INTO migration_evidence(document_id,revision,run_id,source,digest,item_key)
		VALUES(?,1,?,?,?,?)`, id, in.RunID, in.Source, in.Digest, itemKey); err != nil {
		return Document{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Document{}, false, err
	}
	d.ID, d.HeadRevision, d.CreatedAt, d.UpdatedAt = id, 1, ts, ts
	return d, true, nil
}

func (s *Store) CompletedDocumentArtifacts(project string) (map[string][]string, error) {
	if s.reader != nil {
		return s.reader.CompletedDocumentArtifacts(project)
	}
	rows, err := s.db.Query(`SELECT e.source,e.digest
		FROM migration_evidence e
		JOIN migration_runs r ON r.id=e.run_id
		JOIN documents d ON d.id=e.document_id
		JOIN document_revisions dr ON dr.document_id=e.document_id AND dr.revision=e.revision AND dr.digest=e.digest
		WHERE r.project=? AND r.state='complete' AND d.project=? AND e.document_id IS NOT NULL`, project, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var source, digest string
		if err := rows.Scan(&source, &digest); err != nil {
			return nil, err
		}
		out[source] = append(out[source], digest)
	}
	return out, rows.Err()
}

func (s *Store) CompletedMigrationArtifacts(project string) (map[string][]string, error) {
	if s.reader != nil {
		return s.reader.CompletedMigrationArtifacts(project)
	}
	rows, err := s.db.Query(`SELECT a.path,a.digest FROM migration_artifacts a JOIN migration_runs r ON r.id=a.run_id WHERE r.project=? AND r.state='complete'`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var path, digest string
		if err := rows.Scan(&path, &digest); err != nil {
			return nil, err
		}
		out[path] = append(out[path], digest)
	}
	return out, rows.Err()
}

type MigratedEntry struct {
	Knowledge                               Knowledge
	RunID                                   int64
	Digest, Quote, ItemKey                  string
	RequestState, EvidenceKind, EvidenceRef string
}

type MigratedResult struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
}

type MigrationEvidence struct {
	RunID   int64  `json:"run_id"`
	Source  string `json:"source"`
	Digest  string `json:"digest"`
	ItemKey string `json:"item_key"`
	Quote   string `json:"quote"`
}

func (s *Store) MigrationEvidenceForKnowledge(id int64) (MigrationEvidence, error) {
	if s.reader != nil {
		return s.reader.MigrationEvidenceForKnowledge(id)
	}
	var proof MigrationEvidence
	err := s.db.QueryRow(`SELECT run_id,source,digest,item_key,quote FROM migration_evidence WHERE knowledge_id=?`, id).
		Scan(&proof.RunID, &proof.Source, &proof.Digest, &proof.ItemKey, &proof.Quote)
	return proof, err
}

// InsertMigrated atomically stores an entry, its source proof and its ledger
// state. The stable item key makes retries after a partial run idempotent.
func (s *Store) InsertMigrated(in MigratedEntry) (MigratedResult, error) {
	// The text of a file that moves into ghosttree is a write like any other.
	if err := refuseSecrets("title", in.Knowledge.Title, "body", in.Knowledge.Body, "quote", in.Quote); err != nil {
		return MigratedResult{}, err
	}
	if s.writer != nil {
		return queueValue(s, []any{in}, func(d *Store, p []any) (MigratedResult, error) { return d.InsertMigrated(p[0].(MigratedEntry)) })
	}
	tx, err := s.db.Begin()
	if err != nil {
		return MigratedResult{}, err
	}
	defer tx.Rollback()
	var existingKind string
	var existingID int64
	err = tx.QueryRow(`SELECT CASE WHEN request_id IS NOT NULL THEN 'request' ELSE 'knowledge' END,
		COALESCE(request_id,knowledge_id) FROM migration_evidence WHERE item_key=?`, in.ItemKey).Scan(&existingKind, &existingID)
	if err == nil {
		return MigratedResult{Kind: existingKind, ID: existingID}, nil
	}
	if err != sql.ErrNoRows {
		return MigratedResult{}, err
	}
	k := in.Knowledge
	if k.Type == "request" {
		return insertMigratedRequest(tx, in, k)
	}
	if err := activation.ValidateRule(k.Activation); err != nil {
		return MigratedResult{}, err
	}
	if k.Type != "instruction" && len(k.Activation.Paths) > 0 {
		return MigratedResult{}, fmt.Errorf("activation requires instruction, got %s", k.Type)
	}
	if k.Origin == "" {
		k.Origin = "distilled"
	}
	if k.Confidence == "" {
		if k.Origin == "distilled" {
			k.Confidence = "quarantined"
		} else {
			k.Confidence = "trusted"
		}
	}
	if k.Status == "" {
		k.Status = "active"
	}
	ts := now()
	res, err := tx.Exec(`INSERT INTO knowledge(type,title,body,project,branch,machine,confidence,status,origin,superseded_by,person,harness,session_ref,observed_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, k.Type, k.Title, k.Body, k.Scope.Project, k.Scope.Branch, k.Scope.Machine, k.Confidence, k.Status, k.Origin, k.SupersededBy, k.Person, k.Harness, k.SessionRef, ts, ts, ts)
	if err != nil {
		return MigratedResult{}, err
	}
	id, _ := res.LastInsertId()
	if _, err := tx.Exec(`INSERT INTO search_documents(kind,domain_id,title,body,project,branch,machine) VALUES('knowledge',?,?,?,?,?,?)`, id, k.Title, k.Body, k.Scope.Project, k.Scope.Branch, k.Scope.Machine); err != nil {
		return MigratedResult{}, err
	}
	if err := recordAuthorTx(tx, id, authorForWriteTx(tx, k.AuthorID, k.Person, k.Origin, k.SessionRef)); err != nil {
		return MigratedResult{}, err
	}
	for _, pattern := range k.Activation.Paths {
		if _, err := tx.Exec(`INSERT INTO instruction_activation_path(knowledge_id,pattern) VALUES(?,?)`, id, pattern); err != nil {
			return MigratedResult{}, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO migration_evidence(knowledge_id,run_id,source,digest,item_key,quote) VALUES(?,?,?,?,?,?)`, id, in.RunID, k.SessionRef, in.Digest, in.ItemKey, in.Quote); err != nil {
		return MigratedResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return MigratedResult{}, err
	}
	return MigratedResult{Kind: "knowledge", ID: id}, nil
}

func insertMigratedRequest(tx *sql.Tx, in MigratedEntry, k Knowledge) (MigratedResult, error) {
	state := in.RequestState
	if state == "" {
		state = "open"
	}
	if state != "open" && state != "done" && state != "dropped" {
		return MigratedResult{}, fmt.Errorf("invalid request state %q", state)
	}
	if state == "done" && in.EvidenceRef == "" {
		return MigratedResult{}, fmt.Errorf("state done requires evidence_ref")
	}
	ts := now()
	res, err := tx.Exec(`INSERT INTO requests(type,title,description,state,project,branch,machine,origin,person,session_ref,idempotency_key,created_at,updated_at,done_at,dropped_at)
		VALUES('feature',?,?,?,?,?,?,'distilled',?,?,?, ?,?, CASE WHEN ?='done' THEN ? ELSE '' END, CASE WHEN ?='dropped' THEN ? ELSE '' END)`,
		k.Title, k.Body, state, k.Scope.Project, k.Scope.Branch, k.Scope.Machine, k.Person, k.SessionRef, in.ItemKey, ts, ts, state, ts, state, ts)
	if err != nil {
		return MigratedResult{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return MigratedResult{}, err
	}
	if err := recordRequestAuthorTx(tx, id, authorForWriteTx(tx, 0, k.Person, "distilled", k.SessionRef)); err != nil {
		return MigratedResult{}, err
	}
	if _, err := tx.Exec(`INSERT INTO migration_evidence(request_id,run_id,source,digest,item_key,quote) VALUES(?,?,?,?,?,?)`, id, in.RunID, k.SessionRef, in.Digest, in.ItemKey, in.Quote); err != nil {
		return MigratedResult{}, err
	}
	if state == "done" {
		kind := in.EvidenceKind
		if kind == "" {
			kind = "file"
		}
		if _, err := tx.Exec(`INSERT INTO request_evidence(request_id,kind,ref,person,created_at) VALUES(?,?,?,?,?)`, id, kind, in.EvidenceRef, k.Person, ts); err != nil {
			return MigratedResult{}, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO request_activity(request_id,kind,person,data,created_at) VALUES(?,'request.migrated',?,?,?)`, id, k.Person, k.SessionRef, ts); err != nil {
		return MigratedResult{}, err
	}
	if _, err := tx.Exec(`INSERT INTO search_documents(kind,domain_id,title,body,project,branch,machine) VALUES('request',?,?,?,?,?,?)`, id, k.Title, k.Body, k.Scope.Project, k.Scope.Branch, k.Scope.Machine); err != nil {
		return MigratedResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return MigratedResult{}, err
	}
	return MigratedResult{Kind: "request", ID: id}, nil
}
