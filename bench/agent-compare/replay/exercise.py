"""Selbst erzeugtes Übungsrepo für Probeläufe der echten Arme (B4) und ein kleiner Bewerter dafür.

`make_exercise(dest)` baut ein winziges Go-Modul mit drei gemergten PRs (`--no-ff`), einen Spiegel (`mirror.git`) und
`tasks.jsonl`. Es enthält nichts aus einem privaten Repo. Der Bewerter `ExerciseGrader` ist nur für dieses Repo und für Tests
gedacht: er legt die Testdateien des echten PRs in eine Kopie von `base` plus Patch und führt `go test ./...` in einer Sandbox
ohne Netz aus. Die Bewertung der Zielrepos (Fail-to-Pass, Regression) gehört zu B3 und läuft dort."""
from __future__ import annotations

import json
import os
import subprocess
import tempfile
from pathlib import Path

from ._harness import GIT, IsolationError, rm_tree, sbx
from .gitstate import oracle_files, prepare_clone
from .interfaces import InfraError
from .patchfilter import patch_paths, strip_paths
from .schema import FAILED, SOLVED

REPO = "example/tally"
GIT_ENV = {"PATH": "/usr/local/bin:/usr/bin:/bin", "HOME": "/nonexistent", "GIT_CONFIG_GLOBAL": "/dev/null",
           "GIT_CONFIG_NOSYSTEM": "1", "GIT_AUTHOR_NAME": "Dev", "GIT_AUTHOR_EMAIL": "dev@example.invalid",
           "GIT_COMMITTER_NAME": "Dev", "GIT_COMMITTER_EMAIL": "dev@example.invalid"}

BASE_FILES = {
    "go.mod": "module example.com/tally\n\ngo 1.22\n",
    "README.md": "# tally\n\nZählt Wörter. Wörter werden beim Zählen klein geschrieben und von Leerraum befreit; leere Wörter zählen nicht.\n",
    "tally.go": '''package tally

import "strings"

// Counter zählt, wie oft ein Wort vorkam.
type Counter struct{ counts map[string]int }

// New liefert einen leeren Zähler.
func New() *Counter { return &Counter{counts: map[string]int{}} }

func normalize(word string) string { return strings.ToLower(strings.TrimSpace(word)) }

// Add zählt ein Vorkommen von word. Leere Wörter zählen nicht.
func (c *Counter) Add(word string) {
	w := normalize(word)
	if w == "" {
		return
	}
	c.counts[w]++
}

// Count liefert, wie oft word vorkam.
func (c *Counter) Count(word string) int { return c.counts[normalize(word)] }
''',
    "tally_test.go": '''package tally

import "testing"

func TestAddCount(t *testing.T) {
	c := New()
	c.Add(" Go ")
	c.Add("go")
	c.Add("")
	if got := c.Count("GO"); got != 2 {
		t.Fatalf("Count = %d, want 2", got)
	}
}
''',
}

# (Zweig, Dateien des echten PRs, Auftrag, Vertrag)
PRS = [
    ("top", {
        "top.go": '''package tally

import "sort"

// Entry ist ein Wort mit seiner Anzahl.
type Entry struct {
	Word  string
	Count int
}

// Top liefert die n häufigsten Wörter, absteigend nach Anzahl, bei Gleichstand aufsteigend nach Wort.
func (c *Counter) Top(n int) []Entry {
	out := make([]Entry, 0, len(c.counts))
	for w, k := range c.counts {
		out = append(out, Entry{w, k})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Word < out[j].Word
	})
	if n < len(out) {
		out = out[:n]
	}
	return out
}
''',
        "top_test.go": '''package tally

import "testing"

func TestTop(t *testing.T) {
	c := New()
	for _, w := range []string{"b", "a", "b", "c", "c", "d"} {
		c.Add(w)
	}
	got := c.Top(2)
	if len(got) != 2 || got[0] != (Entry{"b", 2}) || got[1] != (Entry{"c", 2}) {
		t.Fatalf("Top(2) = %v", got)
	}
	if len(c.Top(10)) != 4 {
		t.Fatalf("Top(10) liefert nicht alle Wörter")
	}
}
''',
    }, "Das Paket tally soll die häufigsten Wörter liefern können. Setze das um und schreibe Tests; `go test ./...` muss grün sein.",
     "type Entry struct { Word string; Count int }\nfunc (c *Counter) Top(n int) []Entry   // absteigend nach Anzahl, bei Gleichstand aufsteigend nach Wort; höchstens n Einträge"),
    ("merge", {
        "merge.go": '''package tally

// Merge zählt alle Vorkommen aus other zu c dazu. other bleibt unverändert; ein nil-Zähler ist erlaubt und ändert nichts.
func (c *Counter) Merge(other *Counter) {
	if other == nil {
		return
	}
	for w, k := range other.counts {
		c.counts[w] += k
	}
}
''',
        "merge_test.go": '''package tally

import "testing"

func TestMerge(t *testing.T) {
	a, b := New(), New()
	a.Add("x")
	b.Add("x")
	b.Add("y")
	a.Merge(b)
	a.Merge(nil)
	if a.Count("x") != 2 || a.Count("y") != 1 || b.Count("x") != 1 {
		t.Fatalf("Merge falsch: x=%d y=%d b.x=%d", a.Count("x"), a.Count("y"), b.Count("x"))
	}
}
''',
    }, "Zwei Zähler sollen sich zusammenführen lassen. Setze das um und schreibe Tests; `go test ./...` muss grün sein.",
     "func (c *Counter) Merge(other *Counter)   // addiert die Anzahlen aus other; other bleibt unverändert; nil ist erlaubt"),
    ("total", {
        "total.go": '''package tally

// Total liefert die Summe aller Anzahlen.
func (c *Counter) Total() int {
	n := 0
	for _, k := range c.counts {
		n += k
	}
	return n
}

// Distinct liefert die Anzahl verschiedener Wörter.
func (c *Counter) Distinct() int { return len(c.counts) }
''',
        "total_test.go": '''package tally

import "testing"

func TestTotalDistinct(t *testing.T) {
	c := New()
	for _, w := range []string{"a", "A", "b", " "} {
		c.Add(w)
	}
	if c.Total() != 3 || c.Distinct() != 2 {
		t.Fatalf("Total=%d Distinct=%d", c.Total(), c.Distinct())
	}
}
''',
    }, "Der Zähler soll Gesamtzahl und Zahl verschiedener Wörter nennen können. Setze das um und schreibe Tests; `go test ./...` muss grün sein.",
     "func (c *Counter) Total() int      // Summe aller Anzahlen\nfunc (c *Counter) Distinct() int   // Anzahl verschiedener Wörter"),
]


def _git(cwd, *args):
    r = subprocess.run(["git", *args], cwd=cwd, env=GIT_ENV, capture_output=True, text=True, stdin=subprocess.DEVNULL)
    if r.returncode != 0:
        raise RuntimeError(f"git {' '.join(args)}: {r.stdout}{r.stderr}")
    return r.stdout.strip()


def make_exercise(dest):
    """Legt unter dest `src/`, `mirror.git` und `tasks.jsonl` an. Liefert (Spiegel, tasks.jsonl)."""
    dest = Path(dest)
    src = dest / "src"
    src.mkdir(parents=True)
    _git(src, "init", "-q", "-b", "main")
    for name, text in BASE_FILES.items():
        (src / name).write_text(text)
    _git(src, "add", "-A")
    _git(src, "commit", "-q", "-m", "tally: erster Stand")
    lines = []
    for i, (branch, files, prompt, contract) in enumerate(PRS, 1):
        base = _git(src, "rev-parse", "HEAD")
        _git(src, "switch", "-q", "-c", branch)
        for name, text in files.items():
            (src / name).write_text(text)
        _git(src, "add", "-A")
        _git(src, "commit", "-q", "-m", f"tally: {branch}")
        _git(src, "switch", "-q", "main")
        _git(src, "merge", "-q", "--no-ff", "-m", f"Merge {branch}", branch)
        merge = _git(src, "rev-parse", "HEAD")
        lines.append({"repo": REPO, "pr": i, "base": base, "merge": merge, "position": i, "klasse": "II",
                      "schicht": "wissensabhängig" if i > 1 else "lokal", "prompt": prompt, "contract": contract})
    mirror = dest / "mirror.git"
    _git(dest, "clone", "-q", "--mirror", str(src), str(mirror))
    tasks = dest / "tasks.jsonl"
    tasks.write_text("".join(json.dumps(line, ensure_ascii=False) + "\n" for line in lines))
    return mirror, tasks


class ExerciseGrader:
    """Bewertung für das Übungsrepo: Patch auf base, Testdateien des echten PRs darüber, `go test ./...` ohne Netz.
    Alles, was Agentencode ausführt oder anwendet, läuft im Container; der Host schreibt nur in Verzeichnisse, die er selbst anlegt."""

    def __init__(self, mirror, scratch, cfg=None, timeout=600):
        self.mirror, self.scratch, self.timeout = Path(mirror), Path(scratch), timeout
        self.kw = cfg.container_kw() if cfg is not None else {}
        self.n = 0

    def grade(self, task, patch):
        self.n += 1
        root = Path(tempfile.mkdtemp(prefix=f"grade-{self.n}-", dir=self.scratch))
        try:
            return self._grade(task, patch, root)
        except IsolationError as ex:
            raise InfraError(f"Bewertungs-Sandbox: {ex}") from ex
        finally:
            rm_tree(root)

    def _grade(self, task, patch, root):
        work, hidden, pdir, cache = root / "work", root / "hidden", root / "patch", root / "gocache"
        for d in (hidden, pdir, cache):
            d.mkdir()
        prepare_clone(self.mirror, task, work)
        for f in oracle_files(self.mirror, task):
            if f.endswith("_test.go"):
                dest = hidden / f
                dest.parent.mkdir(parents=True, exist_ok=True)
                dest.write_bytes(subprocess.run(["git", "show", f"{task.merge}:{f}"], cwd=self.mirror, env=GIT_ENV,
                                                capture_output=True, check=True).stdout)
        # Testdateien des Agenten fallen weg: die des echten PRs ersetzen sie, und gleichnamige Testfunktionen in anderen Dateien
        # (TestMerge in tally_test.go neben merge_test.go) brächen sonst den Bau, obwohl die Lösung stimmt (Rauchtest REQ-888).
        patch = strip_paths(patch, [p for p in patch_paths(patch) if p.endswith("_test.go")])
        (pdir / "patch.diff").write_text(patch)
        env = {"PATH": "/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin", "HOME": sbx.SANDBOX_HOME, "USER": "agent",
               "LOGNAME": "agent", "LANG": "C.UTF-8", "TMPDIR": "/tmp", "GOTOOLCHAIN": "local", "GOCACHE": "/var/cache/gocache",
               "GOPROXY": "off", "GOFLAGS": "-buildvcs=false", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null"}
        home = root / "home"
        home.mkdir()
        mounts = [sbx.Mount(str(work), "/work", True), sbx.Mount(str(hidden), "/hidden"), sbx.Mount(str(pdir), "/patch"),
                  sbx.Mount(str(cache), "/var/cache/gocache", True), sbx.Mount(str(home), sbx.SANDBOX_HOME, True)]
        spec = sbx.SandboxSpec(run_id=f"grade-{os.getpid()}-{self.n}", mounts=mounts, env=env, host_home=str(Path.home()),
                               allowed_roots=[str(root)], uid=os.getuid(), gid=os.getgid(), workdir="/work")
        box = sbx.make_sandbox("container", spec, root / "in", **self.kw)
        with box:
            if patch.strip():
                r = box.exec([*GIT, "apply", "--binary", "/patch/patch.diff"], cwd="/work", timeout=120)
                if r.rc != 0:
                    return FAILED  # der Patch lässt sich nicht anwenden
            box.exec(["sh", "-c", "cp -r --remove-destination /hidden/. /work/"], cwd="/work", timeout=60)
            r = box.exec(["go", "test", "./..."], cwd="/work", timeout=self.timeout)
        return SOLVED if r.rc == 0 and not r.timed_out else FAILED
