package cmd

import "github.com/dyeyyyccc/tracelet/internal/loops"

// ruleMark flags a broken repo rule.
func ruleMark() string { return red(bold("!")) }

func severityMark(sev loops.Severity) string {
	if sev == loops.High {
		return red("↻")
	}
	return yellow("↻")
}
