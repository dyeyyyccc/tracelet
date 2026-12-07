package otlp

import (
	"strings"
	"unicode/utf8"
)

// Bounds for values copied onto spans. File contents and diffs are not
// exported at all; these limits cover prompts, commands and outputs.
const (
	maxText     = 1024
	maxOutput   = 2048
	maxThought  = 512
	maxEditLine = 256
	maxPaths    = 100
	maxThoughts = 8
	maxSpanName = 200
)

// truncate shortens s to at most max runes, on a rune boundary, and drops NULs.
// A shortened value ends with an ellipsis so the cut is visible.
func truncate(s string, max int) string {
	s = strings.ReplaceAll(s, "\x00", "")
	if max <= 0 || s == "" {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	cut := max - 1
	n := 0
	for i := range s {
		if n == cut {
			return s[:i] + "…"
		}
		n++
	}
	return s
}

// oneLine is the first line of s, trimmed and truncated. Diffs are
// multi-line, so a file edit keeps its description and loses the patch.
func oneLine(s string, max int) string {
	line, _, _ := strings.Cut(s, "\n")
	line = strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(line, "---"),
		strings.HasPrefix(line, "+++"),
		strings.HasPrefix(line, "@@"),
		strings.HasPrefix(line, "diff "):
		return ""
	}
	return truncate(line, max)
}

// fuller returns whichever of a or b carries more text.
func fuller(a, b string) string {
	if len(b) > len(a) {
		return b
	}
	return a
}
