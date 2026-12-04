package transcript

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// TestRealClaudeTranscripts is an opt-in smoke test against real Claude Code
// transcripts on this machine. It prints counts only, never content.
//
//	TRACELET_REAL_CLAUDE_DIR=~/.claude TRACELET_REAL_REPO=$PWD go test -run Real -v ./internal/transcript
func TestRealClaudeTranscripts(t *testing.T) {
	dir, repo := os.Getenv("TRACELET_REAL_CLAUDE_DIR"), os.Getenv("TRACELET_REAL_REPO")
	if dir == "" || repo == "" {
		t.Skip("set TRACELET_REAL_CLAUDE_DIR and TRACELET_REAL_REPO to run")
	}
	w := Window{Repo: repo, Start: time.Now().Add(-72 * time.Hour), End: time.Now()}
	ts, errs := Collect(w, ClaudeCode{ConfigDir: dir})
	for _, err := range errs {
		t.Errorf("error: %v", err)
	}
	if len(ts) == 0 {
		t.Fatal("no transcripts found")
	}
	for _, tr := range ts {
		kinds := map[string]int{}
		failed, withExit := 0, 0
		for _, a := range tr.Actions {
			kinds[a.Kind]++
			if a.Failed {
				failed++
			}
			if a.ExitCode != nil {
				withExit++
			}
		}
		cost := "unknown"
		if tr.CostUSD != nil {
			cost = fmt.Sprintf("$%.4f", *tr.CostUSD)
		}
		t.Logf("models=%v actions=%v failed=%d commands-with-exit-code=%d usage=%+v cost=%s",
			tr.Models, kinds, failed, withExit, tr.Usage, cost)
	}
}
