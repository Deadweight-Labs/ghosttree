package web

import (
	"strings"
	"testing"
)

// The detectors of language_residue_test.go must find a mixed text and leave the glossary words alone;
// without this a detector that finds nothing would pass.
func TestResidueDetectorsFindMixedTextAndSpareGlossaryWords(t *testing.T) {
	// English words in a German text.
	if got := foreignWords("Speichere the changes", wordsEN, wordsDE); len(got) != 1 || got[0] != "the" {
		t.Errorf("found %v, want [the]", got)
	}
	// German small words in an English text.
	if got := foreignWords("Open the settings und more", wordsDE, wordsEN); len(got) != 1 || got[0] != "und" {
		t.Errorf("found %v, want [und]", got)
	}
	// The words of the glossary and German sentences with them are no residue in a German text.
	for _, text := range []string{"Keine offenen Pull Requests", "Pull Requests und Issues mit Session und Runbook", "Wissen, Pains und Features im Workflow"} {
		if got := foreignWords(text, wordsEN, wordsDE); len(got) > 0 {
			t.Errorf("%q: %v is found, and is no English word", text, got)
		}
	}
	if texts := visibleTexts(`<main><p>Offene Pull Requests</p><a title="Einstellungen">x</a></main>`); !strings.Contains(strings.Join(texts, "|"), "Einstellungen") {
		t.Error("the attributes of a page are not read")
	}
	if texts := visibleTexts(`<script>var a = "Hallo Welt"</script><style>.a{}</style><p> Wähle   eine  Option </p>`); len(texts) != 1 || texts[0] != "Wähle eine Option" {
		t.Errorf("visible texts: %q", texts)
	}
}
