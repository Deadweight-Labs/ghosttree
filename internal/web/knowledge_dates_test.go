package web

import (
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The knowledge list finds an old entry by its date behind more younger ones than
// it reads, with and without a search word, among open and closed entries.
func TestKnowledgeListFindsTheOldByItsDate(t *testing.T) {
	e := seedSessions(t)
	const old = "2020-05-05T10:00:00Z"
	db := e.St.DB()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, status := range []string{"active", "deprecated"} {
		id := knInsert(t, e.St, store.Knowledge{Title: "needle the old one " + status})
		young := knInsert(t, e.St, store.Knowledge{Title: "needle young"})
		var cols string
		if err := db.QueryRow(`SELECT group_concat(name) FROM pragma_table_info('knowledge') WHERE name<>'id'`).Scan(&cols); err != nil {
			t.Fatal(err)
		}
		exec(`UPDATE knowledge SET status=? WHERE id IN (?,?)`, status, id, young)
		exec(`WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM s WHERE n<450)
			INSERT INTO knowledge(`+cols+`) SELECT `+cols+` FROM s, knowledge WHERE id=?`, young)
		exec(`UPDATE knowledge SET created_at=?, updated_at=? WHERE id=?`, old, old, id)
		state := ""
		if status != "active" {
			state = "is:closed "
		}
		for _, line := range []string{"created:<2021-01-01", "updated:2020-05-05", "needle created:<2021-01-01", "-created:>=2021-01-01"} {
			_, body := fetchPage(t, e.Owner, e.Base+"/ui/knowledge?q="+url.QueryEscape(state+line))
			if !strings.Contains(body, "KN-"+strconv.FormatInt(id, 10)) || strings.Contains(body, "needle young") {
				t.Errorf("%s: %q does not list the old entry alone", status, line)
			}
		}
	}
}
