# tracelet

**See what your coding agent actually did to your codebase.**

`tracelet` wraps a coding agent session (Capy, Claude Code, Aider, Codex, or any
command), records a step-by-step timeline of every file it touched, and
snapshots your repo before and after. It's a single Go binary with no account,
server or cloud.

```bash
tracelet run -l "fix login bug" -- claude   # record a session
tracelet ls                                  # list sessions in this repo
tracelet show                                # files + timeline of the latest session
tracelet diff 3 -- internal/auth             # full diff of session 3, filtered by path
```

```
$ tracelet show
Session #1  fix login bug
  command   claude
  duration  3m12s
  exit      ✗ 1
  changes   3 files +7 -2

  created   internal/token.go  +3 -0
  modified  login.go           +4 -1   4 edits
  deleted   notes.txt          +0 -1

Timeline
    +0:04  modified  login.go           +3 -1
    +0:31  created   internal/token.go  +3 -0
    +1:10  modified  login.go           +1 -0
    +1:52  modified  login.go           +1 -1
    +2:40  modified  login.go           +1 -1
    +3:05  deleted   notes.txt          +0 -1
```

`4 edits` on one file is often a sign the agent was stuck in an
edit → test → fail loop.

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
   files and the timeline in SQLite.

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
- [ ] Loop detection: repeated edit→test→fail cycles on the same file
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
internal/store/             SQLite persistence (pure Go, no cgo)
internal/gitx/              shared helper for running git
```
