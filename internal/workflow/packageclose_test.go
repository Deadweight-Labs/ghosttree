package workflow

import (
	"strings"
	"testing"
)

// REQ-834: a proof names a commit of the change or a file of it, nothing else.
func TestProofOfNamesOnlyWhatTheChangeShows(t *testing.T) {
	sha := strings.Repeat("ab", 20)
	shas, paths := []string{sha}, []string{"internal/workflow/packageclose.go"}
	for ref, want := range map[string]string{
		sha[:7]:                             "commit:" + sha[:12],
		strings.ToUpper(sha[:9]):            "commit:" + sha[:12],
		"packageclose.go":                   "file:internal/workflow/packageclose.go",
		"internal/workflow/packageclose.go": "file:internal/workflow/packageclose.go",
		"see commit " + sha[:8] + " for it": "commit:" + sha[:12],
		"deadbeef":                          "",
		"abab":                              "",
		"internal/web/not-in-the-change.go": "",
		"packageclose":                      "",
		"":                                  "",
	} {
		if got := proofOf(ref, shas, paths); got != want {
			t.Errorf("proofOf(%q) = %q, want %q", ref, got, want)
		}
	}
	if kind, ref := splitProof("commit:abc"); kind != "commit" || ref != "abc" {
		t.Errorf("splitProof: %q %q", kind, ref)
	}
	for _, bad := range []string{"", "commit:", "url:https://x", "abc"} {
		if kind, _ := splitProof(bad); kind != "" {
			t.Errorf("splitProof(%q) accepted", bad)
		}
	}
}

// The follow-up carries exactly the criteria that stayed open, its evidence is
// the lines of the package input (which the block builds), and it names every
// issue the rest comes from once.
func TestFollowUpCarriesExactlyTheOpenCriteria(t *testing.T) {
	pk := &ClosePackage{ID: 7, PR: 51}
	a := CloseMember{RequestID: 3, Title: "Merge-Abschluss", Role: "pflicht"}
	b := CloseMember{RequestID: 4, Title: "Board", Role: "pflicht"}
	open := []closeOpen{
		{a, CloseCriterion{Number: 2, Text: "Ohne Beleg nie erfüllt", State: "open"}},
		{a, CloseCriterion{Number: 3, Text: "Probelauf auf prod", State: "open"}},
		{b, CloseCriterion{Number: 1, Text: "Board zeigt den Stand", State: "open"}},
	}
	r := followUpOf(pk, open)
	if r.Kind != ResultFollowUp || r.PackageID != 7 || r.PR != 51 || len(r.Criteria) != 3 || len(r.Origins) != 2 || r.Origins[0] != 3 || r.Origins[1] != 4 {
		t.Fatalf("follow-up: %+v", r)
	}
	if !strings.Contains(r.Title, "PR #51") || !strings.Contains(r.Title, "+1 weitere") || strings.Contains(r.Body, "Grund") {
		t.Errorf("title and body: %q %q", r.Title, r.Body)
	}
	if r.Evidence[0] != "AC-3.2 [open] Ohne Beleg nie erfüllt" || len(r.Evidence) != 3 {
		t.Errorf("evidence: %q", r.Evidence)
	}
	if !strings.Contains(pk.withMembers(a, b).Text(), "  "+r.Evidence[0]) {
		t.Error("the evidence is not a line of the package input")
	}
}

func (p *ClosePackage) withMembers(m ...CloseMember) *ClosePackage {
	p.Members = m
	a, b := &p.Members[0], &p.Members[1]
	a.Criteria = []CloseCriterion{{Number: 2, Text: "Ohne Beleg nie erfüllt", State: "open"}}
	b.Criteria = []CloseCriterion{{Number: 1, Text: "Board zeigt den Stand", State: "open"}}
	return p
}

// What the package could not show is named in the follow-up by its number only.
func TestFollowUpNamesWhatWasNotChecked(t *testing.T) {
	pk := &ClosePackage{ID: 7, PR: 5, Hidden: 1, Truncated: 2}
	m := CloseMember{RequestID: 3, Title: "T", Role: "pflicht"}
	r := followUpOf(pk, []closeOpen{{m, CloseCriterion{Number: 1, Text: "Ein offenes Pflichtkriterium", State: "open"}}})
	if !strings.Contains(r.Body, "Hinweis: 3 Issues oder Kriterien des Pakets konnten nicht geprüft werden.") {
		t.Errorf("body: %q", r.Body)
	}
}
