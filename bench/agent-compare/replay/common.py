"""Gemeinsame Helfer: Pfade, git, JSONL, Regeln für Testdateien.

Nichts in diesem Paket kennt ein Zielrepo. Das Repo wird als `<besitzer>/<name>` übergeben, alle Daten
liegen unter `$BENCH_PRIVATE` (Standard `~/bench-private/replay`), nie im öffentlichen Repo.
"""
import hashlib
import json
import os
import re
import subprocess
from pathlib import Path

SINCE_DEFAULT = "2026-07-01"

# Regel „mittelgroß“ (README, Abschnitt Aufgaben-Pipeline). Gezählt werden geänderte Zeilen (hinzugefügt plus
# entfernt) in Nicht-Test-Dateien ohne erzeugte Dateien und Sperrdateien.
MIN_NONTEST_LINES = 50
MAX_NONTEST_LINES = 1500
MIN_FILES = 2  # Dateien im ganzen Diff (Test und Nicht-Test)
MAX_FILES = 30
MAX_CONTRACT_SIGNATURES = 40  # Konzept, Abschnitt 2: mehr Signaturen heißt Klasse III

# Testpfade: Go-Tests und alles, was vitest nach seinen Include-Regeln (`**/*.{test,spec}.?(c|m)[jt]s?(x)`) ausführt, dazu
# Snapshots (`__snapshots__/`, `*.snap`), die Tests lesen und die ein Agent nicht mitbringen darf.
TEST_PATH = re.compile(
    r"(^|/)(testdata|__tests__|__snapshots__|e2e|features)/|_test\.go$|\.(test|spec)\.[cm]?[jt]sx?$|\.snap$")
TEST_CODE = re.compile(r"_test\.go$|\.(test|spec)\.[cm]?[jt]sx?$")
GENERATED_PATH = re.compile(
    r"(^|/)(go\.sum|package-lock\.json|pnpm-lock\.yaml|yarn\.lock|vendor/|node_modules/|dist/)|\.pb\.go$|_gen\.go$|\.generated\.")


def private_root():
    return Path(os.environ.get("BENCH_PRIVATE", "~/bench-private/replay")).expanduser()


def split_slug(slug):
    """`<besitzer>/<name>` oder `<besitzer>/<name>@<linie>`: die Linie trennt die Ausgaben (zum Beispiel `alt`)."""
    base, _, line = slug.partition("@")
    if not re.fullmatch(r"[\w.-]+/[\w.-]+", base) or (line and not re.fullmatch(r"[\w-]+", line)):
        raise SystemExit(f"Repo muss <besitzer>/<name>[@linie] heißen: {slug!r}")
    return base, line


def base_slug(slug):
    return split_slug(slug)[0]


def repo_name(slug):
    base, line = split_slug(slug)
    return base.split("/")[1] + (f"-{line}" if line else "")


def repo_dir(slug):
    return private_root() / repo_name(slug)


def shared_dir(slug):
    """Ordner für Dinge, die alle Linien eines Repos teilen (Modulcache)."""
    return private_root() / base_slug(slug).split("/")[1]


def mirror_path(slug):
    return private_root() / "mirrors" / f"{base_slug(slug).split('/')[1]}.git"


def is_test_path(path):
    return bool(TEST_PATH.search(path))


def is_test_code(path):
    return bool(TEST_CODE.search(path))


def is_generated(path):
    return bool(GENERATED_PATH.search(path))


def lang_of(path):
    if path.endswith(".go"):
        return "go"
    if re.search(r"\.([cm]?[jt]sx?)$", path):
        return "ts"
    return "other"


def sha256_text(text):
    return hashlib.sha256(text.encode()).hexdigest()


def read_jsonl(path):
    path = Path(path)
    if not path.exists():
        return []
    return [json.loads(line) for line in path.read_text().splitlines() if line.strip()]


def write_jsonl(path, rows):
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_suffix(path.suffix + ".tmp")
    tmp.write_text("".join(json.dumps(r, sort_keys=True, ensure_ascii=False) + "\n" for r in rows))
    tmp.replace(path)


def git(repo, *args, check=True, text=True, input=None):
    """git gegen einen Spiegel oder ein Arbeitsverzeichnis. Nie mit Netz und ohne Benutzerkonfiguration."""
    env = {**os.environ, "GIT_CONFIG_NOSYSTEM": "1", "GIT_TERMINAL_PROMPT": "0"}
    cmd = ["git", "-C", str(repo), *args]
    r = subprocess.run(cmd, capture_output=True, text=text, env=env, input=input)
    if check and r.returncode != 0:
        raise RuntimeError(f"git {' '.join(args[:3])} gescheitert: {(r.stderr or '').strip()[-300:]}")
    return r.stdout


def parents(repo, sha):
    return git(repo, "rev-list", "--parents", "-n", "1", sha).split()[1:]


def changed_files(repo, base, merge):
    """[(Pfad, hinzugefügt, entfernt)] des Diffs base..merge; binäre Dateien zählen mit 0 Zeilen."""
    out = git(repo, "diff", "--numstat", "--no-renames", base, merge)
    rows = []
    for line in out.splitlines():
        a, d, path = line.split("\t", 2)
        rows.append((path, int(a) if a.isdigit() else 0, int(d) if d.isdigit() else 0))
    return rows


def cat_file(repo, sha, path):
    r = subprocess.run(["git", "-C", str(repo), "show", f"{sha}:{path}"], capture_output=True)
    return r.stdout if r.returncode == 0 else None


def log(msg):
    print(msg, flush=True)


def variant_name(allow_unexported=False, allow_bump=False, ts=False):
    """Name der Variante: strict (Standardregel), unexported, bump oder relaxed (beide Schalter); `-ts` hängt an, wenn
    TypeScript-Tests gewertet werden."""
    if allow_unexported and allow_bump:
        name = "relaxed"
    else:
        name = "unexported" if allow_unexported else "bump" if allow_bump else "strict"
    return name + ("-ts" if ts else "")


def base_variant(variant):
    """Variante ohne TypeScript (deren Läufe für Go-Kandidaten dieselben sind)."""
    return variant.removesuffix("-ts")


def vfile(slug, stem, variant, ext="jsonl"):
    """Ausgabedatei je Variante, zum Beispiel tasks.strict.jsonl. Kandidaten und Texte gehören allen Varianten."""
    return repo_dir(slug) / f"{stem}.{variant}.{ext}"


def contract_dir(slug, variant):
    return repo_dir(slug) / "contracts" / variant
