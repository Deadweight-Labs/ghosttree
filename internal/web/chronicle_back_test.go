package web

import "testing"

// The return address of the chronicle forms is a path of the interface and nothing else.
func TestUIBackOnlyReturnsAPathOfTheInterface(t *testing.T) {
	for _, bad := range []string{"//evil.com", "/ui/../..//evil.com", `/\evil.com`, `/ui/\evil.com`, "https://evil.com/ui/",
		"/ui//evil.com", "/ui/x\r\nSet-Cookie: a=b", "/ui/\x1b[0m", "/ui/‮x", "evil.com", "/join/pair", "/", "/uix", "/ui/language", "/ui/a/../../b"} {
		if got := uiBack(bad); got != "" {
			t.Errorf("uiBack(%q) = %q", bad, got)
		}
		if got := backOr(bad, "/ui/home"); got != "/ui/home" {
			t.Errorf("backOr(%q) = %q", bad, got)
		}
	}
	if got := uiBack("/ui/x?y=1#z"); got != "/ui/x?y=1#z" {
		t.Errorf("a valid address came back as %q", got)
	}
}
