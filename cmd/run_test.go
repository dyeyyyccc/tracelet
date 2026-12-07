package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/store"
)

// A step's content must survive `git prune` while the session is still
// running, and be pinned before the session ends (a session that is killed
// never reaches the final pin).
func TestStepContentsArePinnedWhileRecording(t *testing.T) {
	repo := t.TempDir()
	if real, err := filepath.EvalSymlinks(repo); err == nil {
		repo = real
	}
	git := func(args ...string) (string, error) {
		c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		c.Dir = repo
		out, err := c.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	must := func(args ...string) string {
		t.Helper()
		out, err := git(args...)
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return out
	}
	must("init", "-q")
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644)
	must("add", ".")
	must("commit", "-qm", "init")

	t.Setenv("TRACELET_DB", filepath.Join(t.TempDir(), "tracelet.db"))
	t.Chdir(repo)
	old := pinStepsEvery
	pinStepsEvery = 50 * time.Millisecond
	defer func() { pinStepsEvery = old }()

	var id int64
	var waitErr string
	err := recordSession(sessionConfig{
		watchFiles: true, alerts: "off", command: []string{"agent"},
		onStart: func(s *store.Session) { id = s.ID },
		wait: func([]string) int {
			content := "a step the agent wrote\n"
			os.WriteFile(filepath.Join(repo, "a.txt"), []byte(content), 0o644)
			c := exec.Command("git", "hash-object", "--stdin")
			c.Stdin = strings.NewReader(content)
			out, err := c.Output()
			if err != nil {
				waitErr = err.Error()
				return 1
			}
			blob := strings.TrimSpace(string(out))

			// The session's timeline ref names each pinned blob by its SHA.
			ref := fmt.Sprintf("refs/tracelet/%d/timeline:%s", id, blob)
			deadline := time.Now().Add(10 * time.Second)
			for {
				if _, err := git("cat-file", "-e", ref); err == nil {
					break
				}
				if time.Now().After(deadline) {
					waitErr = "the step was not pinned while the session ran"
					return 1
				}
				time.Sleep(20 * time.Millisecond)
			}
			if out, err := git("prune", "--expire=now"); err != nil {
				waitErr = "git prune: " + out
				return 1
			}
			if _, err := git("cat-file", "-e", blob); err != nil {
				waitErr = "git prune removed the step's content mid-session"
				return 1
			}
			return 0
		},
	})
	if waitErr != "" {
		t.Fatal(waitErr)
	}
	if err != nil {
		t.Fatal(err)
	}
}
