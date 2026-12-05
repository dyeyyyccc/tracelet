package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// EventsEnv names the file tracelet creates for each session. Any agent,
// wrapper or hook can append one JSON object per line to it:
//
//	{"kind":"command","summary":"go test ./...","exit_code":1,"duration_ms":3200,"output":"FAIL TestLogin"}
//	{"kind":"prompt","summary":"fix the login bug"}
//	{"kind":"edit","path":"internal/auth/login.go","subagent":"reviewer"}
//	{"model":"some-model","input_tokens":1200,"output_tokens":300,"cost_usd":0.004}
//
// Fields (all optional):
//
//	at                  RFC 3339 time; recommended. Without it the action is
//	                    placed at the end of the session.
//	agent               agent name shown by tracelet (first one wins)
//	kind                prompt | command | edit | read | search | tool
//	tool, summary, path what happened (path may be absolute or repo-relative)
//	failed, exit_code   outcome; exit_code != 0 implies failed
//	duration_ms         how long it took
//	output              bounded output snippet (e.g. stderr on failure)
//	subagent            subagent name/ID when the action came from a subagent
//	model               model used; tokens and cost below are added up
//	input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd
//
// A line without "kind" only contributes model, tokens and cost.
const EventsEnv = "TRACELET_EVENTS"

// SessionEnv holds the tracelet session ID, for tools that want to log it.
const SessionEnv = "TRACELET_SESSION"

// Events reads a $TRACELET_EVENTS file.
type Events struct{ File string }

// Agent implements Reader.
func (Events) Agent() string { return "custom" }

// Find implements Reader.
func (e Events) Find(Window) ([]string, error) {
	if info, err := os.Stat(e.File); err != nil || info.Size() == 0 {
		return nil, nil
	}
	return []string{e.File}, nil
}

type eventLine struct {
	At         *time.Time `json:"at"`
	Agent      string     `json:"agent"`
	Kind       string     `json:"kind"`
	Tool       string     `json:"tool"`
	Summary    string     `json:"summary"`
	Path       string     `json:"path"`
	Failed     bool       `json:"failed"`
	ExitCode   *int       `json:"exit_code"`
	DurationMs int64      `json:"duration_ms"`
	OutputText string     `json:"output"`
	Subagent   string     `json:"subagent"`
	Model      string     `json:"model"`
	Input      int64      `json:"input_tokens"`
	Output     int64      `json:"output_tokens"`
	CacheRead  int64      `json:"cache_read_tokens"`
	CacheWrite int64      `json:"cache_write_tokens"`
	CostUSD    *float64   `json:"cost_usd"`
}

var validKinds = map[string]bool{Prompt: true, Reply: true, Thought: true, Command: true, Edit: true, Read: true, Search: true, Tool: true}

// Parse implements Reader. Malformed lines are skipped, since the file is
// written by arbitrary tools; the error lists how many.
func (e Events) Parse(file string, w Window) (*Transcript, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	t := &Transcript{Agent: e.Agent(), File: file}
	models := map[string]bool{}
	bad := 0
	r := bufio.NewReader(f)
	for {
		line, rerr := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var ev eventLine
			if json.Unmarshal(line, &ev) != nil {
				bad++
			} else {
				e.apply(ev, w, t, models)
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return nil, rerr
		}
	}
	for m := range models {
		t.Models = append(t.Models, m)
	}
	if bad > 0 {
		return t, fmt.Errorf("%s: skipped %d malformed line(s)", file, bad)
	}
	return t, nil
}

func (e Events) apply(ev eventLine, w Window, t *Transcript, models map[string]bool) {
	if ev.Agent != "" && t.Agent == e.Agent() {
		t.Agent = ev.Agent
	}
	if ev.Model != "" {
		models[ev.Model] = true
	}
	t.Usage.Add(Usage{Input: ev.Input, Output: ev.Output, CacheRead: ev.CacheRead, CacheWrite: ev.CacheWrite})
	if ev.CostUSD != nil {
		if t.CostUSD == nil {
			t.CostUSD = new(float64)
		}
		*t.CostUSD += *ev.CostUSD
	}
	if !validKinds[ev.Kind] {
		return
	}
	a := Action{
		At: w.End, Kind: ev.Kind, Tool: ev.Tool, Summary: firstLine(ev.Summary, 500),
		Path: w.RelPath(ev.Path), Failed: ev.Failed, ExitCode: ev.ExitCode,
		Duration:         time.Duration(ev.DurationMs) * time.Millisecond,
		Output:           truncateOutput(ev.OutputText),
		Subagent:         strings.TrimSpace(ev.Subagent),
		InputTokens:      ev.Input,
		OutputTokens:     ev.Output,
		CacheReadTokens:  ev.CacheRead,
		CacheWriteTokens: ev.CacheWrite,
	}
	if ev.CostUSD != nil {
		c := *ev.CostUSD
		a.CostUSD = &c
	}
	if ev.At != nil {
		a.At = *ev.At
	}
	if a.ExitCode != nil && *a.ExitCode != 0 {
		a.Failed = true
	}
	if a.Summary == "" {
		a.Summary = firstLine(a.Path+" "+a.Tool, 500)
	}
	t.Actions = append(t.Actions, a)
}
