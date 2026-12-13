package web

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-848: the hints of the workflows between the merges stand in the inbox in
// the words of the reader and lead to the issue they are about.
func TestAHintAboutWorkLeadsToTheIssueAndSpeaksTheReadersLanguage(t *testing.T) {
	e := ovEnv(t)
	if _, err := e.St.AddInboxHint(store.InboxHint{Project: shellProject, Source: "festhaenger-waechter", Code: "watch_stuck", Args: []string{"Claude · shell", "3 h", "REQ-5"}, Subject: "REQ-5", Dedupe: "s"}, []int64{2}); err != nil {
		t.Fatal(err)
	}
	_, page := fetchPage(t, e.Member, e.Base+"/ui/inbox")
	for _, want := range []string{"Claude · shell has been silent for 3 h in the middle of its work on REQ-5: limit reached or gone?", "/issues/5"} {
		if !strings.Contains(page, want) {
			t.Errorf("the inbox lacks %q", want)
		}
	}
}

// Every text of these hints fills its places in both languages, with as many
// arguments as the server writes: a missing or extra one would show as %!s.
func TestTheHintTextsOfTheWorkflowsBetweenMergesFillInBothLanguages(t *testing.T) {
	args := map[string]int{"watch_question": 3, "watch_task": 3, "watch_stuck": 3, "tidy_package_dropped": 3, "tidy_package_merged": 3, "tidy_task": 2, "resurface_date": 3, "resurface_words": 4}
	for code, n := range args {
		key, ok := hintKeys[code]
		if !ok {
			t.Errorf("the code %s has no text", code)
			continue
		}
		fill := make([]any, n)
		for i := range fill {
			fill[i] = fmt.Sprintf("a%d", i+1)
		}
		for lang, catalog := range map[string]map[string]string{"en": messages, "de": messagesDE} {
			got := fmt.Sprintf(catalog[key], fill...)
			if strings.Contains(got, "%!") || !strings.Contains(got, fmt.Sprintf("a%d", n)) {
				t.Errorf("%s in %s: %q", key, lang, got)
			}
		}
	}
}
