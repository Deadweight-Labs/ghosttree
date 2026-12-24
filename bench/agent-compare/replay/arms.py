"""Arme des PR-Replays als Konfiguration: welche Pfade sein Gedächtnis sind, ob das HOME je Aufgabe neu ist,
was der Aufgabentext zusätzlich enthält und welche Hintergrundarbeit nach der Sitzung zu Ende laufen muss.

Wurzeln der Gedächtnispfade (`MemoryPath.root`):
  home  HOME des Agenten der Kette
  work  der Klon des Repos (Pfade im Repo, etwa CLAUDE.md)
  aux   Hilfsverzeichnis der Kette (beim Arm ghosttree: das Datenverzeichnis des Servers unter `gt/`)
`pattern` ist ein Glob relativ zur Wurzel; ein Verzeichnis zählt mit allem darunter."""
from __future__ import annotations

from dataclasses import dataclass

MD_SUFFIX = ("Halte fest, was für spätere Arbeit wichtig ist, in `docs/agent-notes.md` und `CLAUDE.md`.")
ORACLE_HEADER = "Hinweis: Der echte PR zu dieser Aufgabe hat genau diese Dateien geändert:"


@dataclass(frozen=True)
class MemoryPath:
    root: str
    pattern: str


@dataclass(frozen=True)
class ArmSpec:
    name: str
    memory_paths: tuple = ()
    fresh_home_per_task: bool = False
    auto_memory: bool = False
    prompt_suffix: str = ""
    oracle: bool = False
    background: str | None = None  # None oder "ctx-watch-once"
    # Annahme des Benchmarks (DEC-72): ein Mensch nähme jeden Vorschlag an. Nach dem Destiller gibt der Harness alle neuen Einträge der Kette frei
    # (`ctx review approve --all`), sonst blieben sie `quarantined` und kämen nie bei Sitzung k+1 an.
    approve_distilled: bool = False
    ignore_in_grading: tuple = ()  # Pfade, die der Bewerter im Patch nicht sieht (Notizdateien sind Gedächtnis, nicht Lösung)

    def env_hints(self):
        """Umgebungsvariablen, die der echte Agent bekommen soll (der Runner setzt sie nicht selbst)."""
        return {} if self.auto_memory else {"CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1"}


NATIVE_MEMORY = (MemoryPath("home", ".claude/projects/*/memory"), MemoryPath("home", ".claude/CLAUDE.md"))
GHOSTTREE_MEMORY = (MemoryPath("aux", "gt"),)
MD_MEMORY = (MemoryPath("work", "CLAUDE.md"), MemoryPath("work", "docs/agent-notes.md"))

ARMS = {
    "vanilla": ArmSpec("vanilla", fresh_home_per_task=True),
    "native": ArmSpec("native", memory_paths=NATIVE_MEMORY, auto_memory=True),
    "md": ArmSpec("md", memory_paths=MD_MEMORY, prompt_suffix=MD_SUFFIX, ignore_in_grading=("CLAUDE.md", "docs/agent-notes.md")),
    "ghosttree": ArmSpec("ghosttree", memory_paths=GHOSTTREE_MEMORY, background="ctx-watch-once", approve_distilled=True),
    "ghosttree+native": ArmSpec("ghosttree+native", memory_paths=GHOSTTREE_MEMORY + NATIVE_MEMORY, auto_memory=True,
                                background="ctx-watch-once", approve_distilled=True),
    "orakel": ArmSpec("orakel", fresh_home_per_task=True, oracle=True),
}


def get_arm(name):
    try:
        return ARMS[name]
    except KeyError:
        raise ValueError(f"unbekannter Arm {name!r}; bekannt: {', '.join(ARMS)}") from None


def build_prompt(arm, task, oracle_files=()):
    """Aufgabentext + fester Zusatz des Arms (md) + Dateiliste des echten PRs (orakel)."""
    parts = [task.agent_text().rstrip()]
    if arm.prompt_suffix:
        parts.append(arm.prompt_suffix)
    if arm.oracle:
        parts.append(ORACLE_HEADER + "\n" + "\n".join(f"- {f}" for f in oracle_files))
    return "\n\n".join(parts) + "\n"
