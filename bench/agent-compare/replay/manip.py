"""Manipulationscheck: kam das Gedächtnis des Arms bei dieser Sitzung an? (Konzept, Abschnitt 3; REQ-890)

Je Lauf entsteht `runs/<id>/manip.json` mit den Größen
  angekommen   Zeichen und Einträge des Gedächtnisses im Kontext des Agenten, je Arm aus der passenden Quelle
  gesucht      aktive Abrufe des Agenten im Gedächtnis
  aufgegriffen Einträge, deren Bezeichner im späteren Tun des Agenten wieder auftauchen (einfache Heuristik, unten)
und den Texten der Einträge. Das Feld „passend“ gibt es hier nicht: es braucht den echten Diff und wird erst in der Auswertung
bestimmt (analysis.py), nie im Lauf.

Quellen je Arm
  ghosttree         Hook-Ausgaben SessionStart und UserPromptSubmit im Transkript (hook_additional_context, ersatzweise die
                    Ausgabe des Hooks `hook_success`). Nach KN-5941 trägt SessionStart oft nur einen Zeiger („Also in scope, not
                    shown“, zählt nicht als angekommen), der Inhalt kommt meist über UserPromptSubmit. PreToolUse-Hinweise werden
                    getrennt gezählt (`nachladen`) und nicht als angekommen gewertet. Bestätigung nach KN-4511: die Zeichen der
                    Hooks im Transkript werden mit `context_delivery_log` der Server-Datenbank der Kette abgeglichen (Zeilen mit
                    via bootstrap und relevance der Sitzung). Stimmt es nicht, steht `bestaetigung.status = "abweichend"` und die
                    Auswertung zählt den Lauf nicht als angekommen.
  native            geladene Auto-Memory-Dateien (Anweisungsdateien vom Typ AutoMem bzw. Pfad `.claude/projects/*/memory/`);
                    Abgleich mit dem MEMORY.md des eingesetzten Schnappschusses des Vorschritts.
  md                geladene CLAUDE.md des Klons (Anweisungsdatei Project) und gelesene `docs/agent-notes.md`.
  vanilla, orakel   kein Gedächtnis; die CLAUDE.md des Repos ist fester Vorlauf, kein Gedächtnis.

Einträge: ghosttree zählt Listenpunkte der Hook-Ausgabe („- [typ|projekt|…] Titel — Text“), native und md die Absätze und
Listenpunkte der geladenen Dateien.

„aufgegriffen“ (S1/S2 des Profil-Konzepts sind hier nicht vorhanden): ein Eintrag gilt als aufgegriffen, wenn mindestens
min(2, Anzahl) seiner Bezeichner (Pfade, Namen mit Punkt, Unterstrich oder Binnenmajuskel, Aufrufe `f()`, großgeschriebene
Wörter nicht am Satzanfang; ohne die, die schon im Aufgabentext stehen) im Tun des Agenten nach der Ankunft vorkommen: Text seiner
Antworten, Eingaben von Edit/Write/Bash. Eingaben, die das Gedächtnis selbst beschreiben (Notizdateien), zählen nicht. Die Heuristik
überschätzt eher (ein Repo-Name, der in Eintrag und Tun vorkommt, genügt); sie ist als Obergrenze zu lesen.

Transkripte und Hook-Ausgaben sind feindliche Eingaben: gelesen wird nur über safe_file, mit Größengrenzen, und der Text wird nur mit
einfachen Mustern durchsucht (nie ausgeführt)."""
from __future__ import annotations

import json
import os
import re
import sqlite3
from pathlib import Path

from ._harness import safe_file

MANIP_VERSION = 1
MAX_TRANSCRIPT_BYTES = 64 * 1024 * 1024
MAX_LINE_BYTES = 8 * 1024 * 1024
MAX_TEXT = 200_000          # Zeichen je Text, die nach Bezeichnern durchsucht werden
MAX_STORED_TEXT = 4_000     # Zeichen je Eintrag in manip.json
MAX_ENTRIES = 400
MAX_DB_BYTES = 512 * 1024 * 1024
HOOK_EVENTS = {"SessionStart": "sessionstart", "UserPromptSubmit": "userpromptsubmit"}
POINTER = re.compile(r"Also in scope, not shown", re.I)
READ_VERBS = re.compile(r"\b(cat|head|tail|less|more|bat|grep|egrep|rg|sed|awk|nl|wc|strings|xxd|od|open|view|type)\b")
WRITE_REDIR = re.compile(r">>?\s*\S*(CLAUDE\.md|agent-notes\.md)|\btee\b")

STOP_WORDS = frozenset("""This That These Those When Then With From Also Note Only Used None True False Error String Test Tests
Func Todo Fixme Please Before After Since While Where Which What Each Every Some Such Both Into Over Under Never Always
""".split())
_WORD = re.compile(r"[A-Za-z_][A-Za-z0-9_]*(?:[./][A-Za-z_][A-Za-z0-9_]*)*(?:\(\))?")
_PATHLIKE = re.compile(r"[A-Za-z0-9_./-]+\.[A-Za-z]{1,5}|[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+")
_ITEM = re.compile(r"^\s*(?:[-*]\s|\d+[.)]\s)")


# ---------------------------------------------------------------- Bezeichner
def idents(text, code=False):
    """Menge der Bezeichner eines Textes (Pfade, Punkt- und Unterstrichnamen, Binnenmajuskeln, Aufrufe, Eigennamen).
    code=True: Quelltext, die Satzanfangsregel entfällt."""
    out = set()
    text = (text or "")[:MAX_TEXT]
    for m in _WORD.finditer(text):
        w = m.group(0)
        s = w[:-2] if w.endswith("()") else w
        if len(s) < 4:
            continue
        keep = False
        if "/" in s or "." in s or "_" in s or w.endswith("()") or re.search(r"[a-z0-9][A-Z]", s):
            keep = True
        elif s[0].isupper() and s[1:].islower() and s not in STOP_WORDS:
            if code:
                keep = True
            else:
                before = text[:m.start()].rstrip(" \t")
                last = before[-1:]
                bullet = last in ("-", "*", "#", ">") and (len(before) == 1 or before[-2] in "\n#>")
                keep = not (last in ("", ".", "!", "?", ":", "\n", "]") or bullet)
        if keep:
            out.add(s)
            if "/" in s:
                out.add(s.rsplit("/", 1)[1])
            if "." in s and "/" not in s:
                for part in s.split("."):
                    if len(part) >= 4 and (part[0].isupper() or "_" in part) and part not in STOP_WORDS:
                        out.add(part)
    return out


def path_tokens(text):
    return {p.strip(".,;:)(`'\"") for p in _PATHLIKE.findall((text or "")[:MAX_TEXT]) if len(p) >= 3}


def split_entries(text):
    """Einträge einer geladenen Datei: Listenpunkte (mit Fortsetzungszeilen) und Absätze, Überschriften zählen nicht."""
    entries, cur = [], []

    def flush():
        if cur:
            entries.append("\n".join(cur).strip())
            cur.clear()

    for line in (text or "")[:MAX_TEXT].splitlines():
        if not line.strip():
            flush()
        elif line.lstrip().startswith("#") and not _ITEM.match(line):
            flush()
        elif _ITEM.match(line):
            flush()
            cur.append(line)
        else:
            cur.append(line)
    flush()
    return [e for e in entries if e][:MAX_ENTRIES]


# ---------------------------------------------------------------- Transkript
def read_transcript(run_dir):
    """Ereignisse des Transkripts (Liste von Objekten). Nur eine reguläre Datei unter run_dir, begrenzte Größe, defekte Zeilen
    werden übersprungen."""
    p = safe_file(Path(run_dir) / "transcript.jsonl", run_dir)
    if p is None or p.stat().st_size > MAX_TRANSCRIPT_BYTES:
        return None
    events = []
    with open(p, "rb") as f:
        for raw in f:
            if len(raw) > MAX_LINE_BYTES:
                continue
            try:
                ev = json.loads(raw)
            except (ValueError, UnicodeDecodeError):
                continue
            if isinstance(ev, dict):
                events.append(ev)
    return events


def _as_text(content):
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        parts = []
        for c in content:
            if isinstance(c, str):
                parts.append(c)
            elif isinstance(c, dict) and isinstance(c.get("text"), str):
                parts.append(c["text"])
        return "\n".join(parts)
    return ""


def _session_id(events, meta):
    sid = (meta.get("agent_notes") or {}).get("session_id")
    if isinstance(sid, str) and sid:
        return sid
    for ev in events:
        if isinstance(ev.get("sessionId"), str):
            return ev["sessionId"]
    return None


def _prompt_text(events):
    for ev in events:
        if ev.get("type") == "user" and isinstance(ev.get("message"), dict):
            return _as_text(ev["message"].get("content"))[:MAX_TEXT]
        if ev.get("type") == "queue-operation" and isinstance(ev.get("content"), str):
            return ev["content"][:MAX_TEXT]
    return ""


def _walk(events):
    """(Index, Ereignis, Anhang-Objekt oder None) in Reihenfolge."""
    for i, ev in enumerate(events):
        a = ev.get("attachment")
        yield i, ev, a if isinstance(a, dict) else None


def _tool_calls(events):
    """[(Index, Id, Name, Eingabe)] der Werkzeugaufrufe und {Id: Ergebnistext}."""
    calls, results = [], {}
    for i, ev in enumerate(events):
        msg = ev.get("message")
        if not isinstance(msg, dict) or not isinstance(msg.get("content"), list):
            continue
        for c in msg["content"]:
            if not isinstance(c, dict):
                continue
            if c.get("type") == "tool_use" and isinstance(c.get("name"), str):
                calls.append((i, c.get("id"), c["name"], c.get("input") if isinstance(c.get("input"), dict) else {}))
            elif c.get("type") == "tool_result":
                results[c.get("tool_use_id")] = _as_text(c.get("content"))[:MAX_TEXT]
    return calls, results


def _agent_actions(events, calls, memory_hit):
    """[(Index, Text)] dessen, was der Agent tut: Antworttexte und Eingaben von Edit/Write/MultiEdit/Bash. Eingaben, die das
    Gedächtnis selbst beschreiben, fehlen."""
    acts = []
    for i, ev in enumerate(events):
        msg = ev.get("message")
        if ev.get("type") == "assistant" and isinstance(msg, dict) and isinstance(msg.get("content"), list):
            for c in msg["content"]:
                if isinstance(c, dict) and c.get("type") == "text" and isinstance(c.get("text"), str):
                    acts.append((i, c["text"][:MAX_TEXT]))
    for i, _id, name, inp in calls:
        if name in ("Edit", "Write", "MultiEdit", "NotebookEdit"):
            if memory_hit(inp.get("file_path") or ""):
                continue
            parts = [inp.get(k) for k in ("new_string", "content")] + [
                e.get("new_string") for e in inp.get("edits", []) if isinstance(e, dict)]
            acts.append((i, "\n".join(p for p in parts if isinstance(p, str))[:MAX_TEXT]))
        elif name == "Bash":
            cmd = inp.get("command")
            if isinstance(cmd, str) and not memory_hit(cmd):
                acts.append((i, cmd[:MAX_TEXT]))
    return acts


def _picked_up(entries, acts, prompt_ids):
    """Welche Einträge (Liste von dicts mit text und `at`, Index der Ankunft) tauchen im späteren Tun wieder auf."""
    out = []
    for e in entries:
        own = idents(e["text"]) - prompt_ids
        if not own:
            continue
        need = min(2, len(own))
        seen = set()
        for i, text in acts:
            if i >= e["at"]:
                seen |= own & idents(text, code=True) | {t for t in own if t in text}
        if len(seen) >= need:
            out.append({"quelle": e["quelle"], "id": e.get("id"), "bezeichner": sorted(seen)[:12]})
    return out


# ---------------------------------------------------------------- ghosttree
def _hook_contexts(events):
    """{Hook-Ereignis: [(Index, Text)]} für SessionStart und UserPromptSubmit; Dopplungen zwischen additional_context und
    hook_success fallen weg."""
    out = {k: [] for k in HOOK_EVENTS}
    for i, _ev, a in _walk(events):
        if not a:
            continue
        event = a.get("hookEvent")
        if event not in HOOK_EVENTS:
            continue
        texts = []
        if a.get("type") == "hook_additional_context":
            texts = [_as_text(a.get("content"))]
        elif a.get("type") == "hook_success" and isinstance(a.get("stdout"), str):
            try:
                o = json.loads(a["stdout"][:MAX_LINE_BYTES])
            except ValueError:
                o = None
            ctx = ((o or {}).get("hookSpecificOutput") or {}).get("additionalContext") if isinstance(o, dict) else None
            if isinstance(ctx, str):
                texts = [ctx]
        for t in texts:
            t = t[:MAX_TEXT]
            if t.strip() and all(t != old for _j, old in out[event]):
                out[event].append((i, t))
    return out


def _hook_entries(text):
    """Einträge der Hook-Ausgabe: Listenpunkte „- [typ|…] …“ oder „- KN-12 [typ|…] …“ mit Fortsetzungszeilen."""
    items, cur = [], None
    for line in text.splitlines():
        if re.match(r"- (KN-\d+ )?\[", line):
            if cur:
                items.append("\n".join(cur))
            cur = [line]
        elif cur is not None and line.strip() and not line.startswith("#"):
            cur.append(line)
        elif cur is not None:
            items.append("\n".join(cur))
            cur = None
    if cur:
        items.append("\n".join(cur))
    return items[:MAX_ENTRIES]


def _open_db(db_path, root):
    p = safe_file(db_path, root)
    if p is None or p.stat().st_size > MAX_DB_BYTES:
        return None
    try:
        con = sqlite3.connect(f"file:{p}?mode=ro&immutable=1", uri=True)
        con.execute("select 1 from context_delivery_log limit 1")
        return con
    except sqlite3.Error:
        return None


def db_deliveries(run_dir, session_id):
    """Zustellungen dieser Sitzung aus dem Server der Kette (Schnappschuss nach der Sitzung): (Zeichen, [Eintrags-IDs], Texte) oder None."""
    if not session_id:
        return None
    db = Path(run_dir) / "memory" / "files" / "aux" / "gt" / "ghosttree.db"
    con = _open_db(db, Path(run_dir) / "memory")
    if con is None:
        return None
    try:
        rows = con.execute(
            "select via, kind, object_id, chars from context_delivery_log where session_key = ? and via in ('bootstrap','relevance')",
            (session_id,)).fetchall()
        ids = sorted({r[2] for r in rows if r[1] in ("knowledge", "runbook") and r[2]})
        texts = []
        for kid in ids:
            row = con.execute("select title, body from knowledge where id = ?", (kid,)).fetchone()
            if row:
                texts.append({"id": kid, "text": f"{row[0]}\n{row[1]}"[:MAX_STORED_TEXT]})
        return {"zeichen": sum(r[3] for r in rows), "eintraege": ids, "texte": texts}
    except sqlite3.Error:
        return None
    finally:
        con.close()


def _ghosttree(events, run_dir, meta, calls, results):
    hooks = _hook_contexts(events)
    arrived, per_source, entries, pointer = 0, {}, [], 0
    for event, key in HOOK_EVENTS.items():
        chars, n = 0, 0
        for i, text in hooks[event]:
            if POINTER.search(text):
                pointer += 1
            chars += len(text)
            items = _hook_entries(text)
            n += len(items)
            for it in items:
                m = re.match(r"- (?:KN-\d+ )?\[[^\]|]*\|[^\]|]*\|[^\]]*\]\s*", it)
                entries.append({"quelle": key, "text": it[m.end() if m else 0:][:MAX_STORED_TEXT], "at": i, "id": None,
                                "kopf": m.group(0).strip() if m else ""})
        per_source[key] = {"zeichen": chars, "eintraege": n}
        arrived += chars
    sid = _session_id(events, meta)
    db = db_deliveries(run_dir, sid)
    if db is None:
        status = "ohne_db"
        conf = {"status": status, "transcript_zeichen": arrived}
    else:
        status = "bestaetigt" if db["zeichen"] == arrived else "abweichend"
        conf = {"status": status, "transcript_zeichen": arrived, "db_zeichen": db["zeichen"], "db_eintraege": db["eintraege"]}
        for t in db["texte"]:
            entries.append({"quelle": "db", "text": t["text"], "at": 0, "id": t["id"]})
    # gesucht
    searched, retrieved = [], []
    for i, cid, name, inp in calls:
        if name.startswith("mcp__ghosttree__context_") and name.rsplit("_", 1)[-1] in ("search", "get"):
            res = results.get(cid, "")
            searched.append({"werkzeug": name.replace("mcp__ghosttree__", ""), "ziel": json.dumps(inp, ensure_ascii=False)[:200]})
            retrieved.append({"quelle": "abruf", "text": res[:MAX_STORED_TEXT], "at": i, "id": None, "zeichen": len(res)})
    nachladen = {"zeichen": 0, "anzahl": 0}
    for _i, _ev, a in _walk(events):
        if a and a.get("type") == "hook_additional_context" and str(a.get("hookEvent")) == "PreToolUse":
            nachladen["zeichen"] += len(_as_text(a.get("content")))
            nachladen["anzahl"] += 1
    n_entries = sum(v["eintraege"] for v in per_source.values())
    return {
        "angekommen": {"zeichen": arrived, "eintraege": n_entries, "zeiger": pointer, "quellen": per_source},
        "bestaetigung": conf,
        "nachladen": nachladen,
        "gesucht": {"anzahl": len(searched), "aufrufe": searched[:50], "abgerufene_zeichen": sum(r["zeichen"] for r in retrieved)},
        "_entries": entries, "_retrieved": retrieved, "_memory_hit": lambda s: False,
    }


# ---------------------------------------------------------------- native und md
def _instruction_files(events):
    out = []
    for i, _ev, a in _walk(events):
        if a and a.get("type") == "instructions" and isinstance(a.get("files"), list):
            for f in a["files"]:
                if isinstance(f, dict) and isinstance(f.get("path"), str):
                    out.append((i, f["path"], str(f.get("type") or ""), _as_text(f.get("content"))))
    return out


def _is_native_path(p):
    return bool(re.search(r"(^|/)\.claude/projects/[^/]+/memory(/|$)", p))


def _is_md_path(p):
    return bool(re.search(r"CLAUDE\.md|agent-notes\.md", p))


def _accesses(calls, results, is_mem_path, known):
    """Lesende Zugriffe auf Gedächtnispfade: [{werkzeug, ziel, zeichen, text, at}]. Ein Bash-Aufruf liefert oft mehr als die
    Notiz (`cat notes.md && cat *.go`): gezählt wird dort der Stand der Datei zu Sitzungsbeginn (`known`, Basisname -> Text aus
    dem Schnappschuss des Vorschritts), sofern ihre erste Zeile im Ergebnis steht, sonst nichts."""
    out = []
    for i, cid, name, inp in calls:
        flat = json.dumps(inp, ensure_ascii=False)
        if not is_mem_path(flat):
            continue
        if name in ("Edit", "Write", "MultiEdit", "NotebookEdit"):
            continue
        res = results.get(cid, "")
        if name == "Bash":
            cmd = str(inp.get("command") or "")
            if WRITE_REDIR.search(cmd) or not READ_VERBS.search(cmd):
                continue
            texts = []
            for base, text in known.items():
                first = next((ln.strip() for ln in text.splitlines() if ln.strip()), "")
                if base in cmd and first and first in res:
                    texts.append(text)
            res = "\n".join(texts)
        elif name not in ("Read", "Grep", "Glob", "LS"):
            continue
        out.append({"werkzeug": name, "ziel": flat[:200], "zeichen": len(res), "text": res[:MAX_STORED_TEXT], "at": i})
    return out


def _previous_run(out_dir, meta):
    """Lauf-Verzeichnis des Vorschritts der Kette (dessen Schnappschuss wurde eingesetzt) oder None."""
    if not out_dir or not meta.get("index"):
        return None
    runs = Path(out_dir) / "runs"
    prefix = str(meta.get("chain", "")).replace("+", "-") + f"-p{int(meta['index']) - 1:03d}-a"
    best = None
    try:
        names = sorted(os.listdir(runs))
    except OSError:
        return None
    for n in names:
        if n.startswith(prefix):
            m = safe_file(runs / n / "meta.json", runs / n)
            if m is None:
                continue
            try:
                pm = json.loads(m.read_text())
            except ValueError:
                continue
            if pm.get("outcome") and pm.get("outcome") != "infrastruktur":
                best = runs / n
    return best


def _read_small(path, root, cap=2_000_000):
    p = safe_file(path, root)
    if p is None or p.stat().st_size > cap:
        return ""
    return p.read_text(errors="replace")


def _file_memory(events, calls, results, arm, out_dir, meta):
    mem_arm = arm
    is_path = _is_native_path if mem_arm == "native" else _is_md_path
    arrived_files, entries = [], []
    fixed = 0
    for i, path, typ, content in _instruction_files(events):
        if mem_arm == "native" and (typ == "AutoMem" or _is_native_path(path)):
            arrived_files.append({"pfad": path, "zeichen": len(content)})
            for e in split_entries(content):
                entries.append({"quelle": "geladen", "text": e[:MAX_STORED_TEXT], "at": i, "id": None})
        elif mem_arm == "md" and typ == "Project" and path.endswith("CLAUDE.md"):
            arrived_files.append({"pfad": path, "zeichen": len(content)})
            for e in split_entries(content):
                entries.append({"quelle": "geladen", "text": e[:MAX_STORED_TEXT], "at": i, "id": None})
        else:
            fixed += len(content)
    prev = _previous_run(out_dir, meta)
    known = _known_files(prev, mem_arm) if prev is not None else {}
    for f in arrived_files:
        known.pop(Path(f["pfad"]).name, None)  # schon als geladene Datei gezählt
    acc = _accesses(calls, results, is_path, known)
    read_chars = sum(a["zeichen"] for a in acc)
    for a in acc:
        for e in split_entries(a["text"]):
            entries.append({"quelle": "gelesen", "text": e[:MAX_STORED_TEXT], "at": a["at"], "id": None})
    loaded = sum(f["zeichen"] for f in arrived_files)
    # Abgleich mit dem eingesetzten Stand: was lag zu Beginn der Sitzung im Gedächtnis?
    expected = None
    if prev is not None:
        files = prev / "memory" / "files"
        if mem_arm == "md":
            expected = len(_read_small(files / "work" / "CLAUDE.md", prev))
        else:
            expected = sum(len(_read_small(q, prev)) for q, _l in _safe_walk_files(files / "home" / ".claude" / "projects")
                           if q.name == "MEMORY.md") if (files / "home" / ".claude" / "projects").is_dir() else 0
    if expected is None:
        conf = {"status": "ohne_schnappschuss", "geladen_zeichen": loaded}
    else:
        ok = (expected == 0) == (loaded == 0)
        conf = {"status": "bestaetigt" if ok else "abweichend", "geladen_zeichen": loaded, "erwartet_zeichen": expected}
    return {
        "angekommen": {"zeichen": loaded + read_chars, "eintraege": len(entries), "geladen_zeichen": loaded,
                       "gelesen_zeichen": read_chars, "dateien": arrived_files},
        "bestaetigung": conf,
        "gesucht": {"anzahl": len(acc), "aufrufe": [{"werkzeug": a["werkzeug"], "ziel": a["ziel"]} for a in acc[:50]],
                    "abgerufene_zeichen": read_chars},
        "vorlauf_zeichen": fixed,
        "_entries": entries, "_retrieved": [], "_memory_hit": is_path,
    }


def _known_files(prev, arm):
    """{Basisname: Text} der Gedächtnisdateien im Schnappschuss des Vorschritts."""
    files = prev / "memory" / "files"
    out = {}
    if not files.is_dir():
        return out
    for q, _l in _safe_walk_files(files):
        rel = q.relative_to(files).as_posix()
        ok = rel in ("work/CLAUDE.md", "work/docs/agent-notes.md") if arm == "md" else bool(re.search(r"^home/\.claude/projects/[^/]+/memory/", rel))
        if ok:
            out[q.name] = _read_small(q, prev)
    return out


def _safe_walk_files(root):
    from ._harness import safe_walk
    for p, is_link in safe_walk(root):
        if not is_link:
            yield p, is_link


# ---------------------------------------------------------------- Zusammenbau
def scan_run(run_dir, out_dir=None):
    """manip.json-Inhalt eines Laufs. Ohne Transkript: {"fehler": ...} (die Auswertung zählt den Lauf dann als ohne Daten)."""
    run_dir = Path(run_dir)
    mp = safe_file(run_dir / "meta.json", run_dir)
    if mp is None:
        return {"version": MANIP_VERSION, "fehler": "meta.json fehlt"}
    meta = json.loads(mp.read_text())
    base = {"version": MANIP_VERSION, "run_id": meta.get("run_id"), "arm": meta.get("arm"), "index": meta.get("index"),
            "position": meta.get("position"), "pr": meta.get("pr")}
    events = read_transcript(run_dir)
    if events is None:
        return {**base, "fehler": "Transkript fehlt oder zu groß"}
    arm = meta.get("arm", "")
    calls, results = _tool_calls(events)
    prompt_ids = idents(_prompt_text(events))
    if arm.startswith("ghosttree"):
        part = _ghosttree(events, run_dir, meta, calls, results)
        if arm == "ghosttree+native":
            nat = _file_memory(events, calls, results, "native", out_dir, meta)
            part["native"] = {"angekommen": nat["angekommen"], "bestaetigung": nat["bestaetigung"], "gesucht": nat["gesucht"]}
            part["_entries"] += nat["_entries"]
            part["_memory_hit"] = nat["_memory_hit"]
    elif arm in ("native", "md"):
        part = _file_memory(events, calls, results, arm, out_dir, meta)
    else:
        part = {"angekommen": {"zeichen": 0, "eintraege": 0}, "bestaetigung": {"status": "nicht_anwendbar"},
                "gesucht": {"anzahl": 0, "aufrufe": [], "abgerufene_zeichen": 0}, "_entries": [], "_retrieved": [],
                "_memory_hit": lambda s: False}
    entries, retrieved, hit = part.pop("_entries"), part.pop("_retrieved"), part.pop("_memory_hit")
    acts = _agent_actions(events, calls, hit)
    picked = _picked_up([e for e in entries if e["quelle"] != "db"] + retrieved, acts, prompt_ids)
    texts = [{"quelle": e["quelle"], "id": e.get("id"), "text": e["text"]} for e in entries]
    texts += [{"quelle": e["quelle"], "id": None, "text": e["text"]} for e in retrieved]
    part["aufgegriffen"] = {"eintraege": len(picked), "von": len(entries) - sum(1 for e in entries if e["quelle"] == "db") + len(retrieved),
                            "details": picked[:50]}
    part["eintraege"] = texts[:MAX_ENTRIES]
    return {**base, **part}


def write_manip(run_dir, out_dir=None):
    data = scan_run(run_dir, out_dir)
    tmp = Path(run_dir) / f"manip.json.{os.getpid()}.tmp"
    tmp.write_text(json.dumps(data, indent=2, ensure_ascii=False))
    os.replace(tmp, Path(run_dir) / "manip.json")
    return data


def write_all(out_dir, force=False):
    """manip.json für jeden Lauf unter <out_dir>/runs, dem es fehlt (force: alle). Liefert die Zahl der geschriebenen."""
    runs = Path(out_dir) / "runs"
    n = 0
    for name in sorted(os.listdir(runs)) if runs.is_dir() else []:
        rd = runs / name
        if rd.is_symlink() or not rd.is_dir():
            continue
        if force or not (rd / "manip.json").exists():
            write_manip(rd, out_dir)
            n += 1
    return n


def load_manip(run_dir):
    p = safe_file(Path(run_dir) / "manip.json", run_dir)
    if p is None or p.stat().st_size > 32 * 1024 * 1024:
        return None
    try:
        data = json.loads(p.read_text())
    except ValueError:
        return None
    return data if isinstance(data, dict) and data.get("version") == MANIP_VERSION else None
