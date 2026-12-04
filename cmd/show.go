package cmd

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

func newShowCmd() *cobra.Command {
	var noTimeline bool
	c := &cobra.Command{
		Use:   "show [session-id]",
		Short: "Show a session's files and step-by-step timeline (default: latest)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			s, err := resolveSession(st, args)
			if err != nil {
				return err
			}
			files, err := st.Files(s.ID)
			if err != nil {
				return err
			}
			events, err := st.Events(s.ID)
			if err != nil {
				return err
			}

			res, loopErr := detectLoops(s, events)

			printHeader(s)
			printFiles(files, events)
			printLoops(res, loopErr)
			if !noTimeline {
				printTimeline(s, events, res)
			}
			if s.EndedAt != nil {
				fmt.Fprintf(os.Stderr, "\nFull diff: tracelet diff %d\n", s.ID)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&noTimeline, "no-timeline", false, "only show the summary and changed files")
	return c
}

func printHeader(s *store.Session) {
	title := fmt.Sprintf("Session #%d", s.ID)
	if s.Label != "" {
		title += "  " + s.Label
	}
	fmt.Println(bold(title))
	fmt.Printf("  command   %s\n", strings.Join(s.Command, " "))
	fmt.Printf("  repo      %s\n", s.Repo)
	fmt.Printf("  started   %s (%s)\n", s.StartedAt.Format("2006-01-02 15:04:05"), timeAgo(s.StartedAt))
	fmt.Printf("  duration  %s\n", formatDuration(s.Duration()))
	fmt.Printf("  exit      %s\n", exitLabel(s, true))
	fmt.Printf("  changes   %s\n", changeSummary(s))
}

// printFiles lists the net changes, with how many times each file was
// written when there is a timeline. A file edited over and over is often
// where an agent got stuck.
func printFiles(files []store.File, events []store.Event) {
	if len(files) == 0 {
		return
	}
	edits := map[string]int{}
	for _, e := range events {
		edits[e.Path]++
	}
	width := 0
	for _, f := range files {
		width = max(width, len(f.Path))
	}
	fmt.Println()
	for _, f := range files {
		line := fmt.Sprintf("  %s  %-*s  %s", statusLabel(f.Status), width, f.Path, lineStat(f.Insertions, f.Deletions))
		if n := edits[f.Path]; n > 1 {
			line += dim(fmt.Sprintf("   %d edits", n))
		}
		fmt.Println(line)
	}
}

func printLoops(res loops.Result, err error) {
	if err != nil {
		fmt.Printf("\n%s\n", dim(err.Error()))
		return
	}
	if len(res.Findings) > 0 {
		fmt.Printf("\n%s\n", bold("Possible loops"))
		for _, g := range res.Groups() {
			fmt.Printf("  %s %s\n", severityMark(g.Severity), g.Subject)
			for _, f := range g.Findings {
				fmt.Printf("      %s\n", f.Message)
			}
		}
	}
	if res.Incomplete {
		fmt.Println(dim("  (some checks skipped: earlier file contents are no longer in the repo)"))
	}
}

func printTimeline(s *store.Session, events []store.Event, res loops.Result) {
	if len(events) == 0 {
		return
	}
	// Mark each step that is part of a finding, using the most severe one.
	marks := map[int]loops.Severity{}
	for _, f := range res.Findings {
		for _, seq := range f.Steps {
			marks[seq] = max(marks[seq], f.Severity)
		}
	}
	width := 0
	for _, e := range events {
		width = max(width, len(e.Path))
	}
	fmt.Printf("\n%s\n", bold("Timeline"))
	for _, e := range events {
		mark := " "
		if sev, ok := marks[e.Seq]; ok {
			mark = severityMark(sev)
		}
		fmt.Printf("%s %s  %s  %-*s  %s\n", mark,
			dim(fmt.Sprintf("%8s", offset(e.At.Sub(s.StartedAt), s.Duration()))),
			kindLabel(e.Kind), width, e.Path, lineStat(e.Insertions, e.Deletions))
	}
}

// offset formats time since the session started. Short sessions get tenths
// of a second; longer ones get m:ss so the column stays narrow.
func offset(d, total time.Duration) string {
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
