package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// clone copies row id of a table n times; set replaces columns by an SQL
// expression, in which n is the number of the copy.
func (w *qWorld) clone(t *testing.T, table string, id int64, n int, set map[string]string) {
	t.Helper()
	rows, err := w.f.st.DB().Query(`SELECT name FROM pragma_table_info(?) WHERE name<>'id'`, table)
	if err != nil {
		t.Fatal(err)
	}
	var cols, exprs []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		e, ok := set[c]
		if !ok {
			e = "o." + c
		}
		cols, exprs = append(cols, c), append(exprs, e)
	}
	rows.Close()
	w.exec(t, `WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM s WHERE n<?)
		INSERT INTO `+table+`(`+strings.Join(cols, ",")+`) SELECT `+strings.Join(exprs, ",")+` FROM s, `+table+` o WHERE o.id=?`, n, id)
}

// The one old object of every kind is found by its date although more younger
// ones exist than any query reads ahead.
func TestDatesFindTheOldBehindManyYounger(t *testing.T) {
	w := newQWorld(t)
	const old = "2020-05-05T10:00:00Z"
	const n = 2100
	if _, err := w.f.st.PutGhostFile(store.GhostFile{Project: accProject, Path: "old.go", Kind: "file", Description: "needle", Person: "mia"}); err != nil {
		t.Fatal(err)
	}
	var ghost, task int64
	if err := w.f.st.DB().QueryRow(`SELECT id FROM ghost_files WHERE path='old.go'`).Scan(&ghost); err != nil {
		t.Fatal(err)
	}
	if err := w.f.st.DB().QueryRow(`SELECT MIN(id) FROM human_tasks`).Scan(&task); err != nil {
		t.Fatal(err)
	}
	w.exec(t, `UPDATE knowledge SET title='needle' WHERE id=?`, w.know)
	w.exec(t, `UPDATE requests SET title='needle' WHERE id=?`, w.reqB)
	w.exec(t, `UPDATE search_documents SET title='needle' WHERE kind='request' AND domain_id=?`, w.reqB)
	w.exec(t, `UPDATE pains SET title='needle' WHERE id=?`, w.pain1)
	w.exec(t, `UPDATE ideas SET title='needle' WHERE id=?`, w.idea1)
	w.exec(t, `UPDATE human_tasks SET title='needle' WHERE id=?`, task)

	w.clone(t, "knowledge", w.know, n, nil)
	w.exec(t, `INSERT INTO knowledge_authors(knowledge_id, account_id) SELECT id, 3 FROM knowledge WHERE id NOT IN (SELECT knowledge_id FROM knowledge_authors)`)
	w.clone(t, "requests", w.reqB, 200, map[string]string{"idempotency_key": "'c'||s.n"})
	w.exec(t, `INSERT INTO search_documents(kind,domain_id,title,body,project,branch,machine) SELECT 'request',id,title,'',project,'','' FROM requests WHERE id NOT IN (SELECT domain_id FROM search_documents WHERE kind='request')`)
	w.clone(t, "pains", w.pain1, n, nil)
	w.clone(t, "ideas", w.idea1, n, nil)
	w.clone(t, "human_tasks", task, n, nil)
	w.clone(t, "ghost_files", ghost, n, map[string]string{"path": "'new/'||s.n||'.go'"})

	// Listings put the lowest number first in some kinds, so the old one is the
	// last row there and the first in the others.
	last := func(table string) int64 {
		var id int64
		if err := w.f.st.DB().QueryRow(`SELECT MAX(id) FROM ` + table).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	painOld, taskOld := last("pains"), last("human_tasks")
	for table, id := range map[string]int64{"knowledge": w.know, "requests": w.reqB, "pains": painOld, "ideas": w.idea1, "human_tasks": taskOld} {
		w.exec(t, `UPDATE `+table+` SET created_at=?, updated_at=? WHERE id=?`, old, old, id)
	}
	w.exec(t, `UPDATE ghost_files SET described_at=?, updated_at=? WHERE id=?`, old, old, ghost)

	for kind, ref := range map[string]string{
		"knowledge": "K" + i64(w.know), "requests": "R" + i64(w.reqB), "pains": "P" + i64(painOld), "ideas": "I" + i64(w.idea1), "tasks": "T" + i64(taskOld), "files": "F:old.go",
	} {
		for _, line := range []string{"created:<2021-01-01", "updated:<2021-01-01", "needle created:2020-05-05", "needle -created:>=2021-01-01"} {
			if got := w.refs(t, "mia", line, "kind", kind, "limit", "5"); !slices.Equal(got, []string{ref}) {
				t.Errorf("%s %q = %v, want [%s]", kind, line, got, ref)
			}
		}
	}
}
