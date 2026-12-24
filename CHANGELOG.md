# Changelog

Notable user-visible changes are recorded here. Ghosttree follows Semantic
Versioning, with pre-1.0 compatibility rules described in
[RELEASING.md](RELEASING.md).

## Unreleased

## 0.2.0 — 2026-12-25

### Highlights

- Less noise for agents: the briefing carries only what arose in the project,
  every entry comes with its number, and an everyday word in a prompt no longer
  brings an unrelated entry.
- One rule decides whether a text reaches an agent: the account that wrote it
  must be allowed to write in the project. Search, hooks, mirror, lists,
  snapshots and workflows all follow it, and renaming an account no longer loses
  its texts.
- Workflows and the gardener can apply their results without review, kind by
  kind and rule by rule. Every result is logged and can be undone.
- Documents and ideas work together with a chat: "Copy for chat" on a document
  and `/ghost idea` to think an idea through.

### Before you upgrade

- Update the server and `ctx` together. With withheld entries, an older `ctx`
  stops at `ctx snapshot export`, `ctx snapshot verify` and
  `ctx review approve --all` with the message of the server.
- Run `ctx install` again on every machine: it adds a hook for subagents and
  updates the installed skill.
- Machine and global knowledge from elsewhere is no longer in every briefing.
  Mark what should be with `ctx knowledge everywhere`.
- Look at the workflow policy: a kind that is switched on now applies all its
  results, also those whose evidence is from a pull request or the web.

### Changed

- An entry that supersedes others takes over their regression state and "applies
  everywhere" when the writer may set them; the answer names what it took and what
  it did not. With one uncovered fix among several, the new entry is uncovered, in
  whatever order they are superseded. Taking an automatic cover back clears it in
  the entries that took it over. An entry that superseded others can be retired;
  those stay superseded.
- Knowledge lines that reach an agent unasked start with the number of the entry
  (`KN-42`), and the briefing says how to open one in full.
- Machine and global knowledge is in the briefing only when it arose in the
  project, a session of the project is evidence for it, or it is marked with
  `ctx knowledge everywhere`. Having been picked up in a project no longer counts.
  Sessions outside a project get the marked entries only. The briefing names how
  many were left out.
- A single everyday word of a prompt no longer brings an entry or a hint. Which
  words are everyday language is read from how they are spread over your own
  sessions; commits, numbers and rare names still fire.
- Feature descriptions no longer arrive with a tool call; `context_get` with a
  path and the search return them.
- The `.ghosttree/knowledge` mirror leaves out the gardener's notes; its index
  says how many there are and how to find them.
- The merge close no longer makes a follow-up issue or a task. Required criteria
  that stay open stay on their issue, and the package shows "Merged with rest". A
  saved workflow that declares `followup` keeps running; a follow-up that still
  waits as a proposal is closed by "Apply now".
- Every kind of workflow result can apply without review: met criteria,
  mitigated pains, archived and lifted knowledge, requirements and comments
  join the seven kinds there were. A kind that is switched on now
  applies all its results, also those whose evidence is from a pull request or
  the web; the run page marks these. Results from private sessions still wait
  for their owner. Each result can be undone on the run page, and an undo is
  refused once somebody changed the object since.
- Automatic approvals of the gardener end a proposal as trusted without a
  confirmer instead of verified, and undoing one archives its note.
- An open proposal whose target is settled or gone is closed when the gardener's
  rule "Everything" or "Apply now" finds it, instead of staying open. Its reason
  stays visible, and it can be opened again.
- A hint of a workflow that read a private session goes to the owner of the
  session alone.
- Workflows read a session in turns: a typed message and everything until
  the next. A turn counts for a pull request only when it shows work on it
  (a git event, a `gh pr` command or address, an issue or package of the pull
  request's work package). The wish intake reads only those messages, each with
  the agent's answer before it, makes no model call without a new message, and
  compares wishes with what the search finds instead of every open criterion.
  Messages of turns that nothing with an intake ahead carries (no evidence, an
  issue in no package, a merged, closed or unknown pull request no run read) go
  to the project's daily wish check once, in a run per owner, so that a private
  session hides only its owner's run. Sessions its caps left and messages that
  did not fit into a merge are owed to the next daily check. Knowledge after a
  merge and the review scope take a session's work only from its turns of the
  pull request. Pull request notices and messages of other sessions no longer
  count as typed. A long session is read from its newest end, and the turns of
  a session are kept between runs while it has no new line.
- Lists of documents (web, `ctx doc ls`, API) start with the newest revision
  instead of being sorted by kind and slug.
- On a narrow screen the outline of a document is folded, so the text starts on
  the first screen.

### Added

- A request that only waits to be completed says so: at least one criterion is
  met, none is open and the pull request of its work package is merged. The
  `next` line of `request action=get` and of the answer to the last criterion
  says "ready to complete", the briefing names up to five such requests to an
  account that may complete them, and the issue page says it beside "Done".
  Nothing is closed by it.
- `request action=get` lists the knowledge entries that mention the request, as
  far as the reader may be given them.
- "Copy for chat" on a document: title, address and the marked text as a quote,
  with what an agent needs to add the answer as a new revision.
- A copy button says when the browser did not take the text, and tells a screen
  reader when it did.
- `/ghost idea <topic or IDEA-n>`: think an idea through in a conversation; the
  original words, a summary and the open decisions end up on the idea. Run
  `ctx install` again to update the installed skill.
- A comment, issue, idea or pain that mentions an agent says that no running
  agent was reached.
- `ctx knowledge unmerge <id>` takes back a merge the gardener's rule
  "Everything" applied, with the right the undo on the gardener's tab needs.
- The gardener rule "Everything": every open proposal is applied through the
  checks of the review page, logged, and can be undone. A correction becomes a
  new version of its entry. Proposals that cannot be applied stay open with their
  reason: contradictions, corrections without a whole text, merges whose older
  entry says something the newer one does not carry, entries a person verified or
  changed since, and changes a person took back before.
- A cap for the rules of the gardener per repository and day, 25 unless the
  owner sets another. "Apply now" is exempt.
- The Gardener tab pages through all automatic approvals.
- "Apply now" in the workflow policy: the owner applies once what was open before
  a kind or a rule was switched on.
- The read tools `issue.search`, `idea.search` and `pain.search` for own
  workflow prompts, and the input `wishes.related`.

### Fixed

- What a Claude Code subagent writes from a worktree of its own carries the
  commit of that worktree, not that of the main session. Where the directory of
  a call is not known, the entry has no commit. This needs the hooks of
  `ctx install claude`; `ctx doctor` says so when the hook is missing.
- A late or repeated GitHub delivery no longer puts a pull request back to an
  older state, and never changes the head or base of a merged one.
- "Connect a device" shows the command right after "Install" instead of leading
  members, and owners of an instance in use, to the inbox.
- A task opened in a session of `ctx web` has a link to the full sign-in, and
  back, where the button to report it done is missing.
- "Copy link" on a document copies, on an older revision the link to that one.
- Links from the command line and the tools open again: commits, saved searches
  and the checklist of a pull request led to pages that do not exist. Links that
  were handed out before redirect.
- Projects without a host (`org/name`) and with an unusual id (`ai//opt/x`, a
  subgroup on GitLab) have working pages and links for every kind of object,
  tasks included. The latter live under `/ui/~/`.
- The section ghosttree keeps in a pull request text follows a change within
  minutes. A successful write was reported as an error and paused for 30 minutes.
- The install line in the README downloads the installer from the newest GitHub
  release; the address it named before answers 404.
- `ctx doctor` no longer fails because OpenCode is on the machine but not set up
  for ghosttree, when another agent is, and it speaks English throughout.
- Workflows no longer run on release promotions (head `release/*`, or a
  back-merge of `main` into `dev`) except the chronicle; the other runs show as
  skipped with the reason.
- The input `pr.commits` is bounded: whole messages for up to 20 commits, only
  subject lines above that, and at most 8,000 characters with a note of how many
  commits were left out.
- A workflow whose monthly budget is used up starts no further run: it is
  recorded in the state budget with the cap as reason.
- Knowledge, file descriptions and feature pages reach agents again after their
  author renamed the account. Whether a text is delivered depends on the account
  that wrote it, not on the name it had. The same goes for who confirmed an entry
  and for the author line of descriptions.
- `created:` and `updated:` find an old entry however many younger ones there
  are: in the search of agents, the command line and the search page, the period
  is part of the query for every kind but sessions on that page.
- A word with a colon at its end (`dev: proposals`), as in a pasted title, is
  searched as text instead of being refused as an unknown qualifier.
- More pasted titles are searched as text: a dash before the first word
  (`-race fails`) or a flag (`--json`) in a line without a qualifier, a single
  quotation mark (`27" wide`) and `feature: …` or `task: …` before a word. An
  unknown qualifier such as `continue:false` stays an error, which now says to
  put the text in quotes.
- A known qualifier that would be searched as text without notice is an error:
  behind two dashes (`--label:bug`), in capitals (`Is:open`) or between
  quotation marks that opened by accident (`27" is:open "foo bar"`).
- The gardener no longer replaces a description by a person whose account may not
  write any more, nor drops a paragraph such a person wrote. It leaves the file to
  a person, says so and goes on with its run.
- `ctx ghost archive` names descriptions withheld from agents instead of calling
  the path undescribed, and `ctx mirror` moves them along with a renamed file.
- A description on a branch that agents do not get no longer hides the
  project's description of that path from them.
- Descriptions that a rule of the gardener or its automatic check applied reach
  agents. They count as written by the account that switched the rule on, or by
  the gardener's account for the check, the ones already there included, and
  still say that nobody confirmed them.
- The knowledge list in the web interface takes `created:` and `updated:`.
- A person with write access takes over the text of a feature that agents do not
  get because somebody who wrote it left: "Take over text" on its page, signed in,
  never with a token. Agents get that version and later ones of members, not the
  versions before it. The page keeps who wrote what and who took it over, and the
  take-over holds as long as that account may write.
- The gardener leaves out descriptions only a person may replace before it pays
  for a session, and its report counts them. It asks its model only about
  knowledge that agents get.
- Changing the state or the links of a feature says when its text is withheld, and
  `ctx feature import` names such features and goes on instead of failing.
- Taking a feature text over twice at the same moment reports success both times,
  and earlier versions without their text say so (`withheld`).
- `ctx snapshot export` and `ctx snapshot verify` take `--db` and `--project`: the
  operator reads the whole snapshot from the database on the server host.

### Security

- A knowledge entry that agents do not get no longer hands out its text when read
  by number (`context_search` with `knowledge_id`, `ctx knowledge show`, the API and
  its history). The answer says so and links to the web interface.
- Whoever takes over a placeholder name another account gave up ("user",
  "admin") no longer vouches for the texts that account wrote, and hooks, briefing
  and search no longer deliver texts and confirmations of a disabled account.
- The mirror in `.ghosttree/tree/`, the history of a description, the feature
  search, list, page and export of the API, and the inputs of workflows follow the
  same delivery rule as search and hooks: agents get no text of an account that
  may not write in the project. The web interface still shows everything.
- Answers that carry such a text along with something else leave it out as well:
  the features an idea changes, references (`/api/refs`), the list of unguarded
  fixes, the triage of broad entries, and the answers to changing a feature or an
  entry. A change that succeeded is reported as one, without the text.
- Only a person signed in to the web interface reviews and releases a knowledge
  entry that agents do not get. A token is refused with the address of the page;
  `ctx review approve --all` leaves such entries out and counts them. Reviewing any
  other entry with a token, and rejecting, work as before. No token, and no session
  from a one-time link, moves such an entry or one whose earlier versions agents do
  not get. An entry moved to another project is `trusted` there, no longer
  `verified`: a review counts in the project it was given in.
- The knowledge list of the API, the entries that wait for review and context
  snapshots give agents no such text either. Lists name the entry (`withheld`), a
  snapshot keeps it and refuses it when read. With such entries in a snapshot,
  `ctx snapshot export` with a token fails and `verify` counts what it could not
  check.
- The title of such an entry reaches agents as one line of at most 200 characters.

## 0.1.1 — 2026-12-14

The release workflow refused to publish `v0.1.0` because the release signing
key had not been issued yet. This release is 0.1.0 with that key, so the
archives are signed and the installer can check them.

### Fixed

- The minisign release key is issued. `install.sh`, `ctx update` and
  `ctx server update` verify releases against it, and `SECURITY.md` names it.

## 0.1.0 — 2026-12-14

Changes since `0.1.0-rc.3`. The very detailed notes that used to stand here,
entry by entry with their review rounds, are in the Git history of this file;
the pull request titles in `git log v0.1.0-rc.3..v0.1.0` name every change.

### Highlights

- ghosttree remembers, and it works. Knowledge, requests, pains, ideas and file
  descriptions live next to the code, and workflows (blocks and templates, run
  from events such as a merge or a push, with runs, costs and budgets) use that
  memory: a review of every pull request against the criteria it touches, a wish
  intake that sorts what people asked for, a merge close that files a follow-up
  for what is left, a repository chronicle, a watchdog for stuck work. Workflows
  propose; people decide, in batches, in the inbox.
- A web interface modelled on a code host: repository tabs, one side panel for
  issues, ideas, pains, packages and pull requests, a Checks tab, a command
  palette, a Workflows tab built like Actions, settings and insights.
- GitHub integration: a GitHub App for repositories, pull requests, commits and
  check runs, sign in with GitHub, CI suggestions at the matching criterion, and
  a "Lastenheft" section and check run on the pull request.
- A shared workplace for people and their agents: accounts, organizations and
  roles, coordination rooms with delivery into running Claude Code sessions,
  hybrid search, and the gardener, which checks knowledge and file
  descriptions against the code and only proposes.
- Install and operate it yourself: a signed one-line installer, `ctx server
  install` and `ctx server update`, a Docker image, backups, and a terminal
  interface.
- Security: roles are enforced by default, private sessions stay private, free
  text is checked for secrets before it is stored, request bodies and writes
  are bounded, and releases carry two signatures. Go 1.26.12.

### Before you upgrade

- Run `ctx install` again on every machine after upgrading: it adds the
  SessionEnd and SubagentStart hooks and rewrites the rule section in `CLAUDE.md`
  and `AGENTS.md`, which now names the twelve core tools.
- Per-project roles and visibility are enforced by default. Only the explicit
  value `GHOSTTREE_ENFORCE_ACCESS=0` keeps the old log mode (`access: would
  deny`, nothing refused inside an organization) and prints a warning at start;
  use it only on a server with a single user. In both modes an account of
  another organization sees and changes nothing, private transcripts stay with
  their owner, and project snapshots need the member role. Some refusals hold
  in both modes: a guest writes nothing the role matrix does not give them, and
  approving knowledge needs the review right.
- Existing instances move to owners with `ctx db migrate-owners --db <path>`:
  first `--dry-run`, then `--apply --backup <file>` with the server stopped.
- `ctx person add` is deprecated; use `ctx account add`. Existing person tokens
  keep working and are migrated on startup.
- Hybrid search is off unless `GHOSTTREE_EMBED_URL` is set. Sessions are only
  sent to the embedding server when `session` is named in
  `GHOSTTREE_EMBED_KINDS` (`all` does not include it; `all,session` does).
- Building from source needs Go 1.26.12 or newer.
- Transcript lines are packed from the first start on, and the first start
  builds a narrow index from chunks to sessions. An older ghosttree cannot read
  packed lines, so take a backup before upgrading. `ctx db slim-sessions` and
  `ctx db slim-search` shrink an existing database, followed by `ctx db vacuum`
  with the server stopped; see `deploy/README.md`.
- A saved copy of the template `merge-abschluss` needs the line `pain_close: 5`
  added by hand; new copies have it.

### Added

#### Workflows: memory that does work

- A Workflows tab built like Actions: workflows on the left, the runs on the
  right with status, trigger, pull request, branch, duration, cost and age, and
  filters that live in the address. The gardener and the session distiller are
  pinned as system workflows. Workflows can be started by hand with a dry run
  (`ctx workflow run <name> --pr N [--idea N] [--dry-run]`, the MCP tool
  `workflow_run`); a dry run writes nothing into the project.
- What workflows propose is decided in the inbox: one entry per run with a tick
  for each proposal, accepted or rejected in a batch with the same checks as the
  review page. Hints tell you something that needs no decision, and the
  inbox shows rejected and unread proposals per workflow, the cost per accepted
  one and the acceptance rate. Results that would change the project stay
  proposals until a person accepts them, unless the owner's policy lets a
  kind apply by itself (one click takes it back).
- Review of a pull request (`ghosttree/pr-review`): at the opening and at every
  new head commit it judges each criterion of the requests the pull request
  touches as proven, open or contradicted by the diff. A verdict stands only on
  a passage that is in the diff word for word; the text of a pull request or a
  commit message proves nothing. The review shows as the check run "ghosttree
  Review"; a run without a verdict shows as "action required", not as success,
  and an owner can release or block a head commit with a reason. The review
  also names a test that covers a pitfall when the change removes it, and the
  pitfalls and decisions anchored to the changed files. A public repository gets
  numbers only. A pull request that names no request asks for action, except on
  `fix/`, `hotfix/` and dependency branches and from bots; a `release/` pull
  request reads the requests of the pull requests it brings to main.
- Wish intake (`ghosttree/intake`): reads what people asked for in the sessions
  of a pull request and sorts every wish, with their own words as the quote, as
  already captured, partly captured, done or new. A new wish becomes a proposed
  idea, pain, issue or criterion; a wish that was filed is not proposed again.
  Check-ins on pushes and daily propose nothing twice.
- Merge close (`ghosttree/package-close`): when a pull request with a work
  package is merged, every open criterion is judged against the change. Required
  criteria that stay open become one follow-up issue and a message to whoever
  made the package; a criterion proposed as met is always confirmed by a person.
  For pains of the package it proposes "mitigated" (never "resolved") with a
  required sentence on what remains.
- Branch knowledge after a merge (`ghosttree/branch-knowledge`): each entry that
  applied to the merged branch alone is proposed to be archived or lifted to the
  project or the target branch; none applies by itself. A merge runs these steps
  in a fixed order and they share one budget (1 USD by default).
- Repository chronicle (`ghosttree/chronicle`): one short entry per merge into
  `dev` or `main`, with chapters that sum up the entries since the last one.
  It is a small newsletter: entries appear without an owner's acceptance, unless
  the run read a private session or the text holds an address, a path or
  something that looks like a secret. Owners edit or withdraw an entry. The page "Chronicle",
  `chronicle.atom`, `ctx chronicle` and the MCP tool `chronicle_get` show it,
  and a "Watch" menu (Participating, Branches, Releases, Off) sends new entries
  to the inbox as quiet subscription cards.
- Between the merges: the watchdog tells a person once when running work waits
  for them (a question, a task, an agent silent in the middle of a turn); the
  handover writes a note on the issue when a session ends with open work; the
  tidier suggests closing packages whose pull request is done and reminds of
  tasks marked done but not confirmed; the resubmission suggests reopening
  deferred decisions whose date or trigger has come. New events: `pr.opened`,
  `pr.pushed`, `session.ended`, `session.idle`. None of these closes anything
  by itself or restarts an agent.
- The gardener is a system workflow: its runs, results and costs are listed
  with the others, it shows "Running" only with a recorded run, and a merge into
  the default branch makes it due a few minutes later so that it describes what
  the merge changed. The session distiller is a system workflow of its own,
  off until an owner switches it on.
- Gardener check (`ghosttree/gardener-check`, template `gaertner-pruefen`): takes
  over a proposal of the gardener only when a program can prove it: a
  description that fits its file, a test that stands in the code with green CI,
  an entry whose path is gone. A second model must agree and quote the code word
  for word, the owner ticks each kind in the workflow policy (all off by
  default), nothing from a private session, at most 10 per run and 25 per day.
  It is accepted as machine checked, never as verified, and can be undone.
- Coverage of file descriptions: every file of a project is described, out of
  date, exempt or missing, counted per project and directory (`ctx ghost
  status`, `GET /api/ghosts/coverage`, the Code tab, Insights). Exemptions carry
  a reason, author and time, and are permanent or temporary.
- Balance and outcome of a session: the session page says what the session
  changed, counted from rows of the database (commits, knowledge, requirements,
  issues, ideas, pains, work left open) and not told. It never says that a goal
  was reached and closes nothing. `GET /api/sessions/{id}/balance` and
  `GET /api/session-outcomes` expose it with the same access rules.
- Knowledge release on evidence (`ghosttree/knowledge-release`, no model, applies
  only where an owner ticked it in the workflow policy): a distilled entry
  leaves quarantine as `trusted` when two public sessions of two different
  accounts back it with a quote that is still in the transcript. Nothing that
  rests on a private session is ever released this way. What an agent decides
  alone is stored as a draft until a person confirms it. The gardener also gets
  duplicate candidates to compare (nothing is merged), and `ctx db
  knowledge-stats` measures the result.
- A proposal queue (`ghosttree/proposal-queue`, no model) bundles proposals about
  the same object and sets aside, never deletes, those that no longer apply.
- Insights, counted from the stock without a model: created, done and dropped
  per kind, lead time, open requests, met criteria, workflow runs and their cost
  (`ctx insights`, `GET /api/projects/{p}/insights`), and workflow counters in
  `/metrics`.
- Sessions are tied to the commits and pull requests they produced (from the
  reflog, the commit message and the pushed range), and pull request, commit and
  request pages show which sessions the work came from, at the visibility the
  viewer may read.

#### GitHub

- A GitHub App connects an organization: its repositories join as projects, and
  pull requests, commits and check runs are read by webhook.
- Sign in with GitHub as a second way in (`GHOSTTREE_GITHUB_LOGIN=1`, off by
  default). It signs in an account that linked GitHub on its profile page and
  nothing else: it never creates or links an account and gives a session, not a
  role.
- CI suggestions: finished check runs appear at the matching open criterion as a
  suggestion ("data from GitHub, not evidence yet"); they meet nothing by
  themselves.
- Member comparison: the settings of a connected GitHub organization list who is
  on GitHub and not in ghosttree and the other way round; it never changes a
  member or a role.
- Lastenheft in the pull request: a section between two hidden markers in the
  pull request text and a check run "ghosttree Lastenheft" show request numbers
  and criteria counts, never titles. A pull request on a branch without a work
  package gets one from the server. Text outside the markers is never touched.

#### Web interface

- A web interface modelled on a code host (the previous one is gone, its
  addresses redirect): the repository is the starting point, with the code tree
  and file descriptions, and issues, pains, ideas, features, runbooks, pull
  requests, commits and workflows as tabs, each with what was said about it.
- A home page with your repositories, what waits for you and the latest merges;
  an inbox with two sections (what waits for you, what was said to you); one
  side panel for issues, ideas, pains, packages and pull requests; a Checks tab
  and a merge status line on pull requests.
- A command palette (Ctrl+K or `/`) for pages, repositories, objects by number
  and commands, a search that answers while you type with qualifier completion,
  and one row component for every list.
- Account settings on a page of their own, grouped organization settings, a
  glossary that fixes how each object is named in German and English, and a
  language per person (German or English, with a DE | EN switch).
- Sign-in by email (code or link), optional email and password, one-time login
  links and `ctx web`, a welcome card for new members, and images on pains and
  issues.
- Comments and reactions, Markdown everywhere (including `mermaid` diagrams and
  alerts), documents in the browser and rooms as a conversation.

#### Accounts, organizations and sharing

- Accounts with revocable, time-bound API tokens, sign-in with OIDC, one-time
  codes or login links, and `ctx login`, a browser-approved device login that
  gives each machine its own token.
- Organizations, projects and invitations. Project roles `owner`, `lead`,
  `member` and `guest`, a reviewer flag, and agent roles. Projects have owners as
  on GitHub (a person's namespace or an organization), and a project is shared
  with its organization or private. An organization can claim a repository
  prefix such as `github.com/<org>/*`.
- Projects without Git (`<org>/<name>`), invitation links, and a one-time pairing
  code that connects a new machine (`ctx join --server <url> --pair XXXX-XXXX`).
- "Share my sessions with the project", per person and repository, set from the
  web page only. Workflows read every session of a project, but what comes out
  of a private session belongs to its owner until they accept it.

#### Coordination

- Coordination rooms with delivery states, direct messages and groups, durable
  threads, `ctx coord` and the matching MCP tools.
- Delivery into running Claude Code sessions through an opt-in channel (`ctx
  claude`, or `ghclaude`). `@name` mentions reach people and agents across
  accounts, `@agents` addresses every active agent of a project, and a message
  carries an authority derived from the sender's project role.
- Presence, a loop guard, and pause or interrupt of a Claude agent from the web.
- Agents are authors: entries carry harness, model, machine and session.
  Statistics per harness and model, and search qualifiers `by:agent`, `by:human`,
  `harness:` and `model:`.

#### Knowledge, requests and review

- Pains (`PAIN-n`), tasks for people (`human_task`, with numbered steps), ideas
  with an idea workshop and open decisions, features (`FEAT-n`), runbooks,
  labels, topics, saved searches, work packages bound to a branch and a pull
  request, and comments (`ctx comment`).
- Agents can replace outdated knowledge (`supersedes`) or retire it. Knowledge
  and requests can be filed in another project or for another machine.
- "In short" (Kurz erklärt): a plain-language note for every object, written in
  bulk through the Message Batches API.
- The gardener (`ctx garden check-knowledge`, opt-in): a hardened Claude Code
  agent without Bash that checks knowledge against the code, rotates through
  projects, finds duplicates and contradictions, and writes file descriptions
  after a merge. It only proposes; a person decides.
- Immutable context snapshots (`ctx snapshot`) with per-project access.
- Bounded automatic hook context, a session profile (`lean` or `full`) with a
  short briefing, twelve core MCP tools loaded up front, and knowledge that
  arrives with a prompt is picked from rare words, once per session.
- Qualifier search (`is:`, `label:`, `area:`, `since:`, `pr:`, `branch:` and
  more) and `ctx open` to link any object.

#### Search

- Hybrid search: full text and an embedding ranking fused by reciprocal rank,
  for knowledge, requests, file descriptions, pains, documents and (opt-in)
  sessions. The default search leaves out sessions, and one search index serves
  all transcripts.
- Sessions are searchable and addressable by a random id.

#### Install and operate

- A public `install.sh` that checks a minisign signature and the SHA-256 of the
  archive before it installs `ctx`; `ctx update` does the same and installs a
  release only if both checks pass.
- `ctx server install` sets up a server on a Linux machine with systemd (key,
  settings, service, nightly backup, first administrator, check, login link);
  `ctx server update` goes back to the old version and database if the new one
  does not come up; `ctx server doctor` checks it. TLS through a proxy or the
  server's own certificate (Let's Encrypt).
- A Docker image per release on `ghcr.io` (amd64 and arm64, signed), a
  `compose.yaml`, and `ctx server install --docker`.
- `ctx db backup` and `ctx db restore`, `ctx db vacuum`, `ctx db check`,
  `ctx redact-sessions` and `ctx strip-images`.
- A terminal interface (`ctx` without arguments) with a Project and an Inbox
  mode, a command palette and settings.
- Releases carry a minisign signature over `checksums.txt` next to the Sigstore
  bundle.

### Changed

- Every permission check asks one named right from a catalog, and the browser,
  CLI and MCP ask the same one.
- Secrets typed into a prompt are redacted by their label before a transcript is
  stored. Stored transcripts no longer keep base64 images and files, and are
  packed.
- The MCP server lists twelve core tools instead of 76 up front; `feature`,
  `runbook` and `comment` load on demand. Core tools answer with text alone.
- `ctx` starts in 4.5 ms instead of 14.5 ms, and hooks no longer wait for work
  they do not need.
- Search: sessions are left out by default, several words are joined with AND
  first, and searches have partial results instead of timeouts.
- A bare `#231` in a text of a repository is the pull request of that number;
  knowledge is named KN-n.
- The gardener runs as a real, hardened agent by default and left the inbox;
  its proposals are results of its runs. The model for "In short" has its own
  entry in `llm.json`. `klein` points to `claude-haiku-5-5` on a new server
  using Anthropic.
- Guests see their project only and no longer write in project rooms.
- The web interface's static files are cached by the browser.
- The session distiller shows the 30 entries most like the session (by embedding
  similarity, the word filter as fallback) instead of every title of the
  project, about 35,000 tokens less per session at 1,200 entries. Prompt version
  v6.

### Fixed

- Joining from a fresh machine: the collector service is always set up, `ctx
  doctor` skips harnesses that are not installed, and a machine name that
  another account uses no longer blocks the join.
- Guests no longer learn that hidden sessions exist, no longer get the member
  list of a project room, and cannot count hidden events through ids or cursors.
- Browser sessions survive a server restart.
- Coordination: agents can open question, approval, blocker and handoff waits;
  the `@agents` brake cannot be bypassed.
- Cache tokens are counted for the model jobs; "In short" and the gardener no
  longer fail when thinking used up the output limit.
- The collector skips Workflow journals and backs off on conflicting
  registrations, and a session is assigned to its project once the transcript
  names the working directory.
- No typed text is lost on a failed form, and deleting asks for confirmation.

### Security

- Roles are enforced by default; private sessions are read by their owner alone,
  also by workflows, until the owner accepts what came out of them.
- Free text is checked for secrets at every write path (refused with 422
  `secret_detected`, never echoing the value), for more token formats; new
  tokens start with `gtk_`. Prompts and commands are redacted before upload.
- Every API request body is limited to 1 MiB (more only for transcripts,
  documents, attachments and similar routes), writes per account are limited, and
  server errors answer with a fixed message and a request id.
- A web session started from a one-time link does everyday work only; device
  tokens stop working after 90 days without use; lockouts bind to address and
  source so a stranger cannot lock an owner out; `/metrics` is closed to
  strangers; responses carry HSTS, a permissions policy and a stricter CSP.
- The GitHub access token of a profile link is revoked at GitHub as soon as the
  callback has read who the person is.
- Releases carry two signatures; `install.sh` refuses a downgrade; the release
  workflow creates a draft, checks the files and publishes afterwards.
- The client does not follow links when it writes `.ghosttree/`, keeps the
  mirror private to the user, and runs git with fsmonitor, hooks path and
  external diff switched off.
- Go 1.26.12 and `golang.org/x/net` 0.64.0 (known vulnerabilities in `net/http`,
  `mime/multipart` and `x/net`), after 1.26.10 (`crypto/x509`) and 1.26.11
  (`net/http`); `github.com/go-jose/go-jose/v4` 4.1.6; released binaries use the
  fixed standard library.
- The benchmark harness `bench/agent-compare` runs every agent in a sandbox
  without a network and reaches the model only through a proxy.

## 0.1.0-rc.3 — 2026-08-29

- Reject symlinked SQLite database and sidecar paths before changing file
  permissions.

## 0.1.0-rc.2 — 2026-08-29

- Keep SQLite databases and their WAL sidecars owner-readable only.

## 0.1.0-rc.1 — 2026-08-29

- Initial source-available preview.
- Keep exported transcripts and saved credentials owner-readable only.
- Reject non-local login return targets and bound HTTP server timeouts.
- Add OIDC sign-in for the web UI (authorization code with PKCE, discovery via
  the issuer) configured with `--oidc-issuer`, `--oidc-client-id`,
  `--oidc-redirect-url` (or the `GHOSTTREE_OIDC_*` variables; the client secret
  is read from `GHOSTTREE_OIDC_CLIENT_SECRET` only). Accounts are created by
  one-time codes, never by open registration: an empty instance writes a
  bootstrap code to `<data dir>/bootstrap-code`, `ctx account claim-code`
  connects an existing account to its OIDC identity, and `ctx account
  login-link` issues a single-use login link for setups without an identity
  provider. Web sessions now belong to an account. The token login stays until
  an account has an OIDC identity. Session cookies are `Secure` over HTTPS.
