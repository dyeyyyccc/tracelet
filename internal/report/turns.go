package report

import (
	"sort"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

// Turn groups one human prompt together with the assistant reasoning,
// tool calls, file changes, token usage and cost that followed it.
type Turn struct {
	Number        int
	Prompt        *store.Action // nil for activity before the first prompt
	StartedAt     time.Time
	EndedAt       time.Time
	Replies       []store.Action
	Thoughts      []store.Action
	Actions       []store.Action // all non-prompt actions in this turn
	Steps         []store.Event  // file-change steps that landed during this turn
	Files         []string       // unique file paths changed in this turn, sorted
	Usage         transcript.Usage
	CostUSD       *float64
	CostEstimated bool // true when CostUSD was proportioned from session cost by token share
	FailedCmds    int
}

// Duration is how long the turn lasted.
func (t Turn) Duration() time.Duration {
	if t.EndedAt.After(t.StartedAt) {
		return t.EndedAt.Sub(t.StartedAt)
	}
	return 0
}

// Turns groups a session's actions and file changes into turns starting at
// each human prompt. Returns nil when the session has no actions and no steps.
func (r *Report) Turns() []Turn {
	if len(r.Actions) == 0 && len(r.Events) == 0 {
		return nil
	}

	var turns []Turn
	ensureTurn := func(at time.Time) *Turn {
		if len(turns) == 0 {
			turns = append(turns, Turn{Number: 1, StartedAt: at})
		}
		return &turns[len(turns)-1]
	}

	// Track exact per-turn cost sums separately so we can tell whether every
	// active turn got its own cost-state delta or only a single final delta.
	var turnCost []float64
	var turnHasCost []bool

	for i := range r.Actions {
		a := r.Actions[i]
		if a.Kind == transcript.Prompt {
			p := a
			turns = append(turns, Turn{Number: len(turns) + 1, Prompt: &p, StartedAt: a.At})
			turnCost = append(turnCost, 0)
			turnHasCost = append(turnHasCost, false)
			continue
		}
		t := ensureTurn(r.Session.StartedAt)
		for len(turnCost) < len(turns) {
			turnCost = append(turnCost, 0)
			turnHasCost = append(turnHasCost, false)
		}
		idx := len(turns) - 1
		t.Actions = append(t.Actions, a)
		switch a.Kind {
		case transcript.Reply:
			t.Replies = append(t.Replies, a)
		case transcript.Thought:
			t.Thoughts = append(t.Thoughts, a)
		case transcript.Command:
			if a.Failed {
				t.FailedCmds++
			}
		}
		t.Usage.Add(transcript.Usage{
			Input:      a.InputTokens,
			Output:     a.OutputTokens,
			CacheRead:  a.CacheReadTokens,
			CacheWrite: a.CacheWriteTokens,
		})
		if a.CostUSD != nil {
			turnCost[idx] += *a.CostUSD
			turnHasCost[idx] = true
		}
	}

	if len(turns) == 0 {
		turns = append(turns, Turn{Number: 1, StartedAt: r.Session.StartedAt})
		turnCost = append(turnCost, 0)
		turnHasCost = append(turnHasCost, false)
	}

	// Compute turn end times: each turn ends when the next prompt arrives,
	// and the last turn ends when the session ended (or at its latest event).
	for i := range turns {
		if i+1 < len(turns) {
			turns[i].EndedAt = turns[i+1].StartedAt
			continue
		}
		if r.Session.EndedAt != nil {
			turns[i].EndedAt = *r.Session.EndedAt
		} else {
			turns[i].EndedAt = turns[i].StartedAt
			for _, a := range turns[i].Actions {
				if end := a.At.Add(a.Duration); end.After(turns[i].EndedAt) {
					turns[i].EndedAt = end
				}
			}
			if r.Session.Running() {
				if now := time.Now(); now.After(turns[i].EndedAt) {
					turns[i].EndedAt = now
				}
			}
		}
	}

	// Place each file step into the turn covering its timestamp.
	for _, e := range r.Events {
		idx := len(turns) - 1
		for i := 0; i < len(turns); i++ {
			if i+1 < len(turns) && e.At.Before(turns[i+1].StartedAt) {
				idx = i
				break
			}
		}
		turns[idx].Steps = append(turns[idx].Steps, e)
		if e.At.After(turns[idx].EndedAt) && r.Session.EndedAt == nil {
			turns[idx].EndedAt = e.At
		}
	}

	// Collect unique sorted file paths per turn.
	for i := range turns {
		seen := map[string]bool{}
		for _, e := range turns[i].Steps {
			if !seen[e.Path] {
				seen[e.Path] = true
				turns[i].Files = append(turns[i].Files, e.Path)
			}
		}
		sort.Strings(turns[i].Files)
	}

	// Attribute per-turn cost: use exact action cost deltas when every turn
	// with token usage reported its own cost; otherwise proportionally
	// allocate the session total by weighted token share (marked estimated).
	exactComplete := true
	anyExact := false
	for i := range turns {
		if turnHasCost[i] {
			anyExact = true
		} else if turns[i].Usage.Total() > 0 {
			exactComplete = false
		}
	}
	if anyExact && exactComplete {
		for i := range turns {
			if turnHasCost[i] {
				c := turnCost[i]
				turns[i].CostUSD = &c
			}
		}
	} else if r.Session.CostUSD != nil && *r.Session.CostUSD > 0 {
		totalWeight := 0.0
		weights := make([]float64, len(turns))
		for i, t := range turns {
			weights[i] = weightedTokens(t.Usage)
			totalWeight += weights[i]
		}
		if totalWeight > 0 {
			for i := range turns {
				if weights[i] == 0 {
					continue
				}
				c := *r.Session.CostUSD * (weights[i] / totalWeight)
				turns[i].CostUSD = &c
				turns[i].CostEstimated = len(turns) > 1
			}
		}
	}
	return turns
}

// weightedTokens approximates relative LLM billing weight across token types
// (output ~5x input, cache write ~1.25x, cache read ~0.1x) for proportional
// cost attribution when an agent only reports a single end-of-session total.
func weightedTokens(u transcript.Usage) float64 {
	return float64(u.Input) + 5.0*float64(u.Output) + 1.25*float64(u.CacheWrite) + 0.1*float64(u.CacheRead)
}

// StepCause returns the agent action (Edit, Command, or Tool) that most likely
// caused file-change step e, or nil when none matches.
func (r *Report) StepCause(e store.Event) *store.Action {
	// 1. Prefer an Edit action targeting the exact same path near e.At.
	var bestEdit *store.Action
	bestDist := 4 * time.Second
	for i := range r.Actions {
		a := &r.Actions[i]
		if a.Kind != transcript.Edit || a.Path != e.Path {
			continue
		}
		if e.At.Before(a.At.Add(-time.Second)) || e.At.After(a.At.Add(a.Duration+3*time.Second)) {
			continue
		}
		d := e.At.Sub(a.At)
		if d < 0 {
			d = -d
		}
		if d < bestDist {
			bestDist = d
			bestEdit = a
		}
	}
	if bestEdit != nil {
		return bestEdit
	}

	// 2. Otherwise match a Command or Tool whose execution window contains e.At.
	var bestCmd *store.Action
	bestCmdDist := 10 * time.Second
	for i := range r.Actions {
		a := &r.Actions[i]
		if a.Kind != transcript.Command && a.Kind != transcript.Tool {
			continue
		}
		start := a.At.Add(-500 * time.Millisecond)
		end := a.At.Add(a.Duration + 1500*time.Millisecond)
		if e.At.Before(start) || e.At.After(end) {
			continue
		}
		d := e.At.Sub(a.At)
		if d < 0 {
			d = -d
		}
		if d < bestCmdDist {
			bestCmdDist = d
			bestCmd = a
		}
	}
	return bestCmd
}
