# tracelet

**See what your coding agent actually did to your codebase.**

`tracelet` wraps a coding agent session (Capy, Claude Code, Aider, Codex, or any
command), records a step-by-step timeline of every file it touched, flags the
spots where it looks stuck in a loop, and snapshots your repo before and after.
It's a single Go binary with no account, server or cloud.

```bash
tracelet run -l "fix login bug" -- claude   # record a session
tracelet ls                                  # list sessions in this repo
tracelet show                                # files + timeline of the latest session
tracelet diff 3 -- internal/auth             # full diff of session 3, filtered by path
```

```
$ tracelet show
Session #3  fix expired token
  command   claude
  duration  4m02s
  exit      ✗ 1
  changes   1 file +1 -1

  modified  login_test.go  +1 -1   4 edits

Possible loops
  ↻ login.go
      lines 6–8 rewritten 5 times in a row (steps 1, 3, 5, 7, 9)
      step 9 went back to its original content, undoing the edits in between
  ↻ login_test.go
      line 5 rewritten 4 times in a row (steps 2, 4, 6, 8)
      8 lines changed across 4 edits, but only 2 lines differ from where it started
  ↻ login.go ↔ login_test.go
      switched back and forth 4 times (steps 1–9)

Timeline
↻    +0:00  modified  login.go       +3 -0
↻    +0:31  modified  login_test.go  +1 -1
↻    +1:02  modified  login.go       +1 -1
     ...
↻    +4:02  modified  login.go       +0 -3
```

## Loop detection

Agents often get stuck: they edit a function, run the tests, see the same
failure, and edit it again. tracelet looks for four patterns in the timeline:

| Pattern | What it means | Severity |
|---|---|---|
| **revert** | A file went back to content it had earlier: the agent undid its own work | high |
| **rewrite** | 3+ edits in a row changed the same lines (within 2 lines) | medium; high at 4+ |
| **ping-pong** | 3+ round trips between the same two files, e.g. code ↔ test | medium |
| **churn** | 4+ edits, and the lines changed add up to 4× or more the file's net change | medium |

These are hints, not verdicts: iterating on a file is normal, and the
thresholds aim to flag only patterns worth a second look. `tracelet run`
prints the top finding per file when the agent exits; `tracelet show` lists
all of them and marks the steps involved with `↻`.

Checks run when you view a session, so improvements to the detectors apply to
old sessions too.

## Install

```bash
go install github.com/dyeyyyccc/tracelet@latest
```

Or from source: `make build` puts the binary in `bin/tracelet`.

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

- It shows *file* changes, not the agent's reasoning or the commands it ran.
  Transcript parsing (prompts, tool calls, tokens) is on the roadmap.
- On Linux each watched directory uses one inotify watch. Very large repos may
  need a higher `fs.inotify.max_user_watches`. On macOS the watcher holds a
  file descriptor per watched file. If the watcher can't start, tracelet warns
  and records the session without a timeline.
- `--no-watch` turns the timeline off and keeps only the before/after diff.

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
- [ ] Parse agent transcripts (prompts, tool calls, tokens, cost)
- [x] Loop detection: reverts, same-line rewrites, ping-pong, churn
- [ ] Interactive TUI (Bubble Tea)
- [ ] `tracelet view`: local web UI in TypeScript
- [ ] Releases via GoReleaser and Homebrew

## Development

```bash
make test
make build
```

Layout:

```
main.go                     entry point, exit-code passthrough
cmd/                        cobra commands (run, ls, show, diff)
internal/snapshot/          git snapshots via a temporary index
internal/watch/             file-change timeline (fsnotify + git blobs)
internal/loops/             loop detection over the timeline
internal/store/             SQLite persistence (pure Go, no cgo)
internal/gitx/              shared helper for running git
```
