"""Im öffentlichen Baum liegt nichts aus den Zielrepos (REQ-882, AC-882.5).

Die Daten der Pipeline gehören nach ~/bench-private/replay. Geprüft wird, dass unter bench/agent-compare/ weder ein
Zielrepo-Name vorkommt noch eine Datei, die byteweise mit einer privaten übereinstimmt, und dass .gitignore die
Ausgabeformate abfängt.
"""
import hashlib
import os
import subprocess
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
REPO = ROOT.parent.parent
# Namen der Zielrepos, getrennt geschrieben, damit dieser Test sich nicht selbst findet.
NEEDLES = ["rob" + "cord"]
PRIVATE = Path(os.environ.get("BENCH_PRIVATE_REAL", "~/bench-private/replay")).expanduser()
SKIP_PRIVATE = {"mirrors", "work", "gocache", "gomodcache", "bin"}


def public_files():
    """Alle Dateien unter bench/agent-compare, die git verfolgt oder nicht ignoriert (also einchecken könnte)."""
    out = subprocess.run(["git", "-C", str(REPO), "ls-files", "-co", "--exclude-standard", "-z", "--", "bench/agent-compare"],
                         capture_output=True, check=True).stdout.decode()
    return [REPO / p for p in out.split("\0") if p and (REPO / p).is_file()]


class PrivacyTest(unittest.TestCase):
    def test_keine_zielrepo_namen_im_baum(self):
        hits = []
        for f in public_files():
            data = f.read_bytes().lower()
            for n in NEEDLES:
                if n.encode() in data or n in str(f).lower():
                    hits.append(str(f.relative_to(REPO)))
        self.assertEqual(hits, [], "Inhalt oder Name eines Zielrepos im öffentlichen Baum")

    def test_keine_private_datei_im_baum(self):
        if not PRIVATE.exists():
            self.skipTest("kein privater Ordner auf dieser Maschine")
        private = {}
        for f in PRIVATE.rglob("*"):
            rel = f.relative_to(PRIVATE).parts
            if f.is_file() and not f.is_symlink() and rel[0] not in SKIP_PRIVATE and rel[-1] not in ("candidates.jsonl",):
                if f.stat().st_size > 0:
                    private[hashlib.sha256(f.read_bytes()).hexdigest()] = f
        same = [str(f.relative_to(REPO)) for f in public_files() if hashlib.sha256(f.read_bytes()).hexdigest() in private]
        self.assertEqual(same, [])

    def test_kein_symlink_und_kein_privater_pfad_im_baum(self):
        bad = []
        for f in public_files():
            if f.is_symlink() or str(PRIVATE) in str(f.resolve()):
                bad.append(str(f))
        self.assertEqual(bad, [])
        for f in ROOT.rglob("*"):
            if f.is_symlink():
                self.fail(f"Symlink im Baum: {f}")

    def test_ausgabeformate_sind_ignoriert(self):
        for rel in ("replay/candidates.jsonl", "replay/tasks.jsonl", "replay/contracts/pr1.md", "replay/mirrors/x.git/HEAD",
                    "replay/texts/1.json", "replay/work/x", "bench-private/replay/tasks.jsonl"):
            r = subprocess.run(["git", "-C", str(REPO), "check-ignore", "-q", f"bench/agent-compare/{rel}"])
            self.assertEqual(r.returncode, 0, f"nicht ignoriert: {rel}")

    def test_keine_jsonl_und_keine_git_verzeichnisse_im_baum(self):
        for f in public_files():
            self.assertFalse(f.suffix == ".jsonl", f"JSONL im Baum: {f}")
            self.assertNotIn(".git", f.relative_to(REPO).parts)


if __name__ == "__main__":
    unittest.main()
