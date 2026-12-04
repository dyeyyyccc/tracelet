package cmd

import (
	"fmt"
	"os"
	"time"

	"github.com/mattn/go-isatty"

	"github.com/dyeyyyccc/tracelet/internal/store"
)

var useColor = os.Getenv("NO_COLOR") == "" && isatty.IsTerminal(os.Stdout.Fd())

func paint(code, s string) string {
	if !useColor {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func bold(s string) string   { return paint("1", s) }
func green(s string) string  { return paint("32", s) }
func red(s string) string    { return paint("31", s) }
func yellow(s string) string { return paint("33", s) }

func statusLabel(status string) string {
	switch status {
	case "A":
		return green("added   ")
	case "D":
		return red("deleted ")
	case "M":
		return yellow("modified")
	default:
		return fmt.Sprintf("%-8s", status)
	}
}

// exitLabel describes how a session ended. Pass color=false inside
// tabwriter tables: escape codes count toward column width and break alignment.
func exitLabel(s *store.Session, color bool) string {
	paintIf := func(f func(string) string, v string) string {
		if color {
			return f(v)
		}
		return v
	}
	switch {
	case s.ExitCode == nil:
		return paintIf(yellow, "running?")
	case *s.ExitCode == 0:
		return paintIf(green, "✓ 0")
	default:
		return paintIf(red, fmt.Sprintf("✗ %d", *s.ExitCode))
	}
}

func changeSummary(s *store.Session) string {
	if s.EndedAt == nil {
		return "-"
	}
	noun := "files"
	if s.FilesChanged == 1 {
		noun = "file"
	}
	return fmt.Sprintf("%d %s +%d -%d", s.FilesChanged, noun, s.Insertions, s.Deletions)
}

func formatDuration(d time.Duration) string {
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

func timeAgo(t time.Time) string {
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

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
