"""Echte Arme des PR-Replays in der Container-Sandbox (B4): Agent, Hintergrundarbeit und Dienste einer Kette.

Je Kette (Arm x Wiederholung) gibt es unter `chains/<arm>-<r>/`:
  home, work, aux   vom Runner (replay/runner.py)
  sock/             Unix-Sockets: `model.sock` (Modell-Proxy des Harness) und `gt.sock` (ghosttree-Server der Kette)
  gt-config/        llm.json, key und Konfiguration des Clients des Servers; vom Harness geschrieben, für Container nur lesbar
  gt-home/          HOME des Servers und der Werkzeugschritte auf seiner Datenbank (serve.log; die Konfiguration liegt davon getrennt in gt-config)
  in/               Beschreibungen der Sandboxen (sandbox.py)
  gocache-warm/     vorgewärmter Go-Cache, nur vom Host befüllt und nie in einen Agenten eingehängt

Jede Sitzung läuft in einem frischen Container ohne Netz (`sandbox.ContainerSandbox`, `guarded`: Probe, Agent, Probe in
frischer Instanz). Der Modellzugang ist ein Unix-Socket zum Proxy; der Agent trägt ein Laufkennzeichen, keinen Schlüssel.
Der ghosttree-Server der Kette läuft in einem zweiten Container ohne Netz, erreichbar nur über `gt.sock`, mit der Datenbank
unter `aux/gt`. Er läuft nur während einer Sitzung und der Hintergrundarbeit und ruht, bevor der Runner das Gedächtnis kopiert.
Seine Modellaufrufe (Destiller, Gärtner) gehen über denselben Proxy mit einem eigenen Kennzeichen und zählen zur Phase
`background`; die Aufrufe des Agenten zählen zu `session`.

Alles, was in `home`, `work` und `gt-home` liegt, hat ein Agent oder ein Server mit Agentendaten geschrieben und gilt als feindlich:
der Host liest daraus nur reguläre Dateien (safe_file/safe_walk) und führt nichts davon aus."""
from __future__ import annotations

import hashlib
import http.client
import json
import os
import re
import secrets
import shutil
import socket
import subprocess
import time
from dataclasses import dataclass, field
from pathlib import Path

from ._harness import IsolationError, bench, require_real_dirs, rm_tree, safe_walk, sbx
from .gitstate import SandboxGit, prepare_clone
from .interfaces import AgentResult, CtxWatchBackground, InfraError, NullBackground
from .runner import init_home

import modelproxy  # noqa: E402  (harness/ steht nach dem Import von _harness im Suchpfad)

DEFAULT_MODEL = "claude-haiku-5-5"
WORK_DIR = "/work"
GT_PORT = 18474  # Port des Servers im Netz der Sandbox (jeder Container hat ein eigenes Netz ohne Verbindung nach außen)
GT_URL = f"http://127.0.0.1:{GT_PORT}"
CTX_DIR = "/opt/bench/ctx-bin"
GOCACHE_DIR = "/var/cache/gocache"
GOWARM = "/opt/gowarm/cache"
GT_DATA = "/gt"
GT_CONFIG = "/gt-config"  # XDG_CONFIG_HOME der Dienstseite: llm.json, key und die Konfiguration des Clients
GT_DB = f"{GT_DATA}/ghosttree.db"
SERVER_LISTEN = "127.0.0.1:8474"
PHASE_SESSION, PHASE_BACKGROUND = modelproxy.PHASE_SESSION, "background"
USAGE_FIELDS = ("requests", *modelproxy.Usage.FIELDS)
GO_CACHE_ENTRY = re.compile(r"[0-9a-f]{2}/[0-9a-f]{64}-[ad]|trim\.txt|README|testexpire\.txt")
# PATH der Werkzeugschritte: keine Einträge im beschreibbaren HOME des Agenten
TRUSTED_PATH = [CTX_DIR, "/usr/local/go/bin", "/usr/local/bin", "/usr/bin", "/bin"]

SERVE_SH = f"""#!/bin/bash
# Dienst-Container des ghosttree-Arms: ctx serve auf Loopback, davor ein Unix-Socket (gt.sock) für die Sitzungen, dahinter ein
# Unix-Socket zum Modell-Proxy als 127.0.0.1:{sbx.PROXY_PORT} für Destiller und Gärtner. SIGTERM beendet ctx serve geordnet.
set -u
socat "TCP-LISTEN:{sbx.PROXY_PORT},bind=127.0.0.1,fork,reuseaddr" "UNIX-CONNECT:{sbx.RUN_DIR}/model.sock" &
MODEL_FWD=$!
{CTX_DIR}/ctx serve --db {GT_DB} --listen {SERVER_LISTEN} --explain off >"$HOME/serve.log" 2>&1 &
CTX=$!
socat "UNIX-LISTEN:{sbx.RUN_DIR}/gt.sock,fork,mode=600,unlink-early" "TCP:{SERVER_LISTEN}" &
GT_FWD=$!
trap 'kill -TERM "$CTX" 2>/dev/null; wait "$CTX"; kill "$GT_FWD" "$MODEL_FWD" 2>/dev/null; exit 0' TERM INT
wait "$CTX"
kill "$GT_FWD" "$MODEL_FWD" 2>/dev/null
"""


@dataclass
class RealConfig:
    """Einstellungen der echten Läufe. `model` ist das Modell der Sitzungen und der Hintergrundarbeit; die gewertete
    Messung nimmt ein anderes als die Probeläufe, darum ist es hier ein Parameter und nirgends fest."""
    ctx_bin: Path  # Verzeichnis mit der Linux-Binärdatei `ctx` (build_ctx)
    model: str = DEFAULT_MODEL
    image: str | None = None
    session_timeout: int = 1800
    tool_timeout: int = 600
    max_turns: int = 80
    upstream: str | None = None  # None: BENCH_UPSTREAM_URL oder die Anthropic-API (Tests: ein Schein-Upstream auf Loopback)
    key_env: str | None = None  # Name der Umgebungsvariablen mit dem Schlüssel des Proxys (BENCH_UPSTREAM_KEY_ENV)
    models: str | None = None  # reguläre Erlaubnisliste des Proxys (BENCH_PROXY_MODELS)
    auth_style: str | None = None
    price: tuple | None = None  # USD je Million Token: (Eingabe, Ausgabe, Cache lesen, Cache schreiben); None: keine Kosten in USD
    steps: tuple = ("watch", "distill", "garden")  # Hintergrundarbeit des ghosttree-Arms, in dieser Reihenfolge
    distill_limit: int = 50
    garden_limit: int = 20
    garden_max_usd: float = 0.5
    max_requests: int | None = None
    max_tokens: int | None = None
    limits: dict = field(default_factory=lambda: {"cpus": 4, "memory": "8g", "pids": 2048})
    server_limits: dict = field(default_factory=lambda: {"cpus": 2, "memory": "4g", "pids": 1024})
    extra_probe_targets: tuple = ()  # (("host", port), ...)

    def __post_init__(self):
        self.ctx_bin = Path(self.ctx_bin).resolve()
        if self.price is not None and (len(self.price) != 4 or any(p < 0 for p in self.price)):
            raise ValueError("price: (Eingabe, Ausgabe, Cache lesen, Cache schreiben), USD je Million Token")
        for step in self.steps:
            if step not in ("watch", "distill", "garden"):
                raise ValueError(f"unbekannter Schritt der Hintergrundarbeit: {step!r}")

    def container_kw(self):
        return {"image": self.image} if self.image else {}


def build_ctx(repo_root, dest_dir):
    """Baut `ctx` aus dem Checkout (statisch, Linux, Architektur des Hosts) nach dest_dir/ctx und liefert dest_dir."""
    dest = Path(dest_dir)
    dest.mkdir(parents=True, exist_ok=True)
    env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "HOME": os.environ.get("HOME", "/nonexistent"), "CGO_ENABLED": "0",
           "GOOS": "linux"}
    for name in ("GOPATH", "GOCACHE", "GOMODCACHE", "GOROOT", "GOTOOLCHAIN", "GOPROXY", "GOFLAGS"):
        if os.environ.get(name):
            env[name] = os.environ[name]
    r = subprocess.run(["go", "build", "-trimpath", "-o", str(dest / "ctx"), "./cmd/ctx"], cwd=repo_root, env=env,
                       capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=1200)
    if r.returncode != 0:
        raise RuntimeError(f"go build ./cmd/ctx: {(r.stdout + r.stderr)[-1500:]}")
    return dest


def usage_delta(now, then, price=None):
    """Verbrauch zwischen zwei Ständen von `ModelProxy.phase_usage` im Format von meta.json."""
    d = {k: now.get(k, 0) - then.get(k, 0) for k in USAGE_FIELDS}
    cc, cr = d["cache_creation_input_tokens"], d["cache_read_input_tokens"]
    cost = None
    if price is not None:
        p_in, p_out, p_cr, p_cw = price
        cost = round((d["input_tokens"] * p_in + d["output_tokens"] * p_out + cr * p_cr + cc * p_cw) / 1e6, 6)
    return {"cost_usd": cost, "input_tokens": d["input_tokens"], "output_tokens": d["output_tokens"], "cache_tokens": cc + cr,
            "cache_creation_tokens": cc, "cache_read_tokens": cr, "requests": d["requests"]}


def write_private(root, rel, text, mode=0o600):
    """Schreibt root/rel, ohne einem Symlink zu folgen: jede Elternkomponente unter root muss ein echtes Verzeichnis sein
    (require_real_dirs), die Datei entsteht unter einem neuen Namen (O_EXCL, O_NOFOLLOW), bekommt ihre Rechte auf dem
    Deskriptor und ersetzt das Ziel per rename (ein Symlink als Ziel wird ersetzt, nie durchschrieben)."""
    root = Path(root)
    parent = os.path.dirname(rel)
    if parent:
        require_real_dirs(root, parent)
        cur = root
        for part in Path(parent).parts:
            cur = cur / part
            try:
                os.mkdir(cur, 0o700)
            except FileExistsError:
                pass
        require_real_dirs(root, parent)
    target = root / rel
    tmp = target.with_name(f".{target.name}.{os.getpid()}.tmp")
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, mode)
    try:
        os.fchmod(fd, mode)
        with os.fdopen(fd, "w") as f:
            fd = -1
            f.write(text)
        os.replace(tmp, target)
    except BaseException:
        if fd >= 0:
            os.close(fd)
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise


class _UnixHTTP(http.client.HTTPConnection):
    def __init__(self, path, timeout=5):
        super().__init__("localhost", timeout=timeout)
        self._path = path

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(self._path)


def unix_get(path, url_path, timeout=5):
    """(Status, Rumpf) einer GET-Anfrage über einen Unix-Socket; wirft OSError, wenn er nicht antwortet."""
    conn = _UnixHTTP(path, timeout)
    try:
        conn.request("GET", url_path)
        resp = conn.getresponse()
        return resp.status, resp.read()
    finally:
        conn.close()


class ServerContainer(sbx.ContainerSandbox):
    """Dienst-Container des ghosttree-Servers: derselbe Rahmen (kein Netz, nur lesbare Wurzel, keine Capabilities, kein root,
    Grenzen) wie eine Sitzung, aber der Hauptprozess ist `serve.sh`. `stop` beendet ihn erst geordnet (SIGTERM, SQLite
    schreibt fertig), dann entfernt es den Container und weist nach, dass er weg ist."""

    STOP_GRACE_S = 40

    def entry(self):
        path = ":".join(TRUSTED_PATH)
        return "env", ["-i", f"PATH={path}", f"HOME={sbx.SANDBOX_HOME}", f"XDG_CONFIG_HOME={GT_CONFIG}", "LANG=C.UTF-8", "TMPDIR=/tmp", "/bin/bash",
                       f"{sbx.IN_DIR}/serve.sh"]

    def run_args(self):
        args = super().run_args()
        args[3:3] = ["--label", "bench.role=server"]  # hinter "run -d --init"
        return args

    def prepare_in(self):
        super().prepare_in()
        script = self.in_dir / "serve.sh"
        script.write_text(SERVE_SH)
        script.chmod(0o755)

    def fingerprint_extra(self):
        return {**super().fingerprint_extra(), "serve_sh_sha256": hashlib.sha256(SERVE_SH.encode()).hexdigest()}

    def stop(self):
        if self.started or self.facts:
            subprocess.run([self.docker, "stop", "-t", str(self.STOP_GRACE_S), self.name], capture_output=True, text=True,
                           stdin=subprocess.DEVNULL)
        super().stop()


class ChainInfra:
    """Alles, was zu einer Kette außerhalb des Agenten gehört: Proxy, Kennzeichen, Server, Sandbox-Beschreibungen."""

    def __init__(self, cfg, arm, chain_dir):
        self.cfg, self.arm = cfg, arm
        self.dir = Path(chain_dir).resolve()
        self.chain_id = re.sub(r"[^A-Za-z0-9_-]", "-", self.dir.name)
        if not bench.valid_id(self.chain_id):
            raise ValueError(f"ungültige Kette {self.chain_id!r}")
        self.sock, self.gt_home, self.ins = self.dir / "sock", self.dir / "gt-home", self.dir / "in"
        self.cfg_dir = self.dir / "gt-config"  # vom Harness angelegt, für Server und Werkzeugschritte nur lesbar (außer bei ctx setup)
        self.warm = self.dir / "gocache-warm"
        self.gt_dir = self.dir / "aux" / "gt"
        self.repo_dir = self.dir / "gt-repo"
        self.token, self.bg_token = secrets.token_hex(16), secrets.token_hex(16)  # Laufkennzeichen, keine Schlüssel
        self.proxy = None
        self.server = None
        self.seq = 0
        self.ghosttree = arm.name.startswith("ghosttree")
        self.background_mark = None
        self.docker = os.environ.get("BENCH_DOCKER", "docker")

    # ---------- Aufbau ----------
    def ensure(self):
        """Verzeichnisse, Proxy, warmer Go-Cache und (ghosttree) Konto und Zugang des Agenten. Idempotent; nach einem
        Neustart des Harness bekommt die Kette neue Laufkennzeichen (sie stehen nur im Prozess und in gt-config/ghosttree)."""
        for d in (self.sock, self.gt_home, self.cfg_dir, self.ins, self.dir / "aux"):
            d.mkdir(parents=True, exist_ok=True)
        if self.proxy is None:
            proxy = modelproxy.ModelProxy(
                self.sock / "model.sock", self.chain_id, self.token, upstream=self.cfg.upstream, key_env=self.cfg.key_env,
                usage_log=self.dir / "proxy-usage.jsonl", models=self.cfg.models, max_requests=self.cfg.max_requests,
                max_tokens=self.cfg.max_tokens, auth_style=self.cfg.auth_style, extra_tokens={self.bg_token: PHASE_BACKGROUND})
            proxy.require_key()
            self.proxy = proxy.start()
        if not self.warm.exists():
            self.warm_gocache()
        if self.ghosttree:
            self.write_llm_config()
            if not (self.dir / "gt-ready").exists():
                self.setup_ghosttree()
        return self

    def warm_gocache(self):
        tmp = self.dir / "gocache-warm.tmp"
        rm_tree(tmp)
        tmp.mkdir()
        with self.box("warm", mounts=[sbx.Mount(str(tmp), GOCACHE_DIR, True)], env=self.tool_env(), model=False) as box:
            r = box.exec(["sh", "-c", f"[ -d {GOWARM} ] && cp -a {GOWARM}/. {GOCACHE_DIR}/ || true"], env=self.tool_env(),
                         cwd="/", timeout=300)
        if r.rc != 0:
            raise InfraError(f"Go-Cache ließ sich nicht vorwärmen: {(r.stdout + r.stderr)[-300:]}")
        os.replace(tmp, self.warm)

    def write_llm_config(self):
        """llm.json und key des Servers: Modell-Proxy auf Loopback, das Hintergrund-Kennzeichen als Schlüssel, einheitliches Modell.
        Sie liegen im Verzeichnis gt-config des Harness (nie in einem Bereich, den ein Server oder Agent beschreibt) und werden
        ohne Symlink-Folgen geschrieben; die Container sehen es nur lesbar."""
        write_private(self.cfg_dir, "ghosttree/key", self.bg_token)
        entry = {"format": "anthropic", "base_url": f"http://127.0.0.1:{sbx.PROXY_PORT}", "model": self.cfg.model,
                 "api_key_file": "key"}
        if self.cfg.price:
            entry.update(input_usd_per_mtok=self.cfg.price[0], output_usd_per_mtok=self.cfg.price[1],
                         cache_read_usd_per_mtok=self.cfg.price[2], cache_write_usd_per_mtok=self.cfg.price[3])
        write_private(self.cfg_dir, "ghosttree/llm.json", json.dumps({**entry, "garden": dict(entry)}, indent=2))

    def server_side_mounts(self, cfg_rw=False):
        """HOME des Servers (beschreibbar) und sein Konfigurationsverzeichnis (nur lesbar, außer für ctx setup)."""
        return [sbx.Mount(str(self.gt_home), sbx.SANDBOX_HOME, True), sbx.Mount(str(self.cfg_dir), GT_CONFIG, cfg_rw)]

    # ---------- Sandboxen ----------
    def box(self, tag, mounts, env=None, workdir="/", model=True, gt=False, limits=None, role="tool"):
        """Beschreibt und erzeugt eine Sandbox dieser Kette (startet sie nicht). model: Weiterleitung zum Proxy; gt: zum
        Server. Der Ordner mit den Sockets ist nur lesbar eingehängt, außer im Server, der `gt.sock` darin anlegt."""
        self.seq += 1
        mounts = list(mounts) + [sbx.Mount(str(self.sock), sbx.RUN_DIR, role == "server")]
        forwards = []
        if model:
            forwards.append((sbx.PROXY_PORT, f"{sbx.RUN_DIR}/model.sock"))
        if gt:
            forwards.append((GT_PORT, f"{sbx.RUN_DIR}/gt.sock"))
        spec = sbx.SandboxSpec(
            run_id=self.chain_id, mounts=mounts, env=dict(env or {}), host_home=str(Path.home()),
            allowed_roots=[str(self.dir), str(self.cfg.ctx_bin)], forwards=forwards, uid=os.getuid(), gid=os.getgid(),
            workdir=workdir, limits=limits or self.cfg.limits,
            extra_probe_targets=[list(t) for t in self.cfg.extra_probe_targets])
        in_dir = self.ins / f"{self.seq:04d}-{re.sub(r'[^A-Za-z0-9_.-]', '_', tag)}"
        if role == "server":
            return ServerContainer(spec, in_dir, **self.cfg.container_kw())
        return sbx.make_sandbox("container", spec, in_dir, **self.cfg.container_kw())

    def ctx_mount(self):
        return sbx.Mount(str(self.cfg.ctx_bin), CTX_DIR)

    @staticmethod
    def tool_env(server_side=False):
        """Umgebung der Werkzeugschritte (ctx, cp): PATH ohne Einträge im beschreibbaren HOME des Agenten.
        server_side: die Konfiguration kommt aus gt-config statt aus dem HOME."""
        e = {"PATH": ":".join(TRUSTED_PATH), "HOME": sbx.SANDBOX_HOME, "USER": "agent", "LOGNAME": "agent",
                "LANG": "C.UTF-8", "TERM": "dumb", "SHELL": "/bin/bash", "TMPDIR": "/tmp", "GIT_CONFIG_NOSYSTEM": "1",
                "GIT_CONFIG_GLOBAL": "/dev/null"}
        if server_side:
            e["XDG_CONFIG_HOME"] = GT_CONFIG
        return e

    def agent_env(self, ctx):
        bindirs = [f"{sbx.SANDBOX_HOME}/.local/bin", "/opt/bench/bin"] + ([CTX_DIR] if self.ghosttree else [])
        e = {"PATH": ":".join(bindirs + ["/usr/local/go/bin", "/usr/local/bin", "/usr/bin", "/bin"]),
             "HOME": sbx.SANDBOX_HOME, "USER": "agent", "LOGNAME": "agent", "LANG": "C.UTF-8", "TERM": "dumb",
             "SHELL": "/bin/bash", "TMPDIR": "/tmp", "GOTOOLCHAIN": "local", "GOCACHE": GOCACHE_DIR, "GOPROXY": "off",
             "GOFLAGS": "-buildvcs=false", "GIT_CONFIG_NOSYSTEM": "1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
             "DISABLE_AUTOUPDATER": "1", "ANTHROPIC_BASE_URL": f"http://127.0.0.1:{sbx.PROXY_PORT}", sbx.TOKEN_ENV: self.token}
        e.update(ctx.env)
        return e

    def session_box(self, ctx, gocache):
        mounts = [sbx.Mount(str(ctx.home), sbx.SANDBOX_HOME, True), sbx.Mount(str(ctx.work), WORK_DIR, True),
                  sbx.Mount(str(gocache), GOCACHE_DIR, True)]
        if self.ghosttree:
            mounts.append(self.ctx_mount())
        return self.box(f"{ctx.run_id}-session", mounts, env=self.agent_env(ctx), workdir=WORK_DIR, gt=self.ghosttree)

    def home_tool(self, home, argv, tag, timeout=None, server_side=False, cfg_rw=False):
        """Ein Werkzeugschritt mit einem HOME (ctx setup, install, watch, project claim): eigene Sandbox. Ist `gt-repo` da (der
        saubere Klon der Hintergrundarbeit), liegt er nur lesbar als /work darin: der Collector findet daran das Projekt (origin).
        server_side: HOME des Servers; seine Konfiguration liegt in gt-config (nur lesbar, bei ctx setup beschreibbar)."""
        mounts = [sbx.Mount(str(home), sbx.SANDBOX_HOME, True), self.ctx_mount()]
        if server_side:
            mounts.append(sbx.Mount(str(self.cfg_dir), GT_CONFIG, cfg_rw))
        if self.repo_dir.is_dir():
            mounts.append(sbx.Mount(str(self.repo_dir), WORK_DIR))
        env = self.tool_env(server_side)
        with self.box(tag, mounts, env=env, workdir=sbx.SANDBOX_HOME, gt=True) as box:
            return box.exec(argv, env=env, cwd=WORK_DIR if self.repo_dir.is_dir() else sbx.SANDBOX_HOME,
                            timeout=timeout or self.cfg.tool_timeout)

    def server_tool(self, argv, tag, timeout=None, repo=False, gt=False):
        """Ein Befehl von ctx auf der Datenbank des Servers (person add, distill-sessions, garden), in einer Sandbox ohne Netz,
        mit dem Modell-Proxy als 127.0.0.1 und dem Schlüssel des Hintergrunds aus gt-config. repo: der saubere Klon als /work (nur lesbar).
        gt: Weiterleitung zum laufenden Server (der Gärtner liest und schreibt über dessen Schnittstelle, mit der Konfiguration in gt-config)."""
        mounts = [sbx.Mount(str(self.gt_dir), GT_DATA, True), *self.server_side_mounts(), self.ctx_mount()]
        if repo:
            mounts.append(sbx.Mount(str(self.repo_dir), WORK_DIR))
        cwd = WORK_DIR if repo else sbx.SANDBOX_HOME
        env = self.tool_env(server_side=True)
        with self.box(tag, mounts, env=env, workdir=cwd, limits=self.cfg.server_limits, gt=gt) as box:
            return box.exec(argv, env=env, cwd=cwd, timeout=timeout or self.cfg.tool_timeout)

    def prepare_repo(self, ctx):
        """Sauberer Klon bei base_k aus dem Spiegel (nicht der Klon des Agenten) mit origin, für Collector und Gärtner."""
        if ctx.mirror is None:
            raise InfraError("SessionContext ohne Spiegel: der Hintergrund des ghosttree-Arms braucht den sauberen Klon")
        prepare_clone(ctx.mirror, ctx.task, self.repo_dir, ctx.remote)

    # ---------- ghosttree-Server ----------
    def setup_ghosttree(self):
        """Konto `dev` mit Token, Server starten, `ctx setup` und `ctx install claude` im HOME des Agenten, Server ruhen lassen."""
        self.gt_dir.mkdir(parents=True, exist_ok=True)
        home = self.dir / "home"
        if not home.exists():
            home.mkdir()
            init_home(home, self.arm)
        tokfile = self.dir / ".dev-token"  # im Kettenverzeichnis, das in keine Sandbox eingehängt wird
        if not tokfile.exists():
            # Ein Konto (kein „person“ der alten Art): nur ein Konto ordnet beim ersten Schreiben ein Projekt zu, und ohne
            # Projekt bleiben die Sitzungen projektlos, die der Destiller und der Gärtner dann nie ansehen.
            ra = self.server_tool([f"{CTX_DIR}/ctx", "account", "add", "dev", "--admin", "--db", GT_DB], "account-add")
            if ra.rc != 0:
                raise InfraError(f"ctx account add: rc={ra.rc} {(ra.stdout + ra.stderr)[-300:]}")
            r = self.server_tool([f"{CTX_DIR}/ctx", "account", "token", "create", "dev", "--label", "bench", "--db", GT_DB],
                                 "account-token")
            m = re.search(r"token:\s*(\S+)", r.stdout)
            if r.rc != 0 or not m:
                raise InfraError(f"ctx account token create: rc={r.rc} {r.stderr[-300:]}")
            write_private(self.dir, ".dev-token", m.group(1))
            (self.dir / "gt-account.log").write_text((ra.stdout + r.stdout).replace(m.group(1), "<token>"))
        token = tokfile.read_text().strip()
        self.server_start()
        try:
            r1 = self.home_tool(home, [f"{CTX_DIR}/ctx", "setup", "--server", GT_URL, "--token", token], "gt-setup")
            r2 = self.home_tool(home, [f"{CTX_DIR}/ctx", "install", "claude"], "gt-install")
            # derselbe Zugang im HOME des Servers: der Gärtner ist ein Client und liest und schreibt über die Schnittstelle
            r3 = self.home_tool(self.gt_home, [f"{CTX_DIR}/ctx", "setup", "--server", GT_URL, "--token", token], "gt-setup-server",
                                server_side=True, cfg_rw=True)
        finally:
            self.server_stop()
        log = (r1.stdout + r1.stderr + "\n---\n" + r2.stdout + r2.stderr + "\n---\n" + r3.stdout + r3.stderr).replace(token, "<token>")
        (self.dir / "gt-install.log").write_text(log)
        if r1.rc != 0 or r2.rc != 0 or r3.rc != 0:
            raise InfraError(f"ghosttree setup/install gescheitert (gt-install.log): rc={r1.rc}/{r2.rc}/{r3.rc}")
        tokfile.unlink()
        (self.dir / "gt-ready").write_text("1")

    def claim_project(self, remote):
        """Das Repo der Kette wird ein Projekt des Servers (`ctx project claim`). Ohne Projekt blanken die Server die Sitzungen:
        der Destiller und der Gärtner sähen dann nichts. Der Server läuft; einmal je Kette (Marke gt-project)."""
        marker = self.dir / "gt-project"
        if remote is None or (marker.is_file() and marker.read_text() == remote):
            return
        r = self.home_tool(self.gt_home, [f"{CTX_DIR}/ctx", "project", "claim", remote], "gt-claim", server_side=True)
        if r.rc != 0:
            raise InfraError(f"ctx project claim {remote}: rc={r.rc} {(r.stdout + r.stderr)[-300:]}")
        (self.dir / "gt-claim.log").write_text(r.stdout + r.stderr)
        marker.write_text(remote)

    def server_start(self):
        if self.server is not None:
            return
        (self.sock / "gt.sock").unlink(missing_ok=True)
        mounts = [sbx.Mount(str(self.gt_dir), GT_DATA, True), *self.server_side_mounts(), self.ctx_mount()]
        box = self.box("server", mounts, env={}, workdir=sbx.SANDBOX_HOME, model=False, limits=self.cfg.server_limits,
                       role="server")
        box.start()
        self.server = box
        try:
            self.wait_server()
        except BaseException:
            self.server_stop()
            raise

    def wait_server(self, timeout=90):
        end = time.time() + timeout
        while time.time() < end:
            try:
                if unix_get(str(self.sock / "gt.sock"), "/api/health")[0] == 200:
                    return
            except OSError:
                pass
            time.sleep(0.3)
        log = self.gt_home / "serve.log"
        tail = log.read_text(errors="replace")[-400:] if log.is_file() and not log.is_symlink() else ""
        raise InfraError(f"ghosttree-Server antwortet nicht über gt.sock: {tail}")

    def server_stop(self):
        """Hält den Server an (geordnet), entfernt den Container und nimmt den Socket weg."""
        box, self.server = self.server, None
        if box is not None:
            box.stop()
        (self.sock / "gt.sock").unlink(missing_ok=True)

    def server_running(self):
        """True, wenn ein Dienst-Container dieser Kette existiert (nach Label, nie nach einem Muster in Prozessen)."""
        r = subprocess.run([self.docker, "ps", "-a", "--filter", "label=bench.sandbox=1", "--filter", "label=bench.role=server",
                            "--filter", f"label=bench.run={self.chain_id}", "--filter", f"label=bench.pid={os.getpid()}",
                            "--format", "{{.Names}}"],
                           capture_output=True, text=True, stdin=subprocess.DEVNULL)
        if r.returncode != 0:
            raise IsolationError(f"docker ps gescheitert: {r.stderr.strip()[:200]}")
        return bool(r.stdout.strip())

    def assert_dormant(self):
        if self.server is not None or self.server_running():
            raise IsolationError("der ghosttree-Server der Kette läuft noch: das Gedächtnis darf nicht kopiert werden")

    def close(self):
        try:
            self.server_stop()
        finally:
            if self.proxy:
                self.proxy.stop()
                self.proxy = None
            # Nur Container dieses Prozesses: parallele Prozesse anderer Repos haben Ketten mit derselben Kennung.
            sbx.remove_containers(self.chain_id, docker=self.docker, pid=os.getpid())


class SandboxAgent:
    """Agent-Schnittstelle des Runners (`run`, `prepare_chain`, `finish_chain`, `quiesce`) über die Container-Sandbox."""

    def __init__(self, cfg, arm):
        self.cfg, self.arm = cfg, arm
        self.chains = {}

    def infra(self, chain_dir):
        key = Path(chain_dir).resolve()
        if key not in self.chains:
            self.chains[key] = ChainInfra(self.cfg, self.arm, key)
        return self.chains[key].ensure()

    # ---------- Hooks des Runners ----------
    def prepare_chain(self, chain_dir, roots):
        self.infra(chain_dir)

    def close_all(self):
        """Server, Proxy und Container aller Ketten dieses Agenten beenden (auch nach einem Abbruch)."""
        for key in list(self.chains):
            self.chains.pop(key).close()

    def finish_chain(self, chain_dir, roots):
        inf = self.chains.pop(Path(chain_dir).resolve(), None)
        if inf:
            inf.close()

    def quiesce(self, ctx):
        """Der Server ruht, bevor das Gedächtnis kopiert wird; ohne ctx (Abbruch) bei allen Ketten dieses Agenten."""
        for inf in ([self.infra(ctx.aux.parent)] if ctx else list(self.chains.values())):
            inf.server_stop()
            inf.assert_dormant()

    def execute(self, argv, ctx):
        """Führt einen Werkzeugbefehl von ctx im HOME der Kette aus (für CtxWatchBackground): (rc, Ausgabe)."""
        r = self.infra(ctx.aux.parent).home_tool(ctx.home, argv, f"{ctx.run_id}-exec", timeout=self.cfg.tool_timeout)
        return r.rc, r.stdout + r.stderr

    # ---------- Sitzung ----------
    def run(self, ctx):
        inf = self.infra(ctx.aux.parent)
        if inf.ghosttree:
            inf.server_start()
            inf.claim_project(ctx.remote)
        proxy = inf.proxy
        inf.background_mark = proxy.phase_usage(PHASE_BACKGROUND)
        gocache = inf.dir / "gocache-session"  # unter dem Kettenverzeichnis: nur dort darf die Sandbox einhängen
        rm_tree(gocache)
        shutil.copytree(inf.warm, gocache, symlinks=True)
        cmd = ["claude", "--model", self.cfg.model, "-p", ctx.prompt, "--output-format", "json",
               "--dangerously-skip-permissions", "--max-turns", str(self.cfg.max_turns), "--disallowedTools", "Agent"]
        before = proxy.phase_usage(PHASE_SESSION)
        notes = {}
        try:
            with inf.session_box(ctx, gocache) as box:
                res, ilog = box.guarded(cmd, ctx.run_dir / "isolation.json", self.cfg.session_timeout, cwd=WORK_DIR)
        finally:
            notes.update(self.collect_gocache(ctx, gocache))
        after = proxy.phase_usage(PHASE_SESSION)
        (ctx.run_dir / "stdout.json").write_text(res.stdout or "")
        (ctx.run_dir / "stderr.txt").write_text(res.stderr or "")
        try:
            parsed = json.loads(res.stdout)
            parsed = parsed if isinstance(parsed, dict) else {}
        except ValueError:
            parsed = {}
        rec = {"timed_out": res.timed_out, "subtype": parsed.get("subtype"), "is_error": parsed.get("is_error"),
               "api_error_status": parsed.get("api_error_status"), "terminal_reason": parsed.get("terminal_reason"),
               "result_head": (parsed.get("result") or "")[:400]}
        infra = bench.Chain.is_infra_failure(rec, res.stdout or "", res.stderr or "")
        notes.update(isolation_sha256=ilog.sha256(), rc=res.rc, session_id=parsed.get("session_id"),
                     num_turns=parsed.get("num_turns"), subtype=rec["subtype"], cost_usd_claude=parsed.get("total_cost_usd"),
                     models=sorted((parsed.get("modelUsage") or {}).keys()), model=self.cfg.model)
        self.copy_transcript(ctx, parsed.get("session_id"))
        return AgentResult(infra_error=f"Sitzung: {rec['result_head'] or (res.stderr or '')[-200:]}" if infra else None,
                           timed_out=res.timed_out, usage=usage_delta(after, before, self.cfg.price), notes=notes)

    @staticmethod
    def copy_transcript(ctx, session_id):
        """Das Transkript der Sitzung als Beleg in den Lauf (nur eine reguläre Datei unter echten Verzeichnissen)."""
        if not session_id or not re.fullmatch(r"[0-9a-fA-F-]{8,64}", str(session_id)):
            return
        projects = ctx.home / ".claude" / "projects"
        if projects.is_symlink() or not projects.is_dir():
            return
        for proj in sorted(os.scandir(projects), key=lambda e: e.name):
            if proj.is_symlink() or not proj.is_dir(follow_symlinks=False):
                continue
            f = Path(proj.path) / f"{session_id}.jsonl"
            if bench.safe_file(f, ctx.home):
                shutil.copyfile(f, ctx.run_dir / "transcript.jsonl")
                return

    @staticmethod
    def collect_gocache(ctx, gocache):
        """Der Go-Cache ist je Sitzung frisch (sonst wäre er ein Kanal für Notizen über Aufgaben hinweg). Was nicht wie ein
        Eintrag des Caches heißt, geht als Beleg in den Lauf; danach ist der Cache weg."""
        n = size = 0
        foreign = []
        for p, is_link in safe_walk(gocache, skip=()):
            rel = os.path.relpath(p, gocache)
            if is_link or not GO_CACHE_ENTRY.fullmatch(rel):
                foreign.append(rel + (" (Symlink)" if is_link else ""))
                if not is_link:
                    dest = ctx.run_dir / "gocache-foreign" / rel
                    dest.parent.mkdir(parents=True, exist_ok=True)
                    shutil.copyfile(p, dest)
            else:
                n += 1
                size += os.path.getsize(p)
        rm_tree(gocache)
        return {"gocache_files": n, "gocache_bytes": size, "gocache_foreign": foreign[:50]}


def project_of(remote):
    """Projektname des Servers zu einem Remote: https://github.com/o/r.git -> github.com/o/r."""
    if not remote:
        return None
    m = re.fullmatch(r"https://([^/\s]+/[^\s]+?)(?:\.git)?/?", remote)
    return m.group(1) if m else None


def approved_count(out):
    """Zahl der freigegebenen Einträge aus der Ausgabe von `ctx review approve --all` (0 bei „nothing awaiting review“)."""
    m = re.search(r"^approving (\d+) entries", out, re.M)
    return int(m.group(1)) if m else 0


class GhosttreeBackground:
    """Hintergrundarbeit des ghosttree-Arms nach jeder Sitzung: `ctx watch --once` (Collector, bei laufendem Server), dann
    Gärtner (`ctx garden check-knowledge --mode api`, ein Client des laufenden Servers); dann ruht der Server, und der Destiller
    (`ctx distill-sessions`) läuft auf der Datenbank. Alles als Werkzeugschritte ohne Netz, mit dem Hintergrund-Kennzeichen am Proxy. Verbrauch: Phase background,
    seit Beginn der Sitzung (auch Aufrufe des Servers während der Sitzung zählen dazu)."""

    def __init__(self, agent, cfg):
        self.agent, self.cfg = agent, cfg
        self.watch = CtxWatchBackground(execute=agent.execute, argv=(f"{CTX_DIR}/ctx", "watch", "--once"),
                                        timeout=cfg.tool_timeout)

    def approve(self, ctx, inf):
        """Annahme des Benchmarks (DEC-72): alle neuen Einträge der Kette gelten als von einem Menschen angenommen. Nur gegen den Server der
        Kette (Konfiguration und Token aus gt-config, nie prod); er läuft dafür kurz wieder und ruht danach vor dem Schnappschuss."""
        project = project_of(ctx.remote)
        if not project:
            raise InfraError("Freigabe: kein Projekt der Kette (ctx.remote fehlt)")
        inf.server_start()
        try:
            r = inf.server_tool([f"{CTX_DIR}/ctx", "review", "approve", "--all", "--project", project], f"{ctx.run_id}-approve", gt=True)
        finally:
            inf.server_stop()
        (ctx.run_dir / "approve.log").write_text(r.stdout + r.stderr)
        if r.rc != 0:
            raise InfraError(f"ctx review approve endete mit {r.rc}: {(r.stdout + r.stderr)[-300:]}")
        return {"approve_rc": r.rc, "approved": approved_count(r.stdout)}

    def settle(self, ctx):
        inf = self.agent.infra(ctx.aux.parent)
        info = {}
        inf.prepare_repo(ctx)
        if "watch" in self.cfg.steps:
            info.update(self.watch.settle(ctx))
        if "garden" in self.cfg.steps:  # der Gärtner ist ein Client: der Server läuft noch
            r = inf.server_tool([f"{CTX_DIR}/ctx", "garden", "check-knowledge", "--mode", "api", "--state-file",
                                 f"{GT_DATA}/garden-state.json", "--propose", "--limit", str(self.cfg.garden_limit),
                                 "--max-usd", str(self.cfg.garden_max_usd)], f"{ctx.run_id}-garden", repo=True, gt=True)
            (ctx.run_dir / "garden.log").write_text(r.stdout + r.stderr)
            info["garden_rc"] = r.rc
            if r.rc not in (0, 3):  # 3: eine Grenze der Läufe ist erreicht, sauber beendet
                raise InfraError(f"ctx garden endete mit {r.rc}: {(r.stdout + r.stderr)[-300:]}")
        inf.server_stop()  # ab hier hat die Datenbank nur noch einen Schreiber
        if "distill" in self.cfg.steps:
            time.sleep(2)  # der Destiller nimmt nur Sitzungen, die mindestens eine Sekunde ruhen
            r = inf.server_tool([f"{CTX_DIR}/ctx", "distill-sessions", "--db", GT_DB, "--idle", "1s", "--limit",
                                 str(self.cfg.distill_limit)], f"{ctx.run_id}-distill", repo=True)
            (ctx.run_dir / "distill.log").write_text(r.stdout + r.stderr)
            info["distill_rc"] = r.rc
            if r.rc != 0:
                raise InfraError(f"ctx distill-sessions endete mit {r.rc}: {(r.stdout + r.stderr)[-300:]}")
        if self.agent.arm.approve_distilled:
            info.update(self.approve(ctx, inf))
        info["usage"] = usage_delta(inf.proxy.phase_usage(PHASE_BACKGROUND), inf.background_mark or {}, self.cfg.price)
        return info


def make_agent_and_background(cfg, arm):
    """(Agent, Hintergrundarbeit) eines Arms für ChainRunner."""
    agent = SandboxAgent(cfg, arm)
    background = GhosttreeBackground(agent, cfg) if arm.background == "ctx-watch-once" else NullBackground()
    return agent, background


def make_git(cfg, scratch):
    """Git auf dem Stand des Agenten in einer Sandbox ohne Netz (replay/gitstate.SandboxGit), mit demselben Image."""
    return SandboxGit("container", scratch, **cfg.container_kw())
