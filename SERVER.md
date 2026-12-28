# Macron Agent — server guide

Installation, service management, dependencies, backups and recovery.

## Installation scope

On Linux or macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/Metixpro/Macron-Agent/main/install.sh | bash
```

The installer asks for the scope before changing files and shows its plan.
Run it as the account that should own the agent. Selecting user scope as root
installs for the root account; it does not switch to another user automatically.

| Scope | Program | Private data | System packages |
|---|---|---|---|
| User | `~/.local/bin/macron` | `~/.macron` | No sudo or package-manager calls |
| System/root | `/usr/local/bin/macron` | `/var/lib/macron` | Supported helpers via apt/dnf |

Python tools are installed by default into the private `venv`. If Python 3.12+
or venv support is missing, the installer provisions a private uv runtime and
Python. Neither needs root. Missing optional native executables are reported in
user scope; FFmpeg and browser system libraries may still need host provisioning.
The program adds its private `venv/bin` to PATH at startup, including in services.
`--browser` downloads a private Chromium; `--browser-agent` also creates a separate
autonomous-browser environment. `--no-tools` skips Python and system packages.

For unattended user installation:

```sh
bash install.sh --scope user --yes --no-setup
macron setup --yes --api-url URL --model NAME     # the model (the key: macron config set MACRON_API_KEY …)
macron telegram setup --yes --token TOKEN --owner ID
```

`--prefix` selects the binary directory, `--home` selects private data,
`--no-service` keeps the Telegram bot from being started in the background. An installation receipt
remembers the scope and home, so later CLI calls and updates use the same paths.

## Build and install from source

Git, Make and Go 1.26+ are required for building, not for release installation:

```sh
make build
./install.sh --scope user --binary ./bin/macron --no-setup
# Or build and install directly from the checkout:
./install.sh --scope user --source-dir "$PWD" --no-setup
```

## Complete removal

```sh
macron uninstall --dry-run
macron uninstall
```

Uninstall shows the paths and asks for confirmation. It stops matching services
and running copies before deleting their unit files, program and backup binaries,
installation receipts, installer-owned PATH entries, and the entire private home.
That includes secrets, conversations, workspaces, profiles and private runtimes.
Run as the installation owner; system installations require root. A failed service
or process stop aborts removal before data is erased.

Use `macron uninstall --keep-data` to retain private data, or `--yes` for unattended
removal. `install.sh --uninstall` delegates to the same command. Shared system
packages and files outside the installation home are not removed. Back up wanted
files first; the default removal cannot be undone.

## Run tasks from SSH or cron, without Telegram

Set `MACRON_API_URL`, `MACRON_MODEL`, and, for authenticated providers,
`MACRON_API_KEY` in the environment or private `config.env`. Exported environment
settings take precedence over the file.
For example, with an already-running Ollama and a downloaded tool-capable model:

```sh
export MACRON_API_URL=http://127.0.0.1:11434/v1
export MACRON_MODEL=qwen3:8b
macron exec --timeout 5m --max-steps 20 'Create a Python script that checks disk usage and test it'
```

For specialized jobs, reduce the advertised tool schemas explicitly:

```sh
macron exec --tools bash_execute,read_file,write_file,apply_patch,search_code,shell_jobs 'Inspect and test this project'
```

Unknown tool names return exit status 2. This controls the model's tool surface;
shell access still carries the account's privileges and is not a sandbox.

The default CLI now starts with six general shell/file tools and a compact
on-demand catalog. `tool_search` loads the requested tools on demand; `more_tools` exposes the remaining allowed schemas when needed;
`--all-tools` restores immediate broad advertisement. Explicit `--tools` keeps
its exact selection. Tool discovery preserves the system prefix; adding schemas
can still change provider cache behavior. Existing SOUL.md files are preserved;
the shorter default personality applies to newly created homes.

Run `macron doctor --tools-only` to check executable and Python dependencies
without Telegram or model credentials. `install.sh --browser` downloads Chromium;
`--browser-agent` also installs the optional autonomous runtime in a separate venv.

The command uses the shared agent/tool engine and reads SOUL.md, USER.md,
MEMORY.md and skills. Each invocation uses an independent `workspaces/exec-*`
directory (printed on stderr). The answer goes to stdout. Exit status is 0 for a
completed engine result, 1 for an error, deadline or partial result, and 2 for
invalid arguments. Completion does not independently prove every model claim.
Ctrl-C/SIGTERM cancels the task. Session shell jobs are stopped at command exit;
this command is intended for bounded tasks. Use the existing bot/background-job
workflow for ongoing jobs.

Current boundaries: `exec` is one-shot, does not persist a conversation archive,
does not load the Telegram provider database/failover or Telegram-specific
memory/scheduling/plugin tools. Its shared built-in tools include real filesystem
and command execution with the current user's privileges. The working directory
is an organizational boundary, not a sandbox. It does not require a bot token.
Fully local inference requires a local model server; cloud endpoints still send
requests to that provider. Web/media tools require their respective networks.

## Telegram service

```sh
macron telegram            # connect the bot, or show its state and actions
macron telegram status
macron telegram restart
macron telegram logs -f
macron doctor
```

`macron telegram` checks the token with Telegram, finds your id from a message
you send the bot, saves both in `config.env`, makes a trial run
(`macron telegram run --check`; use `--check-online` to verify its API connection) and keeps the bot running: as a systemd unit
(`ExecStart=… telegram run`) or a launchd agent, or, where systemd is not running
(containers, WSL without systemd), as a background process recorded in
`telegram.pid` with its log in `macron.log`; that one is started again after a
reboot with `macron telegram start`. `macron service install` still writes the
unit directly. `macron telegram run` runs the bot in the foreground. A bare
`macron` opens the terminal interface when it has a terminal; without one (an
older unit file) it still runs the bot.

Use a dedicated ordinary account. Service files now preserve spaces, literal
percent/dollar characters and XML characters in paths, and use UMask=0077 for new
files. This does not restrict the account's host access. Do not install arbitrary
plugins or expose an unauthenticated agent to the Internet.

## Backups and restoration

```sh
macron backup /private/backups/macron.tar.gz
macron backup --all /private/backups/macron-with-workspaces.tar.gz
```

A backup inside MACRON_HOME excludes itself. Only the actual live DB and its
SQLite journal files are replaced with the consistent snapshot; similarly named
user files are kept. Missing or unreadable input is a failure, not a successful
empty/incomplete backup. Existing destination files are never overwritten.
Archives contain credentials and must remain private. Stop the agent before
restoring into the home directory using the restore command printed by backup.

## Validate

```sh
make check
# For optional Python integration tests in a development shell:
PATH="$HOME/.macron/venv/bin:$PATH" make check
# Static analysis, known vulnerabilities and every test under the race detector (CI runs this too):
make audit
```

`make test` also checks interactive scope selection, isolated user/system install
paths, Python bootstrap, failure recovery and PATH quoting. Separate lifecycle
tests install a real binary into temporary directories and verify dry-run,
confirmation, full removal and data-preserving removal.
The local execution test uses a mock HTTP model, performs a real file write, and
verifies the result returns to the model. It does not measure model intelligence.

## New in 1.2.0: settings at a glance

UPPER_CASE keys live in `config.env`; lower_case keys are the agent's own settings in its database (the panel changes them; `macron config get|set|unset KEY` too). Restart after a change: `macron service restart`.

| Key | Default | What it does |
|---|---|---|
| `auto_continue` | `0` | `0`: a job's budget grows for as long as it makes progress; `N`: at most N extensions; `-1`: a fixed budget (🦾 → ⏩) |
| `idle_timeout` | `15` | minutes with nothing happening (no model reply, no tool progress) before a job stops |
| `approvals.mode` | `smart` | the command gate: `smart` (guardian model, then you), `manual` (always ask), `off` (only the hardline floor) — 🦾 → 🛡 |
| `approvals.denial_breaker_threshold` | `3` | refusals in a row that stop a job (`0` never) |
| `approvals.deny` | — | globs that never run, one per line or a JSON list, e.g. `git push --force*` |
| `approvals.smart_policy` | — | your words for the guardian, e.g. «approve docker compose restarts in ~/deploys» |
| `approvals.checkpoints` | `false` | keep a tar of what a destructive `rm` deletes, in `~/.macron/checkpoints` |
| `MACRON_YOLO` | — | `1` turns the gate off from start (read once; the floor still holds). `/yolo` does it for 30 minutes |
| `learn_auto_adopt` | `true` | a lesson goes into its skill at once (`/learn undo ID` takes it back exactly) |
| `learn_review_interval` | `25` | jobs between two background reviews of the lessons (`0` never) |
| `moa.presets` | — | multi-model presets (JSON list; 🦾 → ⚖️ builds them); `/moa TASK` runs one request through the default one |
| `moa.privacy_filter` | — | `display` or `full`: hide emails and phone numbers in the advisors' text |
| `triage` | `off` | `local` or `model`: decide what a request needs before the model works (🤖 → 🧭 → 🧭 triage) |
| `update_notice` | `true` | tell the owners once per new release (`/update` installs it) |
| `premium_emoji` | `false` | premium emoji (then managed from 🦾 → 🖥) |
| `MACRON_PROFILE` | — | another agent on the same machine: home `~/.macron/profiles/NAME`, service `macron-NAME` |
| `MACRON_WEBHOOK_ADDR` | — | e.g. `:8787`: signed events on `POST /hook/NAME` become background tasks (`/dashboard` shows the secret) |
| `MACRON_DASHBOARD_ADDR` | — | e.g. `127.0.0.1:8788`: a read-only status page (loopback only; `/dashboard` gives the link) |

Commands: `/settings` (the panel), `/update`, `/moa`, `/learn undo ID`, `/approve`, `/yolo [off]`, `/board`, `/search WORDS`, `/dashboard`.

### 1.2.1 presentation cleanup

Progress uses the classic code block. Appearance selection, the private-view
selector and the attached final work report are removed. `/mode` selects only
fast/deep responses. Private progress uses a live message with a Stop button underneath;
legacy display preferences are ignored. Internal continuation history is kept.

### 1.2.2: private Telegram and GitHub updates

The bot works only in its owners' private chats. Group/channel messages, guest
messages from groups, edits, reactions and callbacks are ignored. It leaves new
group invitations even from an owner; old group schedules are cancelled when due.
Group command menus and the Privacy-mode instructions are removed.

Speech recognition is removed, including its settings, automatic voice-message
transcription, tool and `whisper-stt` program. Audio files can still be saved,
converted and sent; their spoken content is not read. Text to speech remains
available. Music generation was subsequently removed in 1.3.0.

The owner can use `/update` or Settings → Update in Telegram. Updates install the
latest published GitHub **Release**, not unversioned commits on `main`. For a new
version: change `pkg/app/app.go`, commit and push, then push the matching `vX.Y.Z`
tag. The release workflow builds Linux/macOS amd64/arm64 archives and SHA256SUMS.
The Telegram button downloads the correct archive, checks its hash, runs a
preflight, keeps `macron.old` and restarts the service. Old update buttons cannot
downgrade the running version. A failed restart reports the installed state and
keeps the pending version report for a manual `macron service restart`.

### 1.2.3: asset downloads and CLI context

If a GitHub browser/CDN download URL is unavailable, the updater and installer
try the corresponding public GitHub asset API with `application/octet-stream`.
The SHA-256 and executable preflight checks still apply. Both archive and checksum
downloads were tested against the real v1.2.2 Release in isolated local directories;
no running bot or system service was replaced in this check.

The CLI keeps owner personality/rules and execution/safety instructions, while
loading skill descriptions and hidden tool guidance when needed. Skill discovery
and reading still work, and discovery keeps the system prefix stable. Repeated
model measurements are recorded separately from the 1.2.2 baseline.

### 1.2.4: live private messages and queued follow-ups

Private chat progress is an editable message with the classic code block and an
inline Stop keyboard underneath. It does not use Telegram drafts for ordinary
messages. New messages wait in FIFO order and start separate requests after the
active request finishes. Stopping the active request keeps the waiting tasks.
The queue accepts up to eight waiting messages; a full queue is reported explicitly.


### 1.2.8: native live cards and active-task corrections

Private progress uses native RichMessage blocks: heading, checklist, expandable
execution details with a code block, and an elapsed-time footer. Stop stays in
an inline keyboard below the message. Text answers replace the live card;
files and effects retain their separate delivery paths. Unsupported rich APIs
fall back to the classic HTML card. Premium emoji rejection retries without
custom emoji, and temporary server failures keep rich rendering enabled.

A new plain-text message during a model request cancels only that request and
continues the same task with the correction. During tool execution the guidance
waits for the tool boundary. Messages received during delegation, and attachments,
wait for a separate turn. `/queue TEXT` always requests a separate FIFO turn;
it accepts up to eight waiting tasks and Stop preserves them.

Settings exposes Premium emoji even while disabled: import a pack, add mappings,
preview, toggle, or delete. Reaction controls and their old mutation callbacks
have been retired.

Telegram API references: [InputRichMessage](https://core.telegram.org/bots/api#inputrichmessage),
[sendRichMessage](https://core.telegram.org/bots/api#sendrichmessage),
[editMessageText](https://core.telegram.org/bots/api#editmessagetext).
Persistent cards do not use the draft-only `thinking` block.


### 1.2.10: remove obsolete modules and synchronize command menus

The group administration, membership approval, group history and privacy-warning
modules and unused Telegram moderation wrappers have been removed along with
their unused settings, translated copy and obsolete tests. Existing database migrations remain so upgrading an old Snap
installation still removes its tables and secrets safely. The old group-message
expiry cleanup is retained solely for databases from previous versions.

All 35 supported private commands and aliases are registered from one bilingual
catalog. Owner, administrator and common menus follow handler access permissions;
unsupported group commands are excluded. Default, English and Persian scopes are
replaced on startup. Owner-menu registration errors now reach startup logging.
An AST-based test checks every private command handler against the owner menu.

The source distribution contains no Snap classifier or speech-recognition program.
See [Telegram commands](docs/telegram-commands.md).

### 1.3.0: private installation and complete removal

The installer presents user/system scope before changes, installs Python packages
privately without sudo in user scope, and provisions missing Python/venv support.
`macron uninstall` removes the owned installation and its data after confirmation.
Custom installation homes are retained across CLI calls, services and updates.

AI image generation, AI image editing and music generation are removed, including
their tools, admin panels, bundled skills and credentials. Upgrades remove retired
credential keys from the database and config.env, and retire unmodified old bundled
skills; user-edited skill files are preserved. Web image search, charts, document
processing, existing-audio video composition and text to speech remain available.

Telegram now has 24 canonical commands with no alternate spellings. Use `/language`,
`/settings`, `/new`, `/cookies`, `/reminders` and `/cancel`; choose fast/deep with
`/mode`. See [the current command list](docs/telegram-commands.md).

### 1.3.1: reply context and tool runtime fixes

Private replies use one context path for new requests and corrections during an
active task. The referenced bot message, rich blocks, selected quote and available
attachments reach the model. An explicit quote remains available when Telegram
omits the original body, and a short reply such as “ok” keeps its reference instead
of taking the context-free small-talk path. Explicit `/queue` messages retain the
same reference when their turn starts. Long references use bounded excerpts.

The built-in topic refusal list is removed from the application prompt. Owner
identity checks, secret handling, command approval settings and the boundary
between external content and owner requests remain in place. Model providers
can still enforce their own policies; changing the local prompt does not alter
the provider's behavior. Existing custom SOUL.md content is preserved.

Production binaries now register JPEG and PNG decoders explicitly. Previously,
image search could find and download valid images but fail to recognize them;
test-only imports masked the missing runtime registration. Edge text-to-speech
now combines system/custom trusted CAs with its package trust roots and honors
HTTP(S) proxy environment variables and NO_PROXY, keeping TLS verification on.

### 1.3.2: current requests, queued attachments and Android packages

The current user turn carries its own attachment names while conversation history
remains available. Completed jobs are background, and a fresh upload or a reply to
a different message does not implicitly resume an unrelated unfinished job. Bare
“continue” still resumes the latest unfinished job when no intervening task has moved the conversation on; a resume button or reply can explicitly target an older job. Unrelated turns do not receive old-job hints. Mentioning `continue` in a
new programming question does not.

While a task is running, an explicit new-task message queues a separate turn.
A reference to the most recently queued attachment, or
an explicit reply to a queued attachment, adds instructions to that file's queued
turn without changing FIFO order. Ordinary corrections still steer the active
request; `/queue` always starts a separate turn. Unclear text retains the existing
steering behavior; this is not a semantic guarantee for every possible phrasing.

Uploaded documents keep a per-message/file identity in a private `.incoming` index.
Same-named files no longer overwrite one another; replies and repeated processing
resolve to the original saved copy. A queued file keeps its original payload when
its explanatory text arrives later.

APK, AAB, APKS and XAPK files route to code analysis and can be listed or extracted
with the existing archive tool. Their manifest, DEX and assets can be inspected as
data; uploading a package does not install or run it on the server. Binary Android
XML and bytecode may require separate inspection tools for deeper analysis.

The software-update entry in Settings is labelled **Update** in English.

### 1.3.4: the owner is asked before a job touches the agent itself

The agent does whatever its owner asks on the server; none of this refuses. A page,
file or message it reads can also try to instruct it, so the command gate now asks
the owner first (one tap) when a job is about to act on the agent itself or carry a
file off the machine. With `approvals.mode off` or `/yolo` nothing is asked, as for
every other command; scheduled and background jobs have nobody to ask, so there
these are refused and reported.

- `config.env` and `secret.key`: reading, changing, copying or deleting them, from
  the shell, from `run_code` in any language, and from `read_file`, `write_file`
  and `edit_file` (also through a link).
- The `macron` program: `uninstall`, `service stop|restart|install`, `update`,
  `backup`, `exec`, and `config set|unset` (the gate's own settings stay on the
  floor, as before).
- Copying the whole home folder or the database; removing or moving the home folder;
  `find … -delete` and `mv` on system and home folders; `kill $(pgrep macron)`.
- `curl`/`wget` uploads of a file from outside the work folder, and a download piped
  into `python`, `node`, `perl` and the like.
- `write_file`, `edit_file` and `run_code` writing outside the work folder pass the
  gate like the shell command that would write the same file.

These questions are the owner's alone: the guardian model is not consulted for them.

The owner's prompt carries no rule that keeps anything from them. The answers kept
for other readers («جزئیات فنی پیش خودمون می‌مونه») and the check that withheld an
answer naming tools now apply only to guest answers shown in other chats; they no
longer reach the owner's casual messages, scheduled jobs or `macron exec`.

Settings and tool variables are named `MACRON_…` only. A `config.env` or service
environment that still uses the names from before the rename is read once and
rewritten with the new ones. Plugins receive `MACRON_PLUGIN`, `MACRON_TOOL` and
`MACRON_SESSION`; a script plugin's header is `# plugin:` or `# macron-plugin:`.

Also in this release:

- A model's streamed answer is no longer cut after three minutes; only a silent
  stream is (the provider's idle limit).
- A crash inside a scheduled job, a background task, a tool's parallel workers or a
  housekeeping loop is logged and reported as that job's failure instead of ending
  the whole agent; long-lived loops start again.
- `macron config set` refuses a value with a line break.
- The installer takes the Python lockfiles from the release archive it verified.
- Release builds use Go 1.26.10 (32 standard-library advisories fixed since 1.26.0).

The main branch no longer includes test files or explanatory source comments.
Build directives and module dependency annotations remain where required.

### 1.4.0: exact work records, cached history and Telegram widgets

Each reply now keeps an exact record of its work for the next request: the files
it changed, and every step with its outcome (a command's exit code and last output
line, what an edit replaced, what a download saved, a syntax warning). Look-ups are
grouped and a long job is shortened, never its file list. "Continue" and follow-up
requests build on this record instead of listing folders and reading files again to
find out what was done. An unfinished job points at its record instead of repeating
it; an in-job context summary carries the exact step record too.

Only the latest few replies keep their full steps; older ones keep their file list,
thinned three at a time so the cached part of the request stays the same between
turns. The long-term memory summary keeps a "Work so far" section with paths,
servers and what is left.

`bash_execute` returns a terminal transcript (`$ command`, output, `[stderr]`,
`[exit N · time]`) like `run_code`, instead of indented JSON: fewer tokens, and
failed commands are now marked as failed in the live card and the tool statistics.

With Anthropic, the end of the conversation history is a cache breakpoint, so a new
request reads the earlier conversation from the cache. Through OpenRouter or
TrustedRouter, Claude models get the same cache markers.

Telegram widgets (Bot API 10.4): the agent can put an interactive mini app inside
a message — a dashboard, a form, a calculator, a game, a live status panel — with
`send_widget`, and push new data into it with `update_widget`. A widget is one HTML
document with inline CSS and JavaScript (no network, at most 32 KB and 4 KB
compressed); `send_widget` measures it before sending. A widget's requests
(`TelegramWidget.request`) are answered by a handler script in the workspace
(`.py`, `.js`, `.sh`…) that runs on this server, so a tap needs no model call; it
can also update the widget's data by printing `{"answer", "chat_data",
"public_data"}`. Failures reach the widget as `{"error": …}` and are logged in
`.widgets/N.log`. Replying to a widget tells the agent which one it is and the
files it was made from. The built-in `telegram-widgets` skill teaches the format.
Widgets need a Telegram server with Bot API 10.4 (a local Bot API server must be
updated); in production they work in private chats, which is where Macron runs.


### 1.5.0: the terminal interface and `macron telegram`

`macron` with no arguments opens an interactive terminal interface in the current
folder: streamed Markdown answers, each tool step as it happens (a command with its
last output lines and exit status, a file written with its first lines, an edit as a
diff), the plan as a checklist, sub-agents with their progress, and an approval
prompt for flagged commands (once, for this session, always, or no — which also
stops the turn). Esc interrupts; messages typed while it works are handed to it at
its next step. Slash commands: `/model` (a filterable list from the provider),
`/approvals`, `/yolo`, `/new`, `/clear`, `/compact`, `/status`, `/init` (writes
`MACRON.md`), `/telegram` (runs the Telegram setup in place) and `/exit`.

The folder is the workspace: tools use relative paths from it, and its `MACRON.md`,
`AGENTS.md` or `CLAUDE.md` is read every turn. Each folder has its own
conversation, kept in the database with the same exact work records as Telegram,
so running `macron` there again continues the work without re-reading files. The
agent's scratch folders (`.agents/`, `.jobs/`, `.run/`…) are added to the
repository's `.git/info/exclude`. The first run asks for a model when none is set.

`macron telegram` connects the bot step by step and keeps it running (see
"Telegram service"). `macron setup` now sets up the model and the time zone and
only offers Telegram; the installer does the same, and starts the bot only when a
token is configured. Systemd units and launchd agents run `macron telegram run`.

### 1.6.0: approval gates for every action, a sandbox, and new tools

Built on PR #1 by ArtixPortal, reviewed and reworked: what was kept was fixed until
it works and is honest, and what was only a sketch was left out.

Approvals now cover more than shell commands. Reading private keys and
credentials (`~/.ssh`, cloud and tool credentials, `/etc/shadow`, process
environments), reaching cloud metadata services and destroying git history
(force push, `reset --hard`, `clean -f`, history rewrites) are flagged. Browser
actions that act on a site (sending a form, pressing a buy, send or delete button,
uploading, page scripts) are asked first, as are plugin and MCP tools that are not
read-only, `send_file` for a file outside the workspace, the Python kernel, the
deploy tool and every tool that sends something out (email, messengers, cloud
uploads, task boards, GitHub writes, OpenAPI calls other than GET). `macron exec`
uses the same gate and settings: it asks in a terminal and refuses flagged steps
when nobody can answer (cron, pipes) unless `--yolo` or `MACRON_YOLO=1`.

`MACRON_SANDBOX=bwrap` runs commands in a bubblewrap container: the system is
read-only, private keys and the agent's own settings, key and database are hidden,
other sessions' workspaces are invisible, and only the workspace (with the terminal
interface, the project folder) and build caches (`~/.cache`, `~/go`, `~/.npm`,
`~/.cargo`…) are writable. `MACRON_SANDBOX_NO_NET=1` also cuts the network.

A question the agent asks with a poll now survives a restart (kept in the
database for the poll's lifetime). Before saying it is done after changing code,
the agent checks it once (tests, a build, or a run without side effects) when
nothing has run since the change.

New tools, each loaded only when a message asks for it:
- `tsetmc_stock` (prices, volume, EPS, best bid/ask and Codal letters from TSETMC,
  or the indices), `price_alert`, `page_watch` (both check when called; schedule a
  recurring check for alerts) and `generate_briefing`.
- `office_document` (Word and PowerPoint with python-docx/python-pptx, right to left
  for Persian, template filling), `ocr_image` (tesseract, then the vision model),
  `translate_document` (long text files in parts), `generate_diagram` (Graphviz,
  mermaid-cli), `document_diff`, `media_summary` (from a transcript),
  `generate_image` (`MACRON_IMAGE_API_KEY`).
- `database_query` (one read-only statement in a read-only transaction; the
  connection string comes from a `config.env` variable), `python_kernel`,
  `create_dashboard`, `statistics_forecast`, `openapi_call` (a bearer token from a
  `config.env` variable), `deploy_service`, `live_preview`, `crawl_site`,
  `rag_search`, `academic_search` (arXiv, Semantic Scholar), `fact_check`.
- `email_client` (SMTP), `calendar_client`, `iran_messenger` (Bale, Eitaa, Rubika
  bots), `external_messenger` (Slack, Discord, WhatsApp Cloud API),
  `cloud_storage` (S3 with SigV4 for AWS, MinIO and R2, and WebDAV), `task_board`
  (Notion, Trello, Todoist), `github_workflow`.

Their keys go in `config.env` (see `config.env.example`); tools never take a token
or password as a parameter. When a service does not answer, the tool says so; it
never fills in made-up numbers.

`MACRON_API_ADDR=127.0.0.1:8789` serves an OpenAI-compatible API on this machine
(`/v1/chat/completions` with streaming, `/v1/models`) that answers with your
providers and their failover; model `macron` or `macron/<provider>`. It needs the
key `/dashboard` shows.


Builds use Go 1.26.11, which fixes a crash of HTTP servers (GO-2026-6859). New dependencies: the pgx (PostgreSQL) and MySQL drivers.

### 1.6.1: commands keep working when the database refuses

When the database refused a write (a full disk, or another program holding it locked), every message, commands included, got only «Something went wrong». The owner now sees the database error itself, and commands such as /update and /settings still run. A crash while handling a message also shows the owner its cause.

### 1.7.0: messages while it works

Messages you send while Macron is working now reach it right away, the way Hermes Agent handles them:

- A long command (a build, an install, `sleep` in a poller) no longer holds your message until it ends. Two seconds after the message comes in, the command moves to a background job and goes on there; Macron reads your message, and can follow the job with `shell_jobs` (the new `action=wait` waits for it to end). This works in Telegram and in the terminal interface.
- Sub-agents hear you too: a message sent while they work goes to them as well as to the main agent, instead of waiting for them to finish.
- When a message cuts a reply off while it is being written, the cut part stays in the conversation, so the next reply builds on it instead of starting over.
- An answer that cannot be sent (Telegram out of reach, rate limits, a server error) is tried again for about a minute, then kept in the database and sent once Telegram answers, after a restart too, marked «♻️ This answer is late». Kept answers expire after a day.

### 1.8.0: tool calls and incoming messages

- Tools in one batch run in ordered groups, the way Hermes Agent plans them: back-to-back safe tools (searches, page reads, file reads) run together, and every other call runs in its place in the order. Before, one command in the batch made all of it wait in line.
- Tool-call IDs that a provider repeats (some send `call_0` for every call) are made unique, so results always pair with their calls.
- A long message that Telegram splits into pieces reaches Macron as one message. Only a piece near Telegram's length limit waits (1.5 seconds) for the rest; ordinary messages are not delayed.
- After a restart (an update, `macron telegram restart`, a crash) Telegram no longer hands the last messages over again: Macron tells Telegram what it handled before it stops, and skips anything it handled in the day before a crash.

### 1.9.0: answers that stay good

Tested against a real model (DeepSeek V4.1 Flash) in Telegram:

- A check that looks for "done" claims with no tool behind them mistook «تسک زمان‌بندی‌شده» (a noun) for "I scheduled it", questioned a good answer, and the reply to that question replaced the answer. A word joined with a half space to «شده» is now read as a description, not a claim, and every such check lets the model answer «[KEEP]», which sends its first answer unchanged.
- Only one such check runs per request, so one check can no longer lead to another (a greeting had turned into restarting an old server).
- The context Macron gets with each message names the background jobs running now, so it no longer says a server is up after a restart ended it.
- The conversation uses the model's own temperature, as Hermes Agent does, instead of 0.3; a temperature set for a provider in the settings still wins, and Macron's internal helpers keep 0.3.
- Answers match the weight of the question: a short question or «کوتاه بگو» gets a short answer, without filler or news about earlier jobs.

### 1.10.0: fewer tools in each message

Every message used to carry all of Macron's tools (about 90, some 20,000 tokens with a greeting). Now each one carries a fixed core of 27 (web, shell and code, files, memory, reminders, plan, sub-agents, skills, `tool_search`) and the rest are named in one line of the system prompt and loaded when needed:

- words in the message load their group (a download, a PDF, a chart, prices, …), as the focus mode always did;
- the model loads any other with `tool_search` (by name or by what it should do), and calling one by its name loads it too;
- tools loaded in a chat stay loaded for its next messages (up to 30), and they go after the core, so the provider's prompt cache keeps working.

A greeting now sends about 10,700 tokens instead of about 20,000, and the model picks from fewer tools.


### 1.11.0: conversational connections and terminal workspace

- New terminal welcome screen, responsive composer, model/mode status, command palette (`Ctrl+P`) and service picker (`/connect`). First launch can open without a configured provider; `/connect model` runs setup and reloads the provider without leaving the session.
- Build/Plan switching with Tab or Shift+Tab. Plan filters tool definitions and rejects unavailable calls: no shell, file writes, service configuration or outbound messages.
- Owner-only `connections` discovers, describes, configures and read-only tests 15 integrations. Service tools read updated private settings on their next call. Secret values are hidden in tool events; saving credentials never implies verified authentication. Native listeners still need their run command or restart.
- Native private text chat and tool execution in Bale and Rubika, with separate owner IDs, memory, workspaces and approval replies. Eitaayar remains outbound-only. See [the setup guide](docs/messengers-email.md).
- Gmail OAuth search/read/send with refresh and retry; SMTP STARTTLS/implicit TLS, cancellation, valid MIME and header checks. Messenger responses must explicitly confirm success.
- Fixed tool-group metadata indexing and retained `tool_search` in focused/efficient mode. Tools remain loaded on demand rather than advertising every schema.

Validation used the live `qwen-3-8-27b` model for tool discovery, conversational connection setup and messenger tool execution. Service authentication and delivery paths were exercised against controlled API/SMTP fixtures; no real email or messenger recipient was used.


### 1.11.1: stable terminal layout and provider settings

- A full-screen terminal with a pinned composer, colored activity line and scrollable history. Slash suggestions show at most five rows; the command picker is also height-bounded. PageUp/PageDown browse history; Ctrl+End follows new output. Resize and mobile keyboard changes reflow the conversation.
- Persian/Arabic display uses Unicode BiDi ordering and contextual forms without altering logical input, stored conversations or tool arguments. Set `MACRON_TUI_RTL=logical` for a terminal with its own BiDi rendering. Plain text copied from a visually reordered terminal may reflect the displayed glyph order; use logical mode when copying mixed RTL code.
- `/provider` selects a saved provider. `/connect model` loads the active provider's actual settings, offers edits and applies changes without restarting the TUI. `macron setup --provider NAME` creates or edits a named provider. Blank secret input keeps the existing key; `-` clears it. Changing hosts without providing a key does not forward the old host's credential.
- Setup updates the saved provider, not just config.env. Telegram and terminal requests refresh shared provider selection and credentials. CLI `exec` uses saved providers too; `--provider NAME` selects one explicitly. Exported model/API settings retain the explicit CLI override path.
- Telegram provider settings now validate and report write failures; API URL and name can be edited. Model buttons use the displayed snapshot rather than fetching a reordered list when clicked. Connection probes update health; corrected connection settings reset stale cooldowns while preserving learned API capabilities for unchanged clients.
- OpenAI-compatible, Responses and Anthropic settings were exercised with controlled HTTP fixtures, including streaming, vision, temperature, effort, active selection, disabled providers, key rotation and encrypted persistence. Telegram panel actions and mobile terminal interactions were exercised through their real handlers and PTYs.


### 1.11.2: update validation survives messenger outages

`macron --check` now validates local configuration, home and database without
contacting a messenger or model API. It also works for CLI-only profiles. The
updater in older releases already runs this command in the downloaded binary,
so installing this release does not require a working Bale/Rubika/Telegram API.
Invalid local settings or a corrupt database still fail validation, and failed
validation leaves the installed binary untouched.

Use `macron --check-online` to explicitly verify the configured messenger.
`macron bale run --check` and `macron rubika run --check` are local checks;
append `--check-online` for API authentication. Normal bot startup still checks
its API connection. An HTML HTTP 503 is now reported as service unavailability,
rather than an invalid JSON response.

### 1.12.0: a better terminal workspace and installer

The terminal workspace (`macron`):

- While Macron works, a live panel above the input shows the plan (2/5, the current step), each sub-agent with its latest step, and the last output line of a running command; the status line shows what it is doing and for how long. The plan goes into the conversation once, when the job ends, instead of on every change.
- `@path` points Macron at a project file, with completion; `!command` runs a shell command yourself and hands its output to Macron with your next message.
- `/copy` puts the last answer on the clipboard (OSC 52), `/export` saves the conversation as Markdown, `/theme dark|light|auto` sets the colors and is remembered.
- Errors say what happened and what to do («The model is unavailable right now (503) · try again, or switch with /model»).
- Persian lines keep their punctuation and emoji on the right side; your own messages stand out on a panel; the command palette lines up and ranks names first.
- After Esc the half-written answer stays in the conversation; a long approval shows the start and the end of the command (v shows all of it); a long job ends with a terminal notification.
- The conversation is no longer redrawn from scratch for every new block (about 470 ms → 3 ms with 800 blocks), and the screen uses the terminal's own background.

The installer prints the Macron logo, a plan, numbered steps with a progress bar, a spinner that says what it is installing and for how long, and a summary with the next steps. The `macron setup` and `macron telegram` wizards use the same colors. Without a terminal (`--yes`, pipes) the output stays plain.

### 1.12.1: Telegram keeps running when Bale or Rubika is connected

- The service runs Telegram and every messenger that has a token and owner IDs (Bale, Rubika) side by side. Before, `MACRON_MESSENGER=bale` (which the connections tool told the model to set) replaced Telegram with Bale, so connecting Bale switched the Telegram bot off. The variable now only matters when no Telegram bot is configured.
- A messenger that is down (Bale answering 503) no longer stops the service: it is tried again with growing pauses (5 s up to 5 minutes), and a messenger that stops is started again the same way, while Telegram keeps working.
- Processes an earlier run left behind (a shell supervisor, a proxy) are stopped when the service starts, and new service units use `KillMode=mixed`, so they do not pile up and hold memory.

### 1.12.2: Persian in terminals that order it themselves

Some terminals (most mobile SSH apps, Konsole, GNOME Terminal) put right-to-left text in order themselves; Macron's own reordering then reversed Persian a second time. `/rtl` switches between `visual` (Macron orders it, for terminals that do not) and `logical` (the terminal does), and the choice is remembered. Until a choice is made, the status line says «Persian reversed? /rtl» once Persian text is on screen. Konsole and GNOME Terminal on the same machine get `logical` by themselves; `MACRON_TUI_RTL` still overrides both.

### 1.13.0: the desktop app and Windows

- `macron desktop` (on Windows, Macron Desktop in the Start menu) is a window of its own (WebView2 on Windows) with the whole workspace: live answers, steps folded into one line once a job ends and the latest ones open while it runs, the checklist and sub-agents, approvals, Build and Plan, model and effort pickers, one folder per project with its own conversation, Persian text and tables right to left, light and dark, and a narrow layout.
- From the app: connect a model (OpenAI, Anthropic, OpenRouter, Gemini, DeepSeek, Ollama or any compatible address), set effort, context window and temperature, add MCP servers, and connect to Macron on a server over SSH (key, agent or password; the server's key is checked on first use and remembered) or in WSL.
- The terminal workspace gets `/effort`, `/context`, `/temperature`, `/settings` and `/mcp`; mouse wheel scrolling works in the Windows terminal, and Persian lines that start with an English word stay right to left.
- On Windows the agent runs commands with PowerShell (PowerShell 7 when installed), stops whole process trees, finds a real Python, and its approval rules know risky Windows commands.
- `apply_patch` also takes hunks without line numbers and files with Windows line endings, and works without git.
- Releases ship Windows builds for x64, x86 (32-bit) and ARM64, as zips and as plain exe files (Macron-Desktop-…exe, Macron-Terminal-…exe); `install.ps1` picks the right one.

### 1.13.1: files in the chat

Macron can hand you a file of any kind in the desktop app and the terminal workspace, as it does in Telegram: `send_file`, or a `![caption](file)` line in its answer. In the app it is a card with the name, type and size, a preview for pictures (SVG too), a player for audio and video, and Open, Show in folder and Save; on a server, Save downloads it through the SSH connection. Pictures and file links inside an answer open the same way, names with spaces included. In the terminal the file is a link you can click (Ctrl+click in Windows Terminal) with its full path.

### 1.13.2: Windows starts and runs commands

- On Windows 1.13.0 and 1.13.1 stopped at once with «cannot open the database: invalid uri authority»: the database address came out as `file://C:/…`. It is `file:///C:/…` now.
- Commands on Windows (the agent's PowerShell, Python, git) failed with «command with a non-nil Cancel was not created with CommandContext»; they run again.
- `read_file` shows Windows (CRLF) files as plain lines.
- Opening a script or program from a file card (.py, .bat, .ps1, .exe…) shows it in its folder instead of running it.
- This release was run on real Windows, x64 and x86: the engine, a full agent job (PowerShell, Persian output, patches on CRLF files, Python, background jobs, sending a file) and the desktop app.

### 1.14.0: one Windows installer, a first-run setup, and servers that just work

- **Macron-Setup.exe**: one installer for every Windows PC. It picks the 64-bit, 32-bit or ARM build by itself (Intel or AMD makes no difference), installs per user without admin rights into `%LOCALAPPDATA%\Programs\Macron` with the desktop and terminal apps, a Start menu entry, an optional desktop shortcut and `PATH`, closes a running Macron before an upgrade, and uninstalls from Windows' Apps list (your data in `~\.macron` stays). Each release builds it on Windows and installs, runs and uninstalls it before publishing. The separate x64/x86 exe files are gone.
- **First-run setup** in the desktop app: welcome, the model provider (with a link to get a key), the key and a model from the provider's own list (tested before it is saved), the folder to work in, and a few tips. Skip it any time; Settings has everything later.
- **Servers**: the SSH client offers the host key type already known for the server, as `ssh` does; a server first reached with the `ssh` command was wrongly reported as «host key changed». When Macron is missing or too old on a server, the app offers to install or update it there over the same connection, then connects. A request that fails while a server is selected says the server connection dropped, and engine errors are logged to `~\.macron\desktop.log` with their reason instead of «the engine is not answering».

### 1.15.2: a plan panel, live progress while the model writes, and desktop tests on Windows

- **Plan panel**: when Macron writes a plan, it opens in a panel beside the conversation, as in Claude Code and Hermes: the steps with the current one marked, how many are done and how long the job has run. It stays after the job ends; a «2/5» button in the header hides or shows it. Windows narrower than 1100 px keep the plan inline.
- **No more frozen text**: while the model writes a long step (a whole web page for `write_file`), the app showed the last sentence and nothing else. The live card now stays on screen for the whole job and shows the step being written, its file and how much has arrived («Write resume/index.html · writing · 16 KB»); the terminal status line shows the same. This works for OpenAI-compatible, Anthropic and Responses providers.
- **Folder dialog**: a path typed or pasted into «Open a folder» while the first list is still loading is kept and opens on Enter (it used to be replaced by the home folder, or Enter did nothing), and a late list no longer replaces a newer one.
- **Tests**: `tests/desktop` runs the desktop app end to end on Windows in CI for x64 and x86 (a whole agent job through the engine, the desktop app starting, and the real interface in Edge from the first-run setup to a server over SSH); see `docs/testing.md`.

### 1.15.3: Windows-native management commands

- `doctor` uses Windows tool names, PowerShell/winget advice and `venv\Scripts\python.exe`, and recognizes saved desktop providers without config.env. Optional tools warn without failing basic health checks; `--require-tools` makes pinned Python dependencies mandatory.
- `service install` on Windows registers per-user Telegram sign-in startup, starts a detached process, and supports status/start/stop/restart/uninstall. Process identity checks reject stale PIDs belonging to another executable. This does not install an SCM system service or run after sign-out.
- Both log commands read and follow files in Go; no `tail` or `journalctl` is needed on Windows. Update messages use the actual executable backup name; Telegram updates schedule their restart with PowerShell instead of `sh`. Native uninstall defers locked executable deletion until exit and supports `--keep-data`.
- Closing the machine menu or slash suggestions with Escape no longer stops a running desktop job.
- Public regressions run Windows process/startup lifecycle checks and native CLI flows on PowerShell 5.1 and 7, including Persian paths/logs and real portable uninstall.

### 1.16.0: Desktop workspace suite, bilingual RTL UI, GitHub auto-updates and fail-closed execution mode

- **Attachments & screenshots in the desktop composer**: attach files or images via the paperclip button, drag-and-drop anywhere onto the chat, or `Ctrl+V` screenshot paste (`POST /api/projects/{id}/upload`). Uploads are stored inside `.macron-uploads/` (automatically excluded from git) with thumbnail previews in both composer chips and sent messages.
- **Git Changes & Diff Inspector**: tabbed right-side panel (**Plan** / **Changes**) shows the current branch, modified and untracked files with `+N / -M` counters, a colored unified diff viewer, and safe two-step file revert (`GET /api/projects/{id}/changes`, `/diff`, `POST /revert`).
- **`@file` mention autocomplete**: typing `@` in the composer opens a fast fuzzy file picker across the project folder (`GET /api/projects/{id}/files`).
- **Multi-thread conversations per workspace**: `/new` archives the current conversation into a named thread under the active workspace in the sidebar, with isolated per-thread LLM memory, instant switching, and deletion.
- **Bilingual English / Persian (RTL) desktop UI**: switch between `English` and `فارسی` in Settings or the Command Palette (`Ctrl+K`); switches document direction to RTL while preserving LTR for code blocks, diffs, and paths.
- **Skills, Memory & Connections in Settings**: toggle or remove loaded skills, view/add/delete `MEMORY.md` and `USER.md` notes, and configure service credentials (GitHub, Gmail, SMTP, Telegram, Bale, Rubika, Slack, S3, Notion, etc.) directly inside Settings.
- **Automatic GitHub updates**: checks GitHub Releases automatically on startup and on demand in Settings, showing an update card with release notes and SHA-256 verified one-click install (`GET /api/update`, `POST /api/update/install`).
- **Quiet UI notifications**: removed the white bottom toast bar on routine actions; errors appear in a subtle dismissible inline alert above the composer.
- **Fail-closed execution mode**: opt-in `sandbox` / `best-effort` / `local` isolation across CLI, TUI (`/execution`), Telegram (`/execution`), and Desktop Settings, persisted across restarts with `CLI flag > MACRON_EXECUTION_MODE > SQLite > best-effort` precedence.

### 1.17.0: 3-surface parity (Desktop, TUI, Telegram), Per-Model Studio, Smart Routing, MoA Voting, Cost Estimator, Session Search & SpectorDev identity

- **Custom Providers & Per-Model Studio in Desktop**: add unlimited named custom providers, edit any saved provider's Name, Base URL, API Key (with masked display & clear option), Model ID (with `/models` fetch), API format (`Auto` / `OpenAI Chat` / `OpenAI Responses` / `Anthropic Messages`), Effort, custom numeric Context Window (`8k`–`10M`), custom numeric Temperature, Vision toggle, Streaming (SSE) toggle, Priority, Enabled state, live Connection Test with latency, Delete, and global Auto-Failover toggle (`GET/POST /api/providers`, `PUT/DELETE /api/providers/{id}`, `POST /api/providers/{id}/test`, `GET /api/providers/{id}/models`, `POST /api/failover`).
- **Smart Model Routing & Multi-Model Voting (MoA) across Desktop, TUI & Telegram**:
  - Shared SQLite configuration across all three surfaces: configure automatic light/strong routing (strong model selector, Cheap/Balanced/Quality sensitivity, clickable task kind chips, live sample prompt tester) and MoA multi-model voting presets (aggregator, reference advisors, fanout mode, privacy filter, Always-On / Default) in Desktop Settings (`GET/POST /api/routing`, `POST /api/routing/test`, `GET /api/moa`, `POST/DELETE /api/moa/presets`, `POST /api/moa/config`) or TUI (`/routing`, `/moa`), with live Composer `Auto-Route` / `MoA` pills.
- **Live USD Cost Estimator & Global Session Search**:
  - Built-in per-model USD pricing estimator (`pkg/llm/pricing.go`) shows live approximate turn cost (`~$0.014`) right beside `↑in ↓out` token counters in both Desktop Composer and TUI status bar.
  - Fast Global Session Search across every workspace and conversation thread in Desktop (`Ctrl+Shift+F`, Sidebar **Search chats**, `/search`, `GET /api/search?q=...`) with highlighted snippets and 1-click jump, plus `/search <query>` in TUI.
- **Desktop / TUI / Telegram parity & UI polish**:
  - Desktop adds inline `!shell` command execution (`POST /api/projects/{id}/shell`), `/status` system & session inspector (`GET /api/projects/{id}/status`), `/export` Markdown transcript download, `/init` (`MACRON.md` generator), `SOUL.md` editor & reset in Settings (`GET/POST /api/soul`), Composer prompt history (`↑`/`↓`), and fixes the sidebar workspace/thread delete button (`×`) overlap with the active status indicator in both LTR and Persian RTL modes.
  - TUI adds `/provider api|vision|stream|failover|test`, `/routing`, `/moa`, `/search`, and `/about`.
  - Telegram Bot adds `/status`, `/compact`, and `/about`, syncs every handled command (`/status`, `/execution`, `/sandbox`, `/compact`, `/about`, etc.) into Telegram's `SetMyCommands` menu and `/help`, backed by regression tests.
- **SpectorDev Team identity & MIT License**: unified SpectorDev Team (`https://t.me/SpectorDev`) creator identity and MIT License attribution across `LICENSE`, `pkg/app`, `SOUL.md` / `DefaultPersona`, CLI (`macron about`), TUI, Telegram Bot, Desktop UI, and Windows installer metadata.

### 1.18.0: Frosted-glass chrome desktop craft, live download progress updater & UI bug fixes

- **Live Desktop Auto-Updater with real download progress bar**: `pkg/updater.InstallWithProgress` streams live download byte counts, total package size, transfer speed (`MB/s`), percentage (`0–100%`), and phase labels (`Downloading update`, `Verifying SHA-256`, `Extracting package`, `Verifying new binary`, `Installing desktop app`, `Ready to restart`) over Desktop SSE events to both the Sidebar Update Card and Settings → Updates, replacing the previous clipped filename button.
- **Human-crafted frosted-glass & machined-chrome Desktop UI**: redesigned the floating Composer dock, sticky Header, Dialogs, Command Palette, Session Search, Slash/Effort/Machine menus, and Sidebar Update Card with real translucent frosted glass (`backdrop-filter: blur`), subtle top specular chrome bevels, layered obsidian/alabaster surface depth, and zero generic AI-purple styling (replacing MoA/Auto-Route pills with understated chrome status indicators).
- **UI & Upgrade Bug Fixes**:
  - Fixed horizontal overflow in provider test/error boxes (`cleanProviderError` extracts clean human-readable messages from JSON API errors and wraps cleanly within the card).
  - Fixed mixed Persian/English thread and workspace preview alignment inside the Sidebar so Persian titles stay anchored beside their active indicator.
  - Fixed bottom sidebar clearance so `Engine ready` and `SpectorDev · MIT` never clip on Windows.
  - Added automatic legacy `SOUL.md` migration (`pkg/brain`) so users upgrading from pre-SpectorDev versions automatically receive the official SpectorDev identity while preserving custom user-written `SOUL.md` files.

### 1.19.0: Living StarBuddy mascot & app icon, 8-tool Security & DFIR suite, link request timeouts, SQLite hardening & live connection testing

- **Living StarBuddy mascot avatar & new app icon**:
  - Added the living animated **StarBuddy** SVG mascot (`pkg/desk/ui/src/components/StarBuddy.tsx`) in the Desktop Sidebar header, Workspace empty-state hero, Welcome setup dialog, and live thinking card, reacting dynamically to agent state (`idle` breathing/blinking/glancing, `working` peeking & paw-tapping with sapphire halo pulse, `streaming`, `asking`, and `offline`), with full `prefers-reduced-motion` support.
  - Added the multi-frame animated Unicode/ANSI **StarBuddy** mascot (`pkg/tui/avatar.go`) to the TUI Home screen and live activity bar.
  - Updated the Windows multi-resolution executable/installer icon (`packaging/windows/macron.ico`, `cmd/macron/rsrc_windows_{amd64,386,arm64}.syso`) and Desktop web favicon (`pkg/desk/web/index.html`) to match the StarBuddy star-over-planet artwork.
- **8-Tool Defensive Security & DFIR Suite (`pkg/security` + `pkg/tools/security.go`)**:
  - Dedicated `pkg/security` package wired into the shared tool registry across Desktop, TUI, and Telegram with zero-token idle overhead via deferred tool preloading and 3,600-character structured output caps:
    1. `wazuh`: Wazuh Manager REST API (`status`, `agents`, `alerts`, `syscheck`, `sca`, `vulnerabilities` with JWT auth) plus offline `parse_alerts` (`alerts.json`).
    2. `wireshark`: `tshark` packet analysis plus a zero-dependency pure-Go classic `.pcap` fallback (`summary`, `packets`, `conversations`, `dns`, `http`, `tls`, `extract_ips`, `status`).
    3. `suricata`: pure-Go `eve.json` and `fast.log` alert/DNS/HTTP/TLS summarizer plus `scan_pcap` and `test_rules`.
    4. `zeek`: pure-Go Zeek TSV and JSON log analyzer (`parse_log`, `summary_dir`, `scan_pcap`, `status`).
    5. `lynis`: pure-Go `lynis-report.dat` parser (hardening index, warnings, suggestions, vulnerable packages) plus `audit_system` and `audit_dockerfile`.
    6. `trivy`: Trivy CVE/misconfiguration/secret scanner (`fs`, `image`, `config`, `repo`) and deduplicated `parse_report` summarizer.
    7. `semgrep`: Semgrep SAST scanner (`scan`) and JSON/SARIF `parse_report` summarizer with CWE/OWASP tags.
    8. `autopsy`: pure-Go read-only SQLite forensic inspector for `autopsy.db` (`case_summary`, `artifacts`, `files`, `deleted`, `keyword_search`, `timeline`) plus Sleuth Kit `image_info`.
- **Link & HTTP Request Timeout System**:
  - Added `netclient.DefaultTimeout` (45s), `NoTotalTimeout` streaming client option, thread-safe `idleBody` timer guard, and `WithRequestTimeout(ctx, sec, def, max)`.
  - Replaced all remaining unbounded `http.DefaultClient` calls across `pkg/updater`, `pkg/plugins` (with per-request 30s MCP SSE POST timeouts and mutex-protected endpoint state), and `pkg/tools` (`academic`, `cloud_storage`, `deploy`, `openapi`, `iran_messengers`, `social_channels`).
  - Added explicit `timeout_seconds` parameters to `web_fetch` (default 30s, max 120s), `download_file` (default 360s, max 900s), `crawl_site` (per-page default 25s, max 120s), and `browser` (default 60s, max 180s).
- **Browser Tool Cross-Platform Hardening**:
  - Cross-platform Chrome/Chromium/Edge/Brave binary resolution on Windows, macOS, and Linux, resilient Python runtime detection (`python3 -I` → `python3` → `python`), isolated per-call `renderPage` sessions with automatic cleanup, and verified end-to-end live Chromium navigation, form fill, click, and PNG screenshot capture.
- **SQLite Database Concurrency & Transaction Hardening (`pkg/store`)**:
  - Single-connection serialized SQLite pool (`MaxOpenConns(1)` / `MaxIdleConns(1)`) to eliminate `SQLITE_BUSY` lock contention across goroutines, transactional `CountRequest`/`Refund` and `AddFact`, per-migration transactions, `writeMu`-serialized settings/admin cache mutations, and `rows.Err()` verification before cache swaps.
- **App Connections Audit & Live Testing Across All 3 Surfaces**:
  - Deduplicated trailing `/bot`, `/v3`, and `/api` URL suffixes for Bale, Rubika, and Eitaa; added `S3_BUCKET` default bucket support and `r2` provider enum; added in-memory OAuth token caching for Gmail; routed Slack bot-token channel posts via `chat.postMessage`; and added live one-click connection testing in Desktop Settings (`POST /api/connections/test`), TUI (`/connect`), and Telegram (`/connections [test <service>]`).
