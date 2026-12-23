# Operations

Running a Ghosttree server: serving the installer, the interface language, privacy and security notes, and the TLS and reverse-proxy boundary. For systemd units, backups and maintenance commands see [`deploy/README.md`](../deploy/README.md).

## Serving the installer

`ctx serve` can hand out the `ctx` binaries itself, so a new machine needs one
command. Build the archives, put them where the server can read them, and point
the server at that directory:

```sh
make dist                                  # dist/release/ctx_<version>_<os>_<arch>.tar.gz + checksums.txt
GHOSTTREE_DIST_DIR=/srv/ghosttree-dist ctx serve ...   # or --dist-dir
```

The server then answers `GET /install.sh` and `GET /dist/<file>` (only files
listed in `checksums.txt`; nothing else in the directory is reachable). Without
the setting both routes return 404. A machine installs with

```sh
curl -fsSL https://<server>/install.sh | sh
```

The script picks the build for Linux or macOS (amd64, arm64; Windows only
inside WSL), downloads the archive and `checksums.txt`, verifies the SHA-256,
and installs `ctx` to `~/.local/bin` (`$XDG_BIN_HOME` if set), without sudo. The
server address in the script is `GHOSTTREE_PUBLIC_URL`, or else the address the
request came in on. `GHOSTTREE_DOWNLOAD_BASE` on the client replaces the
download location, for example with a GitHub release URL, since the archives
use goreleaser's layout. The installer refuses a plain-http source (except
this machine: loopback, with no user information in the address), and the server serves `/install.sh`
only for an https address: set `GHOSTTREE_PUBLIC_URL`, or let a trusted proxy
send `X-Forwarded-Proto` and `X-Forwarded-Host`. `/dist/` has no rate limit of
its own; limit it at the reverse proxy. Keep one ctx version per directory.
The script checks only the checksum this same server
serves and says so when it runs: it trusts the server with the program that
runs on the machine. A release that the Ghosttree release key signed comes from
the public installer (see "Installing from a release" below). Cautious readers
can fetch the script, read it, and run it afterwards.

`ctx update --channel dev` on a client takes the build of this server. If the
`dist` directory also holds `checksums.txt.minisig` (the signature file of a
release, served next to `checksums.txt`), the client checks it against the
release key built into ctx and installs without a question; a build the server
made itself has no such signature, and the client installs it only with
`--trust-server` and says that only the server vouches for it.

## Installing from a release, and how it is checked

The public installer is for a machine that has no ghosttree server to ask:

```sh
curl -fsSL https://github.com/Deadweight-Labs/ghosttree/releases/latest/download/install.sh | sh
```

It finds the newest stable release on GitHub (`--version v0.1.0-rc.3` for
another one), downloads `checksums.txt` and `checksums.txt.minisig`, and stops
unless the signature is made by the Ghosttree release key and names exactly that
release. Only then does it download the archive for the machine, compare its
SHA-256 with `checksums.txt`, and install `ctx` to `~/.local/bin`. The signature
is checked by the `minisign` program, or, when that is not installed, by OpenSSL
3 (Debian 12, Ubuntu 22.04, Fedora 36 and newer ship it); with neither, the
installer stops and names the package to install. There is no switch to skip the
check. `--connect <url>` goes on to `ctx join`; the options, also for a run
without a terminal, are listed by `... | sh -s -- --help`. The key, how it is
kept and how it is rotated are described in [RELEASING.md](../RELEASING.md).

What the check does not give you, also listed there: it cannot tell the newest
release from an older genuine one (the lookup is unsigned; pin a release with
`--version` when that matters), it refuses releases from before the signature,
macOS needs `brew install minisign` (the system's LibreSSL cannot check the
signature), and downloads need curl or GNU Wget 1.x (BusyBox wget and Wget2 are refused).

## Setting up a server: `ctx server install`

One command sets a server up on a Linux machine with systemd, from the
installer above or from a `ctx` you already have:

```sh
curl -fsSL https://github.com/Deadweight-Labs/ghosttree/releases/latest/download/install.sh | sh -s -- --server
# or, with ctx at hand: sudo ctx server install
```

It asks for what it needs when it has a terminal (the public name, how TLS is
done, the name of the first administrator, the language, an optional model
provider) and takes every answer as an option as well: `--domain`, `--tls`,
`--email`, `--listen`, `--admin`, `--language`, `--ai` with `--ai-key-file`.
With `--yes`, or without a terminal, it asks nothing and uses the options and
the defaults; the defaults keep the server on this machine, on
`http://127.0.0.1:8474`, with `admin` as the first administrator. The list of
options is in `ctx server --help`. Names and addresses are checked against a
plain list before anything is written (`--domain` a lower-case DNS name,
`--email` an ordinary address, `--listen` an address or host name and a port),
because they end up in the settings and the proxy configuration.

**Once is enough.** On a machine that has a server (its unit or
`/var/lib/ghosttree` exists) `ctx server install` stops and points to
`ctx server update`, and `install.sh --server` updates that server instead of
replacing its `ctx`. `ctx server install --force` goes on anyway, the way an
update does: the database is copied first, `ctx` is replaced with the old one
kept, the schema is brought up to date, and everything goes back if the server
does not come up; the server key and the accounts stay and the settings are
written again from the answers.

What it leaves behind:

- `ctx` in `/usr/local/bin`, the settings in `/etc/ghosttree/server.env`
  (access control switched on), and a 32-byte server key in
  `/etc/ghosttree/secret-key` that the service reads as a systemd credential.
  Keep a copy of that key with your backups: without it the AI keys stored in
  the database cannot be opened again. `/etc/ghosttree` can be entered but not
  listed (mode 711); the key and the model provider's key are 0600 and root's,
  `llm.json` (no secret in it) is readable, so the service's dynamic user can
  open it.
- `ghosttree.service` (the unit of `deploy/ghosttree.service` plus the key and
  a hardening block: no capabilities behind a proxy, only
  `CAP_NET_BIND_SERVICE` with the built-in certificate, no devices, kernel
  settings, modules or logs, no namespaces, sockets only, system calls of an
  ordinary service, no writable executable memory), and `ghosttree-backup.timer`,
  which copies the database every night into `/var/lib/ghosttree/backups` and
  keeps the newest fourteen of the nightly copies and of the copies from before
  updates (`ctx db backup`; `ctx db restore` puts a copy back and keeps what it
  replaced, changing nothing if it cannot). The gardener's units call git and
  claude and are not given this block.
- The first administrator, and an account named `gardener` that is set as the
  gardener (the sandboxed runs of the gardener are set up as in
  `deploy/README.md`; the installer does not start them).
- A last check, the same one `ctx server doctor` runs, and a login link for the
  administrator that works once for fifteen minutes.

**TLS.** The default is a proxy in front, which is what most machines have: the
server listens on `127.0.0.1:8474`, `GHOSTTREE_PUBLIC_URL` and
`GHOSTTREE_TRUSTED_PROXIES=127.0.0.1` are set, and ready configuration for
Caddy and nginx is written to `/etc/ghosttree/proxy/Caddyfile` and
`/etc/ghosttree/proxy/nginx.conf` to copy (the nginx one needs a certificate,
for example from certbot; Caddy fetches its own). With `--tls builtin` the server
gets its own certificate from Let's Encrypt instead (`GHOSTTREE_TLS_ACME_HOST`,
optionally `GHOSTTREE_TLS_ACME_EMAIL` and `GHOSTTREE_TLS_ACME_DIR`): it answers
https on `:443` and plain http on `:80` (the certificate challenge, and a
redirect to https) besides its loopback listener, the unit may bind those ports,
and the name has to point at this machine with both ports open to the internet.
Certificates are fetched at the first visit and renewed by the server.

**Updating.** `sudo ctx server update` (or `--version v0.2.0`) only goes up:
an older release is refused as a downgrade, because the database of the newer
one may not open with it, unless you add `--force`. It fetches the
release, checks signature and checksum as the installer does, stops the service,
copies the database to `/var/lib/ghosttree/backups/pre-update-<old>-to-<new>-<time>.db`,
replaces `ctx` (the old one stays as `/usr/local/bin/ctx.prev-<old>`), upgrades
the schema and starts the service. If the new release does not answer with its
own version within `--wait` (90 seconds), the old `ctx` and the copied database
are put back and the old server runs again; what the failed run wrote is kept
as `ghosttree.db.failed-<time>` next to the database, and the command ends with
an error. Nothing is changed before the release is fetched and checked.

## Running the server with Docker

`ctx server install --docker` (also `install.sh --docker`) writes a
`compose.yaml` and a `.env` into a directory (`--dir`, by default `/opt/ghosttree`
for root and `~/ghosttree` otherwise), makes the server key in `secrets/`, starts
the containers, makes the first administrator and the gardener's account in the
running container, and ends with the same check and login link as the systemd
install. It needs Docker with the compose plugin, and a user who may run
`docker`. Where a setup exists already (its `.env` is there) it stops and points
to `ctx server update --docker`; `--force` goes on the way an update does: the
database is copied into the backups volume first, the schema is upgraded with
the new image, and the old image and the copy are put back if it does not come up.

- **Image.** One image per release on `ghcr.io/deadweight-labs/ghosttree`
  (amd64 and arm64, signed keyless like the archives; the tags `X.Y.Z` and, for
  a final release, `latest` are set only after the release has been published): a static `ctx` on a base without a shell,
  run as user 65532, with a read-only root file system and no capabilities. The
  digest of the release's image is a file of the release, `ghosttree-image.txt`,
  listed in the minisign-signed `checksums.txt`; `ctx server install --docker`
  pulls and runs exactly that digest (`.env` holds
  `ghcr.io/deadweight-labs/ghosttree:<version>@sha256:...`), so what the registry
  serves under a tag decides nothing. `--image-repo` pulls it from a mirror, and
  `--image` runs an image of your own choice, which nothing vouches for.
- **Volumes and secrets.** `data` holds the database (`/data/ghosttree.db`),
  `backups` the copies; the server key is a compose secret, a file in the
  directory `secrets/` (mode 700, the file itself readable by the container's
  user). Keep a copy of `secrets/secret-key` with your backups.
- **Backup.** A second container, `backup`, runs `ctx db backup --every 24h` and
  keeps the newest fourteen copies (and the newest fourteen from before updates)
  in the volume `backups`; read one out with
  `docker run --rm -v ghosttree_backups:/b -v "$PWD:/out" debian:12 cp /b/<file> /out/`.
- **Network and proxy.** The server is published on `127.0.0.1:8474` only, and
  no forwarding header is believed (`GHOSTTREE_TRUSTED_PROXIES=none`) unless you
  give a domain and use the generated proxy configuration. Then the installer
  picks a bridge subnet no other Docker network or route of this machine uses
  (`GHOSTTREE_SUBNET`, `GHOSTTREE_GATEWAY` in `.env`) and trusts the gateway,
  the address the proxy on this machine shows up as. With a domain it writes `proxy/Caddyfile` and `proxy/nginx.conf` to copy, as for
  systemd. `--tls builtin` adds `compose.override.yaml`, which publishes ports 80
  and 443 and lets the unprivileged user bind them; the certificate is kept in
  the data volume.
- **Update.** `ctx server update --docker [--dir DIR] [--version TAG]` only goes
  up: an older release is refused as a downgrade unless `--force` is given. It reads the
  image digest from the signed release (signature, trusted comment and checksum
  are checked as for a systemd update), pulls that digest unless it is here,
  stops the containers, copies the database into the volume `backups`
  (`pre-update-<old>-to-<new>-<time>.db`), runs the schema upgrade with the new
  image, starts it and waits for its version. If it does not answer, the old image
  and the copy are put back. Run by hand: `docker compose pull && docker compose up -d`
  (no copy, no way back, nothing checked). The image is also signed keyless:
  `cosign verify --certificate-identity-regexp '^https://github.com/Deadweight-Labs/ghosttree/' --certificate-oidc-issuer https://token.actions.githubusercontent.com ghcr.io/deadweight-labs/ghosttree@<digest>`.
- **The gardener.** Its account is made and set as in the systemd install. The
  image has neither `git` nor Claude Code, so the sandboxed runs of the gardener
  (`ctx garden run-due`, see `deploy/README.md`) belong on a machine that has
  them, as a client of this server.

## Interface language

Every person picks German or English in their profile, or with the switcher
DE | EN in the account menu. The choice is stored on the account, so it holds on
every device and after a new sign-in, and the page you are on stays where it is.
Without a choice of their own, a person gets the server setting
`GHOSTTREE_LANGUAGE=en|de` (or `ctx serve --language de`), and without that the
language of the browser (`Accept-Language`); English if the browser names
neither German nor English. The sign-in and invitation pages follow the cookie
of their own switcher, then `Accept-Language`, then the server setting; a choice
made there is kept for the account at its first sign-in.

The server setting still decides the language of the texts the server writes
(the "In short" notes, mails, the gardener's entries). Text that people or
agents wrote is shown as written, and the texts meant for agents (bootstrap, MCP
descriptions, rules) stay English.

## Signing in: mail, passwords and the ways back in

An instance signs people in in three ways, and any of them can be missing.

- **An identity provider (OIDC)**, where one is set up (`GHOSTTREE_OIDC_*`).
- **Email.** The sign-in page takes an address and mails an eight-character code
  and a magic link; either signs in once, within ten minutes. This needs mail
  sending (below).
- **Email and password**, off by default; `--password-login` (or
  `GHOSTTREE_PASSWORD_LOGIN=1`) switches it on and needs mail sending, because a
  password is set against a confirmed address and reset by mail.

Without OIDC and without mail the sign-in page offers the setup code, a login link
and a pasted token, and says where a login link comes from: an owner of the
organization makes one for a member on the Members page (one use, ten minutes),
and `ctx web` on a connected machine signs the browser in (one use, two minutes,
tied to that device token). Both are limits on purpose: an owner gets a link only
for a member who holds nothing outside that organization (no other seat, guest
seat or project role, no repositories in an own namespace; everyone else signs in
by mail or with `ctx web`); `ctx web` works
with a device token (`ctx login`), not with a pasted or provisioned token, which
keeps its read-only web session; and a session that started from such a link
cannot change the address or the password of the account and cannot pair or
approve a device (a link made by the host with `ctx account login-link` is the
operator's own onboarding and is not limited this way).

A session from such a link does everyday work only (issues, comments, rooms,
reading). Everything that changes roles, access, invitations, organizations,
tokens, devices, machine and runbook releases, workflows, AI keys, held entries or
tasks for people needs a sign-in with a proof (password, mail code or single
sign-on): the page says so and leads to the sign-in, and back. Every route that
changes something is assigned in `internal/web/linkpolicy.go`; a test fails for a
new one that is not. A link session lasts twelve hours without sliding and is
marked on the account pages.

A device login (`ctx login`) shows a code in the terminal, and the person types it
on the approval page; a link never fills it in. Machine names are letters, digits,
`.`, `_` and `-`, at most 64. A device or legacy token that nobody has used for 90
days stops working (every use moves the end; an instance that gets this rule starts
the 90 days that day, so no token is cut off at once).

### Mail sending

| Flag | Environment | Meaning |
| --- | --- | --- |
| `--smtp-host` | `GHOSTTREE_SMTP_HOST` | SMTP server; empty sends no mail; needs `--public-url` |
| `--smtp-port` | `GHOSTTREE_SMTP_PORT` | default 587 (starttls), 465 (tls), 25 (none) |
| `--smtp-security` | `GHOSTTREE_SMTP_SECURITY` | `starttls` (default), `tls` or `none`; `none` with credentials only for a host on this machine |
| `--smtp-from` | `GHOSTTREE_SMTP_FROM` | sender address, e.g. `ghosttree <noreply@example.com>` |
| `--smtp-user` | `GHOSTTREE_SMTP_USER` | SMTP user |
| `--smtp-password-file` | `GHOSTTREE_SMTP_PASSWORD_FILE` | file with the password on one line; there is deliberately no flag or variable for the password itself |
| `--mail-dir` | `GHOSTTREE_MAIL_DIR` | file mailbox: every mail becomes `<time>-<n>-<recipient>.eml` (mode 0600) in this directory instead of being sent; needs `--smtp-from`; for tests and local instances |
| `--password-login` | `GHOSTTREE_PASSWORD_LOGIN=1` | email and password sign-in |

`ctx serve` checks the setup before it listens and says at the start which way
mail takes: `mail: SMTP mail.example.com:587 (starttls), from …`, `mail: file
mailbox /path, from …`, or `mail: off (…)`. A wrong setup (a missing password
file, a host and a directory together, `--password-login` without mail) stops the
start. Mails are plain text in the language of the server (`--language`), carry no
images or links but the one to this server, and go out in the background; a
failed send is logged as `mail_send_failed` with the kind of mail and the error
text without the address. The links in the mails are built from `--public-url`
only, never from the Host header of whoever asked for the mail (that would let
anyone point the link, and the token in it, at their own server); SMTP therefore
needs `--public-url` and `ctx serve` refuses to start without it. The file mailbox
may fall back to the address of the request, because only the operator reads it.
See also [Running behind TLS or a reverse proxy](#running-behind-tls-or-a-reverse-proxy).

To send mail, set `GHOSTTREE_SMTP_HOST`, `GHOSTTREE_SMTP_FROM`,
`GHOSTTREE_SMTP_USER` and `GHOSTTREE_SMTP_PASSWORD_FILE` in the service
environment file and keep the password file readable by the service user only.

### What is stored and how it is guarded

Codes and links are stored as hashes; the code has 40 bits and is guarded by its
short life, five wrong tries per mail, and limits per address and per sender (fifteen
minutes: five mails and ten tries per address, twenty mails and forty tries per
sender). Passwords are argon2id (64 MiB, three passes). An address is on the
account only once confirmed (`persons.email`); an unconfirmed one waits in the
mail itself. Nothing on a sign-in page tells whether an address has an account, and
the mail is made in the background for an address with an account as for one
without. Limits bind to address and source: wrong passwords or mail requests of a
stranger use up only their own share, a success clears the count, and many sources
guessing at one address are let through one at a time with a pause instead of
locking the owner out. Invitation mails are limited per day per account (20),
organization (50) and address (3); the invitation itself stays, and the page says
that no mail went out.

### What the server shows without a sign-in

- `/api/health` answers `{"ok":true}`.
- `/api/version` answers without a token: a client reads it before it can sign
  in, and `ctx server update` waits for the new version there. It names what
  `/dist/` shows in its file names anyway.
- `/metrics` is for the machine itself: a request is served when the client
  address, read through the trusted proxies, is loopback. Anyone else gets 404.
  A scraper on another host sends a bearer token that you set in
  `GHOSTTREE_METRICS_TOKEN` (at least 16 characters; a person's token is no use
  there). A reverse proxy on the same host must set `X-Forwarded-For`; one that
  does not makes every client look like loopback, so do not forward `/metrics`
  through it at all.

## Privacy and security

Ghosttree may hold source paths, prompts, command output, and operational
history. Treat the server as private infrastructure:

- bind it to loopback or a trusted private interface;
- use TLS at a reverse proxy when traffic crosses an untrusted network;
- run the reverse proxy on the same host, or list its network in
  `--trusted-proxies`: forwarding headers are believed only from loopback and
  from those networks (see "Running behind TLS or a reverse proxy");
- keep person tokens out of repositories and logs;
- back up the SQLite database and test restores;
- review retention and access rules for your team.

The collector redacts common credential formats before upload, and document
writes reject suspected secrets instead of rewriting them. Regex redaction is a
last line of defense, not a guarantee. The current bearer token identifies who
made a change. Snapshot reads, creates, and release bindings additionally
require explicit per-project capabilities. Per-project roles (owner, lead,
member, guest) decide what an account may read and write. They are enforced by
default; only the explicit value `GHOSTTREE_ENFORCE_ACCESS=0` switches to a log
mode for a server with a single user, where roles inside an organization are
only logged. The border between organizations, private transcripts and project
snapshots hold in both modes.

Security reports belong at
[security@deadweightlabs.com](mailto:security@deadweightlabs.com), not in a
public issue. See [SECURITY.md](../SECURITY.md).

## Running behind TLS or a reverse proxy

`ctx serve` speaks plain HTTP. The browser session cookie, and the OIDC flow
cookie, are always `HttpOnly` and `SameSite=Lax`. They get `Secure` when any of
these holds:

1. the connection itself is TLS;
2. `--public-url` (env `GHOSTTREE_PUBLIC_URL`) is an `https://` URL, or the
   OIDC redirect URL is `https://`;
3. the request carries exactly one `X-Forwarded-Proto: https` and its TCP peer
   is a trusted proxy.

The login and the logout cookie are built the same way and always carry the
same attributes. Otherwise the cookie is not `Secure`, so a private HTTP
deployment (loopback, VPN) keeps working with no extra setting. A browser never
sends a `Secure` cookie over HTTP, so an https setup that gets this wrong shows
up as a login loop rather than a silent downgrade.

Trusted proxies are loopback (a proxy on the same host) plus whatever you list
in `--trusted-proxies` / `GHOSTTREE_TRUSTED_PROXIES`, a comma-separated list of
CIDRs or addresses. A client outside that list cannot switch `Secure` on with
a header, and its forwarding headers also make the same-origin check on form
posts fail. List only the proxy's own address, never a network that ordinary
clients share. `/0`, IPv4-mapped prefixes and zoned addresses are rejected at
startup.

Loopback is trusted by default. Anything that makes a remote client appear as a
loopback peer (`ssh -L`, `socat`, a Docker port mapping or other local
forwarder) therefore also gets its forwarding headers believed. If you run such
forwarders, add the word `none` to the list (`GHOSTTREE_TRUSTED_PROXIES=none`,
or `none,192.0.2.10`) to switch loopback trust off and trust only what you list.
With `none`, a proxy on the same host is no longer believed either, so forwarding
headers from it are ignored; enter that proxy's address explicitly in the list.

The client address used to rate-limit device logins comes from
`X-Forwarded-For`, read only when the direct peer is trusted: all header lines
are joined and read from right to left, trusted proxies are skipped, and the
first untrusted address is the client. Entries a client sent itself therefore
stay to the left and are ignored.

Recommended setup behind a TLS terminator on another host:

```bash
GHOSTTREE_PUBLIC_URL=https://ghosttree.example.com
GHOSTTREE_TRUSTED_PROXIES=192.0.2.10        # the proxy's address as seen by ctx serve
GHOSTTREE_LISTEN=192.0.2.20:8474            # private interface, not a public one
```

The proxy must forward `Host`, `X-Forwarded-Proto` and `X-Forwarded-Host`, and
must overwrite those headers rather than append to client-supplied ones:

```nginx
location / {
    proxy_pass http://192.0.2.20:8474;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-Host $host;
    proxy_set_header X-Forwarded-For $remote_addr;
}
```

`X-Forwarded-For $remote_addr` overwrites whatever the client sent and is the
recommended form. With `$proxy_add_x_forwarded_for` (append) ghosttree still
picks the proxy-added entry, but only if the proxy is in `--trusted-proxies`.

`--public-url` is the simplest switch: with it every cookie is `Secure` no
matter what headers arrive, and requests whose `Origin` equals it are accepted
even if the proxy forwards no headers. It also fixes the base URL printed by the
device login. Use `--trusted-proxies` alone when one server answers under
several host names. `ctx serve --help` lists both flags.

## Test runs never write to a real server

Set `GHOSTTREE_HOOKS=off` (also `0` or `false`) for every agent a test harness
starts. Every hook then exits at once without a server call, `ctx watch`
does not start, and `ctx mcp` only reads. Independently of that, a remote that names no shared repository
(a local path, a `file://` URL, a checkout under a temporary or cache folder, or
a host under `.invalid`, `.test`, `.example`, `localhost`) never becomes a
project: the collector treats such a folder as one without a remote, and the
server answers `invalid_remote` for writes and stores a session from it without
its project.

## Where the time of a hook call goes

The hooks wait for two routes of the server: `POST /api/context/relevant` (the older `GET` form still answers) (every
prompt) and `GET /api/context/bootstrap` (every session start). Their
`http_request` log line carries the group `phases`, the milliseconds of each
step, next to the total `duration_ms`:

| Phase | What it is |
|---|---|
| `pool_wait` | how long queries of the read pool waited for a connection during the request: the change of the pool's wait counter between the start and the end of the route, so no connection is taken to measure it. An approximation: the counter belongs to the pool, so the waits of requests that run at the same time are in it too (an upper bound under load). It lies inside the other steps, not beside them |
| `access` | building the rights of the caller |
| `knowledge` (bootstrap) | reading the entries of the scope |
| `rights` | the visibility and delivery rules over those entries |
| `project_tie`, `requests`, `package`, `waiting`, `interrupted`, `ledger` (bootstrap) | the sections of the briefing |
| `claim` | writing what was delivered; for a prompt the wait for the writer |
| `render` | building the answer |
| `rel_total`, `rel_doc_freq`, `rel_gate_sample`, `rel_gate_count`, `rel_knowledge_fts`, `rel_hint_terms`, `rel_record_use` (prompt) | the steps of the relevance search: counting entries, the frequency of each word, the language gate, the full-text search |
| `hint`, `hint_requests`, `hint_sessions`, `hint_claim` (prompt) | the pointer to an earlier request or session |

Steps that did not run are absent from the line. `hint` contains
`hint_requests`, `hint_sessions` and `hint_claim`, and `rel_*` are inside the
search, and `pool_wait` is inside all of them; add only the outer steps to compare with the total.

Percentiles of one route over the last hour, with `jq` (needs `jq` 1.6 or
newer; the unit name is the one of your installation):

```sh
journalctl -u ghosttree --since '1 hour ago' -o cat |
  jq -s --arg route /api/context/relevant '
    map(select(.event == "http_request" and .route == $route and .phases))
    | . as $calls
    | ([$calls[] | .phases | keys[]] | unique) + ["total"] | map(. as $k
      | ($calls | map(if $k == "total" then .duration_ms else (.phases[$k] // 0) end) | sort) as $v
      | {phase: $k, n: ($v | length),
         p50: $v[($v | length) * 0.50 | floor], p95: $v[($v | length) * 0.95 | floor], max: $v[-1]})
    | sort_by(-.p95)[]' | jq -c .
```

The same with Python, if `jq` is not at hand:

```sh
journalctl -u ghosttree --since '1 hour ago' -o cat | python3 -c '
import json, sys, statistics as st
route = sys.argv[1]; cols = {}
for line in sys.stdin:
    try: e = json.loads(line)
    except ValueError: continue
    if e.get("event") != "http_request" or e.get("route") != route or "phases" not in e: continue
    cols.setdefault("total", []).append(e["duration_ms"])
    for k, v in e["phases"].items(): cols.setdefault(k, []).append(v)
n = len(cols.get("total", []))
for k, v in sorted(cols.items(), key=lambda kv: -sorted(kv[1])[int(len(kv[1]) * .95) - 1 if len(kv[1]) > 1 else 0]):
    v = sorted(v + [0] * (n - len(v)))
    print(f"{k:20} p50 {v[len(v)//2]:8.2f}  p95 {v[min(len(v)-1, int(len(v)*.95))]:8.2f}  max {v[-1]:8.2f}  (n={n})")
' /api/context/bootstrap
```

`cmd/hookbench` reproduces the figures on a database of production size:
`hookbench gen -db /tmp/hb.db` (about four minutes), then
`hookbench run -db /tmp/hb.db -n 300 [-searches 6 -collectors 2 -judge]`. It
works on the file it is given and writes to it like a hook does, so run it on a
copy.

## Short helper runs: the lean profile

Every session carries about 55 KB of fixed context from ghosttree: the tool
list, the rule section and the briefing at the start. A reviewer, a script that
calls `claude -p` or any other short helper run needs little of it. Set
`GHOSTTREE_PROFILE=lean` in the environment of such an agent (the variable
reaches `ctx mcp` and the hooks through the process that starts the agent; the
installed hooks need no change):

| | `full` (default) | `lean` |
|---|---|---|
| tools loaded up front | `context_search`, `context_get`, `context_remember`, `request`, `pain`, `idea`, `coord`, `human_task`, `package` (34.9 KB) | the first four (15.8 KB) |
| briefing at session start | everything it has | binding instructions, at most three pitfalls of the project, 1,500 characters |
| context the hooks may add | 24,000 characters | 6,000 characters |

Tools not loaded up front (`feature`, `runbook` and `comment` always, the rest
under `lean`) stay in the tool list by name, and every one answers under either
profile. What a harness does with that differs:

- Claude Code loads such a tool on demand through tool search and keeps the four
  of the core tier up front (the `anthropic/alwaysLoad` mark in `tools/list`).
  The measurements in the changelog are from Claude Code.
- Codex defers all MCP tools behind its own `tool_search` when the model and the
  provider support it, and lists them directly otherwise
  ([openai/codex#29486](https://github.com/openai/codex/pull/29486)). Whether it
  reads the `alwaysLoad` mark is not stated there, so do not expect the saving
  of the tool list under Codex to match the figures for Claude Code.
- Any other harness loads the tools the way it does.

The profile is set on purpose only: without the variable, and with a value other
than `lean` or `full`, the session is `full`. `ctx status` shows which profile
applies to the shell it runs in, and `ctx doctor --only budget` names the hook
budget of both profiles ("bis zu 24.000 (lean: 6.000)") next to the profile of
that shell; a budget receipt does not record the profile of its session. The
profile of a session that a harness started with its own environment is not
visible from there.

### What the profile does not change

- **`context_get` without paths** returns the whole briefing under `lean` too.
  Asking for it with a tool is deliberate, and the notice that closes a spent
  hook budget names `context_get` as the way to the rest. A lean session that
  wants the short briefing already has it from its start.
- **Subagents** do not follow the profile. The briefing the SubagentStart hook
  puts in front of a Claude Code subagent (up to 6,000 characters: the working
  rules, the work package, matching pitfalls, the mirror) and the rules in it
  are the same under `lean` and `full`, and they do not count against the hook
  budget of the session.
- **The coordination channel** keeps its own budget (12,000 characters per five
  minutes) under both profiles; messages from other agents arrive as before.

### How the hook budget treats a runbook

A runbook that matches a prompt, a command or a path is delivered once per
session, so it must not be cut: the server remembers it as delivered, and it
would never come again. The hook therefore tells the server how many characters
of the budget are left, and the server claims a runbook only if it fits whole
(shortened to the steps' titles if need be, with the line that asks for the
report). One that does not fit is neither sent nor remembered and waits for a
later call. In the text of a hook the runbook comes before other knowledge, and
if the budget has to cut, it cuts after the last whole line and leaves no half
runbook. A hook that runs at the very moment another uses up the budget can
still lose the race for the last characters; the cut is then still clean, but
the runbook has been remembered.

## The gardener's schedule

Owners switch the gardener on per organization or person in the settings
(Gardener) and set how often, which repositories, the budget per run and per
month, and the rules of automatic approval. The gardener's sandboxed unit asks
the server what is due and reports each run:

```sh
ctx garden run-due --repos-dir /path/to/checkouts --state-file /path/state.json \
  --out-dir /path/reports -- --mode agent --propose --sessions 4 \
  --per-session 30 --turns 60 --no-mcp --claude /path/claude --claude-dir /path/claude-home
```

Run it from a timer every hour; most runs find nothing due. `run-due` is the
only way a timer should start the gardener: calling `ctx garden check-knowledge`
directly ignores the switch, the schedule and the budget and records no run. Each repository
needs a checkout at `<repos-dir>/<owner>/<name>`. The automatic approvals run
inside the server every ten minutes, on the authority of the owner who switched
the rules on, and each one can be undone on the Gardener tab.

The rule "Everything" applies every open proposal the way a click on the review
page would, older ones too. The other rules take only proposals filed after they
were set. A correction becomes a new version of the entry, if the proposed text
can stand for the whole entry. "Outdated" waits a day. A proposal that cannot be
applied stays open and shows its reason: a contradiction always needs a person,
an entry that a person verified or that changed after the proposal is left alone,
and what a person took back is not applied to the same target again.

A proposal whose target is settled or gone is closed instead, by the rule
"Everything" and, for the proposals of workflows, by "Apply now": its note is
archived as if a person had rejected it, and the Gardener tab and the run page say
"Closed automatically" with the reason. Undo there, or restoring the note, opens
it again; it is not closed a second time.

The rules apply at most 25 proposals per repository in 24 hours; the owner
changes the number in the gardener settings. "Apply now" is exempt and does not
use up the day.

Automatic approvals never set `verified`, delete nothing, and leave alone what
is private or held back.

In the policy of the workflows an owner picks the kinds of result that apply
without review; each can be undone on the run page. Proposals that were open
before a kind or a rule was switched on wait until the owner presses "Apply now"
under the policy.
