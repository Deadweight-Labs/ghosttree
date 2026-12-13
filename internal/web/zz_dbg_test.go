package web

import (
	"os"
	"testing"
)

func TestZZDebug(t *testing.T) {
	e := ovEnv(t)
	fillVisible(t, e.St)
	for _, a := range []string{"person:1", "person:2"} {
		e.St.SetAccountLanguage(a, "de")
	}
	for i, p := range residuePages {
		os.WriteFile("/tmp/gt-req844/page-"+string(rune('a'+i))+".html", []byte(pageIn(t, e, e.Owner, p.path)), 0644)
	}
}
