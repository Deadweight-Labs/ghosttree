package workflow

import (
	"embed"
	"slices"
	"strings"
	"unicode"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// Templates are the workflows a person creates with one click in the tab
// Workflows (REQ-696): Robin's four examples with the alias "mittel" and a
// small budget. A template is the text of a first version; after that the
// workflow is edited like any other.

//go:embed templates/*.md
var templateFiles embed.FS

// Template is one template: its name (also the name of the workflow it
// creates) and its text.
type Template struct {
	Name, Text string
}

// TemplateNames lists the templates in the order the tab offers them.
var TemplateNames = []string{"wissen-nach-merge", "wuensche-im-pr", "idee-abgleich", "kriterien-aus-diskussion", "merge-abschluss", "branch-wissen-nach-merge", "repo-chronik", "pr-review", "pr-review-opened", "vorschlags-stau", "wunsch-checkin", "wunsch-taeglich"}

// TemplateByName finds a template.
func TemplateByName(name string) (Template, bool) {
	for _, n := range TemplateNames {
		if n == name {
			raw, err := templateFiles.ReadFile("templates/" + n + ".md")
			if err != nil {
				return Template{}, false
			}
			return Template{Name: n, Text: strings.ReplaceAll(string(raw), "\r\n", "\n")}, true
		}
	}
	return Template{}, false
}

// BranchesFor are the branches a template for pr.merged proposes: the default
// branch and, when the repository has one, the development branch. A trigger
// without branches fires only on the default branch, and merges often go to
// the development branch first (KN-5614). Without a known default branch it
// proposes none: guessing "main" would silently exclude the real one.
func BranchesFor(def string, known []string) []string {
	if def == "" {
		return nil
	}
	out := []string{def}
	for _, dev := range []string{"dev", "develop", "development"} {
		if dev != def && slices.Contains(known, dev) {
			return append(out, dev)
		}
	}
	return out
}

// branchItem writes one branch as an item of an inline list: plain when it is
// plain, in quotes when a character would otherwise be read as syntax. A name
// the inline list cannot carry (a comma, a control character, both kinds of
// quote) comes back false and is left out.
func branchItem(b string) (string, bool) {
	if b == "" || !validBranchPattern(b) || strings.ContainsAny(b, ",\n\r\t") || strings.ContainsFunc(b, unicode.IsControl) {
		return "", false
	}
	plain := true
	for _, r := range b {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._/-", r)) {
			plain = false
			break
		}
	}
	switch {
	case plain && !strings.HasPrefix(b, "-"):
		return b, true
	case !strings.Contains(b, `"`):
		return `"` + b + `"`, true
	case !strings.Contains(b, "'"):
		return "'" + b + "'", true
	}
	return "", false
}

// WithBranches puts a branches line under the "on: pr.merged" line of a
// template text that has none. Other events and texts that name branches stay
// as they are.
func WithBranches(text string, branches []string) string {
	var items []string
	for _, b := range branches {
		if it, ok := branchItem(b); ok {
			items = append(items, it)
		}
	}
	if len(items) == 0 {
		return text
	}
	lines := strings.Split(text, "\n")
	at := -1
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, KeyBranches+":"):
			return text
		case strings.TrimSpace(l) == "on: "+store.EventPRMerged:
			at = i
		}
	}
	if at < 0 {
		return text
	}
	line := KeyBranches + ": [" + strings.Join(items, ", ") + "]"
	return strings.Join(slices.Concat(lines[:at+1], []string{line}, lines[at+1:]), "\n")
}

// Templates lists all templates.
func Templates() []Template {
	out := make([]Template, 0, len(TemplateNames))
	for _, n := range TemplateNames {
		if t, ok := TemplateByName(n); ok {
			out = append(out, t)
		}
	}
	return out
}

func init() {
	// The workflows between the merges (REQ-848), added behind the others.
	TemplateNames = append(TemplateNames, "festhaenger-waechter", "uebergabe-bei-session-ende", "aufraeumer", "wiedervorlage")
}
