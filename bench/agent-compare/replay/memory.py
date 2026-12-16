"""Gedächtnis eines Arms sichern und wieder einsetzen.

Alles, was hier gelesen wird, hat der Agent geschrieben und ist nicht vertrauenswürdig: gelesen werden nur reguläre
Dateien (`safe_file`), Symlinks werden nie gefolgt und nur im Manifest als übersprungen vermerkt. Nichts wird
gelöscht: was beim Einsetzen überschrieben oder ersetzt wird, wandert vorher in ein Archivverzeichnis."""
from __future__ import annotations

import hashlib
import json
import os
import shutil
from pathlib import Path

from ._harness import IsolationError, require_real_dirs, safe_file, safe_walk

# Unter diesen Wurzeln ersetzt das Einsetzen den Bestand genau (Dateien, die im Schnappschuss fehlen, wandern ins Archiv).
# Im Repo (work) wird nur darübergelegt: eine CLAUDE.md des Repos, die der Arm nie angefasst hat, bleibt stehen.
EXACT_ROOTS = ("home", "aux")


def _sha(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def digest_of(files):
    h = hashlib.sha256()
    for key in sorted(files):
        h.update(f"{key}\0{files[key]}\n".encode())
    return h.hexdigest()


def checked_target(root, rel):
    """Ziel `root/rel` für Schreiben oder Verschieben. Jede Komponente unter root muss ein echtes Verzeichnis sein (kein Symlink,
    keine Datei; require_real_dirs des Harness), und das Elternverzeichnis muss auch real unter dem echten root liegen.
    Ein Verstoß wirft IsolationError: die Kette bricht ab, nichts wird still übersprungen. Das Blatt selbst darf ein Symlink sein
    (es wird als Symlink archiviert, nie gefolgt)."""
    root = Path(root)
    parent_rel = os.path.dirname(rel)
    if parent_rel:
        require_real_dirs(root, parent_rel)
    target = root / rel
    real_root = os.path.realpath(root)
    real_parent = os.path.realpath(target.parent)
    if real_parent != real_root and not real_parent.startswith(real_root + os.sep):
        raise IsolationError(f"Gedächtnispfad {rel} führt aus {root} hinaus ({real_parent})")
    return target


class MemoryStore:
    def __init__(self, memory_paths):
        self.paths = tuple(memory_paths)

    def collect(self, roots):
        """({Schlüssel "wurzel/relativer/pfad": absoluter Pfad}, [übersprungene Symlinks]) für alles, was zum Gedächtnis zählt."""
        found, skipped = {}, []
        for mp in self.paths:
            base = Path(roots[mp.root])
            if not base.is_dir():
                continue
            for m in sorted(base.glob(mp.pattern)):
                rel = os.path.relpath(m, base)
                if os.path.realpath(m) != os.path.join(os.path.realpath(base), rel):
                    skipped.append(f"{mp.root}/{rel}")  # Symlink im Pfad
                    continue
                if m.is_dir():
                    for p, is_link in safe_walk(m, skip=()):
                        prel = os.path.relpath(p, base)
                        if is_link:
                            skipped.append(f"{mp.root}/{prel}")
                        else:
                            found[f"{mp.root}/{prel}"] = Path(p)
                elif safe_file(m, base):
                    found[f"{mp.root}/{rel}"] = Path(m)
        return found, sorted(set(skipped))

    def snapshot(self, roots, dest):
        """Kopiert das Gedächtnis nach dest/<wurzel>/<pfad> und schreibt dest/manifest.json. Liefert das Manifest."""
        dest = Path(dest)
        if dest.exists():
            raise FileExistsError(f"Schnappschuss {dest} gibt es schon (er wird nie überschrieben)")
        dest.mkdir(parents=True)
        found, skipped = self.collect(roots)
        files = {}
        for key, src in found.items():
            target = dest / "files" / key
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(src, target)
            files[key] = _sha(target)
        manifest = {"files": files, "skipped_symlinks": skipped, "digest": digest_of(files)}
        (dest / "manifest.json").write_text(json.dumps(manifest, indent=2, ensure_ascii=False))
        return manifest

    def restore(self, roots, snap_dir, archive_dir):
        """Setzt den Schnappschuss ein. Abweichendes und (unter EXACT_ROOTS) Überzähliges geht vorher nach archive_dir.
        Liefert {"archived": [...], "written": [...]}; ein bereits passender Stand bleibt unberührt."""
        snap_dir, archive_dir = Path(snap_dir), Path(archive_dir)
        manifest = json.loads((snap_dir / "manifest.json").read_text())
        wanted = manifest["files"]
        current, _ = self.collect(roots)
        archived, written = [], []

        def archive(key, src):
            root, rel = key.split("/", 1)
            checked_target(roots[root], rel)  # nie etwas von außerhalb der Wurzel verschieben
            target = archive_dir / key
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.move(str(src), target)
            archived.append(key)

        for key, src in current.items():
            root = key.split("/", 1)[0]
            if key in wanted:
                if _sha(src) != wanted[key]:
                    archive(key, src)
            elif root in EXACT_ROOTS:
                archive(key, src)
        for key, sha in wanted.items():
            root, rel = key.split("/", 1)
            target = checked_target(roots[root], rel)
            if target.is_symlink() or (target.exists() and not safe_file(target, roots[root])):
                archive(key, target)
            if not target.exists():
                target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(snap_dir / "files" / key, target)
                written.append(key)
        return {"archived": archived, "written": written}
