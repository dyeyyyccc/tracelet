package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEventsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	lines := strings.Join([]string{
		`{"agent":"capy","kind":"prompt","summary":"fix the login bug","at":"2026-12-04T10:00:01Z"}`,
		`{"kind":"command","summary":"go test ./...","exit_code":1,"duration_ms":3200,"output":"FAIL TestLogin","subagent":"tester","input_tokens":10,"output_tokens":5,"cost_usd":0.005,"at":"2026-12-04T10:00:05Z"}`,
		`not json`,
		``,
		`{"kind":"edit","path":"/work/app/internal/auth/login.go","at":"2026-12-04T10:00:07Z"}`,
		`{"model":"m1","input_tokens":100,"output_tokens":20,"cost_usd":0.01}`,
		`{"model":"m1","input_tokens":50,"output_tokens":10,"cost_usd":0.02}`,
		`{"kind":"bogus","summary":"ignored"}`,
		`{"kind":"command","summary":"no timestamp"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}

	ts, errs := Collect(win, Events{File: path})
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "skipped 1 malformed line") {
		t.Errorf("want one warning about the malformed line, got %v", errs)
	}
	if len(ts) != 1 {
		t.Fatalf("partial transcript should still be returned, got %d", len(ts))
	}
	tr := ts[0]
	if tr.Agent != "capy" {
		t.Errorf("agent = %q", tr.Agent)
	}
	if len(tr.Actions) != 4 {
		t.Fatalf("want 4 actions, got %d", len(tr.Actions))
	}
	cmd := tr.Actions[1]
	if !cmd.Failed || *cmd.ExitCode != 1 || cmd.Duration.Seconds() != 3.2 || cmd.Output != "FAIL TestLogin" || cmd.Subagent != "tester" ||
		cmd.InputTokens != 10 || cmd.OutputTokens != 5 || cmd.CostUSD == nil || *cmd.CostUSD != 0.005 {
		t.Errorf("command: %+v", cmd)
	}
	if tr.Actions[2].Path != "internal/auth/login.go" {
		t.Errorf("path: %q", tr.Actions[2].Path)
	}
	if !tr.Actions[3].At.Equal(win.End) {
		t.Errorf("action without a time should be placed at the end of the session")
	}
	if tr.Usage.Input != 160 || tr.Usage.Output != 35 || tr.CostUSD == nil || *tr.CostUSD < 0.0349 || *tr.CostUSD > 0.0351 {
		t.Errorf("usage %+v cost %v", tr.Usage, tr.CostUSD)
	}
}

func TestEventsFileMissingOrEmpty(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.jsonl")
	os.WriteFile(empty, nil, 0o600)
	for _, f := range []string{filepath.Join(dir, "missing.jsonl"), empty} {
		if ts, errs := Collect(win, Events{File: f}); len(ts) != 0 || len(errs) != 0 {
			t.Errorf("%s: want nothing, got %d transcripts, %v", f, len(ts), errs)
		}
	}
}
