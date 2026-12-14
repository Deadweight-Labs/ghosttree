package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

func TestDBKnowledgeStatsPrintsTheMeasurementAndWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	s, err := store.OpenWithOptions(path, store.OpenOptions{MaxOpenConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"Redirect validation occurs after the SSRF request", "Redirected fetches are not revalidated and permit SSRF"} {
		if _, err := s.InsertKnowledge(store.Knowledge{Type: "pitfall", Title: title, Scope: scope.Axes{Project: "github.com/o/r"},
			Body:   "The redirect chain of httpx with follow_redirects=True is followed before the host is validated; internal addresses behind a redirect are reached.",
			Status: "active", Confidence: "trusted", Origin: "human"}); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	var out bytes.Buffer
	if code := cmdDBKnowledgeStats([]string{"--db", path}, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	for _, want := range []string{"github.com/o/r", "1 redundant", "old title list of the prompt (every entry): 2 lines", "candidates in the prompt now: at most 2 lines", "release rule, dry run"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	var js bytes.Buffer
	if code := cmdDBKnowledgeStats([]string{"--db", path, "--json"}, &js); code != 0 || !strings.Contains(js.String(), `"redundant": 1`) {
		t.Fatalf("json exit %d: %s", code, js.String())
	}
	if code := cmdDBKnowledgeStats(nil, &out); code != 2 {
		t.Fatalf("without --db: exit %d", code)
	}
}
