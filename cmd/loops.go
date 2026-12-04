package cmd

import "github.com/dyeyyyccc/tracelet/internal/loops"

func severityMark(sev loops.Severity) string {
	if sev == loops.High {
		return red("↻")
	}
	return yellow("↻")
}
