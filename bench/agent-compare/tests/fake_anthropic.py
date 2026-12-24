"""Schein-Upstream für Tests der echten Arme: spricht die Messages-API von Anthropic auf Loopback, ohne Modell und ohne Kosten.

Er ersetzt nur das Modell hinter dem Proxy des Harness; Claude Code, ctx und der Container laufen echt. Ein Lauf des Agenten ist
ein festes Drehbuch: eine Datei schreiben (Write), bei ghosttree eine Notiz ablegen (context_remember), dann Schluss. Anfragen des
Destillierers (System-Text „Extract only durable knowledge“) bekommen einen Eintrag mit `distill_marker` im Titel, zitiert aus dem
ersten Abschnitt des Textes (so kommt ein destillierter Eintrag zustande), alles andere Text."""
import json
import re
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

USAGE = {"input_tokens": 100, "output_tokens": 20, "cache_creation_input_tokens": 10, "cache_read_input_tokens": 5}


def _text(req):
    out = []
    for m in req.get("messages") or []:
        c = m.get("content")
        out.append(c if isinstance(c, str) else json.dumps(c))
    return "\n".join(out)


def _system(req):
    s = req.get("system")
    return s if isinstance(s, str) else json.dumps(s or "")


class Fake:
    def __init__(self, marker="MERKE-ES", distill_marker="DESTILLAT-MARKE"):
        self.requests = []
        self.marker = marker
        self.distill_marker = distill_marker
        self.lock = threading.Lock()
        self.server = None

    def script(self, req):
        """Antwort-Blöcke für diese Anfrage (Liste von content-Blöcken) und stop_reason."""
        tools = {t.get("name") for t in req.get("tools") or []}
        msgs = req.get("messages") or []
        # Claude Code fasst Antworten zusammen: fertige Schritte zählen die tool_result-Blöcke, nicht die Antworten
        turns = sum(1 for m in msgs for b in (m.get("content") if isinstance(m.get("content"), list) else [])
                    if isinstance(b, dict) and b.get("type") == "tool_result")
        sysmsg = _system(req)
        if "Extract only durable knowledge" in sysmsg:
            m = re.search(r"\[chunk (\d+), \w+\]\n([^\n]{20,})", _text(req))
            items = []
            if m:
                items.append({"type": "pitfall", "title": f"{self.distill_marker} {m.group(2)[:40]}",
                              "body": f"{self.distill_marker}: Beobachtung zur Aufgabe „{m.group(2)[:40]}“, nicht aus dem Code ablesbar.",
                              "chunk_seq": int(m.group(1)), "quote": m.group(2)[:40]})
            return [{"type": "text", "text": json.dumps({"items": items})}], "end_turn"
        if not tools or "Write" not in tools:
            return [{"type": "text", "text": "ok"}], "end_turn"
        task = "Aufgabe"
        full_user = _text(req)
        steps = [("Write", {"file_path": "/work/agent_note.txt", "content": f"Notiz des Agenten\n{task[:80]}\n"}),
                 ("Write", {"file_path": "/home/agent/stray.txt", "content": "Streudatei im HOME\n"})]
        if "docs/agent-notes.md" in full_user:  # Arm md: der feste Zusatz im Aufgabentext verlangt Notizdateien
            steps.append(("Write", {"file_path": "/work/docs/agent-notes.md", "content": f"{self.marker}: Notiz des md-Arms\n"}))
        if "MEMORY.md" in sysmsg:  # Auto-Memory ist an (Arm native): der Agent legt seine Notiz im Gedächtnisordner ab
            steps.append(("Write", {"file_path": "/home/agent/.claude/projects/-work/memory/MEMORY.md",
                                    "content": f"- {self.marker}: Notiz der Auto-Memory\n"}))
        if "mcp__ghosttree__context_remember" in tools:
            steps.append(("mcp__ghosttree__context_remember", {
                "type": "pitfall", "title": f"{self.marker} Zähler normalisieren", "scope_hint": "project",
                "body": f"{self.marker}: Wörter werden klein geschrieben und getrimmt, bevor sie gezählt werden."}))
        if turns < len(steps):
            name, inp = steps[turns]
            return [{"type": "tool_use", "id": f"toolu_{turns:02d}{'x' * 20}", "name": name, "input": inp}], "tool_use"
        return [{"type": "text", "text": "Fertig."}], "end_turn"

    def handler(self):
        fake = self

        class H(BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def do_POST(self):
                body = json.loads(self.rfile.read(int(self.headers.get("content-length") or 0)))
                with fake.lock:
                    fake.requests.append({"path": self.path, "model": body.get("model"), "system": _system(body)[:200],
                                          "tools": len(body.get("tools") or []), "stream": bool(body.get("stream"))})
                if self.path.startswith("/v1/messages/count_tokens"):
                    return self._json({"input_tokens": 100})
                blocks, stop = fake.script(body)
                msg = {"id": "msg_fake", "type": "message", "role": "assistant", "model": body.get("model"), "content": blocks,
                       "stop_reason": stop, "stop_sequence": None, "usage": dict(USAGE)}
                if not body.get("stream"):
                    return self._json(msg)
                self.send_response(200)
                self.send_header("content-type", "text/event-stream")
                self.end_headers()

                def ev(name, data):
                    self.wfile.write(f"event: {name}\ndata: {json.dumps(data)}\n\n".encode())
                ev("message_start", {"type": "message_start", "message": {**msg, "content": [], "stop_reason": None,
                                                                          "usage": {**USAGE, "output_tokens": 1}}})
                for i, b in enumerate(blocks):
                    if b["type"] == "text":
                        ev("content_block_start", {"type": "content_block_start", "index": i, "content_block": {"type": "text", "text": ""}})
                        ev("content_block_delta", {"type": "content_block_delta", "index": i, "delta": {"type": "text_delta", "text": b["text"]}})
                    else:
                        ev("content_block_start", {"type": "content_block_start", "index": i,
                                                   "content_block": {**b, "input": {}}})
                        ev("content_block_delta", {"type": "content_block_delta", "index": i,
                                                   "delta": {"type": "input_json_delta", "partial_json": json.dumps(b["input"])}})
                    ev("content_block_stop", {"type": "content_block_stop", "index": i})
                ev("message_delta", {"type": "message_delta", "delta": {"stop_reason": stop, "stop_sequence": None},
                                     "usage": {"output_tokens": USAGE["output_tokens"]}})
                ev("message_stop", {"type": "message_stop"})

            def _json(self, obj):
                raw = json.dumps(obj).encode()
                self.send_response(200)
                self.send_header("content-type", "application/json")
                self.send_header("content-length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

        return H

    def start(self):
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), self.handler())
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        return f"http://127.0.0.1:{self.server.server_address[1]}"

    def stop(self):
        if self.server:
            self.server.shutdown()
            self.server.server_close()
