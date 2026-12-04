package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dyeyyyccc/tracelet/internal/live"
	"github.com/dyeyyyccc/tracelet/internal/loops"
)

func hookCall(t *testing.T, inbox, event string) string {
	t.Helper()
	var out bytes.Buffer
	in := `{"session_id":"s","hook_event_name":"` + event + `","tool_name":"Bash"}`
	if err := runHook(strings.NewReader(in), &out, inbox); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestHookDeliversEachAlertOnce(t *testing.T) {
	dir := t.TempDir()
	box := &live.Inbox{Dir: dir}

	if got := hookCall(t, dir, "PostToolUse"); got != "" {
		t.Fatalf("empty inbox: %q", got)
	}
	if got := hookCall(t, "", "PostToolUse"); got != "" {
		t.Fatalf("outside a session: %q", got)
	}

	box.Put(live.Alert{Severity: loops.High, Text: "`go test ./...`: failed 3 times (exit 1) and never passed"})
	box.Put(live.Alert{Rule: "gate-lowered", Text: "eval/suite.ts: lowered 0.83 → 0.80: min: 0.80", Message: "Don't lower a threshold."})

	if got := hookCall(t, dir, "Stop"); got != "" {
		t.Fatalf("events tracelet doesn't answer leave alerts waiting: %q", got)
	}

	var resp struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(hookCall(t, dir, "PostToolUse")), &resp); err != nil {
		t.Fatal(err)
	}
	ctx := resp.HookSpecificOutput.AdditionalContext
	if resp.HookSpecificOutput.HookEventName != "PostToolUse" ||
		!strings.Contains(ctx, "- Possible loop: `go test ./...`: failed 3 times") ||
		!strings.Contains(ctx, `- Broke the repo rule "gate-lowered" (.tracelet.yml): eval/suite.ts: lowered 0.83 → 0.80`) ||
		!strings.Contains(ctx, "The rule says: Don't lower a threshold.") ||
		!strings.Contains(ctx, "try a different approach") || !strings.Contains(ctx, "Undo changes that break a repo rule") {
		t.Fatalf("got %+v", resp)
	}
	if got := hookCall(t, dir, "UserPromptSubmit"); got != "" {
		t.Fatalf("already delivered: %q", got)
	}
	if n := box.Delivered(); n != 2 {
		t.Fatalf("delivered %d", n)
	}
}

func TestHookParallelCallsNeverDuplicate(t *testing.T) {
	dir := t.TempDir()
	box := &live.Inbox{Dir: dir}
	for i := 0; i < 50; i++ {
		box.Put(live.Alert{Text: "x"})
	}
	var mu sync.Mutex
	total := 0
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			alerts, _ := live.Claim(dir)
			mu.Lock()
			total += len(alerts)
			mu.Unlock()
		}()
	}
	wg.Wait()
	if total != 50 {
		t.Fatalf("delivered %d alerts, want each of 50 once", total)
	}
}

func TestInstallKeepsOtherSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".claude", "settings.local.json")
	os.MkdirAll(filepath.Dir(path), 0o755)
	before := `{
  "permissions": {"allow": ["Bash(npm test)"]},
  "hooks": {
    "PostToolUse": [
      {"matcher": "Edit|Write", "hooks": [{"type": "command", "command": "npx prettier --write", "timeout": 30}]}
    ]
  },
  "model": "some-model"
}`
	os.WriteFile(path, []byte(before), 0o644)

	changed, err := installHook(path, "tracelet hook")
	if err != nil || !changed {
		t.Fatalf("install: %v %v", changed, err)
	}
	if changed, err := installHook(path, "/opt/bin/tracelet hook"); err != nil || changed {
		t.Fatalf("second install should be a no-op: %v %v", changed, err)
	}

	s, err := readSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if s["model"] != "some-model" || s["permissions"] == nil {
		t.Fatalf("other settings lost: %v", s)
	}
	hooks := s["hooks"].(map[string]any)
	post := hooks["PostToolUse"].([]any)
	if len(post) != 2 || handlerCommand(groupHandlers(post[0])[0]) != "npx prettier --write" {
		t.Fatalf("PostToolUse: %v", post)
	}
	ours := post[1].(map[string]any)
	if ours["matcher"] != "*" || handlerCommand(groupHandlers(ours)[0]) != "tracelet hook" {
		t.Fatalf("ours: %v", ours)
	}
	if t30 := groupHandlers(post[0])[0].(map[string]any)["timeout"]; t30 != json.Number("30") {
		t.Fatalf("numbers should survive as written, got %v", t30)
	}
	if ups := hooks["UserPromptSubmit"].([]any); len(ups) != 1 {
		t.Fatalf("UserPromptSubmit: %v", ups)
	}

	changed, err = uninstallHook(path)
	if err != nil || !changed {
		t.Fatalf("uninstall: %v %v", changed, err)
	}
	s, _ = readSettings(path)
	hooks = s["hooks"].(map[string]any)
	if _, ok := hooks["UserPromptSubmit"]; ok {
		t.Fatalf("empty events should be removed: %v", hooks)
	}
	if post := hooks["PostToolUse"].([]any); len(post) != 1 || handlerCommand(groupHandlers(post[0])[0]) != "npx prettier --write" {
		t.Fatalf("the other hook should stay: %v", post)
	}
	if changed, _ := uninstallHook(path); changed {
		t.Fatal("second uninstall should be a no-op")
	}
}

func TestInstallIntoNewFileAndRemoveAll(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "settings.json")
	if changed, err := installHook(path, `"/path with space/tracelet" hook`); err != nil || !changed {
		t.Fatalf("%v %v", changed, err)
	}
	if changed, err := uninstallHook(path); err != nil || !changed {
		t.Fatalf("%v %v", changed, err)
	}
	s, _ := readSettings(path)
	if len(s) != 0 {
		t.Fatalf("want an empty settings object, got %v", s)
	}
}

func TestIsTraceletHook(t *testing.T) {
	for cmd, want := range map[string]bool{
		"tracelet hook":                    true,
		"/usr/local/bin/tracelet hook":     true,
		`"/path with space/tracelet" hook`: true,
		`C:\bin\tracelet.exe hook`:         true,
		"tracelet":                         false,
		"other-tool hook":                  false,
		"tracelet hook install":            false,
		"npx prettier --write":             false,
	} {
		if got := isTraceletHook(cmd); got != want {
			t.Errorf("%q: got %v", cmd, got)
		}
	}
}
