"""Einziger Zugang des Replay-Runners zu den Schutzfunktionen des Harness (harness/bench.py, harness/sandbox.py).

bench.py legt beim Import keine Dateien an. Die
Funktionen für Symlinks, Git-Konfiguration und Sandbox werden hier einmal importiert und nicht neu geschrieben."""
import importlib.util
import sys
from pathlib import Path

HARNESS = Path(__file__).resolve().parent.parent / "harness"
if str(HARNESS) not in sys.path:
    sys.path.insert(0, str(HARNESS))

import sandbox as sbx  # noqa: E402

# Eigene Ladung von bench.py unter anderem Namen: bench liest BENCH_BASE und BENCH_RUNS beim Import in Modulkonstanten, und
# andere Tests setzen diese Umgebung vor ihrem eigenen `import bench`. Ein geteiltes Modul machte die Reihenfolge der Tests wichtig.
_spec = importlib.util.spec_from_file_location("replay_bench_harness", HARNESS / "bench.py")
bench = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(bench)

safe_file = bench.safe_file
safe_walk = bench.safe_walk
rm_tree = bench.rm_tree
require_real_dirs = bench.require_real_dirs
reset_git_config = bench.reset_git_config
valid_id = bench.valid_id
GIT = bench.GIT
IsolationError = sbx.IsolationError

__all__ = ["bench", "sbx", "safe_file", "safe_walk", "rm_tree", "require_real_dirs", "reset_git_config",
           "valid_id", "GIT", "IsolationError"]
