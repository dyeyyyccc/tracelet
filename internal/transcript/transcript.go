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
	"unicode/utf8"
)

// Action kinds.
const (
	Prompt  = "prompt"  // a message from the human
	Reply   = "reply"   // a text response or plan from the assistant
	Thought = "thought" // internal reasoning / thinking block from the assistant
	Command = "command" // a shell command the agent ran
	Edit    = "edit"    // the agent wrote or edited a file
	Read    = "read"    // the agent read a file
	Search  = "search"  // grep / glob / web search and similar
	Tool    = "tool"    // any other tool call
)

// Action is one thing the agent (or the human) did.
type Action struct {
	At               time.Time
	Kind             string
	Tool             string        // tool name as the agent calls it, e.g. "Bash"
	Summary          string        // the command, prompt text, or tool name
	Path             string        // repo-relative file, for edits and reads
	Failed           bool          // the tool reported an error
	ExitCode         *int          // for commands, when known
	Duration         time.Duration // from call to result, when known
	Output           string        // bounded output snippet (e.g. error output or full reply/thought)
	Subagent         string        // non-empty when the action came from a subagent / sidechain
	InputTokens      int64         // tokens billed to this API message, when attributed
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	CostUSD          *float64 // cost delta attributed to this action, when known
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

// InRepo reports whether dir is the repo or inside it, resolving symlinks
// when a direct comparison fails (e.g. /var vs /private/var on macOS).
func (w Window) InRepo(dir string) bool {
	if dir == "" {
		return false
	}
	if withinDir(w.Repo, dir) {
		return true
	}
	return withinDir(resolvePath(w.Repo), resolvePath(dir))
}

// RelPath makes an absolute path repo-relative (slash-separated). Paths
// outside the repo are returned unchanged.
func (w Window) RelPath(p string) string {
	if p == "" || !filepath.IsAbs(p) {
		return filepath.ToSlash(p)
	}
	if rel, ok := relWithin(w.Repo, p); ok {
		return rel
	}
	if rel, ok := relWithin(resolvePath(w.Repo), resolvePath(p)); ok {
		return rel
	}
	return p
}

func withinDir(root, path string) bool {
	_, ok := relWithin(root, path)
	return ok
}

func relWithin(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// resolvePath resolves symlinks along p, falling back to resolving the
// deepest existing ancestor when the leaf does not exist on disk.
func resolvePath(p string) string {
	if p == "" {
		return ""
	}
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	var tail []string
	cur := p
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return real
		}
	}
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

const maxOutputBytes = 4096

// truncateOutput trims whitespace and bounds s to maxOutputBytes, keeping
// both the beginning and the end so error headers and final summaries survive.
func truncateOutput(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxOutputBytes {
		return s
	}
	const sep = "\n… (truncated) …\n"
	headMax := 1536
	tailMax := maxOutputBytes - headMax - len(sep)

	head := cutUTF8Prefix(s, headMax)
	if nl := strings.LastIndexByte(head, '\n'); nl > headMax/2 {
		head = head[:nl]
	}
	tail := cutUTF8Suffix(s, tailMax)
	if nl := strings.IndexByte(tail, '\n'); nl >= 0 && nl < tailMax/2 {
		tail = tail[nl+1:]
	}
	return head + sep + tail
}

func cutUTF8Prefix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

func cutUTF8Suffix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}
