// Package format turns durations, times, costs and counts into short,
// uncolored text shared by the CLI and the TUI.
package format

import (
	"fmt"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/store"
)

// Duration formats d compactly: 850ms, 3.2s, 4m05s, 1h12m. Zero or negative is "-".
func Duration(d time.Duration) string {
	switch {
	case d <= 0:
		return "-"
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// TimeAgo formats t relative to now: "just now", "5m ago", "Jan 2".
func TimeAgo(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return t.Format("Jan 2")
	}
}

// Offset formats time since a session started. Sessions under a minute get
// tenths of a second; longer ones get m:ss so the column stays narrow.
func Offset(d, total time.Duration) string {
	if d < 0 {
		d = 0
	}
	if total < time.Minute {
		return fmt.Sprintf("+%.1fs", d.Seconds())
	}
	if d < time.Hour {
		return fmt.Sprintf("+%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("+%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
}

// Cost formats dollars: "$0.42", "<$0.01".
func Cost(usd float64) string {
	if usd > 0 && usd < 0.01 {
		return "<$0.01"
	}
	return fmt.Sprintf("$%.2f", usd)
}

// Tokens formats a token count: 950, 12.3k, 4.1M.
func Tokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprint(n)
	}
}

// Changes summarizes a session's net change: "3 files +10 -2".
func Changes(s *store.Session) string {
	if s.EndedAt == nil && s.FilesChanged == 0 {
		return "-"
	}
	return fmt.Sprintf("%d %s +%d -%d", s.FilesChanged, Plural(s.FilesChanged, "file", "files"), s.Insertions, s.Deletions)
}

// Exit describes how a session ended: "✓ 0", "✗ 3", "● recording", or
// "unfinished" when the recorder stopped without finishing (e.g. killed).
func Exit(s *store.Session) string {
	switch {
	case s.Running():
		return "● recording"
	case s.ExitCode == nil:
		return "unfinished"
	case *s.ExitCode == 0:
		return "✓ 0"
	default:
		return fmt.Sprintf("✗ %d", *s.ExitCode)
	}
}

// Truncate shortens s to at most n runes, ending with "…" when cut.
func Truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return "…"
	}
	return string(r[:n-1]) + "…"
}

// Plural picks one or many by n.
func Plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
