package cmd

import (
	"fmt"

	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

// detectLoops runs loop detection over a session's file timeline and the
// commands from its transcripts.
func detectLoops(s *store.Session, events []store.Event, actions []store.Action) (loops.Result, error) {
	steps := make([]loops.Step, len(events))
	for i, e := range events {
		steps[i] = loops.Step{Seq: e.Seq, At: e.At, Path: e.Path, Kind: e.Kind, Blob: e.Blob,
			Insertions: e.Insertions, Deletions: e.Deletions}
	}
	var cmds []loops.Command
	for _, a := range actions {
		if a.Kind == transcript.Command {
			cmds = append(cmds, loops.Command{Seq: a.Seq, At: a.At, Text: a.Summary, Failed: a.Failed, ExitCode: a.ExitCode})
		}
	}
	if len(steps) == 0 && len(cmds) == 0 {
		return loops.Result{}, nil
	}

	var src loops.Source = noContents{}
	if len(steps) > 0 {
		g, err := loops.NewGitSource(s.Repo, s.BeforeSHA)
		if err != nil {
			return loops.Result{}, fmt.Errorf("loop check skipped: %w", err)
		}
		src = g
	}
	return loops.Detect(steps, cmds, src, loops.Config{}), nil
}

// noContents is the Source for sessions without a file timeline.
type noContents struct{}

func (noContents) Baseline(string) string { return "" }
func (noContents) Hunks(string, string) ([]loops.Hunk, error) {
	return nil, fmt.Errorf("no file contents")
}

func severityMark(sev loops.Severity) string {
	if sev == loops.High {
		return red("↻")
	}
	return yellow("↻")
}
