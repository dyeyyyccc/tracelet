package report

import (
	"testing"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

func TestTurnsGroupingAndExactCost(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	end := t0.Add(30 * time.Second)
	c1, c2, totalCost := 0.10, 0.25, 0.35
	exit1 := 1

	r := &Report{
		Session: &store.Session{ID: 1, StartedAt: t0, EndedAt: &end, CostUSD: &totalCost},
		Actions: []store.Action{
			{Seq: 1, At: t0.Add(1 * time.Second), Kind: transcript.Prompt, Summary: "fix login"},
			{Seq: 2, At: t0.Add(2 * time.Second), Kind: transcript.Thought, Summary: "check token"},
			{Seq: 3, At: t0.Add(3 * time.Second), Kind: transcript.Reply, Summary: "Editing login.go", InputTokens: 100, OutputTokens: 50, CostUSD: &c1},
			{Seq: 4, At: t0.Add(4 * time.Second), Kind: transcript.Edit, Tool: "Edit", Path: "login.go", Summary: "login.go"},
			{Seq: 5, At: t0.Add(10 * time.Second), Kind: transcript.Prompt, Summary: "run tests"},
			{Seq: 6, At: t0.Add(12 * time.Second), Kind: transcript.Command, Tool: "Bash", Summary: "go test ./...", Failed: true, ExitCode: &exit1, Duration: 2 * time.Second, InputTokens: 200, OutputTokens: 150, CostUSD: &c2},
		},
		Events: []store.Event{
			{Seq: 1, At: t0.Add(4500 * time.Millisecond), Path: "login.go", Kind: "modified"},
			{Seq: 2, At: t0.Add(13 * time.Second), Path: "gen.go", Kind: "created"},
		},
	}

	turns := r.Turns()
	if len(turns) != 2 {
		t.Fatalf("got %d turns, want 2", len(turns))
	}
	if turns[0].Prompt.Summary != "fix login" || len(turns[0].Replies) != 1 || len(turns[0].Thoughts) != 1 ||
		len(turns[0].Steps) != 1 || turns[0].Usage.Output != 50 ||
		turns[0].CostUSD == nil || *turns[0].CostUSD != 0.10 || turns[0].CostEstimated {
		t.Errorf("turn 1 = %+v", turns[0])
	}
	if turns[1].Prompt.Summary != "run tests" || turns[1].FailedCmds != 1 || len(turns[1].Steps) != 1 ||
		turns[1].CostUSD == nil || *turns[1].CostUSD != 0.25 || turns[1].CostEstimated {
		t.Errorf("turn 2 = %+v", turns[1])
	}

	// StepCause links login.go to Edit (#4) and gen.go to Bash (#6).
	if c := r.StepCause(r.Events[0]); c == nil || c.Seq != 4 {
		t.Errorf("step 1 cause = %+v, want seq 4", c)
	}
	if c := r.StepCause(r.Events[1]); c == nil || c.Seq != 6 {
		t.Errorf("step 2 cause = %+v, want seq 6", c)
	}
}

func TestTurnsEstimatedCostWhenSingleEndCost(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	end := t0.Add(20 * time.Second)
	totalCost := 1.00

	r := &Report{
		Session: &store.Session{ID: 1, StartedAt: t0, EndedAt: &end, CostUSD: &totalCost},
		Actions: []store.Action{
			{Seq: 1, At: t0.Add(1 * time.Second), Kind: transcript.Prompt, Summary: "first"},
			{Seq: 2, At: t0.Add(2 * time.Second), Kind: transcript.Reply, Summary: "done 1", OutputTokens: 100},
			{Seq: 3, At: t0.Add(10 * time.Second), Kind: transcript.Prompt, Summary: "second"},
			// Only final turn got the single end-of-session cost-state delta.
			{Seq: 4, At: t0.Add(12 * time.Second), Kind: transcript.Reply, Summary: "done 2", OutputTokens: 300, CostUSD: &totalCost},
		},
	}

	turns := r.Turns()
	if len(turns) != 2 {
		t.Fatalf("got %d turns, want 2", len(turns))
	}
	if !turns[0].CostEstimated || turns[0].CostUSD == nil || *turns[0].CostUSD < 0.24 || *turns[0].CostUSD > 0.26 {
		t.Errorf("turn 1 estimated cost = %v (est=%v), want ~0.25", turns[0].CostUSD, turns[0].CostEstimated)
	}
	if !turns[1].CostEstimated || turns[1].CostUSD == nil || *turns[1].CostUSD < 0.74 || *turns[1].CostUSD > 0.76 {
		t.Errorf("turn 2 estimated cost = %v (est=%v), want ~0.75", turns[1].CostUSD, turns[1].CostEstimated)
	}
}

func TestTurnsLiveRunningDuration(t *testing.T) {
	now := time.Now()
	start := now.Add(-5 * time.Second)
	r := &Report{
		Session: &store.Session{ID: 1, StartedAt: start, SeenAt: &now},
		Actions: []store.Action{
			{Seq: 1, At: now.Add(-3 * time.Second), Kind: transcript.Prompt, Summary: "still thinking"},
		},
	}
	turns := r.Turns()
	if len(turns) != 1 || turns[0].Duration() < 2*time.Second {
		t.Fatalf("running turn duration = %v, want >= 2s", turns[0].Duration())
	}
}
