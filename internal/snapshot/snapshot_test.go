package snapshot

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
)

func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "git", "init", "-q")
	return dir
}

func run(t *testing.T, dir string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), identity...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotCapturesTrackedUntrackedAndDeleted(t *testing.T) {
	repo := newRepo(t)
	write(t, repo, "keep.go", "package a\n")
	write(t, repo, "edit.go", "line1\n")
	write(t, repo, "remove.go", "bye\n")
	write(t, repo, ".gitignore", "*.log\n")
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-q", "-m", "init")

	before, err := Take(repo, "before")
	if err != nil {
		t.Fatal(err)
	}

	write(t, repo, "edit.go", "line1\nline2\nline3\n")
	write(t, repo, "pkg/new.go", "new\n") // untracked, in a new dir
	write(t, repo, "debug.log", "ignored\n")
	if err := os.Remove(filepath.Join(repo, "remove.go")); err != nil {
		t.Fatal(err)
	}

	after, err := Take(repo, "after")
	if err != nil {
		t.Fatal(err)
	}
	changes, err := Changes(repo, before, after)
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]FileChange{}
	for _, c := range changes {
		got[c.Path] = c
	}
	want := map[string]FileChange{
		"edit.go":    {Path: "edit.go", Status: "M", Insertions: 2, Deletions: 0},
		"pkg/new.go": {Path: "pkg/new.go", Status: "A", Insertions: 1, Deletions: 0},
		"remove.go":  {Path: "remove.go", Status: "D", Insertions: 0, Deletions: 1},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d changes %v, want %d", len(got), changes, len(want))
	}
	for path, w := range want {
		if got[path] != w {
			t.Errorf("%s: got %+v, want %+v", path, got[path], w)
		}
	}
}

func TestSnapshotLeavesUserStateUntouched(t *testing.T) {
	repo := newRepo(t)
	write(t, repo, "a.txt", "a\n")
	run(t, repo, "git", "add", "a.txt")
	run(t, repo, "git", "commit", "-q", "-m", "init")
	write(t, repo, "staged.txt", "s\n")
	run(t, repo, "git", "add", "staged.txt")
	write(t, repo, "untracked.txt", "u\n")

	statusBefore := gitOut(t, repo, "status", "--porcelain")
	headBefore := gitOut(t, repo, "rev-parse", "HEAD")

	if _, err := Take(repo, "snap"); err != nil {
		t.Fatal(err)
	}

	if s := gitOut(t, repo, "status", "--porcelain"); s != statusBefore {
		t.Errorf("git status changed:\nbefore:\n%s\nafter:\n%s", statusBefore, s)
	}
	if h := gitOut(t, repo, "rev-parse", "HEAD"); h != headBefore {
		t.Errorf("HEAD moved from %s to %s", headBefore, h)
	}
}

func TestSnapshotInEmptyRepo(t *testing.T) {
	repo := newRepo(t) // no commits, no index
	write(t, repo, "first.txt", "hello\n")
	sha, err := Take(repo, "snap")
	if err != nil {
		t.Fatal(err)
	}
	if !Exists(repo, sha) {
		t.Fatal("snapshot commit missing")
	}
}

func TestPinSurvivesGC(t *testing.T) {
	repo := newRepo(t)
	write(t, repo, "a.txt", "a\n")
	sha, err := Take(repo, "snap")
	if err != nil {
		t.Fatal(err)
	}
	if err := Pin(repo, "refs/tracelet/1/before", sha); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "git", "gc", "-q", "--prune=now")
	if !Exists(repo, sha) {
		t.Fatal("pinned snapshot was pruned")
	}
}

func TestRepoRootOutsideRepo(t *testing.T) {
	if _, err := RepoRoot(t.TempDir()); err != ErrNotRepo {
		t.Fatalf("got %v, want ErrNotRepo", err)
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(dir, nil, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPinBlobsSurvivesGC(t *testing.T) {
	repo := newRepo(t)
	var blobs []string
	for _, content := range []string{"v1\n", "v2\n", "v1\n"} {
		sha, err := gitx.Run(repo, nil, strings.NewReader(content), "hash-object", "-w", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		blobs = append(blobs, strings.TrimSpace(sha))
	}
	if err := PinBlobs(repo, "refs/tracelet/1/timeline", append(blobs, ""), "timeline"); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "git", "gc", "-q", "--prune=now")
	for _, b := range blobs {
		if _, err := gitx.Run(repo, nil, nil, "cat-file", "-e", b); err != nil {
			t.Errorf("blob %s was pruned", b)
		}
	}
	if err := PinBlobs(repo, "refs/tracelet/2/timeline", nil, "empty"); err != nil {
		t.Errorf("no blobs should be a no-op, got %v", err)
	}
}
