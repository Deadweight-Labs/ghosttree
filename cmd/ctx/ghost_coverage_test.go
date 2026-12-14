package main

import (
	"bytes"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/config"
	"github.com/Deadweight-Labs/ghosttree/internal/ghost"
	"github.com/Deadweight-Labs/ghosttree/internal/server"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// REQ-433 AC-6: ctx ghost status shows the shares and the lists per state, and
// the exemptions, against a real server.
func TestGhostStatusAndExemptWorkEndToEnd(t *testing.T) {
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	token, _ := st.AddPerson("alice")
	srv := httptest.NewServer(server.New(st))
	t.Cleanup(srv.Close)

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	dir := filepath.Join(home, ".config", "ghosttree")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"server_url":"` + srv.URL + `","token":"` + token + `","machine":"box"}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	repo := newRepo(t) // internal/store/knowledge.go and store.go, committed
	for rel, text := range map[string]string{"go.sum": "x\n", "notes/todo.txt": "todo\n"} {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "more"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	makeDefaultBranch(t, repo)
	t.Chdir(repo)

	run := func(args ...string) (int, string) {
		var out bytes.Buffer
		code := cmdGhost(args, &out)
		return code, out.String()
	}

	// Before any file list: no numbers, and the way to get them.
	if code, out := run("status"); code != 0 || !strings.Contains(out, "ghost status --report") {
		t.Fatalf("status without a file list = %d %q", code, out)
	}

	// One file described, one exempt by the starting list (go.sum), three open.
	c := client.New(config.Config{ServerURL: srv.URL, Token: token})
	_, blob, _, err := ghost.HashFile(filepath.Join(repo, "internal", "store", "store.go"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.PutGhost(store.GhostFile{Project: "github.com/test/repo", Path: "internal/store/store.go", Kind: "file",
		Description: "the store of everything, with enough words to count", GitBlob: blob}); err != nil {
		t.Fatal(err)
	}
	code, out := run("status", "--report")
	if code != 0 {
		t.Fatalf("status --report = %d %q", code, out)
	}
	for _, want := range []string{"2 von 4 Dateien erledigt (50 %)", "beschrieben          1", "ausgenommen, dauerhaft 1", "fehlt                2", "internal/"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	_, list := run("status", "--state", "missing")
	if !strings.Contains(list, "notes/todo.txt") || !strings.Contains(list, "internal/store/knowledge.go") || strings.Contains(list, "go.sum") {
		t.Errorf("list of missing files:\n%s", list)
	}

	// A temporary exemption for one file, then the same file changes markedly.
	if code, out := run("exempt", "notes/todo.txt", "--reason", "scratch notes", "--temporary"); code != 0 {
		t.Fatalf("exempt = %d %q", code, out)
	}
	if code, out := run("exempt", "internal/store/knowledge.go"); code == 0 {
		t.Fatalf("an exemption without a reason was accepted: %q", out)
	}
	_, after := run("status", "--report")
	if !strings.Contains(after, "ausgenommen, temporär  1") || !strings.Contains(after, "fehlt                1") {
		t.Errorf("after exempting:\n%s", after)
	}
	if err := os.WriteFile(filepath.Join(repo, "notes", "todo.txt"), []byte("one\ntwo\nthree\nfour\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "add", ".").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, ended := run("status", "--report")
	if !strings.Contains(ended, "davon 1 mit abgelaufener Ausnahme") || !strings.Contains(ended, "notes/todo.txt  — scratch notes (Datei deutlich geändert)") {
		t.Errorf("an ended exemption must show with its old reason:\n%s", ended)
	}

	_, all := run("exemptions")
	if !strings.Contains(all, "scratch notes") || !strings.Contains(all, "lockfile") {
		t.Errorf("exemptions:\n%s", all)
	}
}
