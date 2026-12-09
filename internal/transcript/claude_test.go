package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Synthetic records shaped like real Claude Code transcripts.
var (
	t0   = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	repo = "/work/app"
	win  = Window{Repo: repo, Start: t0, End: t0.Add(10 * time.Minute)}
)

func at(sec int) string { return t0.Add(time.Duration(sec) * time.Second).Format(time.RFC3339Nano) }

func userPrompt(sec int, text string, extra ...map[string]any) map[string]any {
	r := map[string]any{"type": "user", "timestamp": at(sec), "cwd": repo, "isSidechain": false,
		"message": map[string]any{"role": "user", "content": text}}
	for _, e := range extra {
		for k, v := range e {
			r[k] = v
		}
	}
	return r
}

func assistant(sec int, msgID string, out int, blocks ...map[string]any) map[string]any {
	return map[string]any{"type": "assistant", "timestamp": at(sec), "cwd": repo, "isSidechain": false,
		"message": map[string]any{"id": msgID, "model": "claude-test-1", "role": "assistant", "content": blocks,
			"usage": map[string]any{"input_tokens": 10, "output_tokens": out,
				"cache_creation_input_tokens": 100, "cache_read_input_tokens": 1000}}}
}

func toolUse(id, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}
}

func toolResult(sec int, id string, isError bool, content any) map[string]any {
	return map[string]any{"type": "user", "timestamp": at(sec), "cwd": repo, "isSidechain": false,
		"message": map[string]any{"role": "user", "content": []map[string]any{
			{"type": "tool_result", "tool_use_id": id, "is_error": isError, "content": content}}}}
}

func costState(start int64, total float64) map[string]any {
	return map[string]any{"type": "cost-state", "startTime": start, "totalCostUSD": total}
}

func writeJSONL(t *testing.T, path string, records []map[string]any, trailing string) {
	t.Helper()
	var b strings.Builder
	for _, r := range records {
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	b.WriteString(trailing)
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeCodeParse(t *testing.T) {
	sidechainPrompt := userPrompt(69, "subagent handoff prompt")
	sidechainPrompt["isSidechain"] = true
	sidechainPrompt["agentId"] = "agent-abc"
	sidechain := assistant(70, "m-side", 7, toolUse("t-side", "Bash", map[string]any{"command": "ls"}))
	sidechain["isSidechain"] = true
	sidechain["agentId"] = "agent-abc"
	sidechainResult := toolResult(72, "t-side", true, "Exit code 2\nls: missing")
	sidechainResult["isSidechain"] = true
	sidechainResult["agentId"] = "agent-abc"

	records := []map[string]any{
		// Before the window: ignored, but its cost is the baseline.
		userPrompt(-60, "earlier prompt"),
		costState(111, 0.50),

		// Inside the window.
		userPrompt(1, "fix the login bug\nplease also add a test"),
		assistant(2, "m1", 40, map[string]any{"type": "thinking", "thinking": "check why login fails"}),
		assistant(2, "m1", 40, map[string]any{"type": "text", "text": "Looking."}),
		assistant(2, "m1", 40, toolUse("t1", "Bash", map[string]any{"command": "go test ./...", "description": "run tests"})),
		toolResult(5, "t1", true, "Exit code 1\n--- FAIL: TestLogin"),
		assistant(6, "m2", 30, toolUse("t2", "Edit", map[string]any{"file_path": repo + "/internal/auth/login.go"})),
		toolResult(7, "t2", false, []map[string]any{{"type": "text", "text": "ok"}}),
		assistant(8, "m3", 20,
			toolUse("t3", "Bash", map[string]any{"command": "go test ./..."}),
			toolUse("t4", "Grep", map[string]any{"pattern": "Login"})),
		toolResult(11, "t3", false, "ok"),
		toolResult(11, "t4", false, "found"),
		assistant(12, "m4", 5, toolUse("t5", "Bash", map[string]any{"command": "rm -rf /"})),
		toolResult(12, "t5", true, "Permission denied by policy"),
		userPrompt(13, "<command-name>/clear</command-name>"),
		userPrompt(14, "system reminder", map[string]any{"isMeta": true}),
		sidechainPrompt, // synthetic handoff prompt: skipped
		sidechain,       // tool call tagged with subagent + counts toward usage
		sidechainResult, // attaches exit code, duration and failure output
		costState(111, 0.90),

		// After the window: ignored.
		userPrompt(900, "later prompt"),
		costState(111, 1.50),
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	writeJSONL(t, path, records, `{"type":"assistant","timestamp":"`) // partial last line

	tr, err := ClaudeCode{}.Parse(path, win)
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, a := range tr.Actions {
		s := a.Kind + " " + a.Summary
		if a.Subagent != "" {
			s += " subagent=" + a.Subagent
		}
		if a.Failed {
			s += " FAILED"
		}
		if a.ExitCode != nil {
			s += " exit=" + itoa(*a.ExitCode)
		}
		got = append(got, s)
	}
	want := []string{
		"prompt fix the login bug …",
		"thought check why login fails",
		"reply Looking.",
		"command go test ./... FAILED exit=1",
		"edit internal/auth/login.go",
		"command go test ./... exit=0",
		"search Grep Login",
		"command rm -rf / FAILED", // failed without an exit code
		"command ls subagent=agent-abc FAILED exit=2",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("actions:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// m1's usage (40 output tokens) is attached once to its first action, not repeated on its siblings.
	if tr.Actions[1].OutputTokens != 40 || tr.Actions[2].OutputTokens != 0 || tr.Actions[3].OutputTokens != 0 {
		t.Errorf("m1 usage should attach once: thought=%d reply=%d cmd=%d",
			tr.Actions[1].OutputTokens, tr.Actions[2].OutputTokens, tr.Actions[3].OutputTokens)
	}
	if d := tr.Actions[3].Duration; d != 3*time.Second {
		t.Errorf("command duration = %v, want 3s", d)
	}
	if tr.Actions[3].Output != "Exit code 1\n--- FAIL: TestLogin" {
		t.Errorf("failed command output = %q", tr.Actions[3].Output)
	}
	if tr.Actions[5].Output != "" {
		t.Errorf("passing command should not store output, got %q", tr.Actions[5].Output)
	}
	if tr.Actions[7].Output != "Permission denied by policy" {
		t.Errorf("policy failure output = %q", tr.Actions[7].Output)
	}
	if tr.Actions[8].Output != "Exit code 2\nls: missing" || tr.Actions[8].Duration != 2*time.Second {
		t.Errorf("subagent action = %+v", tr.Actions[8])
	}
	if tr.Actions[8].CostUSD == nil || *tr.Actions[8].CostUSD < 0.3999 || *tr.Actions[8].CostUSD > 0.4001 {
		t.Errorf("cost-state delta should attach to latest action, got %v", tr.Actions[8].CostUSD)
	}
	if tr.Actions[4].Path != "internal/auth/login.go" {
		t.Errorf("edit path not repo-relative: %q", tr.Actions[4].Path)
	}

	// m1 appears twice but is counted once; m2, m3, m4 and the sidechain count too.
	wantUsage := Usage{Input: 50, Output: 40 + 30 + 20 + 5 + 7, CacheRead: 5000, CacheWrite: 500}
	if tr.Usage != wantUsage {
		t.Errorf("usage = %+v, want %+v", tr.Usage, wantUsage)
	}
	if tr.CostUSD == nil || *tr.CostUSD < 0.3999 || *tr.CostUSD > 0.4001 {
		t.Errorf("cost = %v, want 0.40 (0.90 at the end of the window minus 0.50 before it)", tr.CostUSD)
	}
	if len(tr.Models) != 1 || tr.Models[0] != "claude-test-1" {
		t.Errorf("models = %v", tr.Models)
	}
}

func TestClaudeCodeCostForProcessStartedInWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	writeJSONL(t, path, []map[string]any{
		userPrompt(1, "hi"),
		costState(222, 0.25),
		costState(222, 0.75),
	}, "")
	tr, err := ClaudeCode{}.Parse(path, win)
	if err != nil {
		t.Fatal(err)
	}
	if tr.CostUSD == nil || *tr.CostUSD != 0.75 {
		t.Errorf("cost = %v, want 0.75 (no baseline)", tr.CostUSD)
	}
}

func TestClaudeCodeOtherRepoIsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	writeJSONL(t, path, []map[string]any{userPrompt(1, "hi"), costState(1, 1)}, "")
	tr, err := ClaudeCode{}.Parse(path, Window{Repo: "/somewhere/else", Start: win.Start, End: win.End})
	if err != nil {
		t.Fatal(err)
	}
	if !tr.Empty() {
		t.Errorf("transcript from another repo should be empty, got %+v", tr)
	}
}

func TestClaudeCodeMatchesRepoMentionedFromParentDir(t *testing.T) {
	cd := func(sec int, id, cmd string) []map[string]any {
		a := assistant(sec, "m"+id, 1, toolUse(id, "Bash", map[string]any{"command": cmd}))
		a["cwd"] = "/work"
		r := toolResult(sec+1, id, false, "ok")
		r["cwd"] = "/work"
		return []map[string]any{a, r}
	}
	dir := t.TempDir()
	matching := filepath.Join(dir, "a.jsonl")
	writeJSONL(t, matching, cd(1, "t1", "cd /work/app && go test ./..."), "")
	sibling := filepath.Join(dir, "b.jsonl")
	writeJSONL(t, sibling, cd(1, "t1", "cd /work/app2 && go test ./..."), "")

	if tr, _ := (ClaudeCode{}).Parse(matching, win); tr.Empty() || tr.Actions[0].Summary != "cd /work/app && go test ./..." {
		t.Errorf("command that cds into the repo should match: %+v", tr)
	}
	if tr, _ := (ClaudeCode{}).Parse(sibling, win); !tr.Empty() {
		t.Errorf("/work/app2 must not match repo /work/app: %+v", tr)
	}
}

func TestClaudeCodeFindAndCollect(t *testing.T) {
	dir := t.TempDir()
	fresh := filepath.Join(dir, "projects", "-work-app", "new.jsonl")
	stale := filepath.Join(dir, "projects", "-work-app", "old.jsonl")
	writeJSONL(t, fresh, []map[string]any{userPrompt(1, "fresh")}, "")
	writeJSONL(t, stale, []map[string]any{userPrompt(1, "stale")}, "")
	old := t0.Add(-time.Hour)
	os.Chtimes(stale, old, old)
	os.Chtimes(fresh, t0.Add(time.Minute), t0.Add(time.Minute))

	ts, errs := Collect(win, ClaudeCode{ConfigDir: dir})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if len(ts) != 1 || ts[0].File != fresh || ts[0].Actions[0].Summary != "fresh" {
		t.Errorf("want only the fresh transcript, got %d", len(ts))
	}

	// Subagent transcript in projects/<proj>/<sess>/subagents/*.jsonl is also collected.
	sub := filepath.Join(dir, "projects", "-work-app", "new", "subagents", "agent-1.jsonl")
	subRec := assistant(5, "ms1", 5, toolUse("ts1", "Read", map[string]any{"file_path": repo + "/a.go"}))
	subRec["isSidechain"] = true
	writeJSONL(t, sub, []map[string]any{subRec}, "")
	os.Chtimes(sub, t0.Add(time.Minute), t0.Add(time.Minute))

	ts, errs = Collect(win, ClaudeCode{ConfigDir: dir})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if len(ts) != 2 {
		t.Fatalf("want main + subagent transcripts, got %d", len(ts))
	}
	if ts[1].Actions[0].Subagent != "agent-1" || ts[1].Actions[0].Path != "a.go" {
		t.Errorf("subagent file action = %+v", ts[1].Actions[0])
	}
}

func TestClaudeCodeSymlinkRepoPath(t *testing.T) {
	base := t.TempDir()
	realRepo := filepath.Join(base, "real-repo")
	linkRepo := filepath.Join(base, "link-repo")
	if err := os.MkdirAll(realRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realRepo, linkRepo); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	resolvedRepo, err := filepath.EvalSymlinks(realRepo)
	if err != nil {
		t.Fatal(err)
	}

	// Claude logs the symlink path while git rev-parse gave tracelet the real path.
	w := Window{Repo: resolvedRepo, Start: t0, End: t0.Add(time.Minute)}
	rec1 := userPrompt(1, "edit via symlink")
	rec1["cwd"] = linkRepo
	rec2 := assistant(2, "m1", 25, toolUse("t1", "Edit", map[string]any{"file_path": filepath.Join(linkRepo, "newdir", "file.go")}))
	rec2["cwd"] = linkRepo

	path := filepath.Join(t.TempDir(), "s.jsonl")
	writeJSONL(t, path, []map[string]any{rec1, rec2}, "")
	tr, err := ClaudeCode{}.Parse(path, w)
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Actions) != 2 {
		t.Fatalf("expected 2 actions across symlinked repo, got %+v", tr.Actions)
	}
	if tr.Actions[1].Path != "newdir/file.go" {
		t.Errorf("symlinked edit path = %q, want newdir/file.go", tr.Actions[1].Path)
	}
}

func TestClaudeCodeSubagentFileWithoutIsSidechain(t *testing.T) {
	sub := filepath.Join(t.TempDir(), "projects", "-work-app", "s1", "subagents", "agent-7.jsonl")
	writeJSONL(t, sub, []map[string]any{
		userPrompt(1, "synthetic handoff"),
		assistant(2, "m1", 10, toolUse("t1", "Read", map[string]any{"file_path": repo + "/a.go"})),
	}, "")

	tr, err := ClaudeCode{}.Parse(sub, win)
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Actions) != 1 || tr.Actions[0].Kind != Read || tr.Actions[0].Subagent != "agent-7" {
		t.Fatalf("subagent actions = %+v", tr.Actions)
	}
}

func TestClaudeCodeStreamingUsageTakesMax(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	writeJSONL(t, path, []map[string]any{
		assistant(2, "m1", 1, map[string]any{"type": "text", "text": "Working on it."}),
		assistant(2, "m1", 450, toolUse("t1", "Bash", map[string]any{"command": "go test"})),
	}, "")

	tr, err := ClaudeCode{}.Parse(path, win)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Usage.Output != 450 {
		t.Errorf("transcript output tokens = %d, want 450", tr.Usage.Output)
	}
	if len(tr.Actions) != 2 || tr.Actions[0].OutputTokens != 450 || tr.Actions[1].OutputTokens != 0 {
		t.Errorf("action token attribution = %+v", tr.Actions)
	}
}

func TestClaudeCodeMCPToolSummaries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	writeJSONL(t, path, []map[string]any{
		userPrompt(1, "look up the docs"),
		assistant(2, "m1", 10,
			toolUse("t1", "mcp__context__web-scrape", map[string]any{"url": "https://example.com/docs"}),
			toolUse("t2", "mcp__context__web-search", map[string]any{"query": "golang http client"}),
			toolUse("t3", "mcp__other__read_file", map[string]any{"path": repo + "/internal/auth/login.go"}),
			toolUse("t4", "mcp__other__ping", map[string]any{"timeout": 5})),
		toolResult(3, "t1", true, "timeout"),
		toolResult(3, "t2", false, "ok"),
		toolResult(3, "t3", false, "ok"),
		toolResult(3, "t4", false, "ok"),
	}, "")
	tr, err := ClaudeCode{}.Parse(path, win)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range tr.Actions {
		s := a.Kind + " " + a.Summary
		if a.Path != "" {
			s += " path=" + a.Path
		}
		if a.Failed {
			s += " FAILED"
		}
		got = append(got, s)
	}
	want := []string{
		"prompt look up the docs",
		"tool mcp__context__web-scrape https://example.com/docs FAILED",
		"tool mcp__context__web-search golang http client",
		"tool mcp__other__read_file internal/auth/login.go path=internal/auth/login.go",
		"tool mcp__other__ping",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("actions:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestTruncateOutput(t *testing.T) {
	short := "  one line  \n"
	if got := truncateOutput(short); got != "one line" {
		t.Errorf("short = %q", got)
	}

	// Oversized output preserves both head and tail within maxOutputBytes.
	head := "Exit code 1\n" + strings.Repeat("h", 2000) + "\n"
	mid := strings.Repeat("m", 5000) + "\n"
	tail := strings.Repeat("t", 2000) + "\nFAIL: final summary"
	got := truncateOutput(head + mid + tail)
	if len(got) > maxOutputBytes {
		t.Errorf("truncated length %d > %d", len(got), maxOutputBytes)
	}
	if !strings.HasPrefix(got, "Exit code 1\n") || !strings.HasSuffix(got, "FAIL: final summary") || !strings.Contains(got, "… (truncated) …") {
		t.Errorf("unexpected truncation: prefix=%q suffix=%q", got[:min(30, len(got))], got[max(0, len(got)-30):])
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
