package forge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestWithSectionAppendsReplacesAndKeepsTheAuthorsText(t *testing.T) {
	author := "## Zusammenfassung\n\nMein Text mit <!-- Kommentar --> und REQ-5.\n"
	out, changed, err := WithSection(author, "### Lastenheft\n\nv1")
	if err != nil || !changed {
		t.Fatalf("append: %v %v", changed, err)
	}
	if !strings.HasPrefix(out, author) || !strings.Contains(out, SectionBegin+"\n### Lastenheft\n\nv1\n"+SectionEnd) {
		t.Fatalf("appended text: %q", out)
	}
	// Dasselbe noch einmal ändert nichts.
	if again, changed, err := WithSection(out, "### Lastenheft\n\nv1"); err != nil || changed || again != out {
		t.Fatalf("idempotent: %v %v", changed, err)
	}
	// Ersetzen: Text davor und danach bleibt Byte für Byte.
	edited := "Vorher\n" + out + "\nNachher vom Autor\n"
	next, changed, err := WithSection(edited, "### Lastenheft\n\nv2")
	if err != nil || !changed {
		t.Fatalf("replace: %v %v", changed, err)
	}
	if !strings.HasPrefix(next, "Vorher\n"+author) || !strings.HasSuffix(next, SectionEnd+"\n\nNachher vom Autor\n") || strings.Contains(next, "v1") || !strings.Contains(next, "v2") {
		t.Fatalf("replaced text: %q", next)
	}
	// Entfernen.
	gone, changed, err := WithSection(next, "")
	if err != nil || !changed || strings.Contains(gone, "ghosttree:lastenheft") || !strings.HasSuffix(gone, "Nachher vom Autor\n") {
		t.Fatalf("remove: %q %v %v", gone, changed, err)
	}
	// Leerer Text.
	if out, changed, err := WithSection("", "x"); err != nil || !changed || !strings.HasPrefix(out, SectionBegin) {
		t.Fatalf("empty body: %q %v %v", out, changed, err)
	}
}

func TestWithSectionRefusesBrokenMarkersAndTooLongText(t *testing.T) {
	for name, body := range map[string]string{
		"only begin":      "a " + SectionBegin + " b",
		"only end":        "a " + SectionEnd + " b",
		"end before":      SectionEnd + " x " + SectionBegin,
		"twice":           SectionBegin + SectionEnd + SectionBegin + SectionEnd,
		"begin twice one": SectionBegin + SectionBegin + SectionEnd,
	} {
		out, changed, err := WithSection(body, "neu")
		if !errors.Is(err, ErrSectionBroken) || changed || out != body {
			t.Errorf("%s: %q %v %v", name, out, changed, err)
		}
	}
	long := strings.Repeat("a", maxPullBody-10)
	if out, changed, err := WithSection(long, strings.Repeat("b", 100)); !errors.Is(err, ErrBodyTooLong) || changed || out != long {
		t.Errorf("too long: %v %v", changed, err)
	}
}

// Ein Markenpaar im Code des Autors (Zaun, Inline, eingerückt) ist ein Beispiel und
// kein Abschnitt: es bleibt unberührt, der echte Abschnitt kommt daneben.
func TestWithSectionSkipsMarkersInCode(t *testing.T) {
	pair := SectionBegin + "\nBEISPIEL\n" + SectionEnd
	for name, body := range map[string]string{
		"fence":    "So sieht es aus:\n\n```html\n" + pair + "\n```\n",
		"tilde":    "~~~\n" + pair + "\n~~~\n",
		"inline":   "Der Abschnitt `" + SectionBegin + "` beginnt mit einer Marke und endet mit `" + SectionEnd + "`.\n",
		"indented": "Beispiel:\n\n    " + SectionBegin + "\n    BEISPIEL\n    " + SectionEnd + "\n",
	} {
		out, changed, err := WithSection(body, "### Lastenheft\n\nv1")
		if err != nil || !changed || !strings.HasPrefix(out, body) {
			t.Errorf("%s: the author's text must stay: %q %v %v", name, out, changed, err)
			continue
		}
		if n := len(markerAt(out, SectionBegin)); n != 1 {
			t.Errorf("%s: %d real sections", name, n)
		}
		// Ein zweiter Lauf ersetzt den echten Abschnitt und lässt das Beispiel stehen.
		next, changed, err := WithSection(out, "### Lastenheft\n\nv2")
		if err != nil || !changed || !strings.Contains(next, "BEISPIEL") && name != "inline" || strings.Contains(next, "v1") {
			t.Errorf("%s: second run: %q %v %v", name, next, changed, err)
		}
		if strings.Count(next, "v2") != 1 {
			t.Errorf("%s: section written %d times", name, strings.Count(next, "v2"))
		}
	}
	// Ein offener Zaun bis zum Ende würde den Abschnitt selbst verschlucken.
	open := "```\nnie geschlossen\n"
	if out, changed, err := WithSection(open, "x"); !errors.Is(err, ErrSectionBroken) || changed || out != open {
		t.Errorf("open fence: %q %v %v", out, changed, err)
	}
}

// REQ-877: GitHub answers the PATCH with the whole pull request. A written section is a
// success, and the next call with the same section writes nothing.
func TestSetPullSectionWritesOnceAndReportsSuccess(t *testing.T) {
	f := newFakeApp(t)
	text, patches := "My text.\n", 0
	mux := f.srv.Config.Handler.(*http.ServeMux)
	answer := func(w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(map[string]any{"number": 3, "state": "open", "body": text})
	}
	mux.HandleFunc("GET /repos/{o}/{r}/pulls/{n}", func(w http.ResponseWriter, _ *http.Request) { answer(w) })
	mux.HandleFunc("PATCH /repos/{o}/{r}/pulls/{n}", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Body string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		text = in.Body
		patches++
		answer(w)
	})
	for i, want := range []bool{true, false} {
		wrote, err := f.app().SetPullSection(context.Background(), 5, "github.com/a/b", 3, "3 of 8")
		if err != nil || wrote != want {
			t.Fatalf("call %d: wrote=%v err=%v, want %v and no error", i+1, wrote, err, want)
		}
	}
	if patches != 1 || !strings.HasPrefix(text, "My text.\n") || !strings.Contains(text, SectionBegin+"\n3 of 8\n"+SectionEnd) {
		t.Errorf("%d writes, text %q", patches, text)
	}
}
