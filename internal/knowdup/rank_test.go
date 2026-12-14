package knowdup

import "testing"

func TestRankOrdersByRareSharedWordsAndNeverPads(t *testing.T) {
	items := []Item{
		{ID: 1, Title: "SQLite writer", Body: "one writer is enough for the database"},
		{ID: 2, Title: "Redirect validation occurs after the SSRF request", Body: "httpx follows the chain before the host check"},
		{ID: 3, Title: "Colour palette", Body: "the theme uses one palette"},
		{ID: 4, Title: "Redirects", Body: "a note about redirects in general"},
	}
	text := "The redirected request reached the host before the SSRF check ran"
	got := Rank(text, items, 10)
	if len(got) == 0 || got[0].ID != 2 {
		t.Fatalf("rank = %+v, want #2 first", got)
	}
	for _, m := range got {
		if m.ID == 1 || m.ID == 3 {
			t.Errorf("rank lists #%d, which shares nothing", m.ID)
		}
	}
	if got := Rank(text, items, 1); len(got) != 1 {
		t.Errorf("k=1 returned %d", len(got))
	}
	if Rank("", items, 5) != nil || Rank("zebra giraffe", items, 5) != nil {
		t.Error("a text without common words must rank nothing")
	}
}
