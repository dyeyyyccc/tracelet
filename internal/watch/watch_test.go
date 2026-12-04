package watch

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const settle = 40 * time.Millisecond

// setup creates a repo with the given files committed and starts a recorder
// using HEAD as the baseline.
func setup(t *testing.T, files map[string]string) (string, *Recorder) {
	t.Helper()
	repo := t.TempDir()
	git(t, repo, "init", "-q")
	for name, content := range files {
		write(t, repo, name, content)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
	rec, err := Start(repo, "HEAD", Options{Settle: settle})
	if err != nil {
		t.Fatal(err)
	}
	return repo, rec
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func write(t *testing.T, repo, name, content string) {
	t.Helper()
	path := filepath.Join(repo, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// quiet waits long enough for pending changes to settle into events.
func quiet() { time.Sleep(4 * settle) }

// summary renders events as "kind path +i -d" lines for easy comparison.
func summary(events []Event) string {
	var b strings.Builder
	for _, e := range events {
		fmt.Fprintf(&b, "%s %s +%d -%d\n", e.Kind, e.Path, e.Insertions, e.Deletions)
	}
	return b.String()
}

func expect(t *testing.T, rec *Recorder, want string) []Event {
	t.Helper()
	events, warnings := rec.Stop()
	if len(warnings) > 0 {
		t.Errorf("warnings: %v", warnings)
	}
	if got := summary(events); got != want {
		t.Errorf("events:\n%s\nwant:\n%s", got, want)
	}
	return events
}

func TestRecordsCreateModifyDeleteInOrder(t *testing.T) {
	repo, rec := setup(t, map[string]string{"login.go": "a\nb\n", "notes.txt": "x\n"})

	write(t, repo, "login.go", "a\nB\nc\n")
	quiet()
	write(t, repo, "token.go", "t\n")
	quiet()
	os.Remove(filepath.Join(repo, "notes.txt"))
	quiet()

	events := expect(t, rec, "modified login.go +2 -1\ncreated token.go +1 -0\ndeleted notes.txt +0 -1\n")
	if events[0].Blob == "" || events[2].Blob != "" {
		t.Errorf("blobs: modified should have one, deleted should not: %+v", events)
	}
	if !events[0].At.Before(events[1].At) || !events[1].At.Before(events[2].At) {
		t.Error("events are not in time order")
	}
}

func TestBurstOfWritesIsOneEvent(t *testing.T) {
	repo, rec := setup(t, map[string]string{"main.go": "v0\n"})
	for i := 1; i <= 10; i++ {
		write(t, repo, "main.go", fmt.Sprintf("v%d\n", i))
	}
	quiet()
	expect(t, rec, "modified main.go +1 -1\n")
}

func TestRepeatedEditsAreSeparateSteps(t *testing.T) {
	repo, rec := setup(t, map[string]string{"auth.go": "1\n"})
	for _, v := range []string{"1\n2\n", "1\n2\n3\n", "1\n3\n"} {
		write(t, repo, "auth.go", v)
		quiet()
	}
	expect(t, rec, "modified auth.go +1 -0\nmodified auth.go +1 -0\nmodified auth.go +0 -1\n")
}

func TestNewNestedDirectory(t *testing.T) {
	repo, rec := setup(t, nil)
	write(t, repo, "internal/api/v2/handler.go", "h\n")
	quiet()
	expect(t, rec, "created internal/api/v2/handler.go +1 -0\n")
}

func TestRenamedDirectory(t *testing.T) {
	repo, rec := setup(t, map[string]string{"old/a.go": "a\n", "old/b.go": "b\n"})
	if err := os.Rename(filepath.Join(repo, "old"), filepath.Join(repo, "new")); err != nil {
		t.Fatal(err)
	}
	quiet()
	events, _ := rec.Stop()
	got := summary(events)
	for _, line := range []string{"created new/a.go", "created new/b.go", "deleted old/a.go", "deleted old/b.go"} {
		if !strings.Contains(got, line) {
			t.Errorf("missing %q in:\n%s", line, got)
		}
	}
}

func TestIgnoredPathsAndGitDirAreSkipped(t *testing.T) {
	repo, rec := setup(t, map[string]string{".gitignore": "*.log\nnode_modules/\n"})
	write(t, repo, "debug.log", "noise\n")
	write(t, repo, "node_modules/pkg/index.js", "x\n")
	write(t, repo, "src/app.ts", "app\n")
	git(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "touch .git")
	quiet()
	expect(t, rec, "created src/app.ts +1 -0\n")
}

func TestTouchWithoutContentChangeIsIgnored(t *testing.T) {
	repo, rec := setup(t, map[string]string{"same.go": "s\n"})
	write(t, repo, "same.go", "s\n")
	now := time.Now()
	os.Chtimes(filepath.Join(repo, "same.go"), now, now)
	quiet()
	expect(t, rec, "")
}

func TestTempFileCreatedAndRemovedIsIgnored(t *testing.T) {
	repo, rec := setup(t, nil)
	tmp := filepath.Join(repo, "tmp.swp")
	os.WriteFile(tmp, []byte("x"), 0o644)
	os.Remove(tmp)
	quiet()
	expect(t, rec, "")
}

func TestStopFlushesUnsettledChanges(t *testing.T) {
	repo, rec := setup(t, nil)
	write(t, repo, "last.go", "l\n")
	// No quiet(): Stop must still pick this up.
	expect(t, rec, "created last.go +1 -0\n")
}
