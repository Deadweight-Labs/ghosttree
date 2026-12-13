package main

import "testing"

func TestReviewBaseURLDefaultsToTheServerURL(t *testing.T) {
	for _, c := range []struct{ check, public, want string }{
		{"", "https://gt.example", "https://gt.example"},
		{"https://checks.example", "https://gt.example", "https://checks.example"},
		{"", "", ""},
	} {
		if got := reviewBaseURL(serveConfig{CheckPublicURL: c.check, PublicURL: c.public}); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}
