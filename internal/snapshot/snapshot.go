// Package snapshot records the state of a git working tree without touching
// the user's index, worktree or branches.
//
// A snapshot is a regular git commit built from a throwaway index: every
// tracked and untracked file (respecting .gitignore) is staged into a temp
// index, written as a tree, and wrapped in a commit. Pin keeps the commit
// alive under refs/tracelet/ so `git gc` does not prune it.
package snapshot

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
)

// ErrNotRepo is returned when the directory is not inside a git work tree.
var ErrNotRepo = errors.New("not inside a git repository")

// identity is used for snapshot commits so they work even when the user has
// no git identity configured.
var identity = []string{
	"GIT_AUTHOR_NAME=tracelet",
	"GIT_AUTHOR_EMAIL=tracelet@localhost",
	"GIT_COMMITTER_NAME=tracelet",
	"GIT_COMMITTER_EMAIL=tracelet@localhost",
}

// FileChange is one file that differs between two snapshots.
type FileChange struct {
	Path       string
	Status     string // A (added), M (modified), D (deleted), T (type change)
	Insertions int    // -1 for binary files
	Deletions  int    // -1 for binary files
}

// Binary reports whether git treated the file as binary.
func (f FileChange) Binary() bool { return f.Insertions < 0 }

// RepoRoot returns the top-level directory of the git work tree containing dir.
func RepoRoot(dir string) (string, error) {
	out, err := git(dir, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", ErrNotRepo
	}
	return strings.TrimSpace(out), nil
}

// Branch returns the short name of the branch checked out in the repo at
// root, or "" for a detached HEAD.
func Branch(root string) string {
	out, err := git(root, nil, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// Take snapshots the full working tree of the repo at root and returns the
// commit SHA. message becomes the commit message.
func Take(root, message string) (string, error) {
	realIndex, err := git(root, nil, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}

	tmp, err := os.CreateTemp("", "tracelet-index-*")
	if err != nil {
		return "", err
	}
	tmpIndex := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpIndex)

	// Seed the temp index from the real one so git can reuse its stat cache
	// instead of re-hashing every file. A missing index (fresh repo) is fine,
	// but git rejects an empty file, so remove it in that case.
	if err := copyFile(strings.TrimSpace(realIndex), tmpIndex); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		os.Remove(tmpIndex)
	}

	env := append([]string{"GIT_INDEX_FILE=" + tmpIndex}, identity...)
	if _, err := git(root, env, "add", "--all"); err != nil {
		return "", err
	}
	tree, err := git(root, env, "write-tree")
	if err != nil {
		return "", err
	}

	args := []string{"commit-tree", strings.TrimSpace(tree), "-m", message}
	if head, err := git(root, nil, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		args = append(args, "-p", strings.TrimSpace(head))
	}
	sha, err := git(root, env, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(sha), nil
}

// Pin points ref (e.g. "refs/tracelet/7/before") at sha so it survives gc.
func Pin(root, ref, sha string) error {
	_, err := git(root, nil, "update-ref", ref, sha)
	return err
}

// PinBlobs keeps a set of blobs (e.g. a session's per-step file contents)
// alive by wrapping them in a tree and commit pinned at ref. Each blob is
// stored under its own SHA as the file name, so duplicates collapse.
func PinBlobs(root, ref string, blobs []string, message string) error {
	seen := map[string]bool{}
	var tree strings.Builder
	for _, b := range blobs {
		if b == "" || seen[b] {
			continue
		}
		seen[b] = true
		fmt.Fprintf(&tree, "100644 blob %s\t%s\n", b, b)
	}
	if len(seen) == 0 {
		return nil
	}
	treeSHA, err := gitx.Run(root, nil, strings.NewReader(tree.String()), "mktree")
	if err != nil {
		return err
	}
	commit, err := gitx.Run(root, identity, nil, "commit-tree", strings.TrimSpace(treeSHA), "-m", message)
	if err != nil {
		return err
	}
	return Pin(root, ref, strings.TrimSpace(commit))
}

// Exists reports whether sha is present in the repo's object store.
func Exists(root, sha string) bool {
	_, err := git(root, nil, "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

// Changes lists files that differ between two snapshots.
func Changes(root, from, to string) ([]FileChange, error) {
	statusOut, err := git(root, nil, "diff", "--no-renames", "--name-status", "-z", from, to)
	if err != nil {
		return nil, err
	}
	numOut, err := git(root, nil, "diff", "--no-renames", "--numstat", "-z", from, to)
	if err != nil {
		return nil, err
	}

	// --name-status -z: STATUS\0PATH\0STATUS\0PATH\0...
	var changes []FileChange
	index := map[string]int{}
	fields := strings.Split(strings.TrimSuffix(statusOut, "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		index[fields[i+1]] = len(changes)
		changes = append(changes, FileChange{Status: fields[i], Path: fields[i+1]})
	}

	// --numstat -z: ADDED\tDELETED\tPATH\0 ("-" for binary files)
	for _, rec := range strings.Split(strings.TrimSuffix(numOut, "\x00"), "\x00") {
		parts := strings.SplitN(rec, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		i, ok := index[parts[2]]
		if !ok {
			continue
		}
		changes[i].Insertions = atoiOr(parts[0], -1)
		changes[i].Deletions = atoiOr(parts[1], -1)
	}
	return changes, nil
}

// Diff writes a unified diff between two snapshots to stdout. When stdout is
// a terminal git applies its own colors and pager, like a normal `git diff`.
func Diff(root, from, to string, paths []string, stdout, stderr io.Writer) error {
	args := append([]string{"diff", "--no-renames", from, to, "--"}, paths...)
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	cmd.Stdin = os.Stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

func atoiOr(s string, fallback int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return n
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	// Preserve the original index mtime so git's racy-git check still triggers
	// when a file is modified with the same size in the same second as the index.
	return os.Chtimes(dst, info.ModTime(), info.ModTime())
}

func git(dir string, env []string, args ...string) (string, error) {
	return gitx.Run(dir, env, nil, args...)
}
