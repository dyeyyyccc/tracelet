package cmd

import (
	"fmt"

	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

// detectLoops runs loop detection over a recorded session's timeline.
func detectLoops(s *store.Session, events []store.Event) (loops.Result, error) {
	if len(events) == 0 {
		return loops.Result{}, nil
	}
	src, err := loops.NewGitSource(s.Repo, s.BeforeSHA)
	if err != nil {
		return loops.Result{}, fmt.Errorf("loop check skipped: %w", err)
	}
	steps := make([]loops.Step, len(events))
	for i, e := range events {
		steps[i] = loops.Step{Seq: e.Seq, Path: e.Path, Kind: e.Kind, Blob: e.Blob,
			Insertions: e.Insertions, Deletions: e.Deletions}
	}
	return loops.Detect(steps, src, loops.Config{}), nil
}

func severityMark(sev loops.Severity) string {
	if sev == loops.High {
		return red("↻")
	}
	return yellow("↻")
}
