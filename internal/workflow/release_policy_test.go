package workflow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// The policy table is only worth reading if it is true. Every kind has exactly
// one row, and each row says what the gate really does.
func TestThePolicyHasOneRowPerKindAndItIsTrue(t *testing.T) {
	seen := map[string]bool{}
	for _, row := range ReleasePolicy {
		if seen[row.Kind] {
			t.Errorf("two rows for %s", row.Kind)
		}
		seen[row.Kind] = true
		if row.Release != ReleaseNever && row.Evidence == "" {
			t.Errorf("%s applies by itself and names no evidence", row.Kind)
		}
		if row.Release == ReleaseNever && (row.Evidence != "" || row.Back != "") {
			t.Errorf("%s never applies by itself and still names evidence or a way back", row.Kind)
		}
		if row.Release != ReleaseNever && row.Back == "" {
			t.Errorf("%s applies by itself and has no way back", row.Kind)
		}
	}
	for _, kind := range ResultKinds {
		if _, ok := ReleaseOf(kind); !ok {
			t.Errorf("kind %s has no row in the release policy", kind)
		}
	}

	trusted := "Anmeldung per Link mit Ablaufzeit, geschrieben von einem Mitglied"
	g := Gate{Trusted: trusted}
	for _, row := range ReleasePolicy {
		if row.Release == ReleaseRule {
			continue
		}
		offered := slices.Contains(store.WorkflowAutoKinds, row.Kind)
		// A hint always applies; a policy may still name it.
		if offered != (row.Release == ReleaseOptIn) && row.Kind != ResultHint {
			t.Errorf("%s: policy says %s, the owner's switch is offered = %v", row.Kind, row.Release, offered)
		}
		g.Policy = store.WorkflowPolicy{AutoKinds: []string{row.Kind}}
		r := Result{Kind: row.Kind, Evidence: []string{"Anmeldung per Link mit Ablaufzeit"}}
		switch row.Release {
		case ReleaseOptIn:
			if !g.autoApplies(r) || g.foreignMark(r) != "" {
				t.Errorf("%s: policy says the owner's switch applies it, the gate does not", row.Kind)
			}
			g.Trusted = "text of somebody who is no member"
			if !g.autoApplies(r) || (row.Kind != ResultKnowledge && g.foreignMark(r) != store.ResultForeignEvidence) {
				t.Errorf("%s: a quote that is not in text of a member applies, with a mark", row.Kind)
			}
			g.Trusted = trusted
			g.Policy = store.WorkflowPolicy{}
			if g.autoApplies(r) {
				t.Errorf("%s: applied by itself without the owner's switch", row.Kind)
			}
		case ReleaseNever:
			// The owner's switch cannot name the kind (SetWorkflowPolicy refuses it),
			// so the policy that can exist is every offered kind.
			g.Policy = store.WorkflowPolicy{AutoKinds: store.WorkflowAutoKinds}
			if g.autoApplies(r) {
				t.Errorf("%s: the policy says never, the gate applies it", row.Kind)
			}
		case ReleaseAlways:
			if !g.autoApplies(r) {
				t.Errorf("%s: the policy says always, the gate does not apply it", row.Kind)
			}
		}
	}
}

// Nothing from a private session applies by itself, whatever the row says.
func TestNothingFromAPrivateSessionAppliesByItself(t *testing.T) {
	g := Gate{Trusted: "Anmeldung per Link mit Ablaufzeit", Owners: map[string]int64{"s1": 7}, Policy: store.WorkflowPolicy{AutoKinds: store.WorkflowAutoKinds}}
	for _, kind := range store.WorkflowAutoKinds {
		if kind == ResultFollowUp {
			// Text the server built itself, from the ledger: it names no session.
			continue
		}
		if kind == ResultHint {
			// It goes to the owner of the session alone (TestAHintFromAPrivateSessionReachesItsOwnerAlone).
			continue
		}
		if g.autoApplies(Result{Kind: kind, Evidence: []string{"Anmeldung per Link mit Ablaufzeit"}}) {
			t.Errorf("%s from a private session applied by itself", kind)
		}
	}
}

// The block runs the rule of the store and writes numbers and one note, no text
// of a model; a dry run changes nothing.
func TestTheReleaseBlockReleasesAndReportsByNumbers(t *testing.T) {
	st := engineStore(t)
	if _, ok := TemplateByName("wissens-freigabe"); !ok {
		t.Fatal("no template for the knowledge release")
	}
	spec, ok := DefaultCatalog().Lookup(KnowledgeReleaseName + "@v1")
	if !ok || spec.Model {
		t.Fatalf("spec = %+v, want a block without a model", spec)
	}
	out, err := KnowledgeRelease.Run(context.Background(), Input{Store: st, Run: store.WorkflowRun{Project: project, Workflow: "wissens-freigabe", DryRun: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.Result, "dry run: 0 looked at, 0 released") {
		t.Fatalf("result = %q", out.Result)
	}
	if line := releaseLine(store.ReleaseTally{Held: map[string]int{"few_session": 3}}); !strings.Contains(line, "3 held back") || !strings.Contains(line, "(held: few_session 3)") {
		t.Fatalf("line = %q", line)
	}
}

// SHOULD 5: only what the owner switched on changes anything; without the
// switch the block reports what it would have done and writes nothing.
func TestTheReleaseBlockChangesNothingWithoutTheOwnersSwitch(t *testing.T) {
	st := engineStore(t)
	run := store.WorkflowRun{Project: project, Workflow: "wissens-freigabe"}
	out, err := KnowledgeRelease.Run(context.Background(), Input{Store: st, Run: run})
	if err != nil || !strings.HasPrefix(out.Result, "not switched on, nothing changed") {
		t.Fatalf("result = %q err = %v", out.Result, err)
	}
	p, _ := st.ProjectByRemote(project)
	if err := st.SetWorkflowPolicy("person:1", p.OrgID, store.WorkflowPolicy{ReleaseKnowledge: true}); err != nil {
		t.Fatal(err)
	}
	out, err = KnowledgeRelease.Run(context.Background(), Input{Store: st, Run: run})
	if err != nil || !strings.HasPrefix(out.Result, "0 looked at") {
		t.Fatalf("result = %q err = %v", out.Result, err)
	}
}

// The table says what the rule does, by its own numbers.
func TestThePolicyRowOfDistilledKnowledgeMirrorsTheRule(t *testing.T) {
	row, ok := ReleaseOf("distilled_knowledge")
	if !ok {
		t.Fatal("no row")
	}
	r := store.DistilledKnowledgeRule
	for _, want := range []string{
		fmt.Sprintf("%d sessions of %d different accounts", r.MinSessions, r.MinAccounts),
		fmt.Sprintf("at least %d characters", r.MinQuoteRunes),
		fmt.Sprintf("at least %d words", r.MinSupport),
		fmt.Sprintf("at most %d per run and %d per day", r.MaxPerRun, r.MaxPerDay),
		"switched it on",
	} {
		if !strings.Contains(row.Evidence, want) {
			t.Errorf("the row lacks %q:\n%s", want, row.Evidence)
		}
	}
	if r.MinAccounts < 2 {
		t.Errorf("MinAccounts = %d: one account cannot corroborate itself", r.MinAccounts)
	}
}
