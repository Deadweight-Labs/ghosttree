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
