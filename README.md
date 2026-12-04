# tracelet

**See what your coding agent actually did to your codebase.**

`tracelet` wraps a coding agent session (Capy, Claude Code, Aider, Codex, or any
command), snapshots your repo before and after, and lets you inspect every file
it touched. It's a single Go binary with no account, server or cloud.

```bash
tracelet run -l "fix login bug" -- claude   # record a session
tracelet ls                                  # list sessions in this repo
tracelet show                                # files changed in the latest session
tracelet diff 3 -- internal/auth             # full diff of session 3, filtered by path
```

```
$ tracelet show 1
Session #1  fix login bug
  command   claude
  duration  3m12s
  exit      ✗ 3
  changes   3 files +4 -2

  added     internal/token.go  +1 -0
  modified  login.go           +3 -1
  deleted   notes.txt          +0 -1
```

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
2. The agent runs normally, attached to your terminal. Ctrl+C goes to the
   agent; tracelet stays alive to finish recording.
3. **After** it exits, tracelet takes a second snapshot and stores the list of
   changed files in SQLite.

Your index, branches, stash and files are never modified. Snapshots are
ordinary commits kept alive by refs under `refs/tracelet/<id>/{before,after}`,
so `git gc` won't prune them, and a normal `git push` won't send them.

tracelet exits with the wrapped command's exit code, so it's safe in scripts.

## Storage

Sessions live in `~/.local/share/tracelet/tracelet.db` (or
`$XDG_DATA_HOME/tracelet/`). Set `TRACELET_DB` to use a different file.

To remove all snapshot refs from a repo:

```bash
git for-each-ref --format='delete %(refname)' refs/tracelet | git update-ref --stdin
```

## Roadmap

- [x] `run` / `ls` / `show` / `diff` with before/after git snapshots
- [ ] File-change timeline during a session (fsnotify)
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
internal/store/             SQLite persistence (pure Go, no cgo)
```
