package links

import (
	"strings"
	"testing"
)

func TestProjectPathAndItsWayBack(t *testing.T) {
	for remote, want := range map[string]string{
		"git@github.com:Acme/Shop.git":      "acme/shop",
		"https://gitlab.example.com/a/b":    "gitlab.example.com/a/b",
		"github.com/acme/.github":           "acme/.github",
		"github.com/~/ai~1~1opt~1assistant": "github.com/~/ai~1~1opt~1assistant",
		"github.com/-/acme":                 "github.com/-/acme",
		"acme/infra":                        "-/acme/infra",
		"ai:/opt/assistant":                 "~/ai~1~1opt~1assistant",
		"ai/opt/assistant":                  "~/ai~1opt~1assistant",
		"box:~/work":                        "~/box~1~0~1work",
		"gitlab.example.com/group/sub/repo": "~/gitlab.example.com~1group~1sub~1repo",
		"acme/infra.local":                  "~/acme~1infra.local",
	} {
		got := ProjectPath(remote)
		if got != want {
			t.Errorf("ProjectPath(%q) = %q, want %q", remote, got, want)
		}
		id := New(srv, remote).remote
		if back := ProjectOfPath(got); back != id || id == "" {
			t.Errorf("%q leads back to %q, want %q", got, back, id)
		}
		// With a page behind it the project is still the same one.
		if back, rest, ok := ParseProjectPath(strings.Split(got+"/tasks/7", "/")); !ok || back != id || strings.Join(rest, "/") != "tasks/7" {
			t.Errorf("%q/tasks/7 reads as %q %v %v", got, back, rest, ok)
		}
	}
	for _, none := range []string{"", "word", "/home/me/repo", "file:"} {
		if got := ProjectPath(none); got != "" {
			t.Errorf("ProjectPath(%q) = %q, want none", none, got)
		}
	}
}

// REQ-817: a task of a project without a host gets the address of its page, not the
// one of the project the builder was made for.
func TestObjectsOfAProjectWithoutAHostAreLinkedInIt(t *testing.T) {
	b := New(srv, project)
	if got := b.WithProject("acme/infra").Task(209); got != srv+"/ui/-/acme/infra/tasks/209" {
		t.Errorf("task: %q", got)
	}
	if got := b.WithProject("ai//opt/assistant").Knowledge(5); got != srv+"/ui/~/ai~1~1opt~1assistant/knowledge/5" {
		t.Errorf("knowledge: %q", got)
	}
	if got := New(srv, "").Task(209); got != srv+"/ui/t/209" {
		t.Errorf("task without a project: %q", got)
	}
}
