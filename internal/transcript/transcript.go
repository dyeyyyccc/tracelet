// Package transcript reads what an agent said and did during a session:
// prompts, commands, tool calls, tokens and cost.
//
// Each supported agent has a Reader that finds its transcript files and
// extracts the part that falls inside the session's time window. Agents
// without a reader can append to the file named by $TRACELET_EVENTS, which
// tracelet sets for every wrapped command (see events.go).
package transcript

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// Action kinds.
const (
	Prompt  = "prompt"  // a message from the human
	Command = "command" // a shell command the agent ran
	Edit    = "edit"    // the agent wrote or edited a file
	Read    = "read"    // the agent read a file
	Search  = "search"  // grep / glob / web search and similar
	Tool    = "tool"    // any other tool call
)

// Action is one thing the agent (or the human) did.
type Action struct {
	At       time.Time
	Kind     string
	Tool     string        // tool name as the agent calls it, e.g. "Bash"
	Summary  string        // the command, prompt text, or tool name
	Path     string        // repo-relative file, for edits and reads
	Failed   bool          // the tool reported an error
	ExitCode *int          // for commands, when known
	Duration time.Duration // from call to result, when known
}

// Usage is token usage summed over a session.
type Usage struct {
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
}

// Add accumulates u2 into u.
func (u *Usage) Add(u2 Usage) {
	u.Input += u2.Input
	u.Output += u2.Output
	u.CacheRead += u2.CacheRead
	u.CacheWrite += u2.CacheWrite
}

// Total is every token processed, cached or not.
func (u Usage) Total() int64 { return u.Input + u.Output + u.CacheRead + u.CacheWrite }

// Transcript is the slice of one agent transcript that falls inside a session.
type Transcript struct {
	Agent   string // e.g. "claude-code"
	File    string
	Models  []string
	Actions []Action
	Usage   Usage
	// CostUSD is the cost reported by the agent itself, or nil if unknown.
	CostUSD *float64
}

// Empty reports whether nothing from this transcript fell in the window.
func (t *Transcript) Empty() bool {
	return len(t.Actions) == 0 && t.Usage.Total() == 0 && t.CostUSD == nil
}

// Window is the session being matched: its repo and time range.
type Window struct {
	Repo  string
	Start time.Time
	End   time.Time
}

// slack absorbs clock skew between the agent's timestamps and ours.
const slack = 2 * time.Second

// Contains reports whether t falls inside the window (with a little slack).
func (w Window) Contains(t time.Time) bool {
	return !t.Before(w.Start.Add(-slack)) && !t.After(w.End.Add(slack))
}

// InRepo reports whether dir is the repo or inside it.
func (w Window) InRepo(dir string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(w.Repo, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// RelPath makes an absolute path repo-relative (slash-separated). Paths
// outside the repo are returned unchanged.
func (w Window) RelPath(p string) string {
	if p == "" || !filepath.IsAbs(p) {
		return filepath.ToSlash(p)
	}
	rel, err := filepath.Rel(w.Repo, p)
	if err != nil || strings.HasPrefix(rel, "..") {
		return p
	}
	return filepath.ToSlash(rel)
}

// Reader finds and parses one agent's transcripts.
type Reader interface {
	Agent() string
	// Find returns transcript files that may contain activity in the window.
	Find(w Window) ([]string, error)
	// Parse extracts the activity inside the window from one file.
	Parse(file string, w Window) (*Transcript, error)
}

// Collect runs every reader and returns the non-empty transcripts found for
// the window. Errors from one reader don't stop the others, and a reader may
// return a partial transcript together with a warning.
func Collect(w Window, readers ...Reader) ([]*Transcript, []error) {
	var out []*Transcript
	var errs []error
	for _, r := range readers {
		files, err := r.Find(w)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.Agent(), err))
			continue
		}
		for _, f := range files {
			t, err := r.Parse(f, w)
			if err != nil {
				errs = append(errs, err)
			}
			if t != nil && !t.Empty() {
				out = append(out, t)
			}
		}
	}
	return out, errs
}

// firstLine trims s to its first non-empty line, at most n runes.
func firstLine(s string, n int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i]) + " …"
	}
	if r := []rune(s); len(r) > n {
		s = string(r[:n-1]) + "…"
	}
	return s
}
