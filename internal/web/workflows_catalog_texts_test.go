package web

import (
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/workflow"
)

// Every input, block and result kind of the catalogue has a text in both
// languages; without one the editor showed the raw name (chronicle.context).
func TestWorkflowCatalogueHasTextsInBothLanguages(t *testing.T) {
	has := func(kind, name, key string) {
		t.Helper()
		if key == "" {
			t.Errorf("%s %q has no text key", kind, name)
			return
		}
		if messages[key] == "" || messagesDE[key] == "" {
			t.Errorf("%s %q: key %q is missing in en or de", kind, name, key)
		}
	}
	for _, in := range workflow.Inputs {
		has("input", in.Name, wfInputKeys[in.Name])
	}
	cat := workflow.DefaultCatalog()
	for _, n := range cat.Names() {
		if cat[n].External {
			continue
		}
		has("block", n, wfBlockKeys[n])
	}
	for _, k := range workflow.ResultKinds {
		has("result kind", k, wfKindKeys[k])
	}
}
