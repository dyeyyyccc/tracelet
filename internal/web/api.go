package web

import (
	"time"

	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

// The JSON shapes the web UI reads. web/src/api.ts mirrors them; change both
// together.

type sessionJSON struct {
	ID        int64      `json:"id"`
	Repo      string     `json:"repo"`
	Label     string     `json:"label"`
	Command   []string   `json:"command"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at"`
	ExitCode  *int       `json:"exit_code"`
	// Running is true while `tracelet run` is still recording the session.
	// An unfinished session that isn't running was cut short (e.g. killed).
	Running      bool     `json:"running"`
	DurationMs   int64    `json:"duration_ms"` // so far, while running
	FilesChanged int      `json:"files_changed"`
	Insertions   int      `json:"insertions"`
	Deletions    int      `json:"deletions"`
	CostUSD      *float64 `json:"cost_usd"`
	// Loops and Rules count findings; nil when they could not be checked.
	Loops *int `json:"loops"`
	Rules *int `json:"rules"`
}

func toSession(s *store.Session) sessionJSON {
	cmd := s.Command
	if cmd == nil {
		cmd = []string{}
	}
	return sessionJSON{
		ID: s.ID, Repo: s.Repo, Label: s.Label, Command: cmd,
		StartedAt: s.StartedAt, EndedAt: s.EndedAt, ExitCode: s.ExitCode,
		Running: s.Running(), DurationMs: s.Duration().Milliseconds(),
		FilesChanged: s.FilesChanged, Insertions: s.Insertions, Deletions: s.Deletions,
		CostUSD: s.CostUSD,
	}
}

type listJSON struct {
	Repo     string        `json:"repo"` // "" when listing every repo
	Sessions []sessionJSON `json:"sessions"`
}

type usageJSON struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

type fileJSON struct {
	Path       string `json:"path"`
	Status     string `json:"status"`
	Insertions int    `json:"insertions"` // -1 for binary
	Deletions  int    `json:"deletions"`  // -1 for binary
	Edits      int    `json:"edits"`      // timeline steps that touched it
}

type actionJSON struct {
	Seq              int      `json:"seq"`
	Agent            string   `json:"agent"`
	Kind             string   `json:"kind"`
	Tool             string   `json:"tool"`
	Summary          string   `json:"summary"`
	Path             string   `json:"path"`
	Failed           bool     `json:"failed"`
	ExitCode         *int     `json:"exit_code"`
	DurationMs       int64    `json:"duration_ms"`
	Output           string   `json:"output,omitempty"`
	Subagent         string   `json:"subagent,omitempty"`
	InputTokens      int64    `json:"input_tokens,omitempty"`
	OutputTokens     int64    `json:"output_tokens,omitempty"`
	CacheReadTokens  int64    `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64    `json:"cache_write_tokens,omitempty"`
	CostUSD          *float64 `json:"cost_usd,omitempty"`
}

type causeJSON struct {
	Seq     int    `json:"seq"`
	Kind    string `json:"kind"`
	Tool    string `json:"tool"`
	Summary string `json:"summary"`
}

type stepJSON struct {
	Seq        int        `json:"seq"`
	Path       string     `json:"path"`
	Insertions int        `json:"insertions"`
	Deletions  int        `json:"deletions"`
	CausedBy   *causeJSON `json:"caused_by,omitempty"`
}

type turnJSON struct {
	Number        int        `json:"number"`
	Prompt        string     `json:"prompt"`
	PromptSeq     int        `json:"prompt_seq,omitempty"`
	OffsetMs      int64      `json:"offset_ms"`
	DurationMs    int64      `json:"duration_ms"`
	Replies       []string   `json:"replies"`
	Thoughts      []string   `json:"thoughts"`
	Files         []string   `json:"files"`
	Steps         []int      `json:"steps"`
	Commands      []int      `json:"commands"`
	FailedCmds    int        `json:"failed_cmds"`
	Usage         *usageJSON `json:"usage,omitempty"`
	CostUSD       *float64   `json:"cost_usd"`
	CostEstimated bool       `json:"cost_estimated,omitempty"`
}

type rowJSON struct {
	OffsetMs int64       `json:"offset_ms"` // since the session started
	Kind     string      `json:"kind"`      // created/modified/deleted, or an action kind
	Text     string      `json:"text"`
	Loop     string      `json:"loop"` // "high", "medium" or "" when not part of a loop
	Rule     bool        `json:"rule"` // the step broke a repo rule
	Step     *stepJSON   `json:"step,omitempty"`
	Action   *actionJSON `json:"action,omitempty"`
}

type findingJSON struct {
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Steps    []int  `json:"steps"`
	Actions  []int  `json:"actions"`
}

type loopGroupJSON struct {
	Subject  string        `json:"subject"`
	Severity string        `json:"severity"`
	Findings []findingJSON `json:"findings"`
}

type ruleJSON struct {
	Rule    string   `json:"rule"`
	Paths   []string `json:"paths"`
	Detail  string   `json:"detail"`
	Message string   `json:"message"`
	Steps   []int    `json:"steps"`
}

type detailJSON struct {
	Session  sessionJSON `json:"session"`
	Agents   []string    `json:"agents"`
	Models   []string    `json:"models"`
	Usage    *usageJSON  `json:"usage"` // nil without a transcript
	Files    []fileJSON  `json:"files"`
	Timeline []rowJSON   `json:"timeline"`
	Turns    []turnJSON  `json:"turns"`
	// Hidden is how many reads, searches and other tool calls the timeline
	// leaves out unless asked for with ?verbose=1.
	Hidden          int             `json:"hidden"`
	Loops           []loopGroupJSON `json:"loops"`
	LoopsError      string          `json:"loops_error"`
	LoopsIncomplete bool            `json:"loops_incomplete"`
	Rules           []ruleJSON      `json:"rules"`
	RulesError      string          `json:"rules_error"`
	RulesFrom       string          `json:"rules_from"`
	Web             *webJSON        `json:"web,omitempty"`
}

type webJSON struct {
	Fetches int      `json:"fetches"`
	Failed  int      `json:"failed"`
	Domains []string `json:"domains"`
}

type diffJSON struct {
	Diff  string `json:"diff"`
	Error string `json:"error,omitempty"`
}

func severity(s loops.Severity) string {
	switch s {
	case loops.High:
		return "high"
	case loops.Medium:
		return "medium"
	}
	return ""
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func toDetail(r *report.Report, verbose bool) detailJSON {
	s := r.Session
	d := detailJSON{
		Session: toSession(s),
		Files:   []fileJSON{}, Timeline: []rowJSON{}, Turns: []turnJSON{}, Loops: []loopGroupJSON{}, Rules: []ruleJSON{},
		RulesFrom: r.RulesFrom,
	}
	sum := r.Summary()
	d.Agents, d.Models = nonNil(sum.Agents), nonNil(sum.Models)
	if len(r.Transcripts) > 0 {
		u := sum.Usage
		d.Usage = &usageJSON{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite}
	}

	edits := r.EditCounts()
	for _, f := range r.Files {
		d.Files = append(d.Files, fileJSON{Path: f.Path, Status: f.Status, Insertions: f.Insertions,
			Deletions: f.Deletions, Edits: edits[f.Path]})
	}

	rows := r.Timeline(verbose)
	if !verbose {
		d.Hidden = len(r.Timeline(true)) - len(rows)
	}
	for _, row := range rows {
		j := rowJSON{OffsetMs: row.At.Sub(s.StartedAt).Milliseconds(), Kind: row.Kind, Text: row.Text,
			Loop: severity(row.Mark), Rule: row.Rule}
		if e := row.Event; e != nil {
			st := &stepJSON{Seq: e.Seq, Path: e.Path, Insertions: e.Insertions, Deletions: e.Deletions}
			if c := row.CausedBy; c != nil {
				st.CausedBy = &causeJSON{Seq: c.Seq, Kind: c.Kind, Tool: c.Tool, Summary: c.Summary}
			}
			j.Step = st
		}
		if a := row.Action; a != nil {
			j.Action = &actionJSON{Seq: a.Seq, Agent: a.Agent, Kind: a.Kind, Tool: a.Tool, Summary: a.Summary,
				Path: a.Path, Failed: a.Failed, ExitCode: a.ExitCode, DurationMs: a.Duration.Milliseconds(),
				Output: a.Output, Subagent: a.Subagent,
				InputTokens: a.InputTokens, OutputTokens: a.OutputTokens,
				CacheReadTokens: a.CacheReadTokens, CacheWriteTokens: a.CacheWriteTokens, CostUSD: a.CostUSD}
		}
		d.Timeline = append(d.Timeline, j)
	}

	for _, t := range r.Turns() {
		tj := turnJSON{
			Number:        t.Number,
			OffsetMs:      t.StartedAt.Sub(s.StartedAt).Milliseconds(),
			DurationMs:    t.Duration().Milliseconds(),
			Replies:       []string{},
			Thoughts:      []string{},
			Files:         nonNil(t.Files),
			Steps:         []int{},
			Commands:      []int{},
			FailedCmds:    t.FailedCmds,
			CostUSD:       t.CostUSD,
			CostEstimated: t.CostEstimated,
		}
		if t.Prompt != nil {
			tj.Prompt = t.Prompt.Summary
			tj.PromptSeq = t.Prompt.Seq
		}
		for _, rep := range t.Replies {
			txt := rep.Output
			if txt == "" {
				txt = rep.Summary
			}
			tj.Replies = append(tj.Replies, txt)
		}
		for _, th := range t.Thoughts {
			txt := th.Output
			if txt == "" {
				txt = th.Summary
			}
			tj.Thoughts = append(tj.Thoughts, txt)
		}
		for _, e := range t.Steps {
			tj.Steps = append(tj.Steps, e.Seq)
		}
		for _, a := range t.Actions {
			if a.Kind == "command" {
				tj.Commands = append(tj.Commands, a.Seq)
			}
		}
		if t.Usage.Total() > 0 {
			tj.Usage = &usageJSON{Input: t.Usage.Input, Output: t.Usage.Output, CacheRead: t.Usage.CacheRead, CacheWrite: t.Usage.CacheWrite}
		}
		d.Turns = append(d.Turns, tj)
	}

	if r.LoopErr != nil {
		d.LoopsError = r.LoopErr.Error()
	}
	d.LoopsIncomplete = r.Loops.Incomplete
	for _, g := range r.Loops.Groups() {
		gj := loopGroupJSON{Subject: g.Subject, Severity: severity(g.Severity), Findings: []findingJSON{}}
		for _, f := range g.Findings {
			gj.Findings = append(gj.Findings, findingJSON{Kind: f.Kind, Severity: severity(f.Severity),
				Message: f.Message, Steps: nonNil(f.Steps), Actions: nonNil(f.Actions)})
		}
		d.Loops = append(d.Loops, gj)
	}

	if w := r.Web(); w.Fetches > 0 {
		d.Web = &webJSON{Fetches: w.Fetches, Failed: w.Failed, Domains: nonNil(w.Domains)}
	}

	if r.RulesErr != nil {
		d.RulesError = r.RulesErr.Error()
	}
	for _, f := range r.Rules {
		d.Rules = append(d.Rules, ruleJSON{Rule: f.Rule, Paths: nonNil(f.Paths), Detail: f.Detail,
			Message: f.Message, Steps: nonNil(f.Steps)})
	}

	n := 0
	for _, g := range d.Loops {
		n += len(g.Findings)
	}
	if d.LoopsError == "" {
		d.Session.Loops = &n
	}
	if d.RulesError == "" {
		k := len(d.Rules)
		d.Session.Rules = &k
	}
	return d
}
