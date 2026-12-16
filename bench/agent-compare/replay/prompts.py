"""Entschärfte Aufgabentexte (Schritt `prompts`): aus PR-Titel und -Text ein Auftrag ohne Lösungshinweise.

Ein Modell schreibt den Text nach einer festen, versionierten Rubrik (`rubrik/aufgabentext-v1.md`, generisch, ohne Inhalte der
Zielrepos). Die Anfragen gehen über den Bench-Proxy (Standard `http://127.0.0.1:18320/v1/messages`, Modell `claude-sonnet-5-5`);
nie mit Sitzungs-Tokens, nur mit dem Platzhalter-Schlüssel des Proxys. Höchstens zwei Anfragen gleichzeitig, Wiederholung bei 429/529
und Netzfehlern. Je PR entstehen privat (alle Varianten teilen sie):

  prompts/pr<N>.txt    der Auftragstext
  prompts/pr<N>.json   Rubrik-Hash, Text-Hash, Modell, Verbrauch, Versuche, mechanische Befunde

Mechanisch geprüft wird danach (und bei einem Treffer neu gefragt, mit dem Befund im Auftrag): Codeblöcke, Pfade und Dateinamen der
geänderten Nicht-Test-Dateien, Namen der Fail-to-Pass-Tests. Bleibt ein Befund nach den Versuchen stehen, steht `markiert` im
Protokoll und `tasks` nimmt den Text nicht auf. Der Text ersetzt nur den Auftrag; bei Klasse II hängt der Vertrag wie im Schema
(`Task.agent_text`) separat daran."""
from __future__ import annotations

import hashlib
import http.client
import json
import re
import time
import urllib.parse
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from . import common as c

RUBRIK = Path(__file__).resolve().parent / "rubrik" / "aufgabentext-v1.md"
PROXY_URL = "http://127.0.0.1:18320/v1/messages"
MODEL = "claude-sonnet-5-5"
MAX_PARALLEL = 2
MAX_BODY = 12000
MAX_WORDS = 400  # weiche Grenze: die Rubrik sagt 300, 20 Prozent Spielraum; länger ist ein Befund (neue Anfrage)
MAX_TOKENS = 4000
RETRY_STATUS = {429, 500, 502, 503, 504, 529}
FENCE = re.compile(r"```|~~~")
TEST_NAME = re.compile(r"\bTest[A-Z_]\w*")
GENERIC_NAMES = {"readme.md", "go.mod", "go.sum", "package.json", "package-lock.json", "makefile", "dockerfile", "changelog.md"}


def rubrik_text(path=RUBRIK):
    return Path(path).read_text()


def rubrik_sha(path=RUBRIK):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def sha(text):
    return hashlib.sha256(text.encode()).hexdigest()


def post_messages(url, payload, timeout=300):
    """POST an den Proxy; (Status, Rumpf als Dict oder None). Netzfehler werden zu Status 0."""
    u = urllib.parse.urlparse(url)
    conn = http.client.HTTPConnection(u.hostname, u.port or 80, timeout=timeout)
    try:
        conn.request("POST", u.path or "/", body=json.dumps(payload),
                     headers={"content-type": "application/json", "x-api-key": "none", "anthropic-version": "2023-06-01"})
        resp = conn.getresponse()
        raw = resp.read()
        try:
            return resp.status, json.loads(raw)
        except ValueError:
            return resp.status, None
    except (OSError, http.client.HTTPException):
        return 0, None
    finally:
        conn.close()


def ask(url, model, system, user, post=post_messages, retries=8, sleep=time.sleep):
    """Eine Anfrage mit Wiederholung bei 429/529/5xx/Netzfehler (wachsende Wartezeit). Gibt (Text, Verbrauch, stop_reason) zurück."""
    payload = {"model": model, "max_tokens": MAX_TOKENS, "temperature": 0.2, "system": system,
               "messages": [{"role": "user", "content": user}]}
    for attempt in range(retries + 1):
        status, body = post(url, payload)
        if status == 200 and body:
            text = "".join(b.get("text", "") for b in body.get("content", []) if b.get("type") == "text").strip()
            u = body.get("usage") or {}
            return text, {k: int(u.get(k) or 0) for k in ("input_tokens", "output_tokens", "cache_creation_input_tokens",
                                                          "cache_read_input_tokens")}, body.get("stop_reason")
        if status not in RETRY_STATUS and status != 0:
            raise RuntimeError(f"Proxy antwortet mit {status}: {str(body)[:200]}")
        if attempt == retries:
            raise RuntimeError(f"Proxy nach {retries + 1} Versuchen nicht erreichbar (zuletzt {status})")
        sleep(min(60, 2 ** attempt + attempt))


def user_message(title, body, klasse, feedback=""):
    parts = [f"PR-Titel:\n{title.strip()}", f"PR-Beschreibung:\n{(body or '').strip()[:MAX_BODY] or '(leer)'}"]
    if klasse == "II":
        parts.append("Hinweis: Ein Schnittstellenvertrag mit den Signaturen wird dem Auftrag separat angehängt. "
                     "Nenne darin keine Namen, Signaturen oder Typen.")
    if feedback:
        parts.append("Dein letzter Entwurf verstieß gegen die Rubrik: " + feedback + " Schreibe den Auftrag neu, kürzer und ohne diesen Verstoß.")
    parts.append("Schreibe jetzt nur den Auftragstext nach der Rubrik.")
    return "\n\n".join(parts)


def leak_flags(text, nontest_paths, f2p_tests):
    """Mechanische Befunde: Codeblöcke, Pfade/Dateinamen der Lösung, Namen der Fail-to-Pass-Tests, Länge über der Rubrik."""
    flags = []
    if len(text.split()) > MAX_WORDS:
        flags.append(f"zu lang ({len(text.split())} Wörter, höchstens {MAX_WORDS})")
    if FENCE.search(text):
        flags.append("Codeblock")
    low = text.lower()
    for p in nontest_paths:
        base = p.rsplit("/", 1)[-1]
        if p.lower() in low:
            flags.append(f"Pfad {p}")
        elif base.lower() not in GENERIC_NAMES and len(base) >= 5 and re.search(r"(?<![\w.-])" + re.escape(base.lower()) + r"(?![\w-])", low):
            flags.append(f"Dateiname {base}")
    for m in sorted(set(TEST_NAME.findall(text))):
        flags.append(f"Testname {m}")
    for t in f2p_tests:
        name = t.split("::", 1)[-1].split("/", 1)[0]
        if len(name) >= 20 and name.lower() in low:
            flags.append("Testname (aus der Fail-to-Pass-Liste)")
    return sorted(set(flags))


def load_pr_text(slug, pr, fetch=None):
    f = c.repo_dir(slug) / "texts" / f"{pr}.json"
    if f.exists():
        d = json.loads(f.read_text())
        return d.get("title", ""), d.get("body", "")
    if fetch is None:
        raise FileNotFoundError(f"kein PR-Text für {pr}: {f}")
    d = fetch(slug, pr)
    f.parent.mkdir(parents=True, exist_ok=True)
    f.write_text(json.dumps(d, ensure_ascii=False))
    return d.get("title", ""), d.get("body", "")


def gh_fetch(slug, pr):
    import subprocess
    r = subprocess.run(["gh", "pr", "view", str(pr), "--repo", c.base_slug(slug), "--json", "title,body"], capture_output=True,
                       text=True, check=True, stdin=subprocess.DEVNULL, timeout=120)
    return json.loads(r.stdout)


def generate_one(slug, cand, klasse, f2p_tests, url=PROXY_URL, model=MODEL, post=post_messages, rubrik=RUBRIK, max_tries=3, sleep=time.sleep,
                 fetch=gh_fetch):
    """Erzeugt (oder erneuert) Text und Protokoll einer Aufgabe. Gibt das Protokoll zurück."""
    out = c.repo_dir(slug) / "prompts"
    out.mkdir(parents=True, exist_ok=True)
    txt, meta = out / f"pr{cand['pr']}.txt", out / f"pr{cand['pr']}.json"
    rsha = rubrik_sha(rubrik)
    if txt.exists() and meta.exists():
        old = json.loads(meta.read_text())
        if (old.get("rubrik_sha256") == rsha and old.get("model") == model and old.get("klasse") == klasse
                and old.get("text_sha256") == sha(txt.read_text()) and old.get("befund") == [] and old.get("max_tokens") == MAX_TOKENS
                and len(txt.read_text().split()) <= MAX_WORDS):
            return {**old, "wiederverwendet": True}
    title, body = load_pr_text(slug, cand["pr"], fetch)
    nontest = [p for p in cand["paths"] if not c.is_test_path(p) and not c.is_generated(p)]
    system = rubrik_text(rubrik)
    usage = {"input_tokens": 0, "output_tokens": 0, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0, "anfragen": 0}
    feedback, flags, text, tries = "", [], "", []
    for attempt in range(max_tries):
        text, u, stop = ask(url, model, system, user_message(title, body, klasse, feedback), post=post, sleep=sleep)
        for k, v in u.items():
            usage[k] += v
        usage["anfragen"] += 1
        flags = leak_flags(text, nontest, f2p_tests) if text else ["leer"]
        if stop == "max_tokens":
            flags = sorted({*flags, "abgeschnitten (zu lang)"})
        tries.append(flags)
        if not flags:
            break
        feedback = "; ".join(flags[:6]) + "."
    if text:
        txt.write_text(text.rstrip() + "\n")
    rec = {"pr": cand["pr"], "klasse": klasse, "rubrik_sha256": rsha, "model": model, "text_sha256": sha(txt.read_text()) if text else None,
           "verbrauch": usage, "max_tokens": MAX_TOKENS, "versuche": len(tries), "befund_je_versuch": tries, "befund": flags,
           "state": "markiert" if flags else "entschärft", "roh_titel_sha256": sha(title), "roh_text_sha256": sha(body or "")}
    meta.write_text(json.dumps(rec, indent=1, ensure_ascii=False, sort_keys=True))
    return rec


def run(slug, chain, classes, f2p_by_pr, jobs=MAX_PARALLEL, log=c.log, **kw):
    """Texte aller Aufgaben der Kette. `classes` {pr: Klasse}, `f2p_by_pr` {pr: [Testnamen]}. Höchstens zwei Anfragen gleichzeitig."""
    jobs = max(1, min(jobs, MAX_PARALLEL))

    def one(cd):
        try:
            rec = generate_one(slug, cd, classes[cd["pr"]], f2p_by_pr.get(cd["pr"], []), **kw)
            log(f"  PR {cd['pr']}: {rec['state']} {rec.get('befund') or ''} {'(wiederverwendet)' if rec.get('wiederverwendet') else ''}")
            return cd["pr"], rec
        except Exception as ex:
            log(f"  PR {cd['pr']}: FEHLER {ex!r}"[:300])
            return cd["pr"], {"pr": cd["pr"], "state": "fehler", "fehler": str(ex)[:300]}

    with ThreadPoolExecutor(max_workers=jobs) as ex:
        return dict(ex.map(one, chain))


def totals(recs):
    tot = {"input_tokens": 0, "output_tokens": 0, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0, "anfragen": 0}
    for r in recs:
        if r.get("wiederverwendet"):
            continue
        for k in tot:
            tot[k] += (r.get("verbrauch") or {}).get(k, 0)
    return tot
