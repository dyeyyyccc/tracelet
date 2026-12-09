package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ClaudeCode reads Claude Code session transcripts:
// <config dir>/projects/<project>/<session>.jsonl, one JSON record per line.
//
// Records used:
//   - type "user" with string content: a prompt from the human
//   - type "assistant": model, token usage, and tool_use blocks
//   - type "user" with tool_result blocks: the outcome of each tool call
//   - type "cost-state": Claude Code's own running cost for the process
//
// One API response is split across several "assistant" records (one per
// content block) that repeat the same usage, so usage is counted once per
// message ID. Records from sub-agents (isSidechain) count toward usage and
// have their tool actions tagged with Subagent (their synthetic handoff
// prompts are still skipped so only human prompts appear).
type ClaudeCode struct {
	// ConfigDir overrides $CLAUDE_CONFIG_DIR and ~/.claude (for tests).
	ConfigDir string
}

// Agent implements Reader.
func (ClaudeCode) Agent() string { return "claude-code" }

func (c ClaudeCode) configDir() (string, error) {
	if c.ConfigDir != "" {
		return c.ConfigDir, nil
	}
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude"), nil
}

// Find implements Reader: every transcript written to since the session
// started (including per-session subagent transcripts). Project folder names
// encode the working directory lossily, so Parse matches files to the repo by
// their content instead.
func (c ClaudeCode) Find(w Window) ([]string, error) {
	dir, err := c.configDir()
	if err != nil {
		return nil, err
	}
	patterns := []string{
		filepath.Join(dir, "projects", "*", "*.jsonl"),
		filepath.Join(dir, "projects", "*", "*", "subagents", "*.jsonl"),
	}
	var out []string
	for _, pat := range patterns {
		files, err := filepath.Glob(pat)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if info, err := os.Stat(f); err == nil && !info.ModTime().Before(w.Start.Add(-slack)) {
				out = append(out, f)
			}
		}
	}
	return out, nil
}

type ccRecord struct {
	Type        string          `json:"type"`
	Timestamp   string          `json:"timestamp"`
	Cwd         string          `json:"cwd"`
	IsSidechain bool            `json:"isSidechain"`
	AgentID     string          `json:"agentId"`
	IsMeta      bool            `json:"isMeta"`
	Message     json.RawMessage `json:"message"`

	// cost-state records
	StartTime    int64    `json:"startTime"`
	TotalCostUSD *float64 `json:"totalCostUSD"`
}

type ccMessage struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
	Usage   *struct {
		Input      int64 `json:"input_tokens"`
		Output     int64 `json:"output_tokens"`
		CacheWrite int64 `json:"cache_creation_input_tokens"`
		CacheRead  int64 `json:"cache_read_input_tokens"`
	} `json:"usage"`
}

type ccBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

var exitCodeRe = regexp.MustCompile(`^Exit code (\d+)`)

type msgUsage struct {
	usage     Usage
	actionIdx int // index in t.Actions where usage is attached, or -1 if not yet attached
}

// Parse implements Reader.
func (c ClaudeCode) Parse(file string, w Window) (*Transcript, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	t := &Transcript{Agent: c.Agent(), File: file}
	repoRefs := [][]byte{jsonPath(w.Repo)}
	if real := resolvePath(w.Repo); real != "" && real != w.Repo {
		repoRefs = append(repoRefs, jsonPath(real))
	}
	fileSub := fileSubagent(file)
	var (
		matched    bool      // the file touched this repo during the window
		lastTS     time.Time // latest timestamp seen so far, by file position
		msgUsages  = map[string]*msgUsage{}
		models     = map[string]bool{}
		pending    = map[string]int{} // tool_use id -> index in t.Actions
		costBase   = map[int64]float64{}
		costLast   = map[int64]float64{}
		costFound  bool
		lastAction = -1 // index of latest assistant action in t.Actions (for cost deltas)
	)

	handle := func(rec *ccRecord) {
		if rec.Type == "cost-state" {
			// cost-state has no timestamp: place it by the records around it.
			if rec.TotalCostUSD != nil {
				switch {
				case lastTS.IsZero() || lastTS.Before(w.Start.Add(-slack)):
					costBase[rec.StartTime] = *rec.TotalCostUSD
				case w.Contains(lastTS):
					prev, hasPrev := costLast[rec.StartTime]
					if !hasPrev {
						prev = costBase[rec.StartTime]
					}
					delta := *rec.TotalCostUSD - prev
					if delta > 0 && lastAction >= 0 && lastAction < len(t.Actions) {
						a := &t.Actions[lastAction]
						if a.CostUSD == nil {
							a.CostUSD = new(float64)
						}
						*a.CostUSD += delta
					}
					costLast[rec.StartTime] = *rec.TotalCostUSD
					costFound = true
				}
			}
			return
		}
		ts, err := time.Parse(time.RFC3339Nano, rec.Timestamp)
		if err != nil {
			return
		}
		lastTS = ts
		if (rec.Type == "user" || rec.Type == "assistant") && w.Contains(ts) {
			// One file is one agent session. It belongs to this tracelet
			// session if, during the window, it ran in the repo or touched
			// it, e.g. `cd /repo && go test` from a parent folder.
			if !matched {
				if w.InRepo(rec.Cwd) {
					matched = true
				} else {
					for _, ref := range repoRefs {
						if mentions(rec.Message, ref) {
							matched = true
							break
						}
					}
				}
			}
			c.record(rec, ts, w, t, fileSub, msgUsages, models, pending, &lastAction)
		}
	}

	r := bufio.NewReaderSize(f, 1<<20)
	for lineNo := 1; ; lineNo++ {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var rec ccRecord
			if jerr := json.Unmarshal(line, &rec); jerr != nil {
				// A partially written last line is expected while the agent runs.
				if !errors.Is(err, io.EOF) {
					return nil, fmt.Errorf("%s:%d: %w", file, lineNo, jerr)
				}
				break
			}
			handle(&rec)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}

	if !matched {
		return &Transcript{Agent: c.Agent(), File: file}, nil
	}
	for m := range models {
		t.Models = append(t.Models, m)
	}
	if costFound {
		total := 0.0
		for start, last := range costLast {
			total += last - costBase[start] // base is 0 for a process started in the window
		}
		t.CostUSD = &total
	}
	return t, nil
}

func (c ClaudeCode) record(rec *ccRecord, ts time.Time, w Window, t *Transcript,
	fileSub string, msgUsages map[string]*msgUsage, models map[string]bool, pending map[string]int, lastAction *int) {

	var msg ccMessage
	if json.Unmarshal(rec.Message, &msg) != nil {
		return
	}

	if rec.Type == "assistant" {
		if msg.Model != "" && !strings.HasPrefix(msg.Model, "<") { // skip "<synthetic>"
			models[msg.Model] = true
		}
		if msg.Usage != nil && msg.ID != "" {
			u := Usage{Input: msg.Usage.Input, Output: msg.Usage.Output,
				CacheRead: msg.Usage.CacheRead, CacheWrite: msg.Usage.CacheWrite}
			if mu, ok := msgUsages[msg.ID]; ok {
				next := Usage{
					Input:      max(mu.usage.Input, u.Input),
					Output:     max(mu.usage.Output, u.Output),
					CacheRead:  max(mu.usage.CacheRead, u.CacheRead),
					CacheWrite: max(mu.usage.CacheWrite, u.CacheWrite),
				}
				t.Usage.Add(Usage{
					Input:      next.Input - mu.usage.Input,
					Output:     next.Output - mu.usage.Output,
					CacheRead:  next.CacheRead - mu.usage.CacheRead,
					CacheWrite: next.CacheWrite - mu.usage.CacheWrite,
				})
				mu.usage = next
				if mu.actionIdx >= 0 && mu.actionIdx < len(t.Actions) {
					a := &t.Actions[mu.actionIdx]
					a.InputTokens = next.Input
					a.OutputTokens = next.Output
					a.CacheReadTokens = next.CacheRead
					a.CacheWriteTokens = next.CacheWrite
				}
			} else {
				t.Usage.Add(u)
				msgUsages[msg.ID] = &msgUsage{usage: u, actionIdx: -1}
			}
		}
		var blocks []ccBlock
		if json.Unmarshal(msg.Content, &blocks) != nil {
			return
		}
		sub := subagentLabel(rec, fileSub)
		attachUsage := func(a *Action, idx int) {
			if msg.ID == "" {
				return
			}
			if mu := msgUsages[msg.ID]; mu != nil && mu.actionIdx < 0 {
				a.InputTokens = mu.usage.Input
				a.OutputTokens = mu.usage.Output
				a.CacheReadTokens = mu.usage.CacheRead
				a.CacheWriteTokens = mu.usage.CacheWrite
				mu.actionIdx = idx
			}
		}
		for _, b := range blocks {
			switch b.Type {
			case "tool_use":
				a := toolAction(b, ts, w)
				a.Subagent = sub
				idx := len(t.Actions)
				attachUsage(&a, idx)
				pending[b.ID] = idx
				*lastAction = idx
				t.Actions = append(t.Actions, a)
			case "text":
				if txt := strings.TrimSpace(b.Text); txt != "" {
					a := Action{At: ts, Kind: Reply, Summary: firstLine(txt, 200), Output: truncateOutput(txt), Subagent: sub}
					idx := len(t.Actions)
					attachUsage(&a, idx)
					*lastAction = idx
					t.Actions = append(t.Actions, a)
				}
			case "thinking":
				if txt := strings.TrimSpace(b.Thinking); txt != "" {
					a := Action{At: ts, Kind: Thought, Summary: firstLine(txt, 200), Output: truncateOutput(txt), Subagent: sub}
					idx := len(t.Actions)
					attachUsage(&a, idx)
					*lastAction = idx
					t.Actions = append(t.Actions, a)
				}
			}
		}
		return
	}

	// "user" records: a human prompt, or results of tool calls.
	// Subagent user records carry tool results (and synthetic task prompts,
	// which we skip so only human prompts appear).
	if rec.IsMeta {
		return
	}
	isSub := rec.IsSidechain || fileSub != ""
	var text string
	if json.Unmarshal(msg.Content, &text) == nil {
		if !isSub {
			if p := promptText(text); p != "" {
				t.Actions = append(t.Actions, Action{At: ts, Kind: Prompt, Summary: p})
			}
		}
		return
	}
	var blocks []ccBlock
	if json.Unmarshal(msg.Content, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if !isSub {
				if p := promptText(b.Text); p != "" {
					t.Actions = append(t.Actions, Action{At: ts, Kind: Prompt, Summary: p})
				}
			}
		case "tool_result":
			i, ok := pending[b.ToolUseID]
			if !ok {
				continue
			}
			delete(pending, b.ToolUseID)
			a := &t.Actions[i]
			a.Failed = b.IsError
			a.Duration = ts.Sub(a.At)
			if b.IsError {
				res := resultText(b.Content)
				a.Output = truncateOutput(res)
				if a.Kind == Command {
					if m := exitCodeRe.FindStringSubmatch(res); m != nil {
						code, _ := strconv.Atoi(m[1])
						a.ExitCode = &code
					}
				}
			} else if a.Kind == Command {
				zero := 0
				a.ExitCode = &zero
			}
		}
	}
}

func fileSubagent(file string) string {
	if filepath.Base(filepath.Dir(file)) != "subagents" {
		return ""
	}
	name := strings.TrimSuffix(filepath.Base(file), ".jsonl")
	if name == "" {
		return "subagent"
	}
	return name
}

func subagentLabel(rec *ccRecord, fallback string) string {
	if rec.AgentID != "" {
		return rec.AgentID
	}
	if rec.IsSidechain {
		if fallback != "" {
			return fallback
		}
		return "subagent"
	}
	return fallback
}

// jsonPath is how a path appears inside JSON strings (backslashes escaped
// on Windows).
func jsonPath(p string) []byte {
	b, _ := json.Marshal(p)
	return b[1 : len(b)-1]
}

// mentions reports whether raw contains path as a whole path: followed by a
// separator, quote, space or the end, so /work/app doesn't match /work/app2.
func mentions(raw, path []byte) bool {
	const boundary = "/\\\"' \t;&|)"
	for i := 0; ; {
		j := bytes.Index(raw[i:], path)
		if j < 0 {
			return false
		}
		end := i + j + len(path)
		if end == len(raw) || strings.IndexByte(boundary, raw[end]) >= 0 {
			return true
		}
		i = end
	}
}

// promptText returns the prompt to show for a human message, or "" for
// messages Claude Code injects itself (slash-command output and the like).
func promptText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "<command-") || strings.HasPrefix(s, "<local-command") ||
		strings.HasPrefix(s, "[Request interrupted") {
		return ""
	}
	return firstLine(s, 200)
}

func toolAction(b ccBlock, ts time.Time, w Window) Action {
	var in map[string]any
	_ = json.Unmarshal(b.Input, &in)
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := in[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}

	a := Action{At: ts, Tool: b.Name, Summary: b.Name}
	switch b.Name {
	case "Bash":
		a.Kind, a.Summary = Command, firstLine(str("command"), 500)
	case "Edit", "MultiEdit", "Write", "NotebookEdit":
		a.Kind = Edit
		a.Path = w.RelPath(str("file_path", "notebook_path"))
		a.Summary = a.Path
	case "Read":
		a.Kind = Read
		a.Path = w.RelPath(str("file_path"))
		a.Summary = a.Path
	case "Grep", "Glob", "LS", "WebSearch", "WebFetch":
		a.Kind = Search
		if q := str("pattern", "query", "url", "path"); q != "" {
			a.Summary = b.Name + " " + firstLine(q, 200)
		}
	default:
		a.Kind = Tool
		// MCP and other tools: keep the first identifying argument so
		// "mcp__context__web-scrape" becomes "mcp__context__web-scrape https://…".
		if q := str("url", "query", "domain", "task"); q != "" {
			a.Summary = b.Name + " " + firstLine(q, 200)
		} else if q := str("path", "file_path"); q != "" {
			a.Path = w.RelPath(q)
			a.Summary = b.Name + " " + firstLine(a.Path, 200)
		}
	}
	return a
}

// resultText returns the text of a tool_result, whose content is either a
// string or a list of {type: "text", text: ...} blocks.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []ccBlock
	if json.Unmarshal(raw, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			if b.Type == "text" && b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}
