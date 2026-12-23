package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// ErrRevisionConflict sagt, dass der Kopf nicht mehr die Basis ist, auf der
// der Aufrufer gearbeitet hat. Es wird nicht gemergt: die Entscheidung, was
// mit den beiden Fassungen geschieht, gehört dem Menschen davor.
var ErrRevisionConflict = errors.New("revision conflict")

type Document struct {
	ID           int64  `json:"id"`
	Project      string `json:"project"`
	Slug         string `json:"slug"`
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	HeadRevision int    `json:"head_revision"`
	Status       string `json:"status"`
	Person       string `json:"person"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
	// Match is set by a search and only to MatchSemantic: the embedding found the
	// document alone, its words do not match the query. A hit of the full-text
	// index leaves it empty, which is also how every other read leaves it.
	Match string `json:"match,omitempty"`
}

type DocumentRevision struct {
	ID         int64  `json:"id"`
	DocumentID int64  `json:"document_id"`
	Revision   int    `json:"revision"`
	Body       string `json:"body"`
	Digest     string `json:"digest"`
	Message    string `json:"message"`
	Person     string `json:"person"`
	CreatedAt  string `json:"created_at"`
}

// Digest ist der Beweis, dass ein Text unterwegs nicht verändert wurde. Er
// steht redundant in document_revisions, damit --clean und der Byte-Rundlauf
// ihn prüfen können, ohne den Body zu laden.
func Digest(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func (s *Store) CreateDocument(d Document, body, message string) (Document, error) {
	// Der Text wird an den Schnittstellen geprüft (er kann Megabytes haben);
	// Titel und Meldung sind kurz und laufen hier mit.
	if err := refuseSecrets("title", d.Title, "message", message); err != nil {
		return Document{}, err
	}
	if s.writer != nil {
		return queueValue(s, []any{d, body, message}, func(direct *Store, p []any) (Document, error) {
			return direct.CreateDocument(p[0].(Document), p[1].(string), p[2].(string))
		})
	}
	ts := now()
	if d.Status == "" {
		d.Status = "active"
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Document{}, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO documents(project,slug,kind,title,head_revision,status,person,created_at,updated_at)
		VALUES(?,?,?,?,1,?,?,?,?)`, d.Project, d.Slug, d.Kind, d.Title, d.Status, d.Person, ts, ts)
	if err != nil {
		return Document{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Document{}, err
	}
	if err := insertRevisionTx(tx, id, 1, body, message, d.Person, ts); err != nil {
		return Document{}, err
	}
	if err := tx.Commit(); err != nil {
		return Document{}, err
	}
	d.ID, d.HeadRevision, d.CreatedAt, d.UpdatedAt = id, 1, ts, ts
	return d, nil
}

// PushRevision hebt den Kopf und schreibt die Fassung in derselben
// Transaktion. Getrennt ginge beides schief: das Update gelingt, der Insert
// scheitert, und der Kopf zeigt fortan auf eine Revision, die niemand lesen
// kann.
func (s *Store) PushRevision(id int64, base int, body, message, person string) (Document, error) {
	if err := refuseSecrets("message", message); err != nil {
		return Document{}, err
	}
	if s.writer != nil {
		return queueValue(s, []any{id, base, body, message, person}, func(d *Store, p []any) (Document, error) {
			return d.PushRevision(p[0].(int64), p[1].(int), p[2].(string), p[3].(string), p[4].(string))
		})
	}
	ts := now()
	tx, err := s.db.Begin()
	if err != nil {
		return Document{}, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE documents SET head_revision=?, updated_at=? WHERE id=? AND head_revision=?`,
		base+1, ts, id, base)
	if err != nil {
		return Document{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Document{}, err
	}
	if n == 0 {
		return Document{}, ErrRevisionConflict
	}
	if err := insertRevisionTx(tx, id, base+1, body, message, person, ts); err != nil {
		return Document{}, err
	}
	if err := tx.Commit(); err != nil {
		return Document{}, err
	}
	return s.DocumentByID(id)
}

func insertRevisionTx(tx *sql.Tx, id int64, revision int, body, message, person, ts string) error {
	_, err := tx.Exec(`INSERT INTO document_revisions(document_id,revision,body,digest,message,person,created_at)
		VALUES(?,?,?,?,?,?,?)`, id, revision, body, Digest(body), message, person, ts)
	if err != nil {
		return fmt.Errorf("insert revision %d: %w", revision, err)
	}
	return nil
}

const documentColumns = `id,project,slug,kind,title,head_revision,status,person,created_at,updated_at`

func scanDocument(row interface{ Scan(...any) error }) (Document, error) {
	var d Document
	err := row.Scan(&d.ID, &d.Project, &d.Slug, &d.Kind, &d.Title,
		&d.HeadRevision, &d.Status, &d.Person, &d.CreatedAt, &d.UpdatedAt)
	return d, err
}

func (s *Store) DocumentByID(id int64) (Document, error) {
	if s.reader != nil {
		return s.reader.DocumentByID(id)
	}
	return scanDocument(s.db.QueryRow(`SELECT `+documentColumns+` FROM documents WHERE id=?`, id))
}

func (s *Store) DocumentRevision(id int64, revision int) (DocumentRevision, error) {
	if s.reader != nil {
		return s.reader.DocumentRevision(id, revision)
	}
	var r DocumentRevision
	err := s.db.QueryRow(`SELECT id,document_id,revision,body,digest,message,person,created_at
		FROM document_revisions WHERE document_id=? AND revision=?`, id, revision).
		Scan(&r.ID, &r.DocumentID, &r.Revision, &r.Body, &r.Digest, &r.Message, &r.Person, &r.CreatedAt)
	return r, err
}

func (s *Store) DocumentBySlug(project, slug string) (Document, error) {
	if s.reader != nil {
		return s.reader.DocumentBySlug(project, slug)
	}
	return scanDocument(s.db.QueryRow(`SELECT `+documentColumns+`
		FROM documents WHERE project=? AND slug=?`, project, slug))
}

// Documents lists the documents of a project, the one with the newest revision
// first. The date of the revision counts and not updated_at, which a rename or
// an archiving moves too; the id keeps the order of one second stable.
func (s *Store) Documents(project, kind string, includeArchived bool) ([]Document, error) {
	if s.reader != nil {
		return s.reader.Documents(project, kind, includeArchived)
	}
	q := `SELECT ` + documentColumns + ` FROM documents WHERE project=?`
	args := []any{project}
	if kind != "" {
		q += ` AND kind=?`
		args = append(args, kind)
	}
	if !includeArchived {
		q += ` AND status='active'`
	}
	q += ` ORDER BY (SELECT r.created_at FROM document_revisions r
		WHERE r.document_id=documents.id AND r.revision=documents.head_revision) DESC, id DESC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Document
	for rows.Next() {
		d, err := scanDocument(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DocumentRevisions liefert das Log ohne Body: eine Übersicht über zwanzig
// Fassungen soll nicht zwanzig Dokumente in den Speicher ziehen. Wer den Text
// einer Fassung braucht, holt sie mit DocumentRevision einzeln.
func (s *Store) DocumentRevisions(id int64) ([]DocumentRevision, error) {
	if s.reader != nil {
		return s.reader.DocumentRevisions(id)
	}
	rows, err := s.db.Query(`SELECT id,document_id,revision,digest,message,person,created_at
		FROM document_revisions WHERE document_id=? ORDER BY revision DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DocumentRevision
	for rows.Next() {
		var r DocumentRevision
		if err := rows.Scan(&r.ID, &r.DocumentID, &r.Revision, &r.Digest,
			&r.Message, &r.Person, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// documentPatchable nennt abschliessend, was sich an einem Dokument ändern
// lässt, ohne dass eine Revision entsteht. `body` steht bewusst NICHT darin:
// Inhalt ändert sich ausschliesslich über PushRevision, sonst gäbe es einen
// zweiten Schreibweg am Compare-and-Swap vorbei — genau die Seitentür, wegen
// der Dokumente keine knowledge-Zeilen mehr sind.
var documentPatchable = map[string]bool{"slug": true, "title": true, "kind": true, "status": true}

func (s *Store) PatchDocument(id int64, patch map[string]string) error {
	var sets []string
	var args []any
	for _, col := range []string{"slug", "title", "kind", "status"} {
		if v, ok := patch[col]; ok {
			sets = append(sets, col+"=?")
			args = append(args, v)
		}
	}
	for col := range patch {
		if !documentPatchable[col] {
			return fmt.Errorf("field %q is not patchable on a document", col)
		}
	}
	if len(sets) == 0 {
		return nil
	}
	if s.writer != nil {
		return queueWrite(s, []any{id, patch}, func(d *Store, p []any) error { return d.PatchDocument(p[0].(int64), p[1].(map[string]string)) })
	}
	ts := now()
	sets = append(sets, "updated_at=?")
	args = append(args, ts, id)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var project, oldSlug string
	if err := tx.QueryRow(`SELECT project, slug FROM documents WHERE id=?`, id).Scan(&project, &oldSlug); err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE documents SET `+strings.Join(sets, ", ")+` WHERE id=?`, args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return sql.ErrNoRows
	}
	// A renamed document keeps its old address: links that were handed out
	// before the rename lead to it (DocumentMovedFrom). The new slug is a live
	// one now and no longer an old address of anything.
	if newSlug, ok := patch["slug"]; ok && newSlug != oldSlug {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO document_slugs(project,slug,document_id,moved_at) VALUES(?,?,?,?)`, project, oldSlug, id, ts); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM document_slugs WHERE project=? AND slug=?`, project, newSlug); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DocumentMovedFrom is the document that had this slug in the project before
// it was renamed. A slug a live document carries is never an old address; the
// caller asks DocumentBySlug first.
func (s *Store) DocumentMovedFrom(project, slug string) (Document, error) {
	if s.reader != nil {
		return s.reader.DocumentMovedFrom(project, slug)
	}
	return scanDocument(s.db.QueryRow(`SELECT d.id,d.project,d.slug,d.kind,d.title,d.head_revision,d.status,d.person,d.created_at,d.updated_at
		FROM document_slugs m JOIN documents d ON d.id=m.document_id WHERE m.project=? AND m.slug=?`, project, slug))
}

// DocumentHeads reads the head revision of each document, without its body: a
// list of documents names who wrote the latest revision and when, and must not
// pull every text into memory for that. A document without a readable head is
// missing from the answer.
func (s *Store) DocumentHeads(ids []int64) (map[int64]DocumentRevision, error) {
	if s.reader != nil {
		return s.reader.DocumentHeads(ids)
	}
	out := map[int64]DocumentRevision{}
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		marks := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.db.Query(`SELECT r.id,r.document_id,r.revision,r.digest,r.message,r.person,r.created_at
			FROM documents d JOIN document_revisions r ON r.document_id=d.id AND r.revision=d.head_revision
			WHERE d.id IN (`+marks+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r DocumentRevision
			if err := rows.Scan(&r.ID, &r.DocumentID, &r.Revision, &r.Digest, &r.Message, &r.Person, &r.CreatedAt); err != nil {
				rows.Close()
				return nil, err
			}
			out[r.DocumentID] = r
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}
