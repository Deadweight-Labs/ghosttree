package web

import (
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-844 AC-2: with every section there is, no two entries and no group and entry carry the same
// name, in either language (before, three entries were called "KI-Anbindungen").
func TestEverySettingsEntryHasANameOfItsOwn(t *testing.T) {
	v := orgsView{Owner: true, ModelsOwner: true, Retention: 30, AI: &aiView{}, AIServer: &aiServerView{}, GardenSet: &gardenSettingsView{},
		Garden: &gardenAdminView{}, Transcripts: &transcriptsAdminView{}, Explain: &explainAdminView{}, Assign: []store.Org{{}},
		GuestLinks: true, InviteProjects: []string{"github.com/x/y"}}
	groups := v.Nav(true)
	if len(groups) != 4 {
		t.Fatalf("with everything there are 4 groups, not %d", len(groups))
	}
	for _, l := range []lang{langEN, langDE} {
		names := map[string]string{}
		note := func(key string) {
			name := strings.ToLower(l.msg(key))
			if other, ok := names[name]; ok {
				t.Errorf("%v: %q is the name of %s and %s", l, name, other, key)
			}
			names[name] = key
		}
		ids := map[string]bool{}
		for _, g := range groups {
			note(g.Key)
			for _, it := range g.Items {
				note(it.Key)
				if ids[it.ID] {
					t.Errorf("the section %q is listed twice", it.ID)
				}
				ids[it.ID] = true
			}
		}
	}
}
