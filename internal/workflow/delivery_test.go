package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/feature"
	"github.com/Deadweight-Labs/ghosttree/internal/idea"
	"github.com/Deadweight-Labs/ghosttree/internal/scope"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// A workflow hands texts to a model: it gets none of an account that may no longer
// write in the project.
func TestWorkflowsReadOnlyWhatMayBeDelivered(t *testing.T) {
	st, _ := gcStore(t)
	st.SetAccessMode(store.AccessMode{Enforce: true})
	run := store.WorkflowRun{Project: project}
	texts := func() string {
		pa := st.Access(store.Principal{ID: "person:1", Label: "robin"})
		a := &assembler{st: st, run: run, pa: pa}
		out, err := toolFileDescribe(context.Background(), &Toolbox{asm: a}, toolArgs{Path: "a.go"})
		if err != nil {
			t.Fatal(err)
		}
		out += a.relatedFeatures(idea.Idea{Project: project, Title: "Fernglas"})
		ks, err := st.KnowledgeForProject(project)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range ks {
			if a.membersReadKnowledge(k) {
				out += k.Title
			}
		}
		return out
	}
	name := "Fernglas feature"
	if _, err := st.PutGhostFile(store.GhostFile{Project: project, Path: "a.go", Kind: "file", Description: "Fernglas description", Person: "gardener"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertKnowledge(store.Knowledge{Type: "note", Title: "Fernglas entry", Body: "b", Confidence: "trusted", Status: "active", Person: "gardener", AuthorID: 3, Scope: scope.Axes{Project: project}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetProjectRole("person:1", project, "person:3", store.RoleMember, false, store.RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Access(store.Principal{ID: "person:3", Label: "gardener"}).CreateFeature(store.CreateFeatureInput{Project: project,
		Content: feature.Patch{Name: &name, Summary: &name}, Actor: feature.Actor{AccountID: 3, Person: "gardener"}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Fernglas description", "Fernglas feature", "Fernglas entry"} {
		if got := texts(); !strings.Contains(got, want) {
			t.Errorf("%q is missing for a member: %s", want, got)
		}
	}
	if err := st.SetProjectRole("person:1", project, "person:3", store.RoleGuest, false, store.RoleViaAPI); err != nil {
		t.Fatal(err)
	}
	if got := texts(); strings.Contains(got, "Fernglas") {
		t.Errorf("a guest's text went into a workflow: %s", got)
	}
}
