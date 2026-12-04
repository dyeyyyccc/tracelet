package cmd

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/mattn/go-isatty"

	"github.com/dyeyyyccc/tracelet/internal/format"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

// Plain formatting shared with the TUI.
var (
	changeSummary  = format.Changes
	formatDuration = format.Duration
	timeAgo        = format.TimeAgo
	truncate       = format.Truncate
	plural         = format.Plural
	formatCost     = format.Cost
	formatTokens   = format.Tokens
)

var useColor = os.Getenv("NO_COLOR") == "" && isatty.IsTerminal(os.Stdout.Fd())

func paint(code, s string) string {
	if !useColor {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func bold(s string) string   { return paint("1", s) }
func dim(s string) string    { return paint("2", s) }
func red(s string) string    { return paint("31", s) }
func green(s string) string  { return paint("32", s) }
func yellow(s string) string { return paint("33", s) }
func cyan(s string) string   { return paint("36", s) }

func runeLen(s string) int { return len([]rune(s)) }

// statusLabel turns a git status letter into the same words the timeline uses.
func statusLabel(status string) string {
	switch status {
	case "A":
		return kindLabel("created")
	case "D":
		return kindLabel("deleted")
	case "M":
		return kindLabel("modified")
	default:
		return fmt.Sprintf("%-8s", status)
	}
}

func kindLabel(kind string) string {
	switch kind {
	case "created":
		return green("created ")
	case "deleted":
		return red("deleted ")
	case "modified":
		return yellow("modified")
	default:
		return fmt.Sprintf("%-8s", kind)
	}
}

// exitLabel describes how a session ended. Pass color=false inside
// tabwriter tables: escape codes count toward column width and break alignment.
func exitLabel(s *store.Session, color bool) string {
	text := format.Exit(s)
	if !color {
		return text
	}
	switch {
	case s.ExitCode == nil:
		return yellow(text)
	case *s.ExitCode == 0:
		return green(text)
	default:
		return red(text)
	}
}

func lineStat(ins, del int) string {
	if ins < 0 {
		return dim("binary")
	}
	return green(fmt.Sprintf("+%d", ins)) + " " + red(fmt.Sprintf("-%d", del))
}

// commandResult describes a command's outcome: "✓", "✗ exit 1 · 3.2s".
func commandResult(exitCode *int, failed bool, d time.Duration) string {
	var out string
	switch {
	case exitCode != nil && *exitCode == 0 && !failed:
		out = green("✓")
	case exitCode != nil:
		out = red(fmt.Sprintf("✗ exit %d", *exitCode))
	case failed:
		out = red("✗ failed")
	}
	if d >= time.Second {
		out += dim(" · " + formatDuration(d))
	}
	return out
}

// colorDiff colors a unified diff for the terminal.
func colorDiff(diff string) string {
	if !useColor {
		return diff
	}
	lines := strings.Split(diff, "\n")
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
			lines[i] = bold(l)
		case strings.HasPrefix(l, "@@"):
			lines[i] = cyan(l)
		case strings.HasPrefix(l, "+"):
			lines[i] = green(l)
		case strings.HasPrefix(l, "-"):
			lines[i] = red(l)
		}
	}
	return strings.Join(lines, "\n")
}
