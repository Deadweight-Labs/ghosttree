package store

import (
	"path/filepath"
	"testing"
)

// The measurement REQ-88 asked for runs on a database file nobody migrated
// (a copy of prod from before the release table existed), writes nothing, and
// says what the release rule would do.
func TestTheMeasurementReadsAnOldFileAndChangesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "copy.db")
	s, err := OpenWithOptions(path, OpenOptions{MaxOpenConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	id := twiceSeenFinding(t, s)
	other := releaseSession(t, s, "c", "assistant", "The robots.txt disallow for the feed path was read as a ban on fetching the feed, nothing else.", false)
	items := []SessionDistilledItem{{Type: "pitfall", Title: "Robots rules must not block feed rights", Body: "The robots.txt disallow for the feed path was read as a ban on fetching the feed.",
		Quote: "The robots.txt disallow for the feed path was read as a ban on fetching the feed", ChunkSeq: 1}}
	if _, err := s.ApplySessionDistillation(other, "dc", "v5", releaseAxes, items); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE knowledge_release`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	m, err := MeasureKnowledgeAt(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Dupes) != 1 || m.Dupes[0].Project != "p" || m.Dupes[0].Knowledge.Items != 2 {
		t.Fatalf("dupes = %+v", m.Dupes)
	}
	if m.Dupes[0].PromptTitles != 2 || m.Dupes[0].PromptBytes == 0 || m.Dupes[0].PromptTokens == 0 {
		t.Fatalf("prompt = %+v", m.Dupes[0])
	}
	if got := m.Dupes[0].Recurrence; got[2] != 1 || got[1] != 1 {
		t.Fatalf("recurrence histogram = %v, want one entry on two sessions and one on one", got)
	}
	rel := m.Release["p"]
	if rel.Released != 1 || len(rel.ReleasedIDs) != 1 || rel.ReleasedIDs[0] != id {
		t.Fatalf("release dry run = %+v", rel)
	}
	if m.Quarantined != 2 || m.BySessions[1] != 1 || m.BySessions[2] != 1 {
		t.Fatalf("quarantine = %d %v", m.Quarantined, m.BySessions)
	}

	// Nothing was written: the table is still gone and the entry still waits.
	again, err := OpenWithOptions(path, OpenOptions{MaxOpenConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if c := confidenceOf(t, again, id); c != "quarantined" {
		t.Fatalf("the measurement changed the entry to %q", c)
	}
}
