package workflow

import (
	"embed"
	"slices"
	"strings"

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
var TemplateNames = []string{"wissen-nach-merge", "wuensche-im-pr", "idee-abgleich", "kriterien-aus-diskussion"}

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
// the development branch first (KN-5614).
func BranchesFor(def string, known []string) []string {
	out := []string{def}
	for _, dev := range []string{"dev", "develop", "development"} {
		if dev != def && slices.Contains(known, dev) {
			return append(out, dev)
		}
	}
	return out
}

// WithBranches puts a branches line under the "on: pr.merged" line of a
// template text that has none. Other events and texts that name branches stay
// as they are.
func WithBranches(text string, branches []string) string {
	if len(branches) == 0 {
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
	line := KeyBranches + ": [" + strings.Join(branches, ", ") + "]"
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
