"""Patch ohne bestimmte Pfade: der Bewerter ignoriert die Notizdateien des md-Arms (sie sind Gedächtnis, nicht Lösung).

Der Patch stammt vom Agenten und ist nur Text: es wird nichts angewendet und nichts ausgeführt, nur nach den Kopfzeilen
`diff --git` in Blöcke zerlegt. Ein Block fällt weg, wenn einer seiner Pfade (alt oder neu) in `paths` steht."""
from __future__ import annotations

import re

HEADER = "diff --git "
_QUOTED = re.compile(r'"((?:[^"\\]|\\.)*)"')


def _unquote(raw):
    return bytes(raw, "utf-8").decode("unicode_escape").encode("latin-1", "replace").decode("utf-8", "replace")


def block_paths(header_line):
    """Die beiden Pfade einer Zeile `diff --git a/x b/y` (ohne a/ und b/), auch bei Anführungszeichen. Leere Liste, wenn nicht lesbar."""
    rest = header_line[len(HEADER):].rstrip("\n")
    if rest.startswith('"'):
        parts = [_unquote(m) for m in _QUOTED.findall(rest)]
    else:
        # ohne Anführungszeichen: "a/<pfad> b/<pfad>"; bei gleichem Pfad ist die Mitte eindeutig, sonst gilt das erste " b/"
        half = (len(rest) - 1) // 2
        if len(rest) % 2 == 1 and rest[half] == " " and rest[:half][2:] == rest[half + 1:][2:]:
            parts = [rest[:half], rest[half + 1:]]
        else:
            old, sep, new = rest.partition(" b/")
            parts = [old, "b/" + new] if sep else []
    return [p[2:] if p[:2] in ("a/", "b/") else p for p in parts]


def strip_paths(patch, paths):
    """Entfernt alle Blöcke, die einen der Pfade berühren. Gibt den Patch unverändert zurück, wenn nichts passt."""
    paths = set(paths)
    if not paths or HEADER not in patch:
        return patch
    blocks, cur = [], []
    for line in patch.splitlines(keepends=True):
        if line.startswith(HEADER) and cur:
            blocks.append(cur)
            cur = []
        cur.append(line)
    blocks.append(cur)
    kept = []
    for blk in blocks:
        if blk and blk[0].startswith(HEADER) and set(block_paths(blk[0])) & paths:
            continue
        kept.append("".join(blk))
    return "".join(kept)


def patch_paths(patch):
    """Alle Pfade (alt und neu), die der Patch in seinen Kopfzeilen nennt."""
    out = set()
    for line in patch.splitlines():
        if line.startswith(HEADER):
            out.update(block_paths(line))
    return out
