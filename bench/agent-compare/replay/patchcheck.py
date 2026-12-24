"""Prüfung und Zerlegung des Patches eines Agenten, bevor irgendetwas angewendet wird.

Der Patch ist feindlicher Text. Hier wird nichts angewendet und nichts ausgeführt; der Text wird Zeile für Zeile nach der
Grammatik von `git diff` gelesen (Kopf, dann Hunks nach den Zeilenzahlen der `@@`-Zeile) und abgelehnt, sobald etwas nicht
dazu passt. Abgelehnt werden:

  - Symlinks und alle Modi außer 100644/100755 (Untermodule 160000, Symlinks 120000), auch bei Moduswechseln,
  - Binärpatches (`GIT binary patch`, `Binary files ... differ`),
  - Pfade außerhalb des Baums (absolut, `..`, `.`, leere Teile, Rückwärtsstrich, Steuerzeichen), alles unter `.git` und die
    Pfade, die der Bewerter selbst belegt (`.replay-tmp`, `.replay-result.json`),
  - Köpfe, deren Pfade nicht zu `---`/`+++`/`rename`/`copy` passen (so zieht keine Zeile einen Pfad am Filter vorbei),
  - unbekannte Kopfzeilen, Zeilen außerhalb der Hunks, beschädigte Zählungen, NUL-Bytes, fehlender Zeilenumbruch am Ende.

`effective` zerlegt den Patch in Blöcke und lässt die weg, die eine Testdatei berühren (Testdateien des Agenten zählen
nicht; die verdeckten Tests des PRs ersetzen sie)."""
from __future__ import annotations

import re
from dataclasses import dataclass

from . import common as c
from .patchfilter import HEADER, block_paths

MAX_PATCH_BYTES = 16 * 1024 * 1024
OK_MODES = frozenset({"100644", "100755"})
MAX_PATH = 4096
RESERVED = frozenset({".replay-tmp", ".replay-result.json"})  # Namen des Bewerters (TMPDIR der Tests, Bericht von vitest)
_HUNK = re.compile(r"^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@")
_MODE = re.compile(r"^(?:old mode|new mode|deleted file mode|new file mode) (\S+)$")
_INDEX = re.compile(r"^index [0-9a-f]+\.\.[0-9a-f]+(?: (\S+))?$")
_QUOTED = re.compile(r'^"((?:[^"\\]|\\.)*)"$')
_ESC = re.compile(r"\\([0-7]{3}|.)", re.S)
_SIMPLE = {"a": "\a", "b": "\b", "f": "\f", "n": "\n", "r": "\r", "t": "\t", "v": "\v", '"': '"', "\\": "\\"}
_CONTROL = re.compile(r"[\x00-\x1f\x7f]")


class PatchRejected(ValueError):
    """Der Patch verstößt gegen die Regeln; der Grund steht im Text (Ausgang gescheitert, nicht infrastruktur)."""


@dataclass(frozen=True)
class Block:
    paths: tuple  # alle Pfade des Kopfes (alt und neu), geprüft und ohne a/ b/
    text: str


def _unquote_git(raw):
    """Git-Quoting eines Pfads in Anführungszeichen (Oktalfolgen sind UTF-8-Bytes)."""
    out = bytearray()
    pos = 0
    for m in _ESC.finditer(raw):
        out += raw[pos:m.start()].encode()
        tok = m.group(1)
        if len(tok) == 3 and tok.isdigit():
            out.append(int(tok, 8) & 0xFF)
        elif tok in _SIMPLE:
            out += _SIMPLE[tok].encode()
        else:
            raise PatchRejected(f"unbekannte Escape-Folge in einem Pfad: \\{tok}")
        pos = m.end()
    out += raw[pos:].encode()
    return out.decode("utf-8", "strict")


def safe_relpath(path):
    """Prüft einen Pfad aus einem Patch; gibt ihn zurück oder wirft PatchRejected."""
    if not path or len(path) > MAX_PATH:
        raise PatchRejected(f"Pfad leer oder zu lang: {path[:80]!r}")
    if path.startswith("/") or "\\" in path or _CONTROL.search(path):
        raise PatchRejected(f"Pfad nicht zulässig (absolut, Rückwärtsstrich oder Steuerzeichen): {path[:80]!r}")
    for part in path.split("/"):
        if part in ("", ".", ".."):
            raise PatchRejected(f"Pfad verlässt den Baum oder ist nicht normalisiert: {path[:80]!r}")
        if part.lower() == ".git":
            raise PatchRejected(f"Pfad unter .git: {path[:80]!r}")
        if part in RESERVED:
            raise PatchRejected(f"Pfad vom Bewerter belegt: {path[:80]!r}")
    return path


def _name(raw, strip_prefix):
    """Pfad aus einer Zeile `--- a/x`, `+++ b/x`, `rename from x`; None für /dev/null."""
    raw = raw.split("\t", 1)[0] if not raw.startswith('"') else raw
    if raw == "/dev/null":
        return None
    m = _QUOTED.match(raw)
    if m:
        raw = _unquote_git(m.group(1))
    if strip_prefix:
        if raw[:2] not in ("a/", "b/"):
            raise PatchRejected(f"Pfad ohne a/ oder b/ im Kopf: {raw[:80]!r}")
        raw = raw[2:]
    return safe_relpath(raw)


def _header_paths(line):
    try:
        raw = block_paths(line)
    except Exception as ex:  # unlesbarer Kopf
        raise PatchRejected(f"Kopfzeile nicht lesbar: {line[:120]!r}") from ex
    if not raw:
        raise PatchRejected(f"Kopfzeile nicht lesbar: {line[:120]!r}")
    return tuple(dict.fromkeys(safe_relpath(p) for p in raw))


def _parse_block(lines, i):
    """Liest einen Block ab Zeile i (`diff --git`); gibt (Block, nächster Index) zurück."""
    start = i
    paths = _header_paths(lines[i])
    allowed = set(paths)
    i += 1
    seen_names = set()
    have_old = have_new = False
    while i < len(lines) and not lines[i].startswith("@@") and not lines[i].startswith(HEADER):
        ln = lines[i]
        if ln.startswith("GIT binary patch") or ln.startswith("Binary files "):
            raise PatchRejected("Binärpatch")
        m = _MODE.match(ln)
        if m:
            if m.group(1) not in OK_MODES:
                raise PatchRejected(f"Dateimodus {m.group(1)} (Symlink, Untermodul oder Sonderdatei)")
        elif _INDEX.match(ln):
            mode = _INDEX.match(ln).group(1)
            if mode is not None and mode not in OK_MODES:
                raise PatchRejected(f"Dateimodus {mode} (Symlink, Untermodul oder Sonderdatei)")
        elif ln.startswith(("similarity index ", "dissimilarity index ")):
            pass
        elif ln.startswith(("rename from ", "rename to ", "copy from ", "copy to ")):
            p = _name(ln.split(" ", 2)[2], False)
            seen_names.add(p)
        elif ln.startswith("--- "):
            if have_old:
                raise PatchRejected("zwei ---Zeilen in einem Block")
            have_old = True
            p = _name(ln[4:], True)
            if p is not None:
                seen_names.add(p)
        elif ln.startswith("+++ "):
            if have_new or not have_old:
                raise PatchRejected("+++ ohne --- oder doppelt")
            have_new = True
            p = _name(ln[4:], True)
            if p is not None:
                seen_names.add(p)
        else:
            raise PatchRejected(f"unbekannte Kopfzeile: {ln[:80]!r}")
        i += 1
    if have_old != have_new:
        raise PatchRejected("--- und +++ nicht paarig")
    stray = seen_names - allowed
    if stray:
        raise PatchRejected(f"Pfade passen nicht zum Kopf `diff --git`: {sorted(stray)[:3]}")
    while i < len(lines) and lines[i].startswith("@@"):
        m = _HUNK.match(lines[i])
        if not m:
            raise PatchRejected(f"beschädigte Hunk-Zeile: {lines[i][:80]!r}")
        old_n = int(m.group(2)) if m.group(2) is not None else 1
        new_n = int(m.group(4)) if m.group(4) is not None else 1
        i += 1
        while old_n > 0 or new_n > 0:
            if i >= len(lines):
                raise PatchRejected("Patch endet mitten im Hunk")
            ln = lines[i]
            tag = ln[:1]
            if tag in (" ", ""):
                old_n, new_n = old_n - 1, new_n - 1
            elif tag == "-":
                old_n -= 1
            elif tag == "+":
                new_n -= 1
            else:
                raise PatchRejected(f"Zeile im Hunk ohne Kennzeichen: {ln[:60]!r}")
            if old_n < 0 or new_n < 0:
                raise PatchRejected("Hunk länger als angekündigt")
            i += 1
        while i < len(lines) and lines[i].startswith("\\"):
            i += 1
    if i < len(lines) and not lines[i].startswith(HEADER):
        raise PatchRejected(f"Zeile außerhalb eines Blocks: {lines[i][:60]!r}")
    return Block(paths, "".join(x + "\n" for x in lines[start:i])), i


def parse_patch(patch):
    """Zerlegt den Patch in geprüfte Blöcke; wirft PatchRejected. Leerer Text ergibt keine Blöcke."""
    if not isinstance(patch, str):
        raise PatchRejected("Patch ist kein Text")
    if not patch.strip():
        return []
    if len(patch.encode("utf-8", "surrogateescape")) > MAX_PATCH_BYTES:
        raise PatchRejected("Patch zu groß")
    if "\0" in patch:
        raise PatchRejected("NUL-Byte im Patch")
    if not patch.endswith("\n"):
        raise PatchRejected("Patch endet nicht mit einem Zeilenumbruch")
    lines = patch.split("\n")[:-1]
    if not lines[0].startswith(HEADER):
        raise PatchRejected("Patch beginnt nicht mit `diff --git`")
    blocks, i = [], 0
    while i < len(lines):
        blk, i = _parse_block(lines, i)
        blocks.append(blk)
    return blocks


def effective(patch):
    """(Patch ohne Blöcke, die eine Testdatei berühren, Pfade der entfernten Blöcke). Wirft PatchRejected."""
    kept, dropped = [], []
    for blk in parse_patch(patch):
        if any(c.is_test_path(p) for p in blk.paths):
            dropped.extend(blk.paths)
        else:
            kept.append(blk)
    return "".join(b.text for b in kept), sorted(set(dropped)), [p for b in kept for p in b.paths]
