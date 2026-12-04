package cmd

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

func newShowCmd() *cobra.Command {
	var noTimeline, verbose bool
	c := &cobra.Command{
		Use:   "show [session-id]",
		Short: "Show a session's files, loops and step-by-step timeline (default: latest)",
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
			ts, err := st.Transcripts(s.ID)
			if err != nil {
				return err
			}
			actions, err := st.Actions(s.ID)
			if err != nil {
				return err
			}
			res, loopErr := detectLoops(s, events, actions)

			printHeader(s, ts)
			printFiles(files, events)
			printLoops(res, loopErr)
			if !noTimeline {
				printTimeline(s, events, actions, res, verbose)
			}
			if s.EndedAt != nil {
				fmt.Fprintf(os.Stderr, "\nFull diff: tracelet diff %d\n", s.ID)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&noTimeline, "no-timeline", false, "only show the summary, files and loops")
	c.Flags().BoolVarP(&verbose, "verbose", "v", false, "include file reads, searches and other tool calls in the timeline")
	return c
}

func printHeader(s *store.Session, ts []store.Transcript) {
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
	if len(ts) == 0 {
		return
	}

	agents, models := map[string]bool{}, map[string]bool{}
	var agentList, modelList []string
	var usage transcript.Usage
	for _, t := range ts {
		if !agents[t.Agent] {
			agents[t.Agent] = true
			agentList = append(agentList, t.Agent)
		}
		for _, m := range t.Models {
			if !models[m] {
				models[m] = true
				modelList = append(modelList, m)
			}
		}
		usage.Add(transcript.Usage{Input: t.Input, Output: t.Output, CacheRead: t.CacheRead, CacheWrite: t.CacheWrite})
	}
	agent := strings.Join(agentList, ", ")
	if len(modelList) > 0 {
		sort.Strings(modelList)
		agent += " (" + strings.Join(modelList, ", ") + ")"
	}
	fmt.Printf("  agent     %s\n", agent)
	if usage.Total() > 0 {
		fmt.Printf("  tokens    %s output · %s input · %s cache read · %s cache write\n",
			formatTokens(usage.Output), formatTokens(usage.Input), formatTokens(usage.CacheRead), formatTokens(usage.CacheWrite))
	}
	if s.CostUSD != nil {
		fmt.Printf("  cost      %s %s\n", formatCost(*s.CostUSD), dim("(as reported by the agent)"))
	}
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

// row is one line of the merged timeline.
type row struct {
	at    time.Time
	mark  loops.Severity // 0 = not part of a finding
	label string         // already padded and colored
	text  string
	note  string // shown after the text: line counts, exit status
}

const maxTextWidth = 72

func printTimeline(s *store.Session, events []store.Event, actions []store.Action, res loops.Result, verbose bool) {
	stepMarks, actionMarks := map[int]loops.Severity{}, map[int]loops.Severity{}
	for _, f := range res.Findings {
		for _, seq := range f.Steps {
			stepMarks[seq] = max(stepMarks[seq], f.Severity)
		}
		for _, seq := range f.Actions {
			actionMarks[seq] = max(actionMarks[seq], f.Severity)
		}
	}

	var rows []row
	for _, a := range actions {
		r := row{at: a.At, mark: actionMarks[a.Seq], text: a.Summary}
		switch a.Kind {
		case transcript.Prompt:
			r.label, r.text = cyan("prompt  "), "“"+a.Summary+"”"
		case transcript.Command:
			r.label, r.note = "ran     ", commandResult(a)
		case transcript.Edit:
			// The watcher already shows real file changes; the agent's own
			// edit calls are only worth showing without them.
			if len(events) > 0 && !verbose {
				continue
			}
			r.label = dim("edit    ")
		default:
			if !verbose {
				continue
			}
			r.label = dim(fmt.Sprintf("%-8s", a.Kind))
		}
		rows = append(rows, r)
	}
	nActions := len(rows)
	for _, e := range events {
		rows = append(rows, row{at: e.At, mark: stepMarks[e.Seq], label: kindLabel(e.Kind),
			text: e.Path, note: lineStat(e.Insertions, e.Deletions)})
	}
	if len(rows) == 0 {
		return
	}
	// Merge by time; at the same instant the agent's action comes before the
	// file change it caused.
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].at.Equal(rows[j].at) {
			return rows[i].at.Before(rows[j].at)
		}
		return i < nActions && j >= nActions
	})

	width := 0
	for i := range rows {
		rows[i].text = truncate(rows[i].text, maxTextWidth)
		width = max(width, runeLen(rows[i].text))
	}
	fmt.Printf("\n%s\n", bold("Timeline"))
	for _, r := range rows {
		mark := " "
		if r.mark > 0 {
			mark = severityMark(r.mark)
		}
		line := fmt.Sprintf("%s %s  %s  %s", mark,
			dim(fmt.Sprintf("%8s", offset(r.at.Sub(s.StartedAt), s.Duration()))), r.label, r.text)
		if r.note != "" {
			line += strings.Repeat(" ", width-runeLen(r.text)) + "  " + r.note
		}
		fmt.Println(line)
	}
}

func commandResult(a store.Action) string {
	var out string
	switch {
	case a.ExitCode != nil && *a.ExitCode == 0 && !a.Failed:
		out = green("✓")
	case a.ExitCode != nil:
		out = red(fmt.Sprintf("✗ exit %d", *a.ExitCode))
	case a.Failed:
		out = red("✗ failed")
	}
	if a.Duration >= time.Second {
		out += dim(" · " + formatDuration(a.Duration))
	}
	return out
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
