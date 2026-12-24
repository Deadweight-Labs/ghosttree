package store

import (
	"strings"
	"testing"
)

func newDocStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir() + "/documents.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestPushRevisionIsAtomic(t *testing.T) {
	s := newDocStore(t)
	d, err := s.CreateDocument(Document{
		Project: "p", Slug: "a", Kind: "spec", Title: "A", Person: "alice",
	}, "eins\n", "erste")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if d.HeadRevision != 1 {
		t.Fatalf("head nach create = %d, erwartet 1", d.HeadRevision)
	}

	// Ein Revisions-Insert, der scheitern MUSS: die Nummer ist schon vergeben.
	// Der Head darf sich dadurch nicht bewegen.
	if _, err := s.db.Exec(
		`INSERT INTO document_revisions(document_id,revision,body,digest,message,person,created_at)
		 VALUES(?,?,?,?,?,?,?)`, d.ID, 2, "kollision", "x", "", "", now()); err != nil {
		t.Fatalf("vorbereitender insert: %v", err)
	}
	if _, err := s.PushRevision(d.ID, 1, "zwei\n", "zweite", "alice"); err == nil {
		t.Fatal("push haette scheitern muessen")
	}
	got, err := s.DocumentByID(d.ID)
	if err != nil {
		t.Fatalf("nachlesen: %v", err)
	}
	if got.HeadRevision != 1 {
		t.Fatalf("head nach gescheitertem push = %d, erwartet 1", got.HeadRevision)
	}
}

func TestPushRevisionRejectsStaleBase(t *testing.T) {
	s := newDocStore(t)
	d, _ := s.CreateDocument(Document{Project: "p", Slug: "a", Kind: "spec", Title: "A"}, "eins\n", "")
	if _, err := s.PushRevision(d.ID, 1, "zwei\n", "", "alice"); err != nil {
		t.Fatalf("erster push: %v", err)
	}
	_, err := s.PushRevision(d.ID, 1, "drei\n", "", "bob")
	if err != ErrRevisionConflict {
		t.Fatalf("erwartet ErrRevisionConflict, bekam %v", err)
	}
	got, _ := s.DocumentByID(d.ID)
	if got.HeadRevision != 2 {
		t.Fatalf("head = %d, erwartet 2", got.HeadRevision)
	}
}

func TestDocumentBodyIsPreservedByteForByte(t *testing.T) {
	body := "# Titel\r\n\ttab\tund\tumlaut ä ö ü — Emoji 🌳\r\nletzte Zeile ohne Umbruch"
	s := newDocStore(t)
	d, err := s.CreateDocument(Document{Project: "p", Slug: "a", Kind: "spec", Title: "A"}, body, "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	rev, err := s.DocumentRevision(d.ID, 1)
	if err != nil {
		t.Fatalf("lesen: %v", err)
	}
	if rev.Body != body {
		t.Fatalf("body veraendert:\nvorher %q\nnachher %q", body, rev.Body)
	}
	if rev.Digest != Digest(body) {
		t.Fatalf("digest passt nicht zum body")
	}
}

func TestSlugIsUniquePerProjectAcrossStatus(t *testing.T) {
	s := newDocStore(t)
	if _, err := s.CreateDocument(Document{Project: "p", Slug: "a", Kind: "spec", Title: "A"}, "x", ""); err != nil {
		t.Fatalf("erstes create: %v", err)
	}
	_, err := s.CreateDocument(Document{Project: "p", Slug: "a", Kind: "plan", Title: "B"}, "y", "")
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "unique") {
		t.Fatalf("erwartet UNIQUE-Verletzung, bekam %v", err)
	}
}

func TestDocumentRevisionsOmitBody(t *testing.T) {
	s := newDocStore(t)
	d, _ := s.CreateDocument(Document{Project: "p", Slug: "a", Kind: "spec", Title: "A"}, "eins\n", "erste")
	if _, err := s.PushRevision(d.ID, 1, "zwei\n", "zweite", "alice"); err != nil {
		t.Fatalf("push: %v", err)
	}
	revs, err := s.DocumentRevisions(d.ID)
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	if len(revs) != 2 {
		t.Fatalf("%d Revisionen, erwartet 2", len(revs))
	}
	if revs[0].Revision != 2 || revs[1].Revision != 1 {
		t.Fatalf("falsche Reihenfolge: %d, %d", revs[0].Revision, revs[1].Revision)
	}
	// Das Log ist eine Übersicht. Wer den Body will, holt die Fassung einzeln —
	// sonst zieht ein Log über zwanzig Revisionen zwanzig Dokumente in den Speicher.
	if revs[0].Body != "" {
		t.Fatalf("log traegt den body: %q", revs[0].Body)
	}
	if revs[0].Digest == "" {
		t.Fatal("log ohne digest")
	}
}

func TestPatchDocumentRefusesBody(t *testing.T) {
	s := newDocStore(t)
	d, _ := s.CreateDocument(Document{Project: "p", Slug: "a", Kind: "spec", Title: "A"}, "eins\n", "")
	if err := s.PatchDocument(d.ID, map[string]string{"body": "geschmuggelt"}); err == nil {
		t.Fatal("patch mit body haette abgewiesen werden muessen")
	}
	if err := s.PatchDocument(d.ID, map[string]string{"slug": "b", "status": "archived"}); err != nil {
		t.Fatalf("patch: %v", err)
	}
	got, _ := s.DocumentByID(d.ID)
	if got.Slug != "b" || got.Status != "archived" {
		t.Fatalf("patch wirkungslos: %+v", got)
	}
	if got.HeadRevision != 1 {
		t.Fatalf("patch hat den kopf bewegt: %d", got.HeadRevision)
	}
}

func TestDocumentsListFiltersArchivedAndKind(t *testing.T) {
	s := newDocStore(t)
	s.CreateDocument(Document{Project: "p", Slug: "a", Kind: "spec", Title: "A"}, "x", "")
	s.CreateDocument(Document{Project: "p", Slug: "b", Kind: "plan", Title: "B"}, "x", "")
	c, _ := s.CreateDocument(Document{Project: "p", Slug: "c", Kind: "spec", Title: "C"}, "x", "")
	s.PatchDocument(c.ID, map[string]string{"status": "archived"})
	s.CreateDocument(Document{Project: "andere", Slug: "a", Kind: "spec", Title: "fremd"}, "x", "")

	active, err := s.Documents("p", "", false)
	if err != nil {
		t.Fatalf("liste: %v", err)
	}
	if len(active) != 2 {
		t.Fatalf("%d aktive, erwartet 2", len(active))
	}
	all, _ := s.Documents("p", "", true)
	if len(all) != 3 {
		t.Fatalf("%d gesamt, erwartet 3", len(all))
	}
	specs, _ := s.Documents("p", "spec", true)
	if len(specs) != 2 {
		t.Fatalf("%d specs, erwartet 2", len(specs))
	}
}

// A rename keeps the old slug as an address of the document; every earlier slug
// leads to the current one, and a slug that is live again is no old address.
func TestRenamedDocumentKeepsItsOldSlugs(t *testing.T) {
	s := newDocStore(t)
	d, err := s.CreateDocument(Document{Project: "p", Slug: "a", Kind: "spec", Title: "T"}, "x", "m")
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"b", "c"} {
		if err := s.PatchDocument(d.ID, map[string]string{"slug": slug}); err != nil {
			t.Fatal(err)
		}
	}
	for _, old := range []string{"a", "b"} {
		got, err := s.DocumentMovedFrom("p", old)
		if err != nil || got.ID != d.ID || got.Slug != "c" {
			t.Errorf("%s: %+v, %v", old, got, err)
		}
	}
	if _, err := s.DocumentMovedFrom("p", "c"); err == nil {
		t.Error("the live slug is an old address")
	}
	if _, err := s.DocumentMovedFrom("other", "a"); err == nil {
		t.Error("an old slug leaks into another project")
	}
	if err := s.PatchDocument(d.ID, map[string]string{"slug": "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DocumentMovedFrom("p", "a"); err == nil {
		t.Error("a slug that is live again still counts as moved")
	}
	if got, err := s.DocumentMovedFrom("p", "c"); err != nil || got.Slug != "a" {
		t.Errorf("c after renaming back: %+v, %v", got, err)
	}
	if err := s.PatchDocument(d.ID, map[string]string{"title": "only the title"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DocumentMovedFrom("p", "only"); err == nil {
		t.Error("a title change made an old slug")
	}
}

// The list shows what was written last first (REQ-927). The date is the one of
// the newest revision, which the list shows: a rename is no new text and moves
// nothing. Documents of the same second keep one order, the newest entry first.
func TestDocumentsListNewestRevisionFirst(t *testing.T) {
	s := newDocStore(t)
	at := func(d Document, rev int, ts string) {
		t.Helper()
		if _, err := s.db.Exec(`UPDATE document_revisions SET created_at=? WHERE document_id=? AND revision=?`, ts, d.ID, rev); err != nil {
			t.Fatal(err)
		}
	}
	made := map[string]Document{}
	for _, d := range []struct{ slug, kind, ts string }{
		{"a-old", "plan", "2026-01-01T10:00:00Z"},
		{"b-same", "spec", "2026-01-02T10:00:00Z"},
		{"c-same", "plan", "2026-01-02T10:00:00Z"},
		{"z-new", "spec", "2026-01-03T10:00:00Z"},
	} {
		doc, err := s.CreateDocument(Document{Project: "p", Slug: d.slug, Kind: d.kind, Title: d.slug}, "x", "")
		if err != nil {
			t.Fatal(err)
		}
		at(doc, 1, d.ts)
		made[d.slug] = doc
	}
	order := func(kind string) string {
		t.Helper()
		ds, err := s.Documents("p", kind, true)
		if err != nil {
			t.Fatal(err)
		}
		var slugs []string
		for _, d := range ds {
			slugs = append(slugs, d.Slug)
		}
		return strings.Join(slugs, " ")
	}
	if got := order(""); got != "z-new c-same b-same a-old" {
		t.Fatalf("order = %s", got)
	}
	if got := order("plan"); got != "c-same a-old" {
		t.Fatalf("order of one kind = %s", got)
	}
	if err := s.PatchDocument(made["b-same"].ID, map[string]string{"title": "Renamed"}); err != nil {
		t.Fatal(err)
	}
	if got := order(""); got != "z-new c-same b-same a-old" {
		t.Fatalf("a new title moved the document: %s", got)
	}
	if _, err := s.PushRevision(made["a-old"].ID, 1, "y", "", ""); err != nil {
		t.Fatal(err)
	}
	if got := order(""); got != "a-old z-new c-same b-same" {
		t.Fatalf("a new revision comes first: %s", got)
	}
}
