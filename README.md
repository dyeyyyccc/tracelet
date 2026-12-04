# tracelet

**See what your coding agent actually did to your codebase.**

`tracelet` wraps a coding agent session (Capy, Claude Code, Aider, Codex, or any
command), records a step-by-step timeline of every file it touched, reads the
agent's transcript for prompts, commands, tokens and cost, flags the spots
where it looks stuck in a loop, and snapshots your repo before and after.
It's a single Go binary with no account, server or cloud.

**Website:** https://dyeyyyccc.github.io/tracelet/ · **Docs:** https://dyeyyyccc.github.io/tracelet/docs/

```bash
tracelet run -l "fix login bug" -- claude    # record a session
tracelet ls                                  # list sessions in this repo
tracelet show                                # files, loops + timeline of the latest session
tracelet show -v                             # ... including reads, searches, other tools
tracelet diff 3 -- internal/auth             # full diff of session 3, filtered by path
tracelet diff 3 --step 2                     # just what step 2 of session 3 changed
tracelet tui                                 # browse sessions, timelines and diffs
tracelet view                                # the same in a local web UI
tracelet rules                               # check this repo's .tracelet.yml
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
      failed 3 times (exit 1) and never passed; edits to login.go in between
  ↻ login.go
      lines 3–6 rewritten 3 times in a row (steps 1, 2, 3)

Timeline
     +0:00  prompt    “fix the expired-token bug in login.go”
↻    +0:24  modified  login.go        +4 -1
↻    +0:51  ran       go test ./...   ✗ exit 1 · 4.1s
↻    +1:30  modified  login.go        +1 -1
↻    +1:58  ran       go test ./...   ✗ exit 1 · 3.9s
↻    +2:36  modified  login.go        +1 -1
↻    +3:05  ran       go test ./...   ✗ exit 1 · 4.0s
     +3:31  ran       golangci-lint run  ✓
```

## Loop detection

Agents often get stuck: they edit a function, run the tests, see the same
failure, and edit it again. tracelet looks for five patterns:

| Pattern | What it means | Severity |
|---|---|---|
| **revert** | A file went back to content it had earlier: the agent undid its own work | high |
| **rewrite** | 3+ edits in a row changed the same lines (within 2 lines) | medium; high at 4+ |
| **ping-pong** | 3+ round trips between the same two files, e.g. code ↔ test | medium |
| **churn** | 4+ edits, and the lines changed add up to 4× or more the file's net change | medium |
| **failing** | the same command failed 3+ times (needs a transcript) | high if it never passed afterwards, else medium |

These are hints, not verdicts: iterating on a file is normal, and the
thresholds aim to flag only patterns worth a second look. `tracelet run`
prints the top finding per file when the agent exits; `tracelet show` lists
all of them and marks the steps involved with `↻`.

Checks run when you view a session, so improvements to the detectors apply to
old sessions too.

### Live alerts

You don't have to wait for the agent to exit. While it runs, `tracelet run`
re-checks the session every time a file settles or the transcript grows, and
reports each new loop or broken [repo rule](#repo-rules) once, as soon as it
appears. A loop that gets worse (3 rewrites, then 4) is reported again.

```
tracelet (+7.0s): ↻ possible loop in cart.go: line 9 rewritten 3 times in a row (steps 1, 2, 3)
tracelet (+8.0s): ↻ possible loop in `go test ./...`: failed 3 times (exit 1) and never passed; edits to cart.go in between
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
- Possible loop: `go test ./...`: failed 3 times (exit 1) and never passed; edits to cart.go in between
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
in `run`, `show` and `tui`:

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

`tracelet tui` opens a full-screen browser over the same data:

```
 tracelet   Session #3 · fix expired token                                   ✗ 1
  claude-code (<model>) · 3m32s · 1 file +4 -1 · 1.4k output tokens · $0.37
  ↻ 2 possible loops · `go test ./...`: failed 3 times (exit 1) and never passed

  Timeline (8)   Files (1)   Rules (0)   Loops (2)

      +0:00  prompt    “fix the expired-token bug in login.go”
▸↻    +0:24  modified  login.go       +4 -1
 ↻    +0:51  ran       go test ./...  ✗ exit 1 · 4.1s
 ...
 ↑↓ move · enter diff/details · d full diff · v all tools: off · tab switch · esc back
```

- **Sessions list:** every session in the repo, newest first (`a` toggles all
  repos). It refreshes every second, so a session recorded in another
  terminal shows up while you watch, marked `● recording`.
- **Live sessions:** open a session that is still recording and it updates as
  the agent works: new file changes, commands and loop or rule marks appear
  within a second or two, and the cursor follows the newest step unless you
  move it. When the agent exits, the view switches to the final report. A
  session whose recorder was killed shows as `unfinished`.
- **Timeline:** press `enter` on a file step to see just that step's diff, or
  on a prompt or command to see it in full with its exit code and duration.
  `v` also shows reads, searches and other tool calls.
- **Files:** the whole session's diff for one file.
- **Rules:** the repo rules the session broke; `enter` jumps to the step.
- **Loops:** `enter` jumps to the first timeline step involved in a finding.
- `d` opens the full session diff from anywhere in a session. Diffs scroll
  with `↑↓`, `pgup`/`pgdn`, `g`/`G`. `esc` goes back and `q` quits.

`tracelet tui 3` opens session 3 directly. Outside a git repo, use
`tracelet tui --all`.

The step diffs come from the timeline's git blobs, so `tracelet diff 3 --step 2`
prints the same thing without the TUI.

## Web UI

`tracelet view` serves the same browser in your web browser, at
`http://127.0.0.1:4317`:

- **Sessions:** every session in the repo with its possible loops and broken
  rules, newest first, plus the last 7 days' runs, lines changed and spend.
  It refreshes every 2 seconds, so a session you start in another terminal
  appears while you watch, marked `recording`. `a` (or "all repos") lists
  every repo.
- **Live sessions:** open one that is still recording and it updates every
  second: steps, diffs, changes so far, and loop and rule findings appear as
  the agent works, and the selection follows the newest step unless you move
  it. It switches to the final report when the agent exits. A session whose
  recorder was killed shows as `unfinished`.
- **Session:** the timeline with each step's diff beside it; files with their
  net change; loop and rule findings that link to the steps involved; and the
  full diff (`d`). `v` shows reads, searches and other tool calls.
- Keys: `j`/`k` move, `enter` opens, `tab` or `1`–`4` switch tabs, `esc` goes
  back, `t` toggles the light and dark themes.

`tracelet view 3` opens session 3. `--port` picks the port (if 4317 is taken
and you didn't ask for it, a free one is used), `--no-open` skips opening the
browser, and `--all` starts on every repo, which also works outside a git repo.

It listens on 127.0.0.1 only, refuses requests addressed to any other host
name, and loads nothing from the network: fonts and code are in the binary.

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

## How it works

1. **Before** the agent starts, tracelet stages your whole working tree
   (tracked and untracked files, respecting `.gitignore`) into a *temporary*
   git index and writes it as a commit.
2. **During** the run, tracelet watches the repo for file changes. When a file
   has been quiet for 300ms, its content is stored as a git blob and diffed
   against the previous version, so every step gets its own `+/-` counts.
   Bursts of writes collapse into one step; `touch` and temp files that come
   and go are dropped. `.git` and gitignored paths (like `node_modules/`) are
   never watched.
3. The agent runs normally, attached to your terminal. Ctrl+C goes to the
   agent; tracelet stays alive to finish recording.
4. **After** it exits, tracelet takes a second snapshot and stores the changed
   files and the timeline in SQLite. The per-step file contents are pinned
   under `refs/tracelet/<id>/timeline` so `git gc` keeps them.

Your index, branches, stash and files are never modified. Snapshots are
ordinary commits kept alive by refs under `refs/tracelet/<id>/{before,after}`,
so `git gc` won't prune them, and a normal `git push` won't send them.

tracelet exits with the wrapped command's exit code, so it's safe in scripts.

### Limits of the timeline

- It shows *file* changes. Prompts, commands and tokens come from the agent's
  transcript when tracelet can read it (see [Transcripts](#transcripts)), not
  from the watcher.
- On Linux each watched directory uses one inotify watch. Very large repos may
  need a higher `fs.inotify.max_user_watches`. On macOS the watcher holds a
  file descriptor per watched file. If the watcher can't start, tracelet warns
  and records the session without a timeline.
- `--no-watch` turns the timeline off and keeps only the before/after diff.

## Transcripts

After the agent exits, tracelet looks for transcripts written during the
session and merges them into the timeline: prompts, shell commands with exit
codes and durations, file edits, and (with `-v`) reads, searches and other
tool calls. Token usage and cost appear in `show` and `ls`.

| Agent | How |
|---|---|
| **Claude Code** | Read from `~/.claude/projects/*/*.jsonl` (or `$CLAUDE_CONFIG_DIR`). Matched to the session by time window and the repo the agent worked in. Cost is Claude Code's own figure. |
| **Anything else** (Capy, scripts, hooks) | Append JSON lines to the file in `$TRACELET_EVENTS`, which tracelet sets for the wrapped command. |

```bash
# from inside an agent, wrapper or hook:
echo '{"kind":"command","summary":"go test ./...","exit_code":1,"duration_ms":3200,"at":"'"$(date -u +%FT%TZ)"'"}' >> "$TRACELET_EVENTS"
echo '{"model":"my-model","input_tokens":1200,"output_tokens":300,"cost_usd":0.004}' >> "$TRACELET_EVENTS"
```

Fields: `at` (RFC 3339, recommended), `agent`, `kind` (`prompt`, `command`,
`edit`, `read`, `search`, `tool`), `tool`, `summary`, `path`, `failed`,
`exit_code`, `duration_ms`, `model`, `input_tokens`, `output_tokens`,
`cache_read_tokens`, `cache_write_tokens`, `cost_usd`. `$TRACELET_SESSION`
holds the session ID.

`tracelet rescan [id]` reads Claude Code transcripts again for a session, for
example one recorded with an older version of tracelet.

Limits: if two Claude Code sessions work in the same repo at the same time,
both are attributed to the tracelet session. Codex, Aider and others need the
events file until they have a reader.

## Storage

Sessions live in `~/.local/share/tracelet/tracelet.db` (or
`$XDG_DATA_HOME/tracelet/`). Set `TRACELET_DB` to use a different file.

To remove all snapshot refs from a repo:

```bash
git for-each-ref --format='delete %(refname)' refs/tracelet | git update-ref --stdin
```

## Roadmap

- [x] `run` / `ls` / `show` / `diff` with before/after git snapshots
- [x] File-change timeline during a session (fsnotify)
- [x] Parse agent transcripts (Claude Code, plus an open events format)
- [ ] Readers for Codex CLI and Aider transcripts
- [x] Loop detection: reverts, same-line rewrites, ping-pong, churn
- [x] Interactive TUI (Bubble Tea)
- [x] Repo rules (`.tracelet.yml`)
- [x] Live alerts while the agent runs, to you and to the agent (Claude Code hook)
- [x] Follow a running session live in the TUI and the web UI
- [x] `tracelet view`: local web UI in TypeScript
- [x] Releases via GoReleaser and Homebrew

## Development

```bash
make test
make build
```

The web UI is TypeScript in `web/`, bundled with esbuild into
`internal/web/dist/`, which is committed so `go install` needs no Node.
After changing `web/`, rebuild it with Node 22+:

```bash
make web          # npm ci, typecheck, tests, build
cd web && npm run watch   # rebuild on save while developing
```

Its look comes from a design canvas in Doop ("tracelet view — web UI"):
the tokens at the top of `web/src/styles.css` and the builders in
`web/src/ui.ts` match the canvas's tokens and components.

### Releasing

Releases are built by [GoReleaser](https://goreleaser.com) from
`.goreleaser.yaml`. Pushing a version tag runs `.github/workflows/release.yml`,
which tests, builds binaries for Linux, macOS and Windows (amd64 and arm64),
and publishes a GitHub release with a changelog grouped by `feat:` / `fix:`:

```bash
git tag v0.1.0
git push origin v0.1.0
```

CI builds every target the same way on each push (without publishing), so a
broken release config shows up early. `make release-snapshot` does the same
locally if GoReleaser is installed.

The Homebrew cask is published to
[dyeyyyccc/homebrew-tap](https://github.com/dyeyyyccc/homebrew-tap). That needs
the tap repo and a `HOMEBREW_TAP_GITHUB_TOKEN` Actions secret: a fine-grained
personal access token with *Contents: read and write* on the tap repo. Without
the secret, releases still happen and the tap is skipped.

The landing page is a Next.js app in `site/`, designed on the same canvas
(page "Landing page"). It is exported as static files, and
`.github/workflows/pages.yml` publishes it to GitHub Pages on every push to
`main` that touches `site/`. Its screenshots come from an example repo, not a
real project.

```bash
make site-dev     # http://localhost:3000
make site         # npm ci, typecheck, static export into site/out
```

The docs pages on the site are this README, split at its `##` headings when
the site is built, so edit the README rather than the site. `site/lib/docs.ts`
maps each section to a page and sidebar group; a new section shows up on its
own under "More". Links to `#anchors` keep working across pages. The command
reference is generated from the CLI into `site/content/commands.json`: after
changing a command, a flag or its help text, run `make docs-ref` (a test fails
until you do).

Layout:

```
main.go                     entry point, exit-code passthrough
cmd/                        cobra commands (run, ls, show, diff, rescan, rules, hook, tui, view)
internal/snapshot/          git snapshots via a temporary index
internal/watch/             file-change timeline (fsnotify + git blobs)
internal/loops/             loop detection over the timeline
internal/rules/             repo rules from .tracelet.yml
internal/live/              live loop and rule alerts during a session
internal/transcript/        agent transcript readers (Claude Code, $TRACELET_EVENTS)
internal/store/             SQLite persistence (pure Go, no cgo)
internal/report/            loads a session and builds its timeline, loops and diffs
internal/tui/               interactive browser (Bubble Tea)
internal/web/               `view`'s HTTP server and JSON API; embeds dist/
web/                        the web UI (TypeScript, built into internal/web/dist)
site/                       the landing page (Next.js), published to GitHub Pages
internal/format/            text formatting shared by the CLI and TUI
internal/gitx/              shared helper for running git
```

## License

MIT. See [LICENSE](LICENSE).
