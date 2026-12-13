package store

import "testing"

// A private proposal is not explained for everybody: the explanation service
// reads it without its project (no shared explanation, no project context), and
// the embeddings do not take it.
func TestExplanationAndEmbeddingsLeavePrivateWorkflowNotesAlone(t *testing.T) {
	s, err := Open(t.TempDir() + "/explain.db")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range []string{
		`PRAGMA foreign_keys=OFF`,
		`INSERT INTO knowledge(id,type,title,body,project,confidence,status,origin,person,harness,created_at,updated_at) VALUES
			(10,'note','[Workflow] private','geheim','p','staged','active','distilled','x','workflow','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z'),
			(11,'note','[Workflow] public','offen','p','staged','active','distilled','x','workflow','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
		`INSERT INTO workflow_run_results(run_id,project,kind,state,note_id,created_at,owner) VALUES
			(1,'p','idea','proposed',10,'2026-01-01T00:00:00Z',5),(1,'p','idea','proposed',11,'2026-01-01T00:00:00Z',0)`,
	} {
		if _, err := s.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if src, err := s.knowledgeSource(10); err != nil || src.Project != "" {
		t.Errorf("the private note is explained as a project's: %+v %v", src, err)
	}
	if src, err := s.knowledgeSource(11); err != nil || src.Project != "p" {
		t.Errorf("the public note: %+v %v", src, err)
	}
	rows, err := s.DB().Query(`SELECT k.id FROM knowledge k WHERE ` + embedKinds[0].active + ` ORDER BY k.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		if id == 10 {
			t.Error("a private proposal is embedded")
		}
	}
}

// A database that has the first form of workflow_checkins (no owner, a key of
// three columns) is migrated: the rows stay, as shared counts, and the new key
// takes an owner. A second start changes nothing.
func TestOldCheckinTableIsMigrated(t *testing.T) {
	path := t.TempDir() + "/old.db"
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DROP TABLE workflow_checkins`,
		`CREATE TABLE workflow_checkins(project TEXT NOT NULL, subject_kind TEXT NOT NULL, subject_id TEXT NOT NULL, checkins INTEGER NOT NULL DEFAULT 0,
			captured INTEGER NOT NULL DEFAULT 0, done INTEGER NOT NULL DEFAULT 0, new_wishes INTEGER NOT NULL DEFAULT 0, last_run INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL DEFAULT '', PRIMARY KEY(project, subject_kind, subject_id)) WITHOUT ROWID`,
		`INSERT INTO workflow_checkins VALUES('p','pr','7',3,4,5,6,9,'2026-12-13T00:00:00Z')`,
	} {
		if _, err := s.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	for i := 0; i < 2; i++ {
		s, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		c, ok := s.WorkflowCheckinOf("p", CheckinPR, "7", 1)
		if !ok || c.Checkins != 3 || c.Captured != 4 || c.Done != 5 || c.New != 6 || c.LastRun != 9 {
			t.Fatalf("start %d: %+v %v", i, c, ok)
		}
		if i == 0 {
			if err := s.RecordWorkflowCheckin(WorkflowCheckinInput{Project: "p", SubjectKind: CheckinPR, SubjectID: "7", Owner: 2, Captured: 1}); err != nil {
				t.Fatal(err)
			}
		}
		var old int
		_ = s.DB().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name='workflow_checkins_old'`).Scan(&old)
		if old != 0 {
			t.Error("the parked table was not dropped")
		}
		s.Close()
	}
}
