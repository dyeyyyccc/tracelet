package cmd

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/otlp"
	"github.com/dyeyyyccc/tracelet/internal/snapshot"
	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/watch"
)

func TestWatchSessionRecordsChangesAndClaudeTranscript(t *testing.T) {
	repo := t.TempDir()
	// Resolve symlinks (macOS /var -> /private/var) so repo matches git rev-parse.
	if real, err := filepath.EvalSymlinks(repo); err == nil {
		repo = real
	}
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package main\n\nfunc f() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "init")

	dbPath := filepath.Join(t.TempDir(), "tracelet.db")
	claudeDir := filepath.Join(t.TempDir(), "claude")
	t.Setenv("TRACELET_DB", dbPath)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	t.Chdir(repo)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	started := make(chan *store.Session, 1)
	seenEvents := make(chan watch.Event, 16)
	done := make(chan error, 1)
	go func() {
		done <- watchSession(ctx, "claude desktop", "off", otlp.Settings{},
			func(s *store.Session) { started <- s },
			func(_ *store.Session, e watch.Event) { seenEvents <- e },
		)
	}()

	var sess *store.Session
	select {
	case sess = <-started:
	case err := <-done:
		t.Fatalf("watch exited early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for watch to start")
	}

	// Simulate an external GUI agent editing a.go and creating b.go.
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package main\n\nfunc f() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "b.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate Claude Desktop's Code tab writing a transcript to ~/.claude/projects/.
	ts1 := time.Now().Format(time.RFC3339Nano)
	ts2 := time.Now().Add(100 * time.Millisecond).Format(time.RFC3339Nano)
	records := []map[string]any{
		{
			"type": "user", "timestamp": ts1, "cwd": repo, "isSidechain": false,
			"message": map[string]any{"role": "user", "content": "update f to return 2"},
		},
		{
			"type": "assistant", "timestamp": ts1, "cwd": repo, "isSidechain": true, "agentId": "sub-1",
			"message": map[string]any{
				"id": "m1", "model": "claude-test", "role": "assistant",
				"content": []map[string]any{{"type": "tool_use", "id": "t1", "name": "Bash", "input": map[string]any{"command": "go test ./..."}}},
			},
		},
		{
			"type": "user", "timestamp": ts2, "cwd": repo, "isSidechain": true, "agentId": "sub-1",
			"message": map[string]any{
				"role":    "user",
				"content": []map[string]any{{"type": "tool_result", "tool_use_id": "t1", "is_error": true, "content": "Exit code 1\nFAIL TestF"}},
			},
		},
	}
	var lines strings.Builder
	for _, r := range records {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		lines.Write(b)
		lines.WriteByte('\n')
	}
	trPath := filepath.Join(claudeDir, "projects", "-test-repo", "session.jsonl")
	if err := os.MkdirAll(filepath.Dir(trPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trPath, []byte(lines.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	// Wait until both file changes settle and reach the live callback.
	gotPaths := map[string]bool{}
	deadline := time.After(5 * time.Second)
	for len(gotPaths) < 2 {
		select {
		case e := <-seenEvents:
			gotPaths[e.Path] = true
		case <-deadline:
			t.Fatalf("timed out waiting for file events; got %v", gotPaths)
		}
	}

	// Stop watching (as Ctrl+C does) and wait for clean shutdown.
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("watchSession returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for watch to finish")
	}

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	got, err := st.Get(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Label != "claude desktop" || len(got.Command) != 1 || got.Command[0] != "watch" {
		t.Errorf("session metadata = %+v", got)
	}
	if got.EndedAt == nil || got.ExitCode == nil || *got.ExitCode != 0 {
		t.Errorf("session not cleanly finished: ended=%v exit=%v", got.EndedAt, got.ExitCode)
	}
	if got.FilesChanged != 2 || got.AfterSHA == "" || !snapshot.Exists(repo, got.AfterSHA) {
		t.Errorf("unexpected session diff summary: files=%d after=%q", got.FilesChanged, got.AfterSHA)
	}

	events, err := st.Events(sess.ID)
	if err != nil || len(events) < 2 {
		t.Fatalf("events = %+v, err=%v", events, err)
	}
	actions, err := st.Actions(sess.ID)
	if err != nil || len(actions) != 2 {
		t.Fatalf("expected 2 Claude transcript actions, got %+v (err=%v)", actions, err)
	}
	if actions[0].Summary != "update f to return 2" {
		t.Errorf("prompt action = %+v", actions[0])
	}
	if actions[1].Subagent != "sub-1" || !actions[1].Failed || !strings.Contains(actions[1].Output, "FAIL TestF") {
		t.Errorf("subagent command action = %+v", actions[1])
	}
}

func TestWatchRejectsUnknownAlerts(t *testing.T) {
	repo := t.TempDir()
	c := exec.Command("git", "init", "-q")
	c.Dir = repo
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	t.Chdir(repo)

	err := watchSession(context.Background(), "", "bogus", otlp.Settings{}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "unknown value") {
		t.Fatalf("expected --alerts validation error, got %v", err)
	}
}
