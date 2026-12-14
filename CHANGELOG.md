# Changelog

Notable user-visible changes are recorded here. Ghosttree follows Semantic
Versioning, with pre-1.0 compatibility rules described in
[RELEASING.md](RELEASING.md).

## Unreleased

Changes since `0.1.0-rc.3`. The very detailed notes that used to stand here,
entry by entry with their review rounds, are in the Git history of this file;
the pull request titles in `git log v0.1.0-rc.3..HEAD` name every change.

### Before you upgrade

- Run `ctx install` again on every machine after upgrading: it adds the
  SessionEnd and SubagentStart hooks and rewrites the rule section in `CLAUDE.md` and
  `AGENTS.md`, which now names the twelve core tools.

- Existing instances move to owners with `ctx db migrate-owners --db <path>`
  (first `--dry-run`, then `--apply --backup <file>` with the server stopped;
  `--apply` refuses while another process has the database open, and the
  backup is the file as it was, taken before anything opens it).
  It keeps what a connected organization's prefix covers in that
  organization, gives everything else to the person who used it first,
  archives throwaway remotes, and refuses (changing nothing) if anyone but a
  service would lose access to a project. Whoever wrote anything under a
  remote counts (sessions, knowledge, requests, documents and the other
  entries); a remote several people wrote to stays where it is and is listed
  as contested until the plan assigns it with `to`. Sessions without an
  account go to the instance owner. A JSON plan (`--plan`) names the
  exceptions by the ids projects have before the migration; running it again
  with the same plan changes nothing.
- What workflows propose is decided in the inbox: one entry per run with a
  tick for each proposal, accepted or rejected in a batch with the same checks
  as the review page. A new kind of entry, the hint, tells you something that
  needs no decision (it leaves when read or after two weeks; a workflow may
  write at most three per run and twenty per person and day). The new
  template `vorschlags-stau` (block `ghosttree/proposal-queue`, no model)
  bundles proposals about the same object and sets aside, never deletes, those
  whose issue is closed, pull request dropped, file or entry gone, or that
  waited over 30 days; "Bring back" restores them. Insights shows accepted,
  rejected and unread proposals per workflow and the cost per accepted one,
  from five runs with a verdict. Owners get a hint at 80 percent of a monthly
  cap, and a suggestion to pause a workflow or sharpen its instruction when
  under 30 percent of its judged proposals were accepted; nothing is switched
  off automatically. The workflow names `system` and `ghosttree` are reserved.
- Distilled knowledge no longer waits for a person to judge each entry. The
  new template `wissens-freigabe` (block `ghosttree/knowledge-release`, no
  model, on a schedule) lets an entry out of quarantine as `trusted` when
  independent evidence stands: two public sessions of two different accounts
  (a second session of one account, or a continued session, is one voice), each
  with a quote of at least 40 characters that is still in its chunk, comes from
  what a person or an agent said before any tool call (not from a tool or a web
  page) and shares at least four words with the claim, and no duplicate or
  contradiction note of the gardener is open about it. It changes something
  only where an owner ticked "Release knowledge with two accounts as evidence"
  in the workflow policy; otherwise it reports what it would have done. Never
  `verified`, never anything that rests on a private session, at most 25
  entries per project and run and 50 per day. The same pass takes an entry back to
  `staged` when that stops holding, or when it was delivered more often than
  nine in ten of the entries that proved useful (never below 10 deliveries,
  never younger than 14 days) without being searched for or used; entries a
  person verified are left alone. Which kind of workflow result applies by
  itself, on which evidence and how it is taken back is one table
  (`workflow.ReleasePolicy`), and a test holds it to what the gate does.
- A workflow may now take over proposals of the gardener, but only what a
  program can prove. The new template `gaertner-pruefen` (block
  `ghosttree/gardener-check`, on a schedule and right after each run of the
  gardener, model alias `gründlich`) checks three kinds against the default
  branch: a description that fits the blob of its file (and the file has none
  yet), a test that stands in the code while the last CI run of the commit is
  green (the pitfall is recorded as covered by it), and an entry whose named path
  is gone (marked `stale`, never deprecated or deleted). A proposal is taken over
  only if all of this holds: the mechanical check passes, a second model, not the
  gardener's own and without its reasoning, agrees and quotes the code word for
  word and the quote is found in the code without comments (for an outdated entry
  it must name what is gone), the owner ticked the kind in the workflow policy
  (all off by default), the proposal comes from no private session, and the caps
  hold (10 per run, 25 per day and project). The owner also names, in the same
  policy, the alias of the second model (it has to be another model than the
  gardener's; a gardener on no alias holds everything back), the required CI
  checks (none named, no test is taken over; a name or `app:<number>`), and per
  repository the branch the work happens on: an entry is outdated only if the
  path is gone on the default branch and on that one, and only for a note whose
  paths were once described, after a day's wait. A directory, link or submodule
  at the path counts as there. Test covers are for Go only, real test functions
  that do not start with a skip. Corrections, duplicates,
  contradictions, a met criterion and a missing test are never taken over. A
  taken-over proposal is accepted as machine checked with the check and the quote
  on the run page, never as `verified`, and can be undone there; the owners get
  at most one note a day with the number. The check reads the default branch
  through the GitHub App (the right Contents: read); without it nothing is taken
  over. `workflow.ReleasePolicy` has a row for it (KN-5767).
- The gardener gets candidate pairs for duplicates: a word filter picks at most
  five similar pairs per session, the model compares them, and a confirmed one
  is a staged note with a verbatim quote from each entry, as before. Nothing
  is merged. `ctx db knowledge-stats --db <path>` measures the share of
  repeated findings, the sessions behind the entries, what the release rule
  would do, the spread of delivery counts and the length of the title list in
  the distillation prompt; it opens the file read only and may run on the live
  database.
- A GitHub owner verified by GitHub has precedence over an unverified
  namespace of the same name: linking a login (a person's namespace takes the
  login as its address) or connecting an organization's GitHub source moves
  an unverified namespace holding that name to `<name>-<n>`, without a
  redirect, logged, and with a notice to its owners on the organizations
  page. Former addresses reserve nothing against a verified owner, and no
  namespace takes a name a verified login or connected source owns.
- A verified GitHub account (`account_github.github_id`) belongs to one
  account, by number and by login: on startup, a number or a login several
  verified accounts share drops back to the login alone on all of them, and
  linking it again moves it.
- Organizations that exist before this version keep their name and address
  when GitHub is connected: only the picture follows the GitHub organization.
  An owner switches "Name and address: Take from GitHub" on in the settings
  (Connected sources) to let both follow; `ctx db migrate-owners` sets it with
  `"follow_github": true` in the plan and otherwise keeps them as set. Named
  project ids from before a change of address (`<old slug>/<name>`) keep
  working: the server reads and writes them as the project's current id.
- `GHOSTTREE_HOOKS=off` switches every hook and `ctx watch` off, and makes
  `ctx mcp` read only (every writing tool answers that nothing was written);
  set it for the agents a test harness starts, so test runs never write to a
  real server.
- The gardener is a built-in feature: its account stays a service but is
  listed neither among an organization's members nor under "Services"; it
  shows on the Gardener tab.
- The gardener has a schedule per organization and person, set by its owner in
  the settings (Gardener: on or off, daily, weekdays or weekly at a time,
  repositories, budget per run and per month, rules of automatic approval).
  Point the gardener's timer at `ctx garden run-due --repos-dir <dir>
  --state-file <file> -- <the flags of check-knowledge>` and run it hourly
  (`--state-file` is required; each namespace's monthly budget is checked
  before every repository); it asks the server what is due
  and reports each run. `ctx garden check-knowledge` keeps working as before.
- File descriptions are now mainly the gardener's: with `--propose` it writes
  them itself (harness `gardener`) instead of filing a description note. The
  files the merges into the default branch brought since its last run come
  first, anchored on their merge commit, and the directory of a new file
  follows; a description that no longer fits its file is revised. Paragraphs
  an agent or a person wrote stay word for word, and the server refuses a text
  of the gardener that drops one (`kept_paragraphs`). The description sessions
  run on `--ghost-model` (default `claude-haiku-5-5`) and count against the
  gardener's budget; `--dry-run` says how many files and directories it would
  describe and at what estimated cost. Agents are asked to describe a path only
  when they know something the code does not show; run `ctx install` again to
  get the new wording of the rule section.
- Projects now have owners as on GitHub. A write makes a remote a project
  only where nothing is in doubt: the claimed prefix of a connected
  organization the writer is a member of, or the writer's own GitHub login
  verified by GitHub. Everything else stays unclaimed (each author sees the
  own entries, sessions run without the project) until somebody claims it
  explicitly with `ctx project claim`; that is refused as contested while
  other accounts have entries under it, and the instance admin decides with
  `ctx project claim --force --org`. A `github.com/<login>/...` repository
  is claimed explicitly only by the verified owner of that login, a member of
  the organization connected to its prefix, or the instance admin
  (`not_github_owner`); the instance admin gives a known project another owner
  in the web (Organizations page, "Ownership") or on the server with
  `ctx project reassign <remote> --to <namespace|org> --db <path>`, logged on
  both sides. Moving ownership never works over the API, not even with the
  admin's token (`web_session_required` for `POST /api/projects/reassign` and
  for `POST /api/projects/claim` with `force`); `ctx project claim --force`
  needs `--db`. Guests never get a
  project or a namespace of their own; people invited into a project as
  members do get their own namespace. Projects in a person's namespace that an
  organization's prefix covers later wait for a takeover (the owner agrees,
  or the instance admin decides). "Organization for new projects" is gone: `ctx org default` and
  `PUT /api/account/default-org` answer that it no longer exists, and
  `ctx project create`/`claim` without `--org` use your own namespace. Existing
  projects keep their owner until an operator migrates them.
- When a remote becomes a project (or gets a new owner), entries others wrote
  under it before (knowledge, requests, pains, ideas, documents by accounts
  that are no owner or member of the new owner) are held back: their author
  still sees them, the project's owners, leads and reviewers decide them under
  "Held back" on the review page, each one readable on its own preview page
  for them only; until then they reach no list, search,
  context or mirror. `GET /api/projects/held` gives agents only the number,
  releasing is web-only. Every change of owner (reassign, move, takeover, the
  owner migration) holds again what the former owner's reviewers released.
- Remote URLs lose the user and a standard port (22, 443, 80, 9418) when they
  become a project id: `ssh://git@github.com:22/a/b` is `github.com/a/b`
  (before, `github.com/22/a/b`); another port stays (`git.internal:2222/a/b`),
  and `ssh.github.com` is `github.com`.
- Local paths, file URLs, checkouts in temporary or cache folders of a machine
  (`tmp`, `.cache`, `var/folders` as whole path segments, on a host without a
  dot; on a forge such names are ordinary owners or repositories), reserved
  test hosts (`.invalid`, `.test`, `.example`, `localhost`) and the reserved
  test owners `example-nobody`, `e2e-collab` and `pitwall-lab` never become
  projects. `ctx db migrate-owners` takes `"to": {"<prefix>": "<organization>"}`
  as well: such remotes go to (or stay in) the organization, shared with its
  members. Writes naming one are refused with `invalid_remote`; a session from
  such a folder is stored without a project.
- Some refusals now hold even without `GHOSTTREE_ENFORCE_ACCESS`: a guest
  writes nothing the role matrix does not give them (no knowledge edits, no
  runbooks, no runbook runs, no tasks), and approving knowledge needs the
  review right (owner, lead or `can_review`). Reporting a run of a project
  runbook (`POST /api/runbooks/{id}/runs`) needs a member, not just reading. Reading stays open in log mode as before. A guest no
  longer marks tasks done, not even one assigned to them.
- `ctx person add` is deprecated; use `ctx account add`. Existing person tokens
  keep working and are migrated on startup.
- Per-project roles and visibility are now enforced by default. Only the
  explicit value `GHOSTTREE_ENFORCE_ACCESS=0` keeps the old log mode
  (`access: would deny`, nothing refused inside an organization) and prints a
  warning at start; use it only on a server with a single user. In both modes an
  account of another organization sees and changes nothing, private transcripts
  stay with their owner, and project snapshots need the member role.
- Hybrid search is off unless `GHOSTTREE_EMBED_URL` is set. Sessions are only
  sent to the embedding server when `session` is named in
  `GHOSTTREE_EMBED_KINDS` (`all` does not include it; `all,session` does).
- Building from source needs Go 1.26.12 or newer (security fixes in net/http and mime/multipart).
- The first start after the upgrade builds a narrow index from chunks to
  sessions (`chunk_index_chunk`). On a large database this takes about as long
  as reading `chunk_index` once (around a minute for three million chunks on
  slow disks) and adds roughly 40 MB.
- Transcript lines are packed (deflate with a dictionary) from the first start
  on: new lines are stored packed, existing ones stay as they are until `ctx
  db slim-sessions` runs. An older ghosttree cannot read packed lines, so going
  back to it needs the backup taken before the upgrade. The first start adds
  the table `session_raw_dicts` and the column `session_chunks.slim_version`
  (both additive, instant); about 90 seconds after the start the server learns
  a dictionary from a sample once, if it has none and at least 5000 lines.
- To shrink an existing database: stop the server and take a compressed
  backup of the database file (with its `-wal` and `-shm`, if present), start
  the new server, run `ctx db
  slim-sessions --db <path> --dry-run` and then without `--dry-run` beside the
  running server (on local transcripts about a minute per 100,000 lines, of
  which 18 seconds hold the write lock, in steps of 200 lines), then stop the
  server and run `ctx db vacuum --db <path>`. The run itself needs no extra
  disk space (it rewrites in place and frees pages); VACUUM needs about the size
  of the remaining data once more in the database directory and in the WAL. On
  local transcripts the file went from 3.2 GiB to 1.0 GiB, `raw` from 2.1 GiB
  to 217 MiB.

### Added

- GitHub beyond reading (REQ-613). Sign in with GitHub is a second way in next to
  the identity provider (`GHOSTTREE_GITHUB_LOGIN=1`, off by default, and still off where an identity
  provider is configured unless `GHOSTTREE_GITHUB_LOGIN_WITH_OIDC=1` says so too; the callback
  `<server>/ui/login/github/callback` has to be registered with the GitHub App). It
  signs in an account that linked GitHub on its profile page and nothing else: it
  never creates an account, never links one, never reads an e-mail address, and
  gives a session and no role. Finished check runs and check suites arrive by
  webhook (events Check run and Check suite) and appear in the requirements list of
  a pull request (`package_review`) as a suggestion at the matching open criterion
  ("CI suggestion (data from GitHub, not evidence yet)", with the evidence kind and
  reference to name); they meet nothing by themselves. The settings of a connected
  GitHub organization compare its members with the members of the ghosttree
  organization (per source, off by default, an owner's preview first, kept current
  by the webhook event Organization): it only lists who is on GitHub and not here,
  who is not linked, and who left GitHub; it never changes a member or a role; accounts the organization does not know
  show only as "linked account exists". The requirements list names the GitHub App
  that wrote a suggested check.
- Coverage of the file descriptions (REQ-433, REQ-629): every file of a project
  is described, out of date, exempt or missing, counted per project and
  directory with `GET /api/ghosts/coverage`, `ctx ghost status`, the Code tab and
  Insights. An exemption (`ctx ghost exempt`, `context_remember
  action=exempt_file`) carries reason, author and time. It is permanent for a
  path or pattern (lockfiles, `*.sum`, generated files, `testdata`, vendored
  code and binaries are exempt from the start, per project and adjustable with
  `ctx ghost unexempt`), or temporary for one file until it changes markedly, a
  date or a request is done; then the file is open again and the next agent
  sees the old reason. After Edit or Write on a file without a description the
  hook offers both ways. The file list is reported at session start by a
  checkout of the default branch (at most every six hours) or by
  `ctx ghost status --report`, only from a checkout whose branch is origin's default; only a lead or the gardener reports the list; members exempt single, rooted files (at most ten while the list is small), a glob, a directory or a bare name that matches in every depth is for a lead, and members together cover at most a fifth of the list (what a new list makes too wide is paused, not deleted); guests see the totals only. A merge into the default branch now makes the
  gardener due a few minutes later, at most every half hour, so it describes
  what the merge changed without waiting for the night; the schedule and the
  runner (`ctx garden run-due`) stay as they are.

- Balance and outcome of a session (REQ-167, REQ-85): the page of a session
  says what the session changed, counted from rows of the database and not told:
  the commits it made (with their SHAs), the knowledge, requirements, issues,
  ideas and pains it wrote, and the work it left open. The one told part is a
  single sentence per work assignment; when a workflow wrote it, it is marked
  "Derived summary". "Where it stands" is a signal over those rows: work left
  open, changed something, or changed nothing. It never says that a goal was
  reached and closes nothing. A session that only read shows "Changed nothing"
  and no invented rows; without the right to read the transcript it says "Not
  assessable", because commits are hidden then. `GET /api/sessions/{id}/balance`
  returns each number with the rows behind it (`truncated` says the ledger list
  was cut). `GET /api/session-outcomes` counts finished sessions by harness and
  outcome with the same rights as the balance, so it never tells of a row the
  caller cannot read. It looks at the last `days` days (default 30, at most 365)
  and at most `limit` sessions (default 200, at most 500), newest first; name the
  project with `project`. The answer is an object `{counts, truncated, days,
  limit}`, not a bare list. A private session of someone else does not exist for
  the caller.

- Project memory in the pull request review and the merge close (REQ-849): the
  check "ghosttree Review" now names, without a model, a test that covers a
  pitfall (`regression_cover`) when the change removes, renames or skips it, and
  at most five pitfalls or decisions anchored to the files of the change, the
  most trusted first. A public repository sees only KN numbers, a private one
  titles too, never those of entries from a private session. The merge close
  proposes "mitigated" (never "resolved") for pains of the package, with a proof
  from the diff and a required sentence on what remains; the new result kind
  `pain_close` never applies by itself, and the template `merge-abschluss`
  declares it (`pain_close: 5`; saved copies need the line added). The review
  shows criteria the ledger already has met or waived as "already done" (not
  counted as open), spreads the diff budget
  over the files instead of cutting after the first 60k characters, and the check
  run links to the run page; without `--check-public-url` the link is written only for private
  repositories (with `--public-url`), never into the check run of a public one.
  Criteria the ledger has met or waived stay context for the model and can only
  turn "contradicted" when the diff undoes them.
- Review of a pull request by ghosttree: the workflow block
  `ghosttree/pr-review` judges, at the opening of a pull request and at every
  new head commit, each criterion of the requests the pull request touches (its
  work package, `REQ-n` and `AC-n.m` in its text and commits, the work of the
  sessions of its commits) as proven, open or contradicted by the diff. A verdict
  of proven or contradicted stands only on a passage that is in the diff word for
  word (for proven, in what the diff adds); a passage of a commit message or of
  the text of the pull request, and a commit a message merely names, prove
  nothing. The review is stored as a result of its own kind and never meets a
  criterion. The new event `pr.opened` (opened, reopened) joins `pr.pushed`:
  one event per head commit, at most one per pull request in ten minutes (it was
  thirty for `pr.pushed` alone), and a push inside the window is kept, the
  youngest head wins and becomes the event when the window has passed. Two
  templates, "Review at every push" and "Review when opened", come with a
  budget of 0.30 USD per run and 10 USD (3 USD) per month. The review shows as
  the check run "ghosttree Review" at the head commit: running while the run
  works, then success (every mandatory criterion proven, met or waived, nothing
  contradicted) or failure, with the link to the run when `--check-public-url`
  is set; a public repository gets numbers only, a private one references and
  files, never the text of a criterion. A run that ends without a verdict (model,
  budget, timeout, a run that died) and a head commit no run reviewed show as
  "action required" with the reason and the link to ghosttree (a required check
  must not be satisfied by a review that did not happen; without a link they
  fail), and say that this is no verdict on the change; an owner releases them
  in ghosttree, which turns the check to success. A pull request that touches no
  request is neutral. Without the right Checks: write the run page and the
  pull request say so, and the verdict is written once the right is there. A
  review also never passes on a diff that is only a part of the change (cut by
  the size bound or the pages of files, a file without a patch, also a removed
  one), and only code of a file of a known source language counts as proof, with
  its line, trailing and block comments taken out (a string literal still counts);
  text of strangers in a prompt cannot close or open any tag of the machine. A
  workflow that declares `results: comment` also writes one comment that every
  push updates and, where the App holds Pull requests: write, a review that asks
  for changes while the review blocks and otherwise only comments (the App never
  approves). The pull request page shows "Released by
  ghosttree" or "Blocked by ghosttree" with the open criteria in its status line,
  and an owner can release a blocked or pending head commit with a reason, naming
  the commit and the review the page showed (a push in between refuses it); the
  override is
  logged on the requests of the package, shown on the pull request and turns the
  check run to success. A dry run writes no check run, no comment and no review.
  A database of before learns the event `pr.opened`.
- Repository chronicle and subscriptions (REQ-836). The new block
  `ghosttree/chronicle@v1` (template "repo-chronik") writes one short entry per
  merge into `dev` or `main`: a headline of at most 90 characters, up to four
  sentences, the features, package and pull request it touches, and up to three
  open points. Invented references are dropped and the gate checks that each exists;
  the text counts as foreign text, so an entry always waits for an owner on the
  review page (the automatic approval cannot be switched on for it), and names
  features and packages by number only. Every way out of the chronicle shows only
  the references the viewer may read.
  A merged package with three requests or more, or a run started by hand as a
  chapter, adds a chapter that sums up the entries since the last one. The page
  "Chronicle" (sidebar of the Insights tab) shows a timeline per branch with the
  chapters set apart; owners edit entries, every edit is a version. Also as
  `GET /api/projects/{p}/chronicle` and `chronicle.atom`, the MCP tool
  `chronicle_get` and `ctx chronicle [--branch main] [--since 7d]`. A "Watch" menu
  in the repository band chooses Participating, Branches, Releases or Off per
  person; new entries of the chosen branches reach the inbox as quiet
  "Subscription" cards that can be switched off and cleared in bulk. Issues,
  packages and pull requests have a subscription switch in their sidebar. The MCP
  tool list ceilings grew by 50 bytes for it.
- Account settings have a page of their own, `/ui/settings`, with a navigation
  at the left (Profile, Language, Notifications, Sessions, Devices and tokens,
  Connections) that opens one section at a time. The page of a person shows no
  settings any more. `/ui/profile`, `?view=settings` and the old anchors
  (`#sprache`, `#benachrichtigungen`, `#sessions`) lead to the matching section.
  Links in mails and in the texts of `ctx` and the MCP tools name the new address.
- The organization settings are in four groups (General, Members and permissions,
  AI and automation, Integrations), and no two entries carry the same name: the
  three "AI connections" are now "AI connections", "Server AI release" and
  "Language model of the server", "Ownership" is "Repository owner" and
  "In short" is "Summaries". The form of the gardener lines up at 1440 and
  390 px; before, its checkboxes ran into the next label.
- A glossary (`internal/web/glossary.go`) fixes how the interface names each
  object in German and in English. Issue, Pull Request, Feature, Workflow,
  Runbook, Session and Pain stay English in German, as in GitHub's German
  interface; Wissen, Idee, Paket, Raum, Aufgabe, Gärtner and Prüfung are German.
  Tests hold both catalogs to it and look for words of the other language in the
  catalogs, on the main pages in both languages, and in Go code.

- Issue, idea, pain, work package and pull request pages share one column of
  facts in a fixed order (assignees, labels, work package, features, development),
  each group with a short "None" when it is empty. Under "Development" an issue
  lists the pull requests and branches tied to it, through its work package and
  through mentions, as pills that say open, merged or closed. A pull request has a
  tab "Checks" with the state GitHub reported for its latest commit and, above the
  conversation, a status line with the checks, the open required criteria and a
  link to merge on GitHub. Text from bots, workflows and GitHub shows as Markdown
  and never with its HTML tags.
- A command palette opens with Ctrl+K or `/` and jumps to recently visited pages,
  repositories, the pages of the current repository, objects by number (REQ-n,
  PKG-n, KN-n, IDEA-n, PAIN-n, TASK-n, #n; only what the viewer may read) and
  commands, with the full-text search as the last row. It works by keyboard and
  as a combobox for screen readers; without JavaScript the header search stays
  as it was.
- "New" in the header makes an issue, idea or pain in the repository the page is
  in. Outside a repository it asks which repository, instead of opening the form
  of the first one.
- Lists: knowledge, sessions, features and work packages use the same row as issues and pull requests, each with an open/closed switch that shows the number behind it (knowledge: open or retired/superseded; sessions: running or ended; features: active or retired). The filter buttons write into the search field and the field sets the buttons (`is:`, `type:`, `author:`, `area:`, `harness:`, `machine:`, `since:`, `branch:`); a word a list does not understand is named in a notice. Gardener and workflow suggestions are shown only under Review. Times read the same everywhere with the full date, including the year, in the tooltip; singular forms are correct in English and German ("1 Monat", "1 issue"), and date groups of another year show the year.
- Insights: figures counted from the stock, without a model. Requests and
  criteria now carry the time they were done, dropped, met or waived (filled
  from the activity log on the first start). `GET /api/projects/{p}/insights`,
  the repository tab Insights, `ctx insights` and `context_get action=insights`
  show created, done and dropped per kind, lead time, open requests, met
  criteria and workflow runs with their cost per week or month; every number
  links to the list behind it (new search qualifier `closed:`). Only what the
  viewer may read is counted. `/metrics` gains workflow run, cost, open request
  and open proposal counters.

- Merge close: the workflow block `ghosttree/package-close` (template "Merge
  close") runs when a pull request with a work package is merged and judges
  every open criterion of the package once against the change: met (with a
  commit or file of the change and a passage of the diff or commits that was
  checked, otherwise the verdict stays "uncertain"), not met, or uncertain,
  each with a reason shown on the run page. Required criteria that stay open
  become one follow-up issue with exactly those criteria, derived from every
  issue they came from and added to the package, plus a message in the inbox of
  whoever made the package. The owner decides: the new result kind `followup`
  is a proposal that waits for one click on the run page or the review page, or
  applies at once where the owner's policy allows it (one click takes it back);
  a criterion proposed as met is always confirmed by a person. A package now
  shows its state after the merge on the package board, in the package list and
  on the pull request page: complete, merged with rest (with a link to the
  follow-up), or merged and not checked (workflow off or run failed). A dry run
  by hand against a merged pull request shows the verdicts and writes nothing
  into the project.

- Wish intake: the workflow block `ghosttree/intake` judges every wish a person
  typed in the sessions of a pull request, once, with their own words as the
  quote: already captured (naming the criterion, idea or pain that carries it),
  partly captured (naming the gap), done (naming the commit or file), or new.
  A new wish becomes a proposed idea, pain, issue or criterion; the owner may
  let ideas and pains apply by themselves, and one click takes them back. The
  run page shows a balance per session, which is also stored for the insights.
  It reads what the session recorded itself, so a wish that was filed is not
  proposed again, and it ignores skill texts, hook reminders and task
  notifications. The new event `pr.pushed` (a push to an open pull request, at
  most one per pull request in 30 minutes) starts check-ins that propose
  nothing twice; a run by hand also takes an open pull request. `pr-wishes`
  stays as an alias, the template "Wishes in the pull request" now uses the
  intake, and `ctx distill-sessions --requests` is gone (`--requests
  --collect` still collects batches of the old mode that are running, and
  submits nothing). Check-ins compare a wish by session and passage, without a
  limit on how far back they look. The insights show the wishes judged per week or month (captured, partly, done, new), for whoever may read the workflow runs. A database of before learns the new event
  at start-up in one write transaction.

- A setting per person and repository, "Share my sessions with the project":
  while it is on, new sessions of that person in the repository are shared
  with its members, guests included, from the moment they arrive. "Share
  existing" shares the sessions made before (the count first, then a
  confirmation); switching the setting off leaves what is already shared
  shared. It is in the profile (block Sessions, linked from the repository
  settings). Switching it on and sharing existing sessions are done by the
  person in the web page: the API refuses a token for them (403
  `web_session_required`), and `ctx session share --default on|--backfill`
  only prints the page (the backfill with the count). Switching off,
  `ctx session share --default off --project <remote>` and reading the state
  (`session_share` action of `context_get`, read only) work with a token. It is the owner's own, for
  repositories they belong to; a token bound to a project and to reading
  (the gardener's) reaches none of it. Workflows that read what people typed
  (such as the pull request wishes) only read shared sessions, so this is
  what lets them see a person's messages.
- Workflows between the merges. Two new events, `session.ended` (the
  SessionEnd hook closed a session) and `session.idle` (an agent that is alive
  has been quiet for a while; `every:` on that event is the minutes of silence,
  5 to 1440, default 120, and each threshold gets its own event). Four new
  blocks and templates use them, none of which declares anything done, closes
  anything because it is old, or restarts an agent: the watchdog ("Festhänger-
  Wächter") tells a person once for each case when running work waits for them
  (a question in the room, a task, an agent silent in the middle of a turn) and
  pauses the work of sessions the hooks proved over, so that issues stop
  showing "Working" for them; the handover ("Übergabe bei Session-Ende") writes
  a handover on the issue when a session ends with open work and none was
  written, with facts from the ledger and one sentence of the small model,
  marked as derived (a private session gets ledger facts only, no commits and
  no model text); the tidier ("Aufräumer") suggests to close a package whose
  pull request was closed or merged, reminds of tasks marked done and not
  confirmed and empties status lines older than two days; the resubmission
  ("Wiedervorlage") suggests to reopen deferred decisions whose date has come
  (a date in the trigger text) or whose trigger in words a new issue or pain
  meets, and names the quote. All of them write hints into the inbox, each case
  once and only to people who can read the project and act on it.
  (the gardener's) reaches none of it. Workflows read every session of the
  project whether it is shared or not (see the next entry), so this setting
  decides who may read a transcript, not what a workflow sees.

- Workflows (the wish intake, the merge close and the others that read what
  people typed) read all sessions of a project, shared or not. What comes out of
  a private session belongs to its owner until somebody accepts it: the proposal
  (title, quote, kind) is invisible to everyone else on the review page, in the
  API, in MCP and in the CLI, on the run page the results, the balance rows
  naming the session and the text of the run are hidden, and an automatic
  approval never applies it. The owner accepts it (or, without the right to
  review, hands it to the reviewers); from then on it is a normal proposal.
  The organization setting "Share sessions by default" (organization settings,
  owner only, only from the web page: the API answers a token with 403
  `web_session_required`) shares all private sessions of the projects of the
  organization with its members, the number first and a confirmation, and every
  new session on arrival; switching it off takes nothing back.

- The wish intake reads more: sessions that filed the issues of a package or
  worked on them (an orchestrator that started the workers, which wrote the
  commits), inside the time of the package, the files and commands an agent
  ran (as evidence for "done", never for an automatic approval) and what
  sub-agents reported back (context only); a turn of a sub-agent's own thread
  is no wish. A check-in on a push, by hand or on the daily schedule reads only
  what came after the last one and carries ONE note forward on the pull request
  (Checks tab: "recorded x, open y"); nothing is written to GitHub. Two
  templates: "Wish check-in on every push" and "Wish check-in every day"; the
  daily look only serves projects with an open package and calls no model
  without news.

- Workflows can be started by hand, like `workflow_dispatch` at GitHub: the
  button "Start run" on the page of a workflow, `ctx workflow run <name> --pr N
  [--idea N] [--dry-run]` and the MCP tool `workflow_run`. A dry run calls the
  model and checks every result, but writes no proposal, note or automatic
  approval; its run page shows what would have been created. A run by hand
  names who started it and counts against the hourly cap of its trigger.
- Branch knowledge after a merge: the workflow block `ghosttree/branch-knowledge`
  (template "Branch knowledge after a merge") reviews, when a pull request is
  merged, every entry that applied to its head branch alone and that members
  read, and gives each one outcome with a reason and a quote from the entry:
  archive it (retired with a reason, never deleted), lift it to the project, or
  lift it to the branch the change was merged into. The results are the new
  kinds `knowledge_retire` and `knowledge_promote`. Every verdict is a
  proposal that a person with the right to edit the entry accepts; none
  applies by itself, since an entry's text may come from an agent. Only where
  an entry applies, or whether it still does, changes, never its text, and an
  accepted verdict can be undone from the run page. Only entries written since
  the last merge of the same branch are judged, and default or development
  branches (such as dev into main) are not.

- Docker: a `Dockerfile` (static `ctx` on a base without a shell, run as an
  unprivileged user, read-only file system), an image per release on
  `ghcr.io/deadweight-labs/ghosttree` (amd64 and arm64, signed), and a
  `compose.yaml` with volumes for the data and the backups, the server key as a
  secret and a container that copies the database every night.
  `ctx server install --docker` (also `install.sh --docker`) sets it up and ends
  with a check and a login link; `ctx server update --docker` and
  `ctx server doctor --docker` update with a rollback and check it.
  Installing over a Docker setup that exists is refused and points to the
  update (`--force` copies the database and upgrades the schema first), an update
  only goes up unless `--force` is given, and the image gets its tags
  (`X.Y.Z`, `latest`) only after the release has been published.
  `ctx server health` is the container's health check, and
  `ctx db backup --every 24h` takes copies on a timer without systemd.

- The README Quick start starts with the one line (`install.sh`), and
  `deploy/README.md` keeps what the installer does not do for you.

- `ctx server install` sets up a server on a Linux machine with systemd in one
  command (also `install.sh --server`): server key, settings, service, a nightly
  database backup, the first administrator, the gardener's account, a final
  check and a login link; every answer is also an option, and `--yes` needs no
  terminal. TLS is a proxy in front by default, with Caddy and nginx
  configuration written to copy, or `--tls builtin` for the server's own
  certificate. `ctx server update` fetches a release, checks its signature,
  copies the database, replaces `ctx`, restarts, and goes back to the old
  version and database when the new one does not come up. `ctx server doctor`
  checks the server of a machine. Tested with real systemd in fresh Debian,
  Ubuntu and Fedora containers. Installing over a server that exists is
  refused and points to the update (`--force` copies the database first, as an
  update does), an update only goes up unless `--force` is given, `--domain`,
  `--email` and `--listen` are checked against a plain list, the unit is
  hardened, the service's user can open `llm.json`, a restore keeps the
  database as it was when it cannot keep what it replaces, and the copies from
  before updates are pruned like the nightly ones.

- `ctx serve` can get its own certificate from Let's Encrypt
  (`--tls-acme-host`, env `GHOSTTREE_TLS_ACME_HOST`): https on `--tls-listen`
  (`:443`), plain http on `--tls-http-listen` (`:80`) for the challenge and a
  redirect, certificates in `--tls-acme-dir`; the listener of `--listen` stays.

- `ctx db backup` writes a verified copy of the database beside a running
  server (`--keep N` prunes a directory of copies), and `ctx db restore` puts
  one back, keeping what it replaces.

- Releases carry a second signature, a minisign signature over `checksums.txt`
  (`checksums.txt.minisig`; the trusted comment names the tag), next to the
  Sigstore bundle. A public installer, `deploy/downloads/ghosttree/install.sh`
  (`curl -fsSL https://downloads.deadweightlabs.com/ghosttree/install.sh | sh`),
  finds the newest stable release itself, checks the signature (the `minisign`
  program, or OpenSSL 3 where that is not installed) and then the SHA-256 of the
  archive, and installs `ctx` or goes on to `ctx join`. A release that fails
  either check is not installed. `--version v0.1.0-rc.3` installs a release
  candidate. It is tested in fresh Debian, Ubuntu and Fedora containers without
  a terminal, with a tampered archive, tampered checksums, a foreign key, a
  missing signature and a signed list of another release. A plain-http address
  is only accepted for this machine (`http://localhost:1@example.org` is not
  this machine), wget is followed redirect by redirect and never from https to
  http (BusyBox wget and Wget2 are refused), and the release job reads the signing key from
  the environment `release`, in the one step before goreleaser.

- Every person chooses German or English: in the profile and with a DE | EN
  switcher in the account menu and on the sign-in and invitation pages. The
  choice is stored on the account and holds on every device. Without it, the
  server setting `GHOSTTREE_LANGUAGE` applies, then the browser's language.
  A server without `GHOSTTREE_LANGUAGE` no longer forces English on everyone.

- Pains and issues carry images, like ideas: the page shows them and has a
  button for whoever may work on the object, Ctrl+V with a screenshot on the
  clipboard adds one, and so does dropping an image file on the page (also on
  an idea). Agents attach one with `ctx pain attach <id> <file>`,
  `ctx request attach <id> <file>` or the actions `attach` of the `pain` and
  `request` tools. An image on a pain or an issue has the rights of the pain or
  issue; whoever may not read it gets the answer of a number that does not
  exist. The table `attachments` is rebuilt once on start to take the new
  subject (all rows stay).
- Signing in by email (REQ-676, v0.1 work package 3). The sign-in page takes an
  address and mails an eight-character code and a magic link; either signs in,
  once, within ten minutes. The page answers the same for an unknown address,
  asks are rate limited per address and per sender, and a link opens only a page
  with a button, so a mail preview cannot use it up. New to `ctx serve`: mail
  through SMTP (needs `--public-url`, the links in mails are built from it;
  `--smtp-host`, `--smtp-port`, `--smtp-security`, `--smtp-from`,
  `--smtp-user`, `--smtp-password-file`; the password comes from a file, never
  from a flag) or a file mailbox (`--mail-dir`, every mail as an `.eml` file) for
  tests and local instances; the start line says which. Without mail nothing
  changes for the instance, and the sign-in page names the ways back in.
  Everything is also available as `GHOSTTREE_SMTP_*`, `GHOSTTREE_MAIL_DIR` and
  `GHOSTTREE_PASSWORD_LOGIN`; see `docs/operations.md`.
- An address on the account, confirmed by mail: the first account, a joiner and
  the profile name one, and it signs in only once confirmed. An invitation bound
  to an address now works on an instance with mail (the confirmation of that
  address is what joins); on an instance without mail the invitation page and
  the refused-invitation page name the masked address and say to ask the inviter
  for a new link, instead of leading in a circle, and the invitation form offers
  no address binding there.
- Optional per instance, `--password-login`: email and password. A password is
  set in the profile (argon2id), changed with the current one, and reset by
  mail; a reset ends every session of the account. Wrong password and unknown
  address give the same answer, at the same cost, and tries are limited.
- Ways back in without mail: an organization owner makes a one-time login link
  for a member who belongs to no other organization (Members page, ten minutes,
  once), and `ctx web` signs in the web interface from a connected machine (two
  minutes, once, tied to the account and the device token that asked; a revoked
  token voids it, and only a device token may ask). A session that started from
  such a link cannot change the address or password. It is the core of REQ-609
  AC-1.
- A welcome card after the first account and after joining an organization:
  the organization's name and the next steps (confirm the address, invite people,
  connect a device, open a repo). It goes away when the steps are done or when
  clicked away. The setup page of an empty instance labels its button "Create
  account".

- The `http_request` log line of `/api/context/relevant` and
  `/api/context/bootstrap` carries the group `phases`: the milliseconds spent
  in each step (`pool_wait`, `access`, `knowledge`, `rights`, `claim`,
  `project_tie`, `render`, and for the prompt the steps of the relevance search
  and of the hint). Evaluate it with `journalctl` and `jq` (see
  `docs/operations.md`). `cmd/hookbench` builds a test database of production
  size and measures both routes with the same steps, also under load.
- The search field answers while you type: Ctrl+K (Cmd+K) or `/` jumps into
  it, a number (`#217`, `REQ-12`, `pr:5`) lists the object it names first, and
  the qualifier being typed is completed (`is:`, `kind:`, `branch:`, `package:`,
  `label:` and the others the search knows). The lists of issues and pull
  requests filter by work package (`package:7`, a Package menu), an open task
  shows as the person it waits for on the repository band and on every branch,
  and the checklist of a pull request shows the agent that works on an issue
  right now. `repo:` is completed as `owner/name`, a value with a comma is
  written in quotes, and nothing is completed inside a phrase that is still
  open. The interface scripts have tests that run in CI in under a second.

- The filter fields of the issue list and the pull list complete the
  qualifiers the way the search field does, with only what their list reads
  (`is:`, `type:`, `priority:`, `label:`, `branch:`, `package:` for issues;
  `is:`, `author:`, `branch:`, `package:` for pull requests). The values come
  from the repository, with the same rights; a guest is offered no `branch:`
  and no `package:`. A pull request page shows the text of the pull request as
  the first post of its conversation, as Markdown, and its Knowledge tab lists
  the sessions that worked on the branch (with the same three levels of
  visibility as the side column) and says why it is empty. ghosttree keeps the
  pull request text from GitHub's pull request events and from `ctx github
  sync-prs` (new column `git_pull_requests.body`, added on start; secrets in it
  are blacked out, at most 20,000 characters). Pull requests that were
  recorded before this change show no text until GitHub sends their next event
  or `ctx github sync-prs` has run.

- `ctx doctor` sets this ctx against the server's version: a ctx older than
  its server fails with the fix (`ctx update`, and the channel when the server
  runs another one); a server older than this ctx, two dev builds and a server
  without `/api/version` are reported as unverified. The settings of `ctx tui`
  show since when the login exists and until when it holds (`/api/whoami` now
  carries `token_created_at` and `token_expires_at`, never the token), and the
  GitHub row names a command: `ctx account github link [--print]` opens the web
  profile where the account is linked, without database access.
- A knowledge entry stored, replaced or retired through MCP reaches the local
  `.ghosttree/` mirror within a few seconds. A subagent that starts in a
  worktree without a mirror has it written in the background.
- Pull request, commit and request pages show which sessions the work came
  from ("Built in", IDEA-31 P4). A request names the sessions behind the pull
  requests of its work package and behind its commit evidence, without
  `start_work` and apart from the sessions `start_work` already lists
  (`GET /api/requests/{id}/sessions`); `request_get` lists their addresses
  (`@ref`, at most five) so an agent can read one with
  `context_search action=sessions session_ref=...`. What a viewer sees follows
  what they may read: title and link with the right to read the transcript,
  person and date with the right to read the metadata, otherwise only a
  number ("2 more sessions, not shared"); a stranger and an anonymous reader
  get nothing. An assignment that rests on a time window only, with the author
  unverified, carries the label "weak".
- A pull request that opens on a branch without a work package gets one from
  the server (REQ-601): named like the pull request, bound to it, holding the
  requests that a session on the branch works on as main task with
  `request_start_work` and the requests named as `REQ-n` in the title of the
  pull request. A branch name an earlier pull request already used, or more
  than twenty candidates, leaves the package empty; the requests are then added
  by hand. The note on each request says where it came from. An explicit
  `package_update create` on such a branch answers `package_exists` and names the
  package to add to. Pull requests first seen as merged or closed get none.
- Check run "ghosttree Lastenheft" at the head commit of a pull request with a
  work package (REQ-601): neutral without mandatory requests, failing while
  mandatory criteria are open, succeeding when all are met or waived. It is
  written when the pull request opens or gets a new commit and again, at most
  every five minutes, when the state of the criteria changes. It shows request
  numbers and counts with links, never titles or criteria. The App needs the
  permission `Checks: write`; without it the server does nothing (no error, one
  attempt per hour and installation). See `deploy/README.md`.
- Section "Lastenheft" in the text of a pull request (REQ-601): between two
  hidden markers (`<!-- ghosttree:lastenheft:begin -->` and `...:end -->`) the
  server writes one line per request with role and criteria counts and keeps it
  current. Text outside the markers is never touched; if the markers are not a
  clean pair, nothing is written. Same rules as the check run: only repositories
  GitHub reports as private, request numbers and counts only (no titles, no
  criteria), links only with `--check-public-url`. Needs the App permission
  `Pull requests: write`; without it the server rests for an hour, no error.
  A marker pair inside a code fence, inline code or an indented block of the
  author is an example and is left alone. Requests that the owner of a private
  session still holds and requests bound to a machine are not listed. An error
  other than a missing permission or a rate limit (404, 422, pull request closed
  or archived on GitHub) lets that pull request rest for 30 minutes; a section
  of a package that became empty is removed; the first sweep after a start
  writes at most five pull requests, later ones 25. A repository that GitHub
  reports as made public (`repository` event, `publicized`) is treated as public
  at once.
- The knowledge tab of a pull request also lists what the sessions of the pull
  request filed (also sub-agents in their own worktrees under another branch
  name) and what was filed on its branch, as far as the viewer may read it
  (REQ-601).

- The search page answers at once: it shows a progress bar and the groups of
  hits (requests, ideas, knowledge, sessions, tasks, pains) as each kind is
  done, streamed from `/ui/search/stream`. Each kind has a time budget; one
  that runs over it is stopped and can be loaded again. Leaving the page, a new
  search or Stop ends the search on the server: the queries of the search
  paths are interrupted (the full-text, vector and fact reads of every kind;
  helper reads such as the rendering of a hit run to their end). An account
  has one running search; a new one ends the old. The kinds of all searches
  together use one read connection less than the server has
  (`--writer-read-connections`). Without JavaScript the page searches before
  it is sent, as before, and now searches the kinds at the same time.
- The search page and its stream write an `http_request` log line with route,
  path (without the query, so no search text), status and duration, as the
  API does.
- Searching session transcripts no longer reads every chunk of every readable
  session: the full-text hits and the session embeddings look up their session
  in a narrow index, and the kinds of one search share a single embedding of the
  query. On the production database a search for a frequent word went from
  15–19 seconds to about one second.

#### Accounts, organizations and sharing

- Accounts with revocable, time-bound API tokens (`ctx account`), sign-in to the
  web interface with OIDC or one-time codes and login links, and `ctx login`, a
  browser-approved device login that gives each machine its own token. Browser
  pages list and revoke tokens.
- Organizations, projects and invitations (`ctx org`, `ctx project`, the
  Organizations page). Project roles `owner`, `lead`, `member` and `guest`, a
  reviewer flag, and agent roles (`ctx claude --role`). Machines, sessions and
  agent identities belong to the account that first claimed them.
- Sharing like on GitHub: a project is shared with its organization or private,
  an organization can claim a repository prefix such as `github.com/<org>/*` and
  connect GitHub to import its repositories as organization projects, and an
  invitation invites into the organization.
- Machines can belong to a person or to an organization (build servers, CI
  runners) and be shared with organizations as read or write. Machine knowledge
  stays private to the owner until each entry is shared with an organization;
  guests, strangers and former members see nothing, and withdrawing a share
  takes its entries back. Sharing a machine is done by a person in the web
  session, or by the operator with `ctx machine share --db`. Agents read with
  `machine_get` and share single entries with `machine_share_entry` or
  `share_with_orgs`.
- Projects without Git: a project can be just a name (`<org>/<name>`), created
  with `ctx project create` or in the web interface.
- Invitation links open a page at `/join/<code>`; a one-time pairing code
  connects a new machine (`ctx join --server <url> --pair XXXX-XXXX`). The
  server can serve the installer itself (`GET /install.sh`, `GET /dist/<file>`,
  with SHA-256 verification) when `GHOSTTREE_DIST_DIR` is set.
- Visibility by role behind `GHOSTTREE_ENFORCE_ACCESS` (see "Before you
  upgrade"), and private means private: a session that is not shared is read by
  its owner alone.

#### Terminal interface

- `ctx` without arguments opens a terminal interface in a terminal (`ctx tui`
  does the same; in pipes and without a terminal `ctx` still prints its help).
  A quick search line jumps straight to `REQ-n`, `PAIN-n`, `TASK-n`, `IDEA-n`,
  `FEAT-n`, `#id` or `pr:n` and shows the card; anything else runs as a
  `ctx search` line, `preset:NAME` included. Enter opens the web page, `c`
  copies the link. Three lists: your open tasks, open requests of the current
  repository and unread room messages.
- Local settings in the interface: servers (as a list, ready for several
  server profiles), the login per server (account, machine, whether the token
  is valid; never the token), update channel, harness state from `ctx doctor`
  with repair, the collector service with restart, the machine name, and a
  link to the web profile for account connections. Each has its own command:
  `ctx login`, `ctx logout`, `ctx config set channel`, `ctx doctor [--fix]`,
  `ctx install watch --restart`.
- `ctx login` in a terminal runs the device login in the interface (server and
  machine, code, browser, waiting, result); `--plain` and runs without a
  terminal keep the text flow.
- New `ctx logout`: the server revokes the token and frees the machine name,
  the client keeps server, machine and channel; exit code 3 when the token was
  removed locally but the server did not confirm the revocation. Signing in on
  another server revokes the login on the previous one, or says it could not.
  New `ctx install watch --restart` restarts the collector, for example after
  an update.
- Text from the server (accounts, codes, addresses, error messages) is
  filtered before it reaches the terminal, in the interface and in the text
  output of `ctx login` and `ctx logout`; only http(s) addresses are opened,
  and the login page only on the server that was confirmed.
- The interface uses what the terminal offers and falls back without it:
  synchronized output, true colour reduced to the terminal's palette, light or
  dark from the terminal background, `NO_COLOR`, clickable links (OSC 8),
  copying over OSC 52, mouse, window title. The logo is drawn in text and
  moves for about a second at start; `--look mark|tree|lines` (or
  `GHOSTTREE_TUI_LOOK`, f2 inside) picks one of three looks,
  `GHOSTTREE_TUI_STILL=1` keeps it still.

- `ctx` in a folder without a project no longer shows a raw `HTTP 400`. The
  terminal interface says what is missing (no git repository, no git remote,
  a remote ghosttree does not know) and offers three ways on: create the
  project from this folder (only with a git remote, after a confirmation with
  the name and the organization; `ctx project claim`), choose another folder
  (typed path with tab completion or the recent folders of this machine's
  sessions; `cd … && ctx`), or show the projects you can see with their open
  requests and your tasks (`ctx project list`). Failed loads read as no
  project, no access, server not reachable or not signed in; search,
  settings and your tasks across all projects keep working. Open requests are
  no longer listed for every project when the folder has none, and an
  unknown room reads as no messages.

- The terminal interface has two working modes instead of one crowded
  screen, switched with shift+tab and shown on a rail at the left (or in the
  header line with `--switch bar`, `GHOSTTREE_TUI_SWITCH=bar` or f3).
  Project: the folder's project with open requests, pains, tasks and room
  messages, one list at a time (tab switches); without a project only the
  "no project" state and its three actions. Inbox: what waits for you across
  projects, each row with its project: your tasks, decisions and questions
  or approvals for people, messages of the last seven days, and suggestions
  to review when there are any; the switch shows a number once something
  waits. The big logo only shows at the start and gives way to a compact
  header line. Room messages are read through the search where this
  terminal never joined the room, so reading never writes.

- Command palette in the terminal interface: ctrl+k opens it over the
  current screen (dimmed behind it where the terminal has colours, framed
  always). Fuzzy search over jump targets (REQ-n, PAIN-n, TASK-n, #id, pr:n,
  projects, recent folders), actions (switch mode, settings, update channel,
  doctor and repair, restart collector, sign out with its confirmation,
  create project from this folder, open in browser, copy link) and a search
  in the search language; each action shows its key or command, the
  recently used ones come first. ctrl+f jumps into the search line from any
  screen but forms; esc leaves it. The footer names ctrl+k.

#### Short ways between agent and human

- Every answer about one object (issue, requirement, task, pain, idea, knowledge
  entry, work package, runbook, room thread) carries its web link and a compact
  card (title, state, next step, who); search hits carry the link only. The link
  has no token and no login: a signed-out browser signs in and returns to that
  very page (internal paths only). This holds for the MCP tools and the `ctx`
  commands that answer about exactly one object (room message, session, saved
  search and document included).
- `ctx open <REQ-n|TASK-n|PAIN-n|IDEA-n|#id|pr:n|commit:sha|preset:name values|path|search line>`
  opens the page in the browser of this machine, or prints link and card over
  ssh or without a display. The MCP tool `open_link` hands link and card to the
  agent without opening anything.
- Human tasks take `steps` (numbered one-line steps with optional links) next to
  `explanation`, shown as a checklist; without steps the answer says so
  (`ctx task add --step "text | https://link"`).
- `ctx install` sets up the `/ghost` shortcuts (`open`, `task`, `req`, `preset`)
  as a skill for Claude Code and Codex; `ctx doctor` checks them. An unchanged
  `/gt` skill from an earlier install is removed (it clashed with Graphite's `gt`).
- `ctx update [--channel stable|dev] [--pre]` replaces the binary with a signed
  release (verified with cosign); `--pre` also takes release candidates on the
  stable channel; `ctx version` also names the server's version.

#### Git-native ledger

- The commit page shows what GitHub says about a commit: parents as pills,
  the whole message, co-authors, the changed files with their added and removed
  lines, and the state of the checks; the list shows the checks and the
  co-authors too, and both have a `<>` button to the code at that commit.
  `ctx github sync-prs --commits` (and the webhook, for the newest commits,
  after it has answered GitHub) fetches and stores it, so a page never asks
  GitHub. The changed files need the App permission `Contents: read`, the checks
  `Checks: read`; a missing permission leaves the block out, is noted per
  installation, and does not keep those commits at the head of the queue. A
  commit GitHub no longer knows (after a force push) is skipped on its own. A guest who may not read every branch gets
  none of it.
- The profile has a block "Notifications" with one switch per kind (mentions,
  questions to me, decisions, tasks, gardener) for the inbox and the bell; a kind
  switched off is missing there and from the count, and stays readable where it
  comes from. Mentions only ever appear in the inbox, the bell does not count
  them, so their switch names only the inbox. The profile grid follows the mock (portrait 296 px).
- A GitHub App connects an organization: its repositories join the
  organization in ghosttree, and pull requests are bound by webhook
  (`ctx github sync-prs` catches up).
  A repository renamed on GitHub renames its project, with everything filed
  under it.
- Every write to knowledge, file descriptions, requests, criteria, pains, ideas,
  runbooks, room messages and threads records its Git anchor (commit, branch,
  pull request, time) and its origin (the paths and areas the session read and
  wrote). `ctx` commands send the anchor of their working directory; edits in
  the web interface are marked as coming from the web instead. Distilled
  entries carry the anchor of their source session, and the gardener measures
  staleness from an entry's anchor commit. Search filters by both: `commit:`, `pr:`, `branch:`, `since:`,
  `until:`, `area:`, plus `label:`, `is:` and free text, in the CLI, MCP and API.
- Labels, topics and saved searches (presets) for people and agents.
- File descriptions can differ per branch and carry over on merge.
- Ideas (`ctx idea`, `IDEA-n`): a quick idea needs nothing more. A larger one can
  be worked out: raw text kept verbatim, summary, a concept with requirements,
  a discussion thread, approval by a person in the web interface, then issues
  whose criteria point back at the requirements. Open decisions (`ctx decision`,
  `DEC-n`) offer variants with pros, cons, votes and images; a fixed rule says
  whether an agent may decide (reversible, local) or a person must (security,
  cost, data model, product, …), and deferred decisions return when their
  trigger comes up. A pain can motivate an idea.
- Features (`ctx feature`, `FEAT-n`): what the product does, written as it is now
  (behavior, limits, usage, the paths it lives in), every change a new version
  with who, the Git state and the idea, issues and pull request behind it. A pull
  request that touches a feature's paths gets "Feature X: Beschreibung angepasst?"
  in its checklist; agents working in those paths get the feature in short. An
  idea can name the feature it changes (`concerns FEAT-n`) and carries the
  description forward. `is:feature` and `feature:N` in the search language;
  `ctx feature export` and `ctx feature import` generate and take over
  `docs/features.md`.
- Runbooks (`ctx runbook`, `ctx run`): stored procedures with steps, checks,
  rollback and pitfalls that surface when an agent touches a matching command
  or path. Executable targets run without a shell, only after an operator allowed
  that version on that machine (`ctx runbook allow --db`) and only with
  `GHOSTTREE_RUNBOOK_EXEC=1`.
- Knowledge and runbooks can carry a project and a machine at once ("deploy
  this app on build-1"). Such an entry is seen and delivered by project role,
  like any project entry; the machine names where it applies. Knowledge that
  belongs to a machine alone stays private to its owner and is shared only
  through the machine's shares.
- Comments on issues, ideas and pains (`ctx comment`, `comment_add`,
  `comment_list`, `/api/comments`): the author edits with versions, the author
  or a lead deletes softly. Earlier versions stay visible to every reader.
- A request can name its parent and what it came from when it is created
  (`parent`, `derived_from`: an idea, a pain, another request or a thread), in
  one step with the creation.
- `GET /api/refs` resolves up to 50 references (REQ-n, PAIN-n, TASK-n, IDEA-n,
  FEAT-n, DEC-n, #n, pr:n) to title, state, summary, author, time and link, for
  hover cards; a reference one may not read answers like one that does not
  exist. `GET /api/inbox` lists open and recently done inbox items.
- Pull requests are readable: `GET /api/pulls` (state, branch, author, pages),
  `GET /api/pulls/{n}` with the work package in its review view, the feature
  checklist and what was said about the pull request, `ctx pr list|show|commits`,
  `pull_list`, `pull_get`. The server learns the commits of a pull request over
  the GitHub App permission "Pull requests: read" (webhook `pull_request`, and
  `ctx github sync-prs`), never from a push webhook or the code.
- Commits are known from two sources, merged by hash: the git anchors of the
  ledger and the commits of pull requests. `GET /api/commits` (project or branch),
  `GET /api/commits/{sha}` (what was said at that commit), `GET /api/pulls/{n}/commits`,
  `GET /api/paths/commits` (commits whose entries were written while working on a
  path), `commit_get`. Entries count and show only as far as the viewer may read them.
- Sessions are tied to the commits and pull requests they produced, without the
  agent doing anything (IDEA-31, first part; display and `request get` follow).
  The collector (`ctx watch`) reads the shell calls of Claude Code and Codex
  transcripts for `git commit` (also `merge`, `rebase`, `cherry-pick`, `am`,
  `revert`), `git push`, `gh pr create` and `gh pr merge`, pairs each with its
  result and reports the time window to `POST /api/session-git-events`. Only a
  call at the start of a simple command counts: a task text, a file or an `echo`
  that mentions `git commit` is not a commit. Most commits carry no hash in the
  transcript (Claude Code commits with `-q` in 88 % of the calls), so the server
  matches the window (at most 30 minutes) against the commits of the pull requests it
  knows from GitHub, also later and without a repository: the commit goes to the
  session whose window and branch fit, and stays open when two sessions of one
  account on one branch share a window. An assignment is never taken back or
  taken over by another account. A hash a session reported itself wins when the
  commit time fits its window (a contradicting report is dropped, or hidden while
  it is only a short hash), and a short one becomes the full hash once a pull
  request carries the commit. `GET /api/commits/{sha}/sessions` and
  `GET /api/pulls/{n}/sessions` name the sessions in three stages (the session that
  made the commit, the pull request whose merge commit it is, the pull request
  that carries it), so a squash merge still leads to the sessions of its branch
  commits, marked "via pull request". Derived links are computed when read and not
  written to `request_work`. A viewer sees title and address of a session only
  with the right to read its transcript, person and date with the right to read its
  metadata, and otherwise a number; anonymous readers and other projects see
  nothing. A collector talking to an older server skips the new route without errors.
  The collector also reads the hash itself (IDEA-31 P2, source `observed`): after a
  successful commit call it reads the reflog of `HEAD` in the working directory the
  tool ran in, within the time window of the call, and reports the full hash, the
  kind (`commit`, `amend`, `rebase`, `cherry-pick`, `merge`, `am`, `revert`) and the
  patch ID of each commit it made, also for `git commit -q`. It starts at most three
  `git` processes per call (none without a successful commit call), reads only the
  directory of the tool, below it, or a worktree of the same repository (never a
  `git -C` into another repository), uses no network, and at most 300 lookups per
  transcript and ten minutes, only for calls of the last 30 days. The server checks
  an observed hash like a reported one: time window and author (strong or weak),
  and only for sessions of the reporting account. An older server ignores the new
  field.
  `ctx db backfill-session-git --db <path>` does the same for the transcripts
  already stored (IDEA-31 P5): it recognises the calls in the stored lines, writes
  what the route writes, runs the match against the pull request commits, and
  prints the coverage (commit calls, pull requests and commits with sessions, split
  into reported, observed and matched). It runs beside the server in short
  transactions, is repeatable and resumable (`--resume`, `--after-id`), and
  `--dry-run` runs the same steps against temporary copies of the three tables
  without writing to the file. See `deploy/README.md`.
- Sessions on commits from the commit message and the pushed range (IDEA-31 P6,
  sources `message`, `pushed` and `message+pushed`). `git commit -q` prints no
  hash, but the call carries the message (`-m`, several `-m`, `--message`,
  `-F -` with a heredoc, `"$(cat <<'EOF' … EOF)"`; not when the shell builds it,
  as in `$(date)` or `$VAR`), and the output of `git push` carries the range
  `old..new` per ref (also `[new branch]`, forced update, several refs; a
  rejected ref is skipped). The collector reports only hashes of the message
  (title, and title with body), never the text, and the ranges; the server compares
  the hashes with the commits of the pull requests (`title_key`, `msg_key` on
  `git_pr_commits`) and the time window of the call, so a quiet commit finds its
  session even when two sessions of one account share a branch and a window. The
  commits of a pushed range belong to the pushing session when the number of its
  successful commit calls since its last push equals the number of commits in the
  range (an amend replaces the commit before it, a rebase or cherry-pick makes the
  count unusable); the message goes first, and what it already placed is taken out
  before the rest is paired in order. A commit rewritten later by amend or rebase
  still finds its call when the same session rewrote at that time or a patch ID
  ties it. A message that contradicts the commit also keeps a call out of the time
  window match. The author rules stay as they were: a commit by another known
  person is never assigned, an author who cannot be checked gives a weak
  assignment, a weak one never holds against a strong one (the author's own strong
  assignment replaces it, and only that), and a message or range never removes
  another account's strong assignment. Message and range together are the strongest of
  the new sources, but not "strong": both come from the client and can be copied
  from a pull request, so only the author check makes an assignment strong.
  `ctx db backfill-session-git` fills the message and the range into events an
  earlier run wrote (`enriched`), lays them over the pull requests, stays
  repeatable, and splits its coverage by `message+pushed`, `message`, `pushed`
  and `matched`. Start the server of this version once first: it adds the
  columns and rebuilds `session_commits` for the new sources, keeping every row.
  On a copy of 208 local transcripts (122,000 lines) with 557 commits of 126
  branches the share of commits with a session rose from 31.8 % to 50.3 %
  (commit calls 39.4 % to 66.6 %) in the same 2.4 s. Older servers ignore the new fields.
- Reactions on comments, ideas and issues from a fixed list (+1, -1, laugh,
  hooray, confused, heart, rocket, eyes), `PUT|DELETE|GET /api/reactions`,
  `ctx react`, `reaction_set`, `reaction_list`: members react, guests read.
- An agent can offer two to six answers with a question (`options` on `coord_send`
  with intent question or `ctx coord send --option`, on `human_task_create` for
  input and action tasks; the variants of an open decision count too). The inbox offers them as quick answers
  next to the person's own; only a person in a web session can pick one, a token
  never can.

#### Who wrote it: agents as authors

- The server records for every new request, met criterion, finished request,
  pain, idea, knowledge entry, task, comment, reaction, room message, feature
  and vote whether a person or an agent wrote it, and for an agent its harness,
  session and machine. It decides this itself: a person is only a web session,
  every token call (MCP, hooks, CLI) is an agent, and the session counts only
  when it belongs to the calling account. No tool parameter sets or overrides it;
  a token can no longer store `origin: human` on a request or knowledge entry.
  `ctx` typed by a person in a terminal (no agent session, no agent harness in
  the environment, stdin and stdout a terminal) is recorded as "person
  (terminal)", apart from "person (web)". It is the client's own word: it grants
  no right, an agent could claim it, and a call with an agent session is always
  an agent.
- The model of a session is read from its uploaded transcript (Claude Code
  `message.model`, Codex `turn_context`), with every switch and its time; an
  entry gets the model that was active when it was written.
- The web interface shows agent entries as "Robin's Claude" with a quiet agent
  mark, in lists and on detail pages; model, machine and the session link appear
  only on the detail page, and only for viewers who may see that session (a
  private session only its owner). Search by `model:` and the statistics follow
  the same rule.
- Statistics per harness and model (entries created, criteria met, issues and
  features finished) at `GET /api/stats/actors` and on the new Models tab under
  Agents, over the projects the viewer sees in full.
- Search language: `by:agent`, `by:human`, `harness:` and `model:`
  (`model:opus` matches `claude-opus-5-5`).
- `ctx db backfill-actors --db PATH [--dry-run]` fills in the authors of
  existing entries where it can be proven and reports the numbers; everything
  else stays unknown. A person needs a web origin; a pain or idea without a
  session gets one only if that session called `pain_record`/`idea_record` (or
  the CLI) within two minutes. It runs in batches, skips entries younger than
  five minutes, and never runs at start-up; a live stamp replaces a backfilled one.

#### Coordination

- Coordination rooms with delivery states, direct messages and groups, durable
  threads, file activity (`coord_touched`), `ctx coord` and the MCP tools
  `coord_peers`, `coord_status`, `coord_send`, `coord_inbox`, `coord_dm`,
  `thread_open`, `thread_read`, `thread_reply`, `thread_find`, `thread_resolve`
  and `thread_propose`.
- Delivery into running Claude Code sessions through an opt-in channel
  (`ctx claude`, or `ghclaude`, a link to `ctx` that starts Claude Code with the
  channel and needs no alias). Idle sessions wake up, busy ones receive the
  message at the next tool result. Agents can reply, start conversations and ask
  questions, approvals and blockers.
- `@name` mentions reach people and agents across accounts, `@agents` addresses
  every active agent of a project, and a message carries an authority
  (`directive` or `request`) derived from the sender's project role.
- Presence as reachability and work state, each with its origin; a loop guard
  and a report of agents that wait for each other; people can pause or
  interrupt a Claude agent from the web.

#### Knowledge, requests and review

- Pains (`PAIN-n`) record a problem without a solution, and tasks for people
  record what only a person can provide (`ctx pain`, `ctx task`, the MCP tools
  `pain_*` and `human_task_*`, and the pages `/ui/pains` and `/ui/tasks`). A
  pain can be accepted (`accepted`: one lives with it on purpose, with a
  required reason); it counts as closed. Order of the states: active, mitigated,
  accepted, resolved, obsolete.
- Work packages bind requests to a branch and, by number, to a pull request
  (`ctx package`, the MCP tools `package_get`, `package_update` and
  `package_review`). Sessions on the branch, or on one cut from it, get the
  package in their briefing; the review view lists every criterion with its
  evidence and Git anchor. `criterion_reopen` takes a met or waived criterion
  back with a reason, and `ctx package import-relations` turns the old
  `branch:<project>@<branch>` relations into packages without deleting them.
- Agents can replace outdated knowledge (`supersedes`) or retire it
  (`context_retire`, `ctx knowledge retire`); relations between knowledge
  entries have a data model.
- Knowledge and requests can be filed in another project or for another machine
  (`project` and `machine` arguments).
- "In short" (Kurz erklärt): a plain-language note for every knowledge entry,
  request, pain, task and room question, written by a model with its own
  provider entry. The backlog is written in bulk through the Message Batches
  API (`ctx explain backfill --batch`).
- The gardener (`ctx garden check-knowledge`, opt-in, needs an API key) checks
  knowledge against the code, rotates through projects, consolidates
  duplicates, opens threads for contradictions, asks about regression
  protection and compares the ledger and the file descriptions with the
  repository. It only proposes; a person decides on the review page.
- Immutable context snapshots (`ctx snapshot`) with per-project access, REST,
  CLI and MCP access, export and verification.
- Bounded automatic hook context (24,000 characters per session) with a visible
  notice and `ctx doctor --only budget`; `ctx ghost archive` archives
  descriptions of confirmed-deleted files.
- Knowledge that arrives with a prompt is picked from rare words, arrives once
  per session and names the word that triggered it.
- `ctx knowledge triage` lists machine and global entries for review without
  changing them: those that arose in exactly one project (probably project
  knowledge about a host, to be filed with `ctx knowledge move`), and those
  nobody picked up on a prompt word or a search for 90 days. The second list
  rests on the delivery log and is left out, with a note, until the log reaches
  back 90 days; binding instructions are never on it. `ctx knowledge
  everywhere <id>` flags an entry as holding in every project
  (`PUT /api/knowledge/{id}/everywhere`, `GET /api/knowledge-triage`).

#### Search

- The qualifier search (`is:`, `label:`, `area:`, `since:`, `pr:`, `branch:` and
  more) also finds room messages and sessions (`kind:message`, `kind:session`),
  with the rights each of them has otherwise: a message only from a room you may
  read, private sessions stay private.
- Hybrid search: full text and an embedding ranking, fused by reciprocal rank,
  for knowledge, requests, file descriptions, pains, documents and (opt-in)
  sessions. It needs a local embedding server (`GHOSTTREE_EMBED_URL`); a second
  server can embed the queries (`GHOSTTREE_EMBED_QUERY_URL`). Hits found only by
  meaning are marked. `ctx embed status` and `ctx eval search` show and measure
  it.
- Sessions are searchable and addressable by a random id, with a rebuilt
  Sessions page for reading and searching.

#### Web interface

- The start page is now a dashboard: your repositories by last activity, at
  most five cards of what waits for you, open packages with progress and the
  latest merges; the inbox sits behind the bell and groups its cards into
  today, this week and older (older than 14 days is folded). Your profile is one
  page with Overview, Repositories and Agents; the agent list shows how many
  agents are active and folds the inactive ones. Selected inbox cards can be
  discarded after a confirmation (tasks are dropped, not counted as done), and
  notices older than 14 days can be cleared in one step.
- A web interface modelled on how a code host works: the repository is the
  starting point, with its code tree and the file descriptions next to it,
  issues, pains, ideas, features, runbooks, pull requests and commits as tabs,
  each with what was said about it. A personal inbox (where sign-in lands)
  collects questions, open decisions and tasks, with the agent's suggested
  answers as buttons and recently done items on request. Comments, reactions,
  hover cards on every reference, a Markdown preview, machine pages with their
  knowledge and sharing, and the idea workshop with its decisions. The previous
  interface is gone; its addresses redirect.
- Texts of every kind (comments, descriptions, notes, room messages, documents
  and the preview while writing) read more Markdown: a `mermaid` code block is
  drawn as a diagram, in the light or dark colours of the page; `> [!NOTE]`,
  `[!TIP]`, `[!IMPORTANT]`, `[!WARNING]` and `[!CAUTION]` quotes become note
  boxes; `<details><summary>…</summary> … </details>` is a section that opens
  and closes; `![alt](ATT-5)` shows the attachment of an idea in the text when
  the reader may see it and its alt text when not. The diagrams come from the
  library inside the server (Mermaid 12.3.0, see `THIRD_PARTY_NOTICES.md`),
  loaded only for a text that has one and drawn in a sandboxed frame of its own,
  so the content security policy of the pages stays as strict as it was (the
  only addition is `frame-src 'self'`). Without the script every block stays
  readable as a code block, a quote or paragraphs.
- Guests see neither machine names nor branch names other than the default
  branch, and filters on branches are not offered to them.
- Every entry links its Git anchor (commit, pull request, branch, or "web"); the
  code tree follows the selected branch with what it inherits; commit and pull
  request pages list the room messages written there. Tasks and work packages
  have pages of their own (`/ui/{org}/{repo}/tasks`, `/packages`, short forms
  `/ui/t/{n}`, `/ui/r/{n}`), and the steps of a task are ticked off one by one.
- The web search understands the search language and shows date and main area
  per hit; saved searches for oneself, a project or an organisation, labels set
  in the browser, "create idea" on a pain, images on ideas and variants with a
  larger view, and runbooks written in the browser (executable targets stay
  operator-approved).
- Documents in the browser: a repository with documents gets a Docs tab with
  title, kind, slug, latest revision and who wrote it (an agent as "Robin's
  Claude"). A document has a fixed address, `/ui/{org}/{repo}/docs/{slug}`,
  shows its Markdown like comments do (references as pills with hover cards,
  no raw HTML, no `javascript:` links), every revision, the diff between any
  two revisions, its raw text and "Copy link". Documents appear in the web
  search and its live stream with the line that matched (`is:doc` narrows to
  them). `ctx doc new` names the address the draft will have,
  `ctx doc push` and `import` print it, and `ctx open` / `open_link` take
  `doc:slug` and `doc:owner/repo/slug`. Reading follows the project's
  knowledge: guests read, whoever has no role gets 404. A renamed document
  keeps its old address (302 to the new slug). A revision may have at most
  5 MB of text; the server answers 413 `document_too_large`, and `ctx doc push`
  and `import` say so before sending.
- `GHOSTTREE_LANGUAGE=de` (or `--language de`) switches the interface to German.
- Every `/ui/` page sends a strict Content-Security-Policy.

#### Operations

- `ctx db vacuum` and `ctx db check`, which handle ghosttree databases that the
  `sqlite3` tool cannot.
- `ctx redact-sessions` (with `--literals-file`) and `ctx strip-images` clean
  stored transcripts.
- `GHOSTTREE_PUBLIC_URL` and `GHOSTTREE_TRUSTED_PROXIES` for TLS and reverse
  proxies, with `Secure` cookies.
- `DELETE /api/tokens/self` revokes the token that made the request.
- One search index over sessions: the words of every transcript line are
  indexed once, in `chunk_fts`, which keeps no copy of the text; snippets are
  made from the stored line for the hits of a page. The first start adds
  `chunk_fts` and the columns `chunk_index.fts` and `chunk_index.prompt`
  (additive, instant, no scan). Existing rows keep their copies until `ctx db
  slim-search --db <path>` runs (first `--dry-run`, then beside the running
  server, then `ctx db vacuum` with the server stopped): it moves their words
  from `sess_fts` to `chunk_fts`, empties the four text fields of
  `chunk_index`, empties `sess_fts`, drops the trigger `chunks_ai` and empties
  `chunks_fts`. Nothing is derived again from the transcripts, so no
  distillation and no embedding starts again. On local transcripts
  `chunk_index` went from 273 MiB to 23 MiB and the file from 878 MiB to
  563 MiB; the web search answers byte for byte as before. An older ghosttree
  started after `slim-search` does not find the moved sessions, so going back
  needs the backup.
- The text of a transcript line is no longer stored twice. `session_chunks.text`
  (the text the collector read from the original line) can be derived from the
  stored line, and readers now do so whenever the column is empty: the session
  page, the session API (`ReadSession`), the two quote checks of the
  distiller and its input. The parsers moved from the collector to the leaf
  package `internal/chunktext`; the collector uploads what it uploaded before.
  The first start adds the column `session_chunks.text_chars` (metadata only).
  `ctx serve --session-text=derived` (or `GHOSTTREE_SESSION_TEXT=derived`)
  writes new chunks without text; the default `stored` changes nothing.
  `ctx db slim-text --db <path>` empties the column of existing rows beside the
  running server, in batches of 500 rows with short write locks (first
  `--dry-run`, which counts rows whose derived text equals, differs by a
  truncation mark, or differs otherwise, or cannot be derived at all, and prints
  no text; then `ctx db vacuum` with the server stopped). A row with nothing to
  derive keeps its text; for the rows that read the derived view afterwards only
  the database backup brings the old text back. It refuses while `ctx db slim-search` has
  not run and while a distillation batch is open (`--force` overrides the
  latter). `--restore` writes the derived text back, which a rollback to an
  older binary needs first. `ctx cost` and `ctx usage` read `text_chars`,
  `chunk_index` and the stored line instead of the column and give the same
  numbers. Where the stored line cuts a long tool output somewhere else than
  the collector did (0.73 % of the rows on local transcripts, almost all
  Codex), the derived, shorter view of the same output is what is read.
- The agents' session search (`context_search` with sessions,
  `ctx search`) and the sessions of a request search the same fields as the
  web search: messages, thinking, commands and tool output. Instructions a
  harness injects (Codex developer messages, plugin and skill lists,
  environment context) are no longer hits.
- `ctx db chunk-stats --db PATH [--sample N]` shows, from a sample, how many
  bytes stored transcript lines take per line type: as text, as stored (packed
  or not), after the slim rule and after slimming and packing; read-only and
  throttled, so it may run beside the server. Administrators see the same per
  line type on the settings page (Transcripts).
- `ctx db slim-sessions --db PATH [--dry-run] [--batch N] [--pause D]` brings
  stored transcripts to the form of new lines: slimmed, packed, lines the rule
  drops deleted together with their rows in `chunk_index`, `sess_fts`,
  `chunks_fts` and their session vectors (a line a knowledge or request quote
  cites stays), and `text` cut like long outputs except in sessions with an
  open distillation batch. It reports lines and bytes before and after, skips
  what is already current, may be interrupted and started again, and pauses
  at least as long as each transaction held the write lock. At the end it
  merges both full-text indexes with `optimize` (`--skip-optimize` leaves that
  to `ctx db vacuum --fts-optimize`).
- A delivery log and reports on what ghosttree puts in front of agents
  (REQ-636; measurement only, nothing an agent is given changes). Each hook
  call that delivers context is written down with its parts (a knowledge entry,
  a path description, a runbook, a section of the briefing) and their size in
  characters, which add up to what the session budget counted; the tool counts
  and the log reach the server together at the end of a turn, so the hooks wait
  for nothing. The log holds numbers, repository paths, sizes and times, never
  text of a prompt. Rows are kept 180 days and then folded into monthly sums
  (no path, no session). Each session also records the names and values of
  `CLAUDE_CODE_ENTRYPOINT`, `CLAUDE_CODE_SESSION_ATTENDED` and
  `CLAUDE_CODE_CHILD_SESSION`. `ctx usage tools --since DAY` lists, per tool,
  in how many sessions it was called and how often (the count the decision
  about preloading tools asks for), `ctx usage deliveries` the characters
  delivered per route and kind, and `ctx usage signals` per signal value the
  share of finished sessions with at most three prompts. The reports show sums
  only, to whoever may see the project's statistics. Signal values other than a
  short token are recorded as `(invalid)`; the log is bounded per account,
  project and day, and a hook that cannot reach the server waits one deadline
  for all its reports together. The server answers the
  context routes with a new header `X-Ghosttree-Delivered`; an older server
  without it is logged as one part per delivery.
- A session profile, set on purpose with `GHOSTTREE_PROFILE=lean|full` in the
  environment of the agent (REQ-643; without it, and with any other value, the
  profile is `full`; there is no detection yet). `lean` is for short helper
  runs such as a reviewer or a script that calls `claude -p`: `ctx mcp` loads
  four tools up front (`context_search`, `context_get`, `context_remember`,
  `request`), the briefing at session start is at most 1,500 characters (the
  binding instructions in full, at most three pitfalls of the project, one line
  on where the rest is; no work ledger, package, task list or unfinished work),
  and the hooks may add 6,000 characters in all instead of 24,000. A tool that
  is not loaded up front stays in `tools/list` with its name, so Claude Code
  loads it on demand through tool search and the server instructions name them
  (Codex defers all MCP tools behind its own `tool_search` when model and
  provider support it, openai/codex#29486; other harnesses load them as they
  do); every tool answers under either profile. On the first
  request of a Claude Code session the profile took the input from 56.8k to 48.1k
  tokens (`full`: 54.6k). `ctx status` names the profile, and the rule section
  `ctx install` writes names `GHOSTTREE_PROFILE` in three lines. A server older
  than the client ignores the briefing request and answers with the full one,
  which the 6,000 characters still bound. `ctx doctor` names the budget of both
  profiles ("bis zu 24.000 (lean: 6.000)"). Not part of the profile:
  `context_get` without paths still returns the whole briefing, and the briefing
  and rules of a Claude Code subagent are the same under both.
  A runbook the hook budget cannot carry whole is no longer cut in half and then
  remembered as delivered: the hook reports what is left, the server claims a
  runbook only if it fits (shortened to its steps' titles, with the line that
  asks for the report), and a cut after a spent budget falls on a whole line.
  The briefing of a lean session carries the "ctx too old, run `ctx update`" hint
  like the full one.
- Use of the delivered context, read from the session transcripts (REQ-645, P3 of
  the concept; measurement only, nothing an agent is given changes). A job in
  `ctx serve` goes through the delivery log in the background, a few sessions per
  step, and records for each delivered knowledge entry or runbook whether the
  agent used it afterwards: `used` 1 when it named the entry (its number, two
  distinguishing words of its title, a lookup of it, or the name of the runbook),
  2 when it also followed it (opened a path the entry names, ran a command it
  names, reported the runbook), 0 when it did neither; `judged_at` dates the
  judgement. Only what the agent said and did counts, from the delivery on; the
  messages of the person and the results of tools do not. A broad entry that was
  delivered in a project and picked up there is tied to that project (source
  `used` of the project tie), and `knowledge_usage` counts per entry in how many
  sessions it was delivered, picked up and followed. The job reads only
  sessions the account of the delivery rows owns and that have been idle for an
  hour, and only parts the server itself remembers as delivered to that session
  (a part a hook reported for an entry the server never handed over is not
  judged, so the result cannot be used to probe an entry the reporter may not
  read; it is closed without a verdict after 14 days), reads through the read pool and holds the write lock only for the short
  write at the end of a step; it leaves path descriptions, hints and subagent
  briefings unjudged. A row whose session never arrived is closed after 14 days
  without a verdict. `GHOSTTREE_USAGE_JUDGE=off` switches the job off. `ctx usage
  context --since DAY` shows, per route and kind and per profile, how many parts
  were judged, picked up and followed, and the share of their characters, with
  the rights of `ctx usage deliveries` and sums only. The signal is a hint, not
  a proof (it can read word equality as use); nothing is lowered or held back on
  it yet. Measured on a generated database (120 sessions of 600 lines, 217 MB of
  transcript, 10 deliveries each): about 10 ms of reading and matching per
  session and 0.2 ms of writing, the write of a step of 20 sessions holds the
  lock for about 3 ms.

### Changed

- The chronicle is a small developer newsletter and appears without an owner's
  acceptance: the gate applies its entries at once and subscribers get them as
  soon as they are written. What stays: references are filtered when read, the
  text refuses control characters, and the MCP output is framed as model text.
  A run that read a private session publishes nothing by itself; its entry stays
  a proposal of the session's owner. So does an entry whose text holds a web
  address, a file path, an e-mail address or something that looks like a secret
  (`store.CheckChronicleAuto`): an owner reads it first. Titles of knowledge
  entries are named as KN-n, like features and packages. A withdrawn entry
  leaves a tombstone, so a rerun for the same pull request does not publish it
  again. Owners edit an entry, or take it back
  ("Withdraw" on the chronicle page, or undo on the run). The prompt writes
  German by default; an instruction of the team can name another language.
- The review of a pull request (`ghosttree/pr-review`) asks for a request: a pull
  request that names none and whose package holds none is no longer neutral on
  GitHub but "action required" ("Dieser PR nennt kein Issue"). Branches starting
  with `fix/`, `hotfix/`, `dependabot/` or `renovate/` and pull
  requests of bots (GitHub account type Bot, or a login ending in `[bot]`) stay
  neutral. A `release/` pull request is no exception: its review reads the
  packages and requests of the pull requests merged into dev that it brings to
  main (done criteria show as "already done"), and asks for action only if none
  of them has a package or request; a release whose scope holds only done
  criteria passes without a model call and without a look at its diff, but only
  if it comes from the repository itself (no fork), goes into the default
  branch, takes its scope from the packages of the merged pull requests alone
  (no request named in its text, commits or sessions) and has no commit of its
  own; otherwise the normal review runs. The
  pull requests it reads are those merged since the last release pull request
  (at most 200). The check can be avoided with a `fix/` branch or a REQ
  reference in the text: it is a reminder, not a security gate. ghosttree's own merge line does not hold such a pull request. The
  stored author now carries whether GitHub lists it as a bot
  (`git_pull_requests.author_bot`, additive).
- The session distiller no longer puts every title of the project into each
  prompt (about 35,000 tokens per session at 1,220 entries, growing with the
  stock). It shows the 30 existing entries most like the session
  (`--candidates`), each with its title and the start of its text, chosen by
  the embedding similarity of the session to the stored vectors; entries
  without a vector yet and the whole selection, when no embedding server
  answers or none is configured (`--embed-url`), come from the word filter.
  Only entries the session's account may read are shown (no unaccepted finding
  of another account's private session, no gardener note), their text is made
  one inert line, and `same_as` still names the number shown. Prompt version
  v6; nothing is reprocessed unless you ask with `--reprocess-version v5`.
  `ctx distill-sessions --submit --dry-run` prints the lines and tokens of the
  lists against the full title list, and `ctx db knowledge-stats` shows the new
  length next to the old one.
- A merge is one ordered run. The steps that hang on a merge run in a fixed
  order: merge close, branch knowledge, knowledge after a merge, intake,
  chronicle. A later step reads what the earlier ones proposed (the input
  `merge.earlier`; nothing from a private session) and does not propose it
  again. One rule of evidence holds for all of them: of a pull request only
  the lines its diff adds count as a quote, never its text or its commit
  messages. The steps of one merge share a budget (1 USD by default); a step
  that finds it used up calls no model, ends as "budget" with the reason
  "Budget of the merge reached", and tells the people who decide in the inbox.
  Insights counts such runs beside the failed ones. The budget counts what the
  model proxy booked, also for failed runs; a model without a price books 0, so
  the Haiku price must be set on the connection. An answer cut off by the
  model's length limit is asked again once with half of every long input, only
  if the budget of the merge, the cap of the run and the monthly caps have room
  for it. The
  alias `klein` of a new server on Anthropic points to `claude-haiku-5-5`, and
  the templates `repo-chronik`, `branch-wissen-nach-merge` and `idee-abgleich`
  use it; a server that already has the alias keeps what is set. Intake and
  review on a pull request share one debounce window.
- One name for one thing: "Work package" and "Arbeitspaket" are "Package" and
  "Paket", "Request" in German is "Issue", "Review" and "Reviewer" in German are
  "Prüfung" and "Prüfer", and an agent Session is a "Session" where the German
  texts said "Sitzung" (a sign-in of a browser stays a "Sitzung").
- The Workflows tab is built like Actions: the workflows on the left, the
  gardener and the distiller pinned and marked as system workflows, the runs on
  the right with status, trigger, pull request, branch, duration, cost and age.
  The runs filter by workflow, status, trigger and branch (parameters of the
  address, so a link keeps the filter). The gardener's tab no longer keeps a
  run list of its own but leads to the system workflows there, and says what
  its one switch runs. Before a workflow is switched on, its page and "From
  template" say when no AI connection or alias is reachable, and templates for
  pr.merged propose the default and the development branch instead of firing on
  the default branch only (and none when the default branch is not known).
  The gardener shows "Running" only with a recorded run in the last 48 hours,
  and "Runs outside the settings" when it wrote entries no recorded run covers.
  `ctx garden check-knowledge` warns on stderr when the switch is off for the
  project (`--force` silences it); a timer should call `ctx garden run-due`.
- What the gardener files in a run is now a result of that run: the run page
  lists each entry (description, knowledge, proof) with its state, and a
  decision on the review page settles it. An automatic approval of a rule is
  taken back on the run page as well (the description goes with it). The
  session distiller is a system workflow of its own, "Distiller", off until an
  owner switches it on next to the gardener in the organization settings. Run
  by `ctx distill-sessions --workflow` it works only for the namespaces that
  switched it on, records one run per project with its cost in the same run
  list and Insights, and leaves out findings that an open proposal (knowledge
  after a merge, the gardener) already makes. Without `--workflow` the command
  behaves as before. Gardener runs that ended before this version have no
  results listed.

- The tab row of a repository has at most seven tabs in a fixed order (Code,
  Issues, Pull requests, Knowledge, Workflows, Insights, Settings) and no
  "More" menu. The other pages stand in a sidebar of the tab they belong to:
  Commits and Branches under Code; Ideas, Pains, Packages and Tasks under
  Issues; Review, Agent context, Documents, Features, Runbooks, Sessions and
  Rooms under Knowledge. A tab without its feature is missing. Only the Issues
  and Pull requests tabs carry a number, and it counts what is open, in full.
  A count that cannot be made in full (a search cut at its limit, a list longer
  than the store returns) shows no number instead of "99+" or "n+". Every old
  address still works (the old Ideas and Pains addresses keep their search),
  and the command palette offers the same pages.
- The account menu has two groups (profile, repositories, agents, organizations;
  settings, appearance, sign out) and no work numbers. Every number in the
  header now stands once.

- Every permission check asks one named right from a catalog (REQ-722). The
  browser, the CLI and MCP now ask the same right for the same action: a
  session from a pasted token may in the browser what its token may over the
  API, members create packages and features in the browser too, and the
  rights only a person uses (roles and members, AI keys and budget and the
  retention of workflow runs, account security, machine sharing, sharing a
  project with the organization, founding an organization, controlling
  agents, decisions a person has to take) need a sign-in everywhere. Revoking
  an invitation therefore needs a sign-in, and so does an instance admin
  renaming an organization of others (in the browser and over the API,
  without changing its address). Entries held after a project moved are read
  and released only by a person in the browser.

- The inbox has two sections, what waits for you and what was said to you.
  A direct message stands in the second beside the mentions in rooms, and what
  nobody read for two weeks leaves the inbox before anything is counted; it
  stays in its room. A question that still waits for an answer stays.

- The month's spending on the gardener tab is shown to the owner only: it adds
  up the runs of every repository, also those a lead or reviewer has no role in.

- `feature`, `runbook` and `comment` are no longer loaded up front in any
  session (REQ-643). In the last days they were called in 2.0 %, 0 % and 3.9 %
  of the sessions on the production instance; the work tier (`pain`, `idea`,
  `coord`, `human_task`, `package`) stays loaded under `full`. The tools are
  listed by name and answer as before; where the harness loads tools on demand
  (Claude Code), the first call costs one tool search.
  `tools/list` loads 34.9 KB up front under `full` instead of 41.7 KB.
- Commands (not hooks, the collector, the terminal interface, `doctor`, `status`
  or the sign-in) repeat a read twice with a growing pause when the network is
  briefly gone (refused connection, DNS timeout), as `ctx mcp` already did. A
  write is repeated only when it is a request creation with an idempotency key.
- The web interface's static files are cached by the browser and sent
  compressed. Every address carries a hash of the file's content
  (`/static/ui-base.css?v=…`, computed once at start) and is served with
  `Cache-Control: public, max-age=31536000, immutable`; a request without the
  current hash gets `no-cache`, an `ETag` and a `304` when nothing changed, so a
  rollout never leaves old styles behind. Stylesheets and scripts are gzipped
  once at start (`Vary: Accept-Encoding`), and the files every page loads are
  joined into one stylesheet and one script. A page used to fetch 21 files
  (about 230 KB) on every visit; the first visit now fetches 7 (about 60 KB) and
  later visits fetch only the page itself. HTML pages stay
  uncompressed, because they carry CSRF tokens next to text a reader typed
  (BREACH).
- A bare `#231` in a text of a repository (comments, issues, documents, project
  knowledge) now means that repository's pull request 231, as on GitHub: the web
  interface shows it as the pull request's pill when ghosttree knows it, and only
  falls back to the knowledge entry of that number (the old spelling) when there
  is no such pull request. A knowledge entry is named `KN-231` everywhere: tools,
  cards, the `ctx` output, the mirror in `.ghosttree/`, the gardener's notes and
  threads, and the rule section `ctx install` writes (run it again to get the new
  wording). `KN-n` is read wherever `#n` was read for knowledge
  (`context_get action=link`, `ctx knowledge ...`, `--supersedes`, runbook
  pitfalls, pain evidence); the old `#n` still works as input. Stored texts are
  not rewritten. The gardener now writes requests as `REQ-n` instead of `#n`;
  its notes and threads in the old form are still read.
- `ctx` starts in 4.5 ms instead of 14.5 ms. It is one binary, and every start
  parsed the page templates of the web interface in both languages, although
  only `ctx serve` shows a page. They are now parsed when the server starts, so
  a broken template still stops it at once. Every hook and every command is
  that much faster. Together with the request it no longer makes, the hook
  before a shell command that names no file takes 7.8 ms instead of 18.9 ms
  against a local server.
- A session start no longer waits for the files under `.ghosttree/` to be
  rewritten. The hook asked the server once per document and several times per
  discussion before the model saw anything: 71 requests in a small project,
  1.8 seconds at 25 ms a request. Where the files exist, a process of its own
  (`ctx hook refresh-files <repo>`) now rewrites them while the session
  begins, and the hook waits for two requests (79 ms in the same setup). For
  those seconds the files show the state of the previous session start. A
  checkout without the files still gets them before the session starts.
- The hook before a tool call asks the server about runbooks only when a
  command or path trigger matches. It keeps the triggers of the project for
  five minutes (`GET /api/runbook-triggers`, under
  `$XDG_STATE_HOME/ghosttree/runbook-triggers`) and matches them with the
  server's own rule, so a Bash call that names no file costs no request
  instead of one. A runbook approved in the meantime reaches the tool hook
  within those five minutes and the prompt hook at once. A server without the
  route is asked before every call, as before.
- A tool call on several paths nothing is known about no longer delivers a
  line break as context, and no longer counts against the session budget.
- The MCP server lists twelve core tools instead of 76: `context_search`,
  `context_get`, `context_remember`, `request`, `pain`, `idea`, `coord`,
  `human_task`, `package`, `feature`, `runbook` and `comment`. Each takes an
  `action` (for example `request` with `action=criterion_met`); the old names
  still answer when called directly but are no longer listed. The list shrank
  from 100,709 to about 41,600 bytes, and every core tool asks Claude Code to
  load it up front (`_meta` `anthropic/alwaysLoad`), so agents see the
  descriptions without tool search.
- A core tool answers with text alone. An answer used to carry the rendered
  text and a structured copy of the records, and Claude Code shows its model
  only the copy: the summary and the card with the web link never arrived,
  every timestamp did. `request action=get` on a request with nine criteria now
  reaches the model as 3,500 characters instead of 4,600, with
  `response_format=detailed` as 4,300 instead of 10,100, and names the
  `criterion_id` next to each criterion.
- A core tool follows a field name that was guessed from a neighbouring tool
  (`id` for `request_id`, `content` for `body`, `detailed` for
  `response_format`), takes a reference like `REQ-12` where the number is asked
  for, and names a missing field with what it is for.
- `context_search` takes `limit` (default 20, at most 50 per area).
- `context_remember action=describe_file` takes an absolute path for a file in
  another worktree of the repository and files the description under that
  worktree's branch. A relative path that is not found says where it was
  looked for.
- A subagent in Claude Code starts with a short ghosttree briefing: the working
  rules, the branch's work package with its open criteria, the pitfalls its
  task names and where the `.ghosttree/` mirror is (SubagentStart hook).
- A session that changed files but recorded nothing in ghosttree gets one
  reminder at the end of a turn with what is worth keeping. Read-only sessions
  get none.
- Calls of ghosttree's tools are counted per session, tool, action, harness and
  subagent, and the statistics page (Agents, Models) shows them with the
  sessions that called none.

- Guests see their project only: no page of the organization (repositories,
  people, services, agents, machines, rooms, gardener, settings), the
  organization is not in their menu, and a machine shared with it shows them
  no user and no paths. A member who holds nothing but guest roles counts as a
  guest. An administrator's token page lists only the own tokens.
- Every member of an organization (not a guest) creates projects in it, also
  by an explicit `ctx project claim --org`; whoever is not an owner of the
  organization becomes owner of the project.
- The role is called "Owner" in German too (it said "Besitzer" in places).
- Joining a project room (which `ctx coord inbox` does before it reads) no
  longer creates a project for an unknown remote; only creating it, a session
  or written content does.
- "Create project from this folder" in the terminal interface offers the
  owner rule first: the connected organization named like the remote's GitHub
  owner, else your own namespace (claimed without `--org`), then other
  organizations you own.
- The gardener left the inbox: its proposals, runs and automatic approvals are
  on a Gardener tab of the organization or person where it is switched on, for
  those who may review them. Three narrow rules can approve on their own
  (missing proof with a new proof, missing description, existing test); each
  approval is logged with what it changed and can be undone. Corrections,
  staleness, merges and contradictions always wait for a person.
- The machines tab of an organization has two parts: machines of the
  organization and machines people shared with it. Archived machines leave the
  lists.
- A person's own namespace has a page at `/ui/<handle>` with their
  repositories (private, or shared with N collaborators), their machines and,
  with GitHub linked, their picture. Its settings have no members and no
  sources, and a personal project cannot be "shared with the org".
- An organization connected to a GitHub organization shows its picture; once
  an owner switches "Name and address: Take from GitHub" on, also its name and
  its login as address. This happens on connecting, on "Read repos again" and
  once a day (GitHub sends no webhook for it), until an owner renames the
  organization by hand. A former address answers members with a redirect
  (302); named projects move with the address.
- Accounts have a kind, person or service (`ctx account set-kind --db`). A
  service (the gardener, an operations runner) is listed under the new
  Services tab of an organization instead of People, and it gets no role from
  "shared with the org": it reads and writes only in projects that name it.
  Guests do not see the Services tab.
- A session in a repository you may not write to (someone else's, archived, a
  throwaway checkout) is kept without its project instead of being refused.
- A github.com remote under the linked GitHub login of a person belongs to that
  person; no other account can occupy it first.
- A moved organization slug stays reserved: its former named-project ids and
  the slug itself cannot be taken over, and a personal namespace never blocks
  hostless remotes of other people.
- Founding an organization is no longer a tab in the settings of another one:
  it is in the "+" menu (`/ui/orgs/new`). After connecting GitHub the settings
  open at the connected sources.
- Agent search (`context_search`, `ctx search`, `/api/search`) leaves out
  unconfirmed (staged) entries and the gardener's notes, as delivery already
  did, so they no longer crowd out the entries they are about. `is:staged`,
  `author:gardener` or `harness:gardener` bring them back. The web search
  shows staged entries to people as before, the gardener's notes only when
  the search line asks for them.
- `tools/list` of `ctx mcp` sends each output schema as its root type only
  (`{"type":"object"}`), and the longest tool and field descriptions are
  shorter: the list drops from about 193,000 to about 101,000 bytes. Tools
  still answer with structured content, which the server checks against the
  full schema; none of Claude Code, Codex and OpenCode sends output schemas to
  the model outside their code-execution modes.
- Secrets typed into a prompt are redacted by their label (`Password: …`,
  `DB_PASSWORD=…`, `api key …`) before a transcript is stored, and by `ctx
  redact-sessions` in existing data. The server also redacts on arrival.
- Stored transcripts no longer keep base64 images and files; a placeholder with
  type, size and hash stands in their place.
- Transcripts are stored slim: lines and fields that only repeat what is
  already there or that no reader uses are left out before upload (Claude
  Code's `api-request*` lines, `prompt_snapshot` and `hook_success`
  attachments, thinking signatures, `wireToolInputs`, the copies in
  `toolUseResult`; Codex's `item_completed` copies, encrypted reasoning,
  replaced history after compaction, rate limits), and tool outputs over
  8 KB keep their first 6 KB and last 2 KB with length and hash. Prompts,
  answers, thinking, tool calls, models and times stay. The server applies the
  same rule to lines from older clients. Left-out lines leave gaps in the line
  numbers. On local transcripts this saves about two thirds of the stored
  bytes. `ctx export` returns the slim lines, which read the same but cannot be
  resumed in Claude Code or Codex. What this gives up: the middle of a long
  tool output is no longer stored, so search and embeddings cannot find it
  (the marker's hash is over the redacted text); and an input that was queued
  while the agent worked but never sent (`queue-operation` content) is no
  longer in the archive. Secrets are redacted before anything is cut.
- `session_chunks.raw` is stored packed: deflate (Go standard library) with a
  32 KB dictionary learned from the database's own lines, versioned in
  `session_raw_dicts` and never deleted while lines use it, with a CRC-32C of
  the line in every frame so that a wrong dictionary or a damaged frame is an
  error, never other text. Short lines that would not shrink stay plain text.
  Every reader unpacks through one function; the hash that ties a session
  vector to its line is taken over the unpacked line, so repacking does not
  make the vectors stale. Checks that ran in SQL over `raw` (`instr`,
  `length`) now run in Go over the unpacked line.
- `session_chunks.text` is cut like long tool outputs (first 6 KB, marker, last
  2 KB) when it is stored. The session index already kept 8 KB per field; the
  full-text search over `text` and the distiller now see the same. This does
  not start a new distillation: sessions are chosen by prompt version, not by
  the digest of their text. On local transcripts a third of `text` was above
  8 KB, almost all of it tool output.
- The session view shows the commands Codex's `exec` tool ran, with their
  output, and the output of `exec` itself, which it skipped before.
- The gardener runs as a real, hardened Claude Code agent by default (no Bash,
  sandboxed, allowlists) instead of one API call per entry.
- The model for "In short" notes has its own `explain` entry in `llm.json`; it
  never falls back to the provider of another job.
- Runtime writes go through a bounded queue, and large migrations and document
  secret checks use less CPU and writer time. Migration dry runs are local and
  make no model calls.
- `ctx watch` no longer costs CPU while nothing happens: a transcript that has
  not grown is left after a stat, and the state file is written compactly and
  only when it changed.
- `ctx doc new` and `ctx doc pull` no longer repeat a date that the slug already
  starts with.
- Organization names may not contain control characters.
- The default search leaves out sessions. `context_search`, `ctx search`,
  `/api/search` and the search page of the web interface answer without kind
  (or with `kind=all`) from knowledge, requests, pains, ideas, features,
  criteria, tasks, file descriptions, documents and messages. Sessions are
  searched on request: `kind=sessions`, `kind:session` or `is:session` in the
  line, `context_search action=sessions`, or the Sessions tab. The page of all
  kinds ends in a plain link "Search in sessions too" that asks nothing and
  shows no number. The session search was the slowest part of every search and
  filled the answer with raw history; run `ctx install` again so the rules in
  `CLAUDE.md` and `AGENTS.md` say so.
- Several words are joined with AND first. The word searches over sessions,
  knowledge, requests, file descriptions and documents asked the index for any
  of the words, so every further word widened the set of hits and made the
  search slower. They now ask for all words and add the hits of the OR search,
  without duplicates, only when AND returned fewer than a page. On 310,000
  chunks the session word search for two common words took 272 ms and now takes
  142 ms, for a common and a middling word 179 ms and now 8.5 ms; one word, or
  words that are rare together, cost the same.
- The prompt hook searches the sessions for its hint ("X also came up in session
  #n") only when the prompt asks about earlier work: a time behind us ("damals",
  "last week"), "did we", "wie hatten wir", "schon besprochen", or a question
  about a thing ("was ist mit X"). Any other prompt does not read the sessions
  for it; a request that names the word is still pointed at ("also came up in
  REQ-n"), because that costs little. On an archive of 100,000 chunks a prompt
  with one rare word and no such question takes 3.4 ms of server time with
  106 KB allocated, where the session lookup took 6.4 ms and 2.4 MB.
- Searches wait for a place of their own, one less than there are read
  connections, so a hook always finds a connection free. With three connections
  and 12 searchers the read of a hook took 26 ms, or 3.4 s when the searches
  went through sessions, and now takes 0.6 ms in both cases (0.46 ms idle,
  310,000 chunks). The API (`/api/search`), the web search and the search of the
  Sessions page share the places. An API search that gets none within two
  seconds answers `search_busy` (503) with `Retry-After`. A read repeats such an
  answer, like a 502, 503 or 504, up to the number of repetitions the client is
  set to (the MCP server sets two), pausing at least as long as `Retry-After`
  says, at most three seconds; a write and the prompt hook never repeat.
- A search of one area (`kind=sessions`) ends with its request: when the caller
  hangs up, the query stops and frees its place and its connection.
- The start-up briefing no longer hands out machine and global knowledge that
  has no tie to the project of the session (PAIN-74). A tie is computed, not
  maintained: the entry was written in a session of the project, a session of
  the project is evidence for it, or a person flagged it as holding everywhere
  (`knowledge_project_affinity`, `knowledge.everywhere`, filled by triggers and
  built from the stock on the first start). Project knowledge now stands first,
  the quarter of the budget reserved for broad knowledge holds only entries with
  a tie, and the closing line counts what was left out. A word in a prompt still
  delivers it and the search finds it. A search in a project returns at most a
  quarter of its hits (5 of 20) from machine and global knowledge while there
  are enough project hits, also with qualifiers; across projects
  (`all_projects`) the search is unchanged. Binding instructions are not
  affected. After the rollout run `ctx knowledge triage` and flag machine and
  safety rules with `ctx knowledge everywhere <id>` (see the deploy guide).

### Fixed

- Gardener and workflow pages, findings of the walkthrough of 2026-12-13
  (REQ-837): the gardener switches in the organization settings are one short
  line each, the weekday only shows for a weekly schedule, the editor names the
  inputs and blocks of the review and the chronicle instead of showing their
  raw names (a test keeps every catalogue entry named in German and English),
  and on a phone the run list comes before the template and the button for a
  new workflow.
- Browser sign-ins survive a server restart (REQ-845). Sessions are kept in the
  database under a hash of the cookie value and end at their expiry, on
  sign-out, when an account's sessions or token are revoked, or when the account
  is disabled. Sessions from one-time login links keep their restrictions and
  fixed lifetime. New `web_sessions` table (additive); the upgrade itself signs
  everyone out once.
- The inbox names the right sender and keeps the whole question (REQ-689). A
  question from one person to another shows the person's name instead of
  "Someone", in the row and in "Reply sent to …". The answer to a question that
  has a thread is a post in that thread, and "Answered" leads to it (a thread
  started after the answer leads to the reply in the room, and does not say "No
  replies yet"). A name typed out after the handle ("@Mara Keller") is said once
  and the addressee does not stand in the title; a long question keeps its first
  word, "z. B." does not end a sentence, and the whole text unfolds under
  "Full text". A proposal that answers a question takes it out of "Waiting for
  you" and the numbers of the tabs follow the list. The preview drops the marks of
  note boxes, quotes and task lists, and the tick says "Done" or "Read".
- A `claude -p` run is bound to its session, quick fixes of the usability run 3
  (REQ-690). `start_work` knows the session of its Claude Code process by the
  harness id and registers it on the server when the collector has not uploaded
  it yet (it sweeps every 30 seconds, an agent calls `start_work` in its first
  seconds); the collector then fills the same row. Without a harness id the work
  goes to the newest session of the machine and the answer says so, otherwise
  the failure says what to do. Setting a criterion twice with the same evidence
  is a repetition, and the MCP tool repeats it after a timeout and checks the
  state. The collector repeats an upload that timed out and writes a report that
  `ctx status` shows. The ghosttree view of a session shows the closing answer of
  the agent. Menus work by keyboard (arrows, Home, End), a label picked is set
  at once and the page says whether it worked. Descriptions in the code tree
  lose the "Synopsis:" and "Context:" labels and are shortened at a word. The
  theme is a choice of light, dark and system, "New …" is in the header on a
  phone, an organization's header does not carry a repository of another page,
  and the toast floats under the tabs.

- Agent tools without detours, readable sessions, answers where the question
  was asked (REQ-688). `human_task` needs no request any more: without one it
  hangs on the session's request, else on a standing "Agent tasks" request per
  project and person, and its recipient is the person `@named` in the text, else
  the human the session belongs to. A question from an agent that names nobody
  goes to the person it works for, and nobody ever addresses themselves. The
  "To" menu of a room lists the people of the project before the agents, and an
  `@name` in the words is a recipient for "Send as an ask". The quick answer to a
  mention in a comment is a comment on the same object, and a resolved thread
  says who resolved it. In the workshop, Decide answers at the decision (also
  without a reason, in the page's language), a decided question says "Decided
  by" the person, and a closed question explains why it takes no vote. The
  ghosttree view of a session shows the tool calls of the run by kind and, for a
  run without anything, leads to the raw history; the title is the first typed
  request (not a skill's text or an "Ok"; sessions stored before keep theirs),
  and sharing asks before more people may read.

- Invitations are honest and complete, and the right organization is active
  (REQ-683). An invitation with an address sends a mail with the link (guest
  links too); without an address, without mail on the server, or when sending
  fails, the page says that no mail went out and that the link has to be passed
  on. After inviting you stay at the members, every open invitation stays in the
  list with link, role, expiry and whether a mail went out, and an accepted one
  names the person who joined with their role. A guest lands in the shared
  project after joining, the organization page names the guest membership, and
  empty states show a guest no agent command. After signing in or joining, an
  organization you made or joined is active instead of the empty standard
  organization; the welcome card names it and lists only the steps still to do,
  and the account menu names your role in the active organization.
- One project per repository, and a missing right is said instead of hidden
  (REQ-675). The project form (Organization, Projects) takes the address of a
  repository in any form git knows (`https://…`, `git@host:owner/repo.git`,
  `github.com/owner/repo`) as well as a plain name. The normalized address is the
  identity of the project, so an agent in a clone of that repository works in
  exactly that project and no second one appears; the usual ownership check of
  `ctx project claim` still applies, and a refusal now comes as a sentence. A
  project without a remote has a repository page (`/ui/-/{org}/{name}`) with an
  empty state, a project shared with the organization opens its room for every
  member (the room exists before the first message), and the role choice of a
  member who only has the default role reads "Default (Member)" instead of
  showing Owner. A member of the organization who has no role in a project gets a
  403 page that names the project, the reason and whom to ask; for anyone else the
  project still looks like one that does not exist. Writing in such a room shows
  that sentence instead of "Failed (HTTP 404)". After moving an issue the page
  says where it went, and the old address and `/ui/r/{n}` lead there;
  `/ui/requests/new` opens the form of the current repository. Lists tell two
  projects with the same name apart by their owner.

- Agents, sessions and machines show what really runs (REQ-678). An agent
  whose turn ended no longer reads "Working": it reads "Waiting for reply"
  (the Stop hook), and a run that said goodbye reads "Ended" and moves to the
  inactive agents (new SessionEnd hook; run `ctx install` again, and
  `claude --resume` brings the session back). The machine named by
  `ctx login --machine` is the one the profile, the devices, the agents and
  the sessions show, each as a link to `/ui/m/<name>`, which offers "Share with
  org"; an organization's Machines tab points at the own machines it could
  get, and a device's requests keep the machine's "last seen" current.
  Empty lists of agents and sessions say what is missing (no agent working; a
  connected machine whose transcripts have not arrived, which come in through
  `ctx watch`) instead of asking to connect an agent that is connected.
- Writing never loses what was typed (REQ-685). A picture added with the button,
  with Ctrl+V or by dropping goes up in the background and shows in the row of
  pictures; the page is not loaded again, so a comment that was begun stays in its
  field. "Report anyway" on a task sends the note that was typed along with the
  report. An agent run that is over, or whose turn is finished, no longer reads
  "working on this right now" or "Live", and an issue that is done never does.
  A device that talks reads "used a minute ago" instead of ten, the number on an
  organization's Machines tab is the number of rows under it, and the inactive
  agents are open when nobody works. An agent that reopened a requirement or
  wrote the text of an idea is named as its owner's agent in the history, not as
  the person.
- The two hook routes are faster (PAIN-76). On a test database of the size of a
  production one (4,500 entries, 3 million chunks, `cmd/hookbench`) the
  briefing at session start takes 25 ms instead of 150 ms (p50), 28 ms instead
  of 180 to 400 ms (p95), and a prompt uses a quarter less processor time.
  Counting the use of an entry rewrote its full-text row (the trigger ran on
  every update of the table), so every briefing held the writer for tens of
  milliseconds and the next write waited behind it; the trigger now runs only
  when the title or the body change and replaces itself once on start. The
  briefing no longer waits for the writer to record what it delivered (the
  queue stays first in, first out, so a following prompt still finds the
  entries taken). The language gate keeps its sample and its verdicts per
  account for a short while, the rights check reads the authors of all entries
  in one query instead of one per entry, the fixed queries of the gate are
  prepared once, and the hint that looks for a word in the sessions gives up
  after 100 ms and leaves the hint out.
- `request action=start_work` finds the own session in a project crowded with
  newer sessions of other agents (an orchestrator with workers in worktrees):
  it looks through 200 sessions instead of 20.
- Uploading a session a second time failed with a UNIQUE violation as soon as a
  machine or global entry was tied to its project (the triggers of the project
  tie used `INSERT OR IGNORE`, which the `ON CONFLICT DO UPDATE` of the session
  upsert overrules). The triggers now use `ON CONFLICT DO NOTHING`, fire on a
  session only when its project changes, and cost about 45 µs instead of 2.6 ms
  per session write on an archive of 20,000 sessions.
- `ctx coord peers`, `inbox` and `rooms` only read: in a repository whose
  remote the server does not know as a project they no longer join its room
  (which bound the `cli:<machine>` identity to that room and made every other
  repository ask for `--agent-name`) and say that there is nothing to read yet.
  A project still starts only with real work in it or with `ctx project claim`.
- A document that names the command `pw` in Markdown code (as in "run
  `pw export`, then `pw deploy`") is no longer refused as a labeled secret: a
  value behind a bare label (`pw` or `Passwort ist` followed by a blank) ends at
  the closing backtick when the label stands in an open code span. Outside of
  code nothing is cut, and `pw: ...`, `password=...`, `Passwort Hx7!kQ2pz` and a
  password with a backtick or `&&` in it stay findings. The refusal now names
  line, column and the label as written (`line 4, column 3, after the label
  "pw"`), never the value.

- `ctx watch` no longer syncs the journals that Claude Code's Workflow tool
  writes under `subagents/workflows/<run>/journal.jsonl`. They are not
  transcripts and carry no session id, so every journal registered as session
  `journal`, the server refused it with `409 session_id_collision`, and the
  collector retried each one on every sweep. A registration refused with 409
  now also waits for the registration backoff instead of being retried every
  30 seconds.

- A search over several areas whose sessions, knowledge or requests run out of
  time (8 s each, 24 s in all) names that area as missing and answers with the
  others. Until now only the sessions had a budget, and the vector ranking of
  sessions and the read of the sessions a reader may open ran past it. The
  default search no longer asks the sessions at all, so this shows only for a
  line that names several kinds.
- A tool call during a restart of the server no longer returns the HTML error
  page of the proxy in front of it. The message is one line, a read is tried
  twice more first (`ctx mcp` only; a write is never repeated), and a failed
  write says that it is not known whether it arrived.
- Searching sessions by meaning no longer takes 40 s or more for a reader who
  may read only part of the transcripts. SQLite looked every embedding up once
  per readable session; it now looks it up once (0.1 s with a thousand readable
  sessions).
- `ctx db slim-sessions` no longer ends when the server holds the write lock
  longer than its busy timeout: the step waits (5 s up to 2 min) and is tried
  again, and its counts are taken only once.
- `context_search` without `kind` and `ctx search` no longer lose every hit
  when one area fails. The areas run at the same time, each with a time
  budget of its own (on the server, sessions get 8 seconds when other areas
  are asked too); a failed area is named in one line (`sessions: timed out`)
  and the hits of the others are returned. Asked for one area alone, its
  failure is still the answer.
- The hint line on a prompt no longer fires on everyday words such as
  "wohin" or "hattest". Common German and English words never count as
  codenames, and a word that more than three of the reader's sessions or the
  project's requests use gets no hint either.

- The server starts without reading every transcript line: the check for
  lines an older binary wrote without search index compares the two highest
  line numbers instead of scanning all lines since the last index run. Once
  per start, two minutes after the index backfill, a throttled background
  pass compares the line keys with the index keys (no transcript text is read)
  and indexes any line it finds missing (`session_index_gaps` in the log).
- The repository list of an organization called projects shared with the
  organization "Knowledge public" and the others "Knowledge private". Nothing
  there is public: the labels now read "Shared with the org" and "Restricted",
  and the filter is called "Visibility".
- The knowledge, review, context and sessions pages of a repository showed
  guests and members without admin rights all projects instead of that
  repository (including machine entries of other people in log mode).
- Pains, ideas, tasks and comments written through MCP now carry their
  session: the server takes the session the client names in its header when the
  body has no numeric id. Before, a pain never had a session.
- Runbooks triggered by a command reach Claude Code: the pre-tool-use hook's
  matcher now includes `Bash` (it covered Read, Edit, Write and NotebookEdit
  only, so command triggers never fired). `ctx install claude` updates the
  existing hook.

- `ctx update` on the stable channel finds the release archives, which
  goreleaser names `ghosttree_<version>_<os>_<arch>.tar.gz`; it looked for
  `ctx_…` and found nothing. It restarts the collector service only when the
  service runs the binary that was just updated.
- The collector service restarts after any exit (`Restart=always`, launchd
  `KeepAlive`). `ctx watch` exits cleanly on SIGTERM, so a collector stopped by
  anything other than the service manager stayed off and sessions stopped
  reaching the server. `ctx install` replaces the older unit.

- Joining from a fresh machine: the collector service is always set up,
  `ctx doctor` skips harnesses that are not installed, and a machine name that
  another account uses no longer blocks the join. Pairing pages no longer
  navigate away from the code, and one-time-code sign-in no longer ends in a 403.
- Guests no longer learn that hidden sessions exist, no longer get the member
  list of a project room, and cannot count hidden events through ids or
  cursors; organization membership alone no longer lists project names;
  snapshots honour project access.
- Coordination: agents can open question, approval, blocker and handoff waits;
  a lifted pause is announced to the session; rejected registrations of
  `ctx coord` are shown; the `@agents` brake cannot be bypassed.
- Idempotency keys of requests are per project and author.
- "In short" and the gardener no longer fail when the model's thinking used up
  the output limit; cache tokens are counted; `ctx cost` works on a database
  without distilled sessions.
- The collector never uploads to session 0 when the server withholds the
  number.
- The web interface: the project selector is readable and works everywhere,
  administration pages are no longer hidden by ad blockers, and the home page
  no longer hides the largest queue.
- `ctx garden check-knowledge --no-mcp` leaves out only the ghosttree tools.

### Security

- The GitHub link of a profile asks GitHub without a scope, and the access token of
  the person is revoked at GitHub (`DELETE /applications/{client_id}/token`) as soon
  as the callback has read who they are, also in the organization flow. A link
  carries `verified` (only the proof of the link flow sets it, never `ctx account
  link-github`); the number is unique across accounts, and a link that is not
  verified signs nobody in. A state of the organization flow is not accepted by the
  link flow and the other way round.
- Every API request body is limited to 1 MiB (413 `body_too_large`); only the
  routes that carry transcripts, documents, attachments, snapshots and idea texts
  take more, from one table (`internal/server/bodylimit.go`). List parameters
  `limit` stop at 1000, a search counts at most 20 words, free text has a length
  limit (titles 1,000 characters, notes 8,000, bodies 1 MiB), and a server error
  answers with a fixed message and the request id instead of the database text.
- One account cannot fill the writer queue for the others: writes per account are
  limited (429 with `Retry-After`; far above what hooks, collector and gardener
  write), coordination messages to 300 in five minutes, and a search place is not
  held by one account while another waits. The time of a coordination message is
  always the server's.
- Ghost descriptions, runbooks, labels, workflow texts, idea corrections and
  document messages go through the same secret check as every other text; the
  checks know more token formats (Google, Stripe, GitLab, npm, PyPI, Hugging Face,
  SendGrid, DigitalOcean, Telegram, Azure) and passwords with a slash in URLs. New
  tokens start with `gtk_` so that they can be found; earlier tokens keep working.
- Database backups are created 0600 (and `ctx db backup` makes its directory 0700),
  `ctx migrate` no longer follows symbolic links into its backup, provider clients
  do not follow redirects (the key header cannot leave), and a replayed GitHub
  webhook is answered but not run again.
- Token issue and revoke are recorded (`token_events`), and the organization and
  machine histories are append-only.
- Writing in a project room needs the role member (`room.post`), for the browser,
  the API and every agent alike. A guest reads the room; agents that joined as a
  guest's agent earlier stay members and can no longer write.
- What an agent decides alone (no person voted) is stored as a draft (`staged`),
  not as trusted knowledge, until a person confirms it.
- Each organization decides whether the server's language model reads its texts
  (short explanations, session analysis, search vectors): the organization
  settings page has the switch, on for organizations that exist now and for those
  of the instance owner, off for every organization someone else creates later.

- A web session that started from a one-time link (an owner's link for a member,
  `ctx web`) does everyday work only for twelve hours; roles, access, invitations,
  tokens, devices, AI keys, workflows and the like need a sign-in with a proof. Every
  changing web route is assigned, and a test fails for one that is not.
- A device login needs the code typed from the terminal (no link fills it in), the
  machine name is plain, and device and legacy tokens stop working after 90 days
  without use (counted from the day this version first starts).
- Lockouts of passwords, mail requests and device approval bind to address and
  source or only slow down, so a stranger cannot lock an owner out; the sign-in mail
  is made in the background; invitation mails are limited per account, organization
  and address, and carry one plain line of the sender's text.
- `/metrics` answers the machine itself and the holder of `GHOSTTREE_METRICS_TOKEN`
  (a scraper on another host sets it, see deploy/README.md), everyone else gets 404.
- Every web answer carries HSTS over https, a permissions policy and an opener
  policy; the CSP names `form-action`; the session cookie is `__Host-gt_session`
  where it is Secure; a Markdown link whose text names another site shows the real
  host; markup with placeholders takes only safe parts; image attachments are
  limited to 16 million pixels.
- Go 1.26.11 (GO-2026-6859 in `net/http`, after GO-2026-6809 in `crypto/x509`
  fixed by 1.26.10); released binaries use the fixed standard library.
- Pull request links only with a host boundary and a fixed path for coordination
  forwarding (CodeQL findings).
- The Claude channel neutralizes `<channel` inside message text, bounds `send`
  and treats plain messages as requests, never as directives.
- Observed activity is bound to the account that reported it; access to the
  coordination event stream no longer exposes the global event sequence.
- Join sessions are hardened after review: invitation pages answer every invalid
  code with the same 404 and are rate limited per client address.
- The benchmark harness `bench/agent-compare` no longer starts agents with
  `--dangerously-skip-permissions` on the host. Every agent session runs in a
  sandbox without a network (container by default, bubblewrap as an alternative)
  with a throwaway home directory. The model is reachable only through a proxy
  on a Unix socket that holds the API key; the agent gets a run token. The
  harness writes an isolation report before and after each session and refuses
  to start an agent when it does not pass.
- Free text is checked for secrets when it is written, with the check that
  documents already had (PAIN-17): knowledge, requests with their criteria,
  evidence and reasons, pains, ideas with texts, concepts and decisions,
  comments, messages, threads, features, work packages and human tasks.
  A text with a password, key or token behind a label is refused with 422
  `secret_detected`, naming the field, line, column and label, never the value,
  and saying what to do; nothing is stored. Editing an old entry does not
  re-check a part it leaves as it was. A part of a value in angle brackets
  (`ap2-<id>`) counts as a placeholder.
- Dependency updates: MCP Go SDK 1.8.0, `modernc.org/sqlite` 1.60, `golang.org/x/sys`,
  GoReleaser action and CodeQL action.
- `ctx update` checks the minisign signature of `checksums.txt` with the release
  key built into ctx (and the tag in the signed comment), then the archive's
  checksum, instead of asking a `cosign` program from the PATH; nothing is
  replaced when a check fails. The dev channel installs the build of a server
  only if the release key signed it; a build without that signature needs
  `ctx update --trust-server`, and the output says that only the server vouches
  for it. A server serves `checksums.txt.minisig` next to its checksums.
- `install.sh` refuses a release older than the ctx that is installed unless
  `--allow-downgrade` is given; the version compared is the signed one. The
  install script a server serves says that it trusts that server alone and no
  longer has the `GHOSTTREE_ALLOW_HTTP` switch: plain http is for this machine only,
  also without a way past it through user information in the address.
- The join command and the install script take the address from
  `GHOSTTREE_PUBLIC_URL`, or else only a plain hostname with an optional port
  from the request; any other `Host` gives no command.
- The release workflow creates the release as a draft, checks the uploaded files
  and publishes afterwards. The signing key has a password (`MINISIGN_PASSWORD`
  in the environment `release`, which needs reviewers), and `SECURITY.md` carries
  the release key as a second place to compare it with.
- The client no longer follows a link in a repository when it writes `.ghosttree/`:
  a checkout that brings `.ghosttree` or a level below it as a symbolic link
  makes the mirror and the tree stop with a message, and nothing is written or
  removed outside the checkout. Path parts a server sends (type, state) cannot
  leave the mirror. The mirror is private to the user (directories `0700`, files
  `0600`, older ones are tightened at the next write), also the document
  worktrees `.ghosttree/edit` and `.ghosttree/workflows`.
- Prompts and shell commands go to the server with secrets blacked out, as the
  collector already did, and the prompt of the relevance hook travels in the body
  of a `POST /api/context/relevant` instead of the address (older servers still
  get the `GET` form). The client reads at most 64 MB of an answer, refuses a
  token over plain `http` to another machine (`GHOSTTREE_ALLOW_HTTP=1` allows it
  where the network is encrypted otherwise) and a redirect from https to http.
- Server text printed by `ctx` commands passes a filter that removes control
  characters except line breaks and tabs, so it cannot steer the terminal.
- `ctx run --run` shows the argument lists and asks for `yes` at a terminal;
  without a terminal it needs `--yes`. It applies the rules of a runbook again to
  what the server sent.
- `idea_attach`, `pain_attach` and `request_attach` read a file by path only
  when it is an image (extension, content, not in a hidden folder of the home
  directory); `ctx ... attach` sends a file only when its content is an image.
- Git calls of the client run with `core.fsmonitor`, `core.hooksPath` and
  `diff.external` switched off, whatever `.git/config` says.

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
