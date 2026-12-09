# tracelet

**See what your coding agent actually did to your codebase.**

tracelet records what a coding agent does in your repo: every prompt, file change and command, in order. It is for developers who let Claude Code, Cursor, or another agent edit their code and want to review the work afterward.

It flags loops and broken repo rules while the agent works. It snapshots your repo before and after. It is one Go binary. It needs no account, server, or cloud: a session stays on your machine unless you export it. It requires `git`.

![The tracelet web UI: a session timeline with the diff of one step beside it and a loop warning above](docs/images/view-diff.png)

**Website:** https://dyeyyyccc.github.io/tracelet/ · **Docs:** https://dyeyyyccc.github.io/tracelet/docs/ · **For LLMs:** https://dyeyyyccc.github.io/tracelet/llms.txt

**Install:** `brew install --cask dyeyyyccc/tap/tracelet` or `go install github.com/dyeyyyccc/tracelet@latest`. See [Install](#install) for other options.

```bash
tracelet run -l "fix login bug" -- claude    # wrap a CLI agent session
tracelet watch -l "claude desktop refactor"  # watch a GUI/IDE agent until Ctrl+C
tracelet ls                                  # list sessions in this repo
tracelet show                                # turns, files, loops + timeline of latest session
tracelet show -v                             # ... including reasoning, reads, searches, tools
tracelet export --otlp                       # send a session to Maple or any OTLP backend
tracelet diff 3 -- internal/auth             # full diff of session 3, filtered by path
tracelet diff 3 --step 2                     # just what step 2 of session 3 changed
tracelet tui                                 # interactive TUI with split-pane live preview
tracelet view                                # local web UI at http://127.0.0.1:4317
tracelet pr --post                           # summarize this branch's sessions on its pull request
tracelet rules                               # validate this repo's .tracelet.yml
tracelet hook install                        # let Claude Code hear about loops as they happen
```

```
$ tracelet show
Session #1  fix expired token
  command   claude
  duration  3m32s
  exit      ✗ 1
  changes   1 file +4 -1
  agent     claude-code (<model>)
  tokens    1.4k output · 35 input · 140.0k cache read · 7.0k cache write
  cost      $0.37 (as reported by the agent)

  modified  login.go  +4 -1   3 edits

Possible loops
  ↻ `go test ./...`
      failed 3 times (exit 1, same error) and never passed; edits to login.go in between
  ↻ login.go
      lines 3–6 rewritten 3 times in a row (steps 1, 2, 3)

Turns
  #1  “fix the expired-token bug in login.go”  · 3m32s · 1 file · 3 failed · 1.4k out · $0.37
      said: Updated token expiry handling in login.go and re-ran the test suite.

Timeline
     +0:00  prompt    “fix the expired-token bug in login.go”
↻    +0:24  modified  login.go        +4 -1
↻    +0:51  ran       go test ./...   ✗ exit 1 · 4.1s
                      --- FAIL: TestExpiredToken (0.01s)
                          login_test.go:42: want 401, got 200
↻    +1:30  modified  login.go        +1 -1
↻    +1:58  ran       go test ./...   ✗ exit 1 · 3.9s · subagent
                      --- FAIL: TestExpiredToken (0.01s)
                          login_test.go:42: want 401, got 200
↻    +2:36  modified  login.go        +1 -1
↻    +3:05  ran       go test ./...   ✗ exit 1 · 4.0s
     +3:31  ran       golangci-lint run  ✓
```

## Install

With Homebrew (macOS and Linux):

```bash
brew install --cask dyeyyyccc/tap/tracelet
```

With Go 1.26+:

```bash
go install github.com/dyeyyyccc/tracelet@latest
```

Or download an archive for Linux, macOS or Windows (amd64 or arm64) from the
[releases page](https://github.com/dyeyyyccc/tracelet/releases), or build from
source: `make build` puts the binary in `bin/tracelet`.

Requires `git` on your `PATH`.

## Quickstart

Record and inspect your first session in under two minutes.

### 1. Record a session

Inside any git repository, wrap a CLI agent with `tracelet run`:

```bash
tracelet run -l "fix login bug" -- claude
```

No agent at hand? Wrap any command. `tracelet run` records the file changes of whatever you run:

```bash
tracelet run -l "demo" -- bash ./my-script.sh
```

Using **Claude Desktop**, **Cursor**, or another GUI/IDE agent instead? Run
`tracelet watch` in the repo before you start, then press `Ctrl+C` when done:

```bash
tracelet watch -l "claude desktop refactor"
```

### 2. Inspect what happened

Print the summary, turns, broken rules, possible loops, and timeline:

```bash
tracelet show
```

Inspect the exact diff of a single step or path:

```bash
tracelet diff --step 2
tracelet diff -- internal/auth
```

Or browse interactively in the terminal or browser:

```bash
tracelet tui     # split-pane terminal UI (press j/k to preview diffs live)
tracelet view    # local web UI at http://127.0.0.1:4317
```

### 3. Optional: let Claude self-correct live

Install the Claude Code hook once per repo (or `--user` globally) so tracelet
tells Claude about loops and broken rules while it is still working:

```bash
tracelet hook install
```

## Watch GUI and IDE agents

Not every coding agent starts from your terminal. `tracelet watch` records a
session in the current repository without wrapping a child command—useful for
**Claude Desktop (Code tab)**, **Cursor**, **Windsurf**, or any external editor.

```bash
tracelet watch -l "refactor auth middleware"
```

While watching, tracelet:

1. Takes a clean `before` snapshot of your working tree.
2. Streams settled file changes live to your terminal (`+offset  kind  path  +ins -del`).
3. Runs live loop detection and [repo rules](#repo-rules), firing desktop notifications (or `--alerts stderr`).
4. Automatically matches any Claude Desktop / Claude Code transcripts written in this repo during the session window.

```
$ tracelet watch -l "claude desktop refactor"
tracelet: watching session #1 (demo-app) — press Ctrl+C to finish
tracelet: live view: tracelet tui 1
     +0.2s  modified  auth.go  +1 -1
     +0.8s  created   auth_test.go  +3 -0
^C
tracelet: session #1 · 1.4s · 2 files +4 -1 · 2 steps · 1 command · exit 0   (tracelet show 1)
```

Press `Ctrl+C` (or send `SIGTERM`) to finish the session, take the `after`
snapshot, pin timeline blobs, and print the final summary. A second `Ctrl+C`
exits immediately.

## Turns, reasoning, and cost

Flat timelines tell you *what* happened; turns tell you *why* and *what each
request cost*.

### Turn grouping & per-turn cost

Every human prompt starts a **Turn** grouping the assistant's text replies,
thinking blocks, tool calls, file steps, token usage, and cost that followed it:

- **Exact cost:** When the agent reports per-turn cost deltas (Claude Code `cost-state` records or `$TRACELET_EVENTS` `cost_usd`), each turn shows its exact spend (e.g. `$0.14`).
- **Estimated cost:** When an agent only reports a single end-of-session total across multiple turns, tracelet proportions it by weighted token share and marks the figure with `~` (e.g. `~$0.05`).

Turns appear in `tracelet show` (the `Turns` section), `tracelet tui` (press
`5` for the `Turns` tab), and `tracelet view` (`Turns` tab with collapsible
reasoning blocks and jump links into the timeline).

### Causal file links

For every file-change step recorded by the watcher, tracelet links it back to
the agent action that most likely caused it—preferring an `Edit`/`Write` on the
same path, or falling back to a `Bash`/tool call active when the file changed.
In `tracelet tui` (Turn details) and `tracelet view` (step diff header), steps
show a clickable `via Edit` / `via Bash` tag.

### Failure outputs & subagents

- **Error snippets:** Failed commands and tool calls store up to 4 KB of error output (preserving both the head and tail on UTF-8/line boundaries). `tracelet show` prints a 3-line snippet under failed rows; `tracelet tui` and `tracelet view` display the full captured output.
- **Subagents:** Subagent tool calls and results (Claude Code `isSidechain` records and `projects/*/*/subagents/*.jsonl` files, or `$TRACELET_EVENTS` with `"subagent"`) are recorded and tagged instead of dropped, while skipping synthetic subagent handoff prompts so only human prompts start turns.

## Loop detection

Agents often get stuck: they edit a function, run the tests, see the same
failure, and edit it again. tracelet looks for six patterns:

| Pattern | What it means | Severity |
|---|---|---|
| **revert** | A file went back to content it had earlier: the agent undid its own work | high |
| **rewrite** | 3+ edits in a row changed the same lines (within 2 lines) | medium; high at 4+ |
| **ping-pong** | 3+ round trips between the same two files, e.g. code ↔ test | medium |
| **churn** | 4+ edits, and the lines changed add up to 4× or more the file's net change | medium |
| **failing** | The same command, search or tool failed 3+ times (notes `same error` when outputs match) | high if it never passed afterwards, else medium |
| **refetch** | The same URL or query was fetched 3+ times (WebFetch, WebSearch, MCP web tools) | medium; high if every attempt failed |

These are hints, not verdicts: iterating on a file is normal, and the
thresholds aim to flag only patterns worth a second look. `tracelet run` and
`tracelet watch` print the top finding per subject when the session ends;
`tracelet show` lists all of them and marks the steps involved with `↻`.

Checks run when you view a session, so improvements to the detectors apply to
old sessions too.

### Live alerts

You don't have to wait for the agent to exit. While it runs, `tracelet run` and
`tracelet watch` re-check the session every time a file settles or the
transcript grows, and report each new loop or broken [repo rule](#repo-rules)
once, as soon as it appears. A loop that gets worse (3 rewrites, then 4) is
reported again.

```
tracelet (+7.0s): ↻ possible loop in cart.go: line 9 rewritten 3 times in a row (steps 1, 2, 3)
tracelet (+8.0s): ↻ possible loop in `go test ./...`: failed 3 times (exit 1, same error) and never passed; edits to cart.go in between
```

`--alerts` picks where they go:

| Value | Where |
|---|---|
| `auto` (default) | a desktop notification if the machine can show one, else stderr |
| `notify` | desktop notification (`notify-send` on Linux, built in on macOS) |
| `stderr` | a line in the terminal, between the agent's own output |
| `off` | only the report at the end |

Values combine, e.g. `--alerts notify,stderr`. A full-screen agent such as
Claude Code redraws over terminal lines, so desktop notifications work best
there. Rules with `unless_ran` wait for the end of the session, since the
agent may still be about to run the command.

### Telling the agent

Alerts can also go to the agent itself, so it changes course without you.
For Claude Code, install tracelet's hook once per repo:

```bash
tracelet hook install          # .claude/settings.local.json: this repo, just you
tracelet hook install --user   # ~/.claude/settings.json: every repo
```

During `tracelet run -- claude`, after each tool call the hook hands Claude
any new alerts as context:

```
tracelet, which is recording this session, noticed:
- Possible loop: `go test ./...`: failed 3 times (exit 1, same error) and never passed; edits to cart.go in between
If you are repeating the same fix, stop and re-read the error, check your assumptions,
or try a different approach before editing again.
```

Each alert is delivered once, usually with the tool call after the one that
caused it. Outside a tracelet session the hook does nothing, so it's safe to
leave installed. `tracelet hook uninstall` removes it and leaves your other
settings alone. Other agents can use the same alerts: each is a JSON file
(`000001.json`, ...) in the folder named by `$TRACELET_ALERTS`; rename one to
`.sent` to claim it.

## Repo rules

Every repo has changes an agent shouldn't make to get a task done: lowering a
test threshold, editing a fixture, skipping a check. Write them down in
`.tracelet.yml` at the repo root and tracelet flags sessions that break them,
in `run`, `watch`, `show`, `tui`, and `view`:

```yaml
rules:
  - name: gate-lowered
    paths: [eval/suite.ts]
    lowered: 'min:\s*([0-9.]+)'
    message: Don't lower a threshold to make a change pass.

  - name: fixtures
    paths: ["testdata/**", "templates/*.json"]
    message: Don't edit fixtures to make a test pass.

  - name: retrieval
    paths: [src/lib/rag.ts, src/lib/escalate.ts]
    unless_ran: 'npm test'
    message: Retrieval changes must pass the full test suite.
```

```
$ tracelet run -- claude
tracelet: ! broke rule gate-lowered: eval/suite.ts: lowered 0.83 → 0.80: { name: "hit_at_1", min: 0.80 }, // 50/60
tracelet: ! broke rule retrieval: src/lib/rag.ts: modified; `npm test` didn't run after the last change
```

| Field | Meaning |
|---|---|
| `name` | Required. Shown with each finding. |
| `paths` | Required. Repo-relative patterns: `*` matches within a folder, `**` across folders. |
| `message` | Why the rule exists, shown under each finding. |
| `lowered` | A regex with one group around a number. The rule fires only when one of those numbers went down; numbers are matched up by the text before them on their line. Deleting the file also fires. |
| `unless_ran` | A regex for a command. The rule doesn't fire if a matching command passed after the last change to those files. Needs a transcript. |

Without `lowered` or `unless_ran`, any change to a matching file fires.
Rules are compared against the session's net change, from start to end.

The rules come from the repo as it was when the session started, so an agent
can't turn a rule off by editing `.tracelet.yml`; doing so is flagged too.
Rules added later still apply to older sessions. `tracelet rules` validates
the file and lists what it checks.

## Interactive TUI

![Browsing a session in the tracelet TUI: the session list, the timeline, a step diff, then the Files, Rules, Loops and Turns tabs](docs/images/tui-demo.gif)

`tracelet tui` opens a full-screen browser over the same data. On wide
terminals (`>= 120` columns, or toggled manually with `p` down to 80 columns),
it opens a **split-pane live preview** so moving `j`/`k` immediately shows each
step's diff, command error output, or turn summary beside the list:

```
 tracelet   Session #2 · fix expired token                                                            ✗ 1
  claude-code (<model>) · 3m32s · 1 file +4 -1 · 1.4k output tokens · $0.37
  ↻ 2 possible loops · `go test ./...`: failed 3 times (exit 1, same error) and never passed

  Timeline (8)   Files (1)   Rules (0)   Loops (2)   Turns (1)
      +0:00  prompt    “fix the expired-token bug…”  │ step 1 · modified login.go
▸↻    +0:24  modified  login.go        +4 -1         │ --- a/login.go
 ↻    +0:51  ran       go test ./...   ✗ exit 1      │ +++ b/login.go
                                                     │ @@ -3,2 +3,2 @@
                                                     │ -  return token.Valid()
                                                     │ +  return token.Valid() && !token.Expired()
 ↑↓ move · J/K scroll preview · enter full · d full diff · p preview · v all tools: off · tab switch · esc back
```

- **Sessions list:** every session in the repo, newest first (`a` toggles all
  repos). Refreshes every second, marking active sessions `● recording`.
- **Live sessions:** open a recording session to follow new steps, diffs,
  commands, turns, and loop/rule marks in real time. A session whose recorder
  was killed shows as `unfinished`.
- **Tabs (`1`–`5` or `tab` / `shift+tab`):**
  - `1` **Timeline:** file steps and actions; `v` reveals assistant replies (`said`), `thought`, reads, searches, and other tools.
  - `2` **Files:** net session diff per file.
  - `3` **Rules:** broken repo rules; `enter` jumps to the offending step.
  - `4` **Loops:** loop findings; `enter` jumps to the first step/action involved.
  - `5` **Turns:** per-turn breakdown of prompt, assistant replies, thinking, tokens, cost, and causal `(via <tool>)` file links.
- **Navigation:** `↑↓` / `j`/`k` move, `J`/`K` or `ctrl+d`/`ctrl+u` scroll the split preview pane, `p` toggles split preview, `enter` opens full-screen diff/details, `d` opens full session diff, `esc` goes back, `q` quits.

`tracelet tui 3` opens session 3 directly. Outside a git repo, use
`tracelet tui --all`.

## Web UI

`tracelet view` serves the same browser at `http://127.0.0.1:4317`:

![The tracelet web UI session list, with a "2 loops" flag on a session](docs/images/view-sessions.png)

- **Sessions:** every session in the repo with its possible loops and broken
  rules, newest first, plus the last 7 days' runs, lines changed, and spend.
  Refreshes every 2 seconds; `a` (or "all repos") lists every repo.
- **Live sessions:** open a recording session and steps, diffs, changes so far,
  turns, and findings appear live every second.
- **Session tabs (`1`–`5` or `tab`):**
  - **Timeline:** each step's diff beside the list (with clickable `via <tool>` causal tags), plus action detail panels showing error output, subagent IDs, tokens, and cost. `v` shows assistant replies, reasoning, reads, searches, and other tools.
  - **Files:** net change diff per file.
  - **Loops & Rules:** finding cards with jump links into the timeline.
  - **Turns:** turn cards (`#/s/:id/turns`) with per-turn duration, tokens, cost, assistant replies, collapsible reasoning blocks, and jump links to steps and commands.
  - **Full diff (`d`):** the whole session's unified diff.
- **Keys:** `j`/`k` move, `enter` opens, `tab` or `1`–`5` switch tabs, `v` toggles all tools, `d` opens full diff, `esc` goes back, `t` toggles light/dark theme.

`tracelet view 3` opens session 3. `--port` picks the port (falling back to a
free port if 4317 is busy), `--no-open` skips launching the browser, and `--all`
lists every repo (works outside a git repo).

It binds `127.0.0.1` only, rejects requests for any other host header, and loads
nothing from the network: fonts and assets are embedded in the binary.

## Pull request summaries

`tracelet pr` writes a Markdown summary of the agent sessions behind the current
branch, for its pull request, so reviewers see how a change was made and not
just the final diff:

```
### tracelet: how this change was made

**2 agent sessions** on `fix-discount` · 14m32s · $0.84 · claude-code (…) · 3 files touched (+41 −12)

> [!CAUTION]
> **1 broken repo rule** (`.tracelet.yml`)
> - `tests-are-the-spec`: `cart_test.go`: modified — Fix the code, not the tests.

**Worth a look**
- ↻ `cart.go`: line 9 rewritten 4 times in a row
- ✓ `go test ./...` failed 3 times before passing

| Session | Task | Agent | Time | Changes | Commands | Exit | Cost |
…plus a collapsed timeline per session
```

```bash
tracelet pr                  # print it for this branch (read it first)
tracelet pr --post           # post it on the branch's PR, or update tracelet's earlier comment
tracelet pr 12 14 --post     # just these sessions
tracelet pr --hide-prompts   # leave out prompts and session labels
```

- **Which sessions:** the ones recorded on the current branch. Sessions recorded
  before tracelet kept branch names are matched by history: they count if they
  started on a commit the branch is built on, after it forked from the base
  branch (the PR's base, else `--base`, else the repo's default branch).
- **Posting** uses the [GitHub CLI](https://cli.github.com) (`gh auth login`
  once). Run it again after more sessions and it edits the same comment. It
  never touches other people's comments.
- **Privacy:** sessions stay on your machine; only the summary is posted. It
  includes your prompts and the commands the agent ran, so read it before
  posting, or use `--hide-prompts`. `@mentions` and `#123` in prompts are
  written as code, so they don't notify anyone or link issues.
- Long summaries are trimmed to fit GitHub's comment limit: fewer timeline rows
  first, then no timelines.

## Transcripts

During and after a session, tracelet reads matching transcripts and merges them
into the timeline and turns: human prompts, assistant replies and thinking
blocks, shell commands with exit codes, durations and error snippets, file
edits, MCP and web-tool arguments, subagent actions, token usage, and cost.

| Agent | How |
|---|---|
| **Claude Code & Claude Desktop (Code)** | Read from `~/.claude/projects/*/*.jsonl` and `projects/*/*/subagents/*.jsonl` (or `$CLAUDE_CONFIG_DIR`). Matched by time window and repo path (resolving symlinks). Cost uses Claude's `cost-state` deltas. |
| **Anything else** (Capy, scripts, hooks) | Append JSON lines to `$TRACELET_EVENTS`, which `tracelet run` sets for the wrapped command. |

```bash
# from inside an agent, wrapper or hook:
echo '{"kind":"command","summary":"go test ./...","exit_code":1,"duration_ms":3200,"output":"FAIL TestLogin","subagent":"tester","at":"'"$(date -u +%FT%TZ)"'"}' >> "$TRACELET_EVENTS"
echo '{"kind":"reply","summary":"Fixed login check","input_tokens":1200,"output_tokens":300,"cost_usd":0.004,"at":"'"$(date -u +%FT%TZ)"'"}' >> "$TRACELET_EVENTS"
```

| Field | Notes |
|---|---|
| `at` | RFC 3339 timestamp (recommended; defaults to session end) |
| `agent` | Agent name shown by tracelet (first non-empty value wins) |
| `kind` | `prompt`, `reply`, `thought`, `command`, `edit`, `read`, `search`, `tool` |
| `tool`, `summary`, `path` | What happened (`path` may be absolute or repo-relative) |
| `failed`, `exit_code`, `duration_ms` | Outcome (`exit_code != 0` implies `failed`) |
| `output` | Bounded output snippet (up to 4 KB, e.g. stderr on failure or full reply text) |
| `subagent` | Subagent name or ID when the action came from a subagent |
| `model`, `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_write_tokens`, `cost_usd` | Model, token usage, and cost (lines without `kind` contribute usage/cost only) |

`$TRACELET_SESSION` holds the session ID. `tracelet rescan [id]` re-reads
Claude Code transcripts for an existing session (preserving `$TRACELET_EVENTS`
entries).

Limits: if two Claude Code sessions work in the same repo at the same time,
both match the session window. Codex, Aider and others need `$TRACELET_EVENTS`
until they have native readers.

## How it works

1. **Before** the session starts, tracelet copies `.git/index` (preserving its
   mtime so git's racy-git check stays accurate) into a *temporary* git index,
   stages your whole working tree (tracked and untracked files, respecting
   `.gitignore`), and writes a commit.
2. **During** the session, tracelet watches non-ignored directories via
   `fsnotify`. When a file stays quiet for 300ms, its content is stored as a
   git blob and diffed against its previous version for per-step `+/-` counts.
   Write bursts collapse into one step; `touch` and ephemeral temp files are
   dropped. `.git` and gitignored paths (such as `node_modules/`) are skipped.
   Every 2 seconds the new blobs are pinned under
   `refs/tracelet/<id>/timeline`, so a session that is killed keeps its
   timeline, and `git gc` or `git prune` can't remove it while the agent works.
3. With `tracelet run`, the agent stays attached to your terminal and receives
   `Ctrl+C` directly; tracelet stays alive to finish recording and exits with
   the wrapped command's exit code. With `tracelet watch`, `Ctrl+C` cleanly
   ends the watch session.
4. **After** the session ends, tracelet takes a second snapshot, saves changed
   files and timeline steps to SQLite, pins the last per-step blobs, collects
   transcripts, and prints broken rules,
   possible loops, and the summary.

Your git index, branches, stash, and working tree are never modified. Snapshots
are ordinary commits pinned under `refs/tracelet/<id>/{before,after}` (and the
timeline's contents under `refs/tracelet/<id>/timeline`), so `git gc` keeps
them and `git push` ignores them.

### Limits of the timeline

- The file watcher records *file* changes. Prompts, assistant reasoning,
  commands, error outputs, tokens, and cost come from agent transcripts (see
  [Transcripts](#transcripts)).
- On Linux each watched directory uses one inotify watch; large repos may need
  a higher `fs.inotify.max_user_watches`. On macOS `kqueue` holds a file
  descriptor per watched entry. If the watcher cannot start, tracelet warns and
  still records before/after snapshots and transcripts.
- In `tracelet run`, `--no-watch` disables the live file timeline and records
  only the before/after diff.

## Storage

Sessions live in `~/.local/share/tracelet/tracelet.db` (or
`$XDG_DATA_HOME/tracelet/`). Set `TRACELET_DB` to use a different database path.
Existing databases migrate automatically when you upgrade tracelet.

To remove all snapshot refs from a repo:

```bash
git for-each-ref --format='delete %(refname)' refs/tracelet | git update-ref --stdin
```

## Send sessions to Maple

Export is off unless you ask for it. tracelet never opens a network
connection on its own. A session stays in the local database until you send
it, and you can point that export at any OTLP backend.
[Maple](https://github.com/MapleTechLabs/maple) is the one the spans are
shaped for.

### Local Maple

```bash
brew install Makisuo/tap/maple
maple start
```

`maple start` listens for OTLP/HTTP on port 4318 and opens a dashboard.

```bash
export OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318
tracelet export --otlp          # latest session in this repo
tracelet export --otlp 3        # session 3
```

The Go SDK's default endpoint is HTTPS, so the `http://` URL matters for a
local Maple. `--otlp-endpoint` sets it for one command:

```bash
tracelet export --otlp --otlp-endpoint http://localhost:4318
```

To send a session as it finishes, pass `--otlp` to `run` or `watch`:

```bash
tracelet run --otlp -- claude
tracelet watch --otlp
```

Or turn it on until you turn it off. In
`~/.config/tracelet/config.yml` (`$XDG_CONFIG_HOME/tracelet/config.yml`, or
the file named by `TRACELET_CONFIG`):

```yaml
export:
  otlp: true
  # optional; OTEL_EXPORTER_OTLP_* environment variables win
  endpoint: http://localhost:4318
  protocol: http/protobuf   # http/protobuf, http/json, or grpc
  service_name: tracelet
```

`TRACELET_OTLP=1` does the same for one shell. `TRACELET_OTLP=0` or
`--otlp=false` turns it off for that command even when the file enables it.

### maple.dev

Create an ingest key, then:

```bash
export OTEL_EXPORTER_OTLP_ENDPOINT=https://ingest.maple.dev
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer <key>"
tracelet export --otlp
```

### What is sent

One trace per session:

- The **session** is the root span (`invoke_agent`), with the repo, branch,
  label, agent, model, exit code, files changed, insertions, deletions,
  tokens and cost.
- Each **turn** is a child span (`chat`) with that turn's prompt and reply
  (both truncated), tokens and cost.
- **Commands, tool calls, subagent runs and file edits** are child spans
  with their real start and end. A failed command is a span error and
  carries its exit code and a truncated output snippet. A file edit carries
  the path and the `+`/`-` counts.
- **Possible loops** and **broken repo rules** are span events on the
  session and on the steps they involve. The same findings are logs, so
  Maple can alert on them. Metrics cover token usage, how long the session
  ran, cost and command failures.

File contents and diffs are not included. Prompts, command lines and outputs
are truncated. `gen_ai.usage.input_tokens` follows the OpenTelemetry
convention and includes cached tokens; `tracelet.tokens.input` is the
uncached input `tracelet show` prints.

| Variable | Meaning |
|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Where to send. Local Maple is `http://localhost:4318`. Hosted Maple is `https://ingest.maple.dev`. |
| `OTEL_EXPORTER_OTLP_HEADERS` | Extra headers, such as `Authorization=Bearer <key>`. |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/protobuf` (the default), `http/json`, or `grpc`. |
| `OTEL_SERVICE_NAME` | Resource `service.name`. Defaults to `tracelet`. |
| `OTEL_RESOURCE_ATTRIBUTES` | Extra resource attributes. |

`--otlp-endpoint` and `--otlp-protocol` override the endpoint and protocol
for one command. A flag wins over the environment, and the environment wins
over the config file. Put keys in the environment rather than the file.
`http/json` encodes traces as JSON; metrics and logs stay protobuf, which is
all the Go SDK's metrics and logs exporters speak.

If the collector is down the export fails after a short timeout.
`tracelet export` exits with an error. `tracelet run` and `tracelet watch`
still finish the session and keep the agent's exit code; they print the
export error and leave the recording in the local database.

## Roadmap

- [x] `run` / `ls` / `show` / `diff` with before/after git snapshots
- [x] `tracelet watch` for GUI and IDE agents (Claude Desktop, Cursor, Windsurf)
- [x] File-change timeline during a session (`fsnotify` + git blobs)
- [x] Agent transcripts: Claude Code (including subagents, failure outputs, reasoning, per-turn cost) and `$TRACELET_EVENTS`
- [x] Turn grouping & causal action → file-step attribution
- [x] Loop detection: reverts, same-line rewrites, ping-pong, churn, repeated failing commands (`same error`), refetch of the same URL/query
- [x] Interactive TUI (Bubble Tea) with split-pane live preview & `Turns` tab
- [x] Repo rules (`.tracelet.yml`)
- [x] Live alerts while the agent runs, to you and to Claude Code (`tracelet hook`)
- [x] Follow a running session live in the TUI and web UI
- [x] `tracelet view`: local web UI in TypeScript
- [x] Releases via GoReleaser and Homebrew
- [x] `tracelet pr`: summarize a branch's agent sessions on its pull request
- [x] Opt-in OTLP export (`tracelet export --otlp`, and `--otlp` on `run` / `watch`) for Maple and any OTLP backend
- [ ] Expanded silent-failure detectors (bad tool calls, lost context, stall spirals)
- [ ] Native transcript readers for Codex CLI and Aider, plus local OTLP receiver

## Development

```bash
make test
make build
```

The web UI is TypeScript in `web/`, bundled with esbuild into
`internal/web/dist/` (committed so `go install` needs no Node). After changing
`web/`, rebuild with Node 22+:

```bash
make web                  # npm ci, typecheck, tests, build
cd web && npm run watch   # rebuild on save while developing
```

### Docs and website

The landing page and docs live in `site/` (Next.js static export, published to
GitHub Pages on pushes to `main` touching `site/` or `README.md`):

```bash
make site-dev     # http://localhost:3000
make site         # npm ci, typecheck, static export into site/out (+ llms.txt)
```

- **Docs pages** are generated directly from this `README.md` (split at `##`
  headings by `site/lib/docs.ts`), so edit `README.md` rather than duplicating
  prose in `site/`.
- **Command reference** is generated from Cobra into `site/content/commands.json`.
  After changing any command, flag, or help text, run `make docs-ref` (CI's
  `TestReference` fails until you do).
- **LLM docs:** `site` builds `llms.txt` and `llms-full.txt` alongside the
  static export so AI coding agents can read the docs cleanly.

### Releasing

Releases are built by [GoReleaser](https://goreleaser.com) from
`.goreleaser.yaml`. Pushing a version tag runs `.github/workflows/release.yml`,
which tests, builds binaries for Linux, macOS, and Windows (amd64/arm64), and
publishes a GitHub release + Homebrew cask to
[dyeyyyccc/homebrew-tap](https://github.com/dyeyyyccc/homebrew-tap):

```bash
git tag v0.2.0
git push origin v0.2.0
```

`make release-snapshot` runs a local dry run without publishing.

### Layout

```
main.go                     entry point, exit-code passthrough
cmd/                        cobra commands (run, watch, ls, show, export, diff, pr, rescan, rules, hook, tui, view)
internal/snapshot/          git snapshots via a temporary index
internal/watch/             file-change timeline (fsnotify + git blobs)
internal/loops/             loop detection over the timeline and commands
internal/rules/             repo rules from .tracelet.yml
internal/live/              live loop and rule alerts during a session
internal/transcript/        agent transcript readers (Claude Code, $TRACELET_EVENTS)
internal/store/             SQLite persistence and schema migrations (pure Go, no cgo)
internal/prsummary/         `pr`'s Markdown summary and which sessions belong to a branch
internal/report/            merged timeline, turns, causal links, loops, rules and diffs
internal/tui/               interactive browser (Bubble Tea) with split-pane live preview
internal/web/               `view`'s HTTP server and JSON API; embeds dist/
web/                        the web UI (TypeScript, built into internal/web/dist)
site/                       the landing page & docs (Next.js), published to GitHub Pages
internal/otlp/              opt-in OpenTelemetry export of a session
internal/format/            text formatting shared by the CLI and TUI
internal/gitx/              shared helper for running git
```

## License

MIT. See [LICENSE](LICENSE).
