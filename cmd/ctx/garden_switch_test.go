package main

import (
	"errors"
	"strings"
	"testing"
)

type fakeEnabled struct {
	on  bool
	err error
}

func (f fakeEnabled) GardenEnabled(string) (bool, error) { return f.on, f.err }

// REQ-837: a run started without run-due warns on stderr when the gardener's
// switch is off for the project, and says nothing when it is on or when the
// server cannot be asked (an older server).
func TestGardenWarnsWhenTheSwitchIsOff(t *testing.T) {
	var out strings.Builder
	if !warnGardenSwitchOff(&out, fakeEnabled{on: false}, "github.com/x/y") {
		t.Fatal("no warning for a switch that is off")
	}
	for _, want := range []string{"warning:", "github.com/x/y", "run-due", "--force"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the warning lacks %q: %s", want, out.String())
		}
	}
	out.Reset()
	if warnGardenSwitchOff(&out, fakeEnabled{on: true}, "github.com/x/y") || out.Len() != 0 {
		t.Fatalf("a switch that is on warns: %q", out.String())
	}
	if warnGardenSwitchOff(&out, fakeEnabled{err: errors.New("404")}, "github.com/x/y") || out.Len() != 0 {
		t.Fatalf("an unanswered question warns: %q", out.String())
	}
}
