package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/format"
	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/rules"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

func newShowCmd() *cobra.Command {
	var noTimeline, verbose bool
	c := &cobra.Command{
		Use:   "show [session-id]",
		Short: "Show a session's files, broken rules, loops and timeline (default: latest)",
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
			r, err := report.Load(st, s)
			if err != nil {
				return err
			}
			printHeader(r)
			printFiles(r)
			printRules(r)
			printLoops(r)
			printTurns(r)
			if !noTimeline {
				printTimeline(r, verbose)
			}
			if s.EndedAt != nil {
				fmt.Fprintf(os.Stderr, "\nFull diff: tracelet diff %d   ·   one step: tracelet diff %d --step N   ·   browse: tracelet tui\n", s.ID, s.ID)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&noTimeline, "no-timeline", false, "only show the summary, files, rules and loops")
	c.Flags().BoolVarP(&verbose, "verbose", "v", false, "include file reads, searches and other tool calls in the timeline")
	return c
}

func printHeader(r *report.Report) {
	s := r.Session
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
	if len(r.Transcripts) == 0 {
		return
	}
	sum := r.Summary()
	agent := strings.Join(sum.Agents, ", ")
	if len(sum.Models) > 0 {
		agent += " (" + strings.Join(sum.Models, ", ") + ")"
	}
	fmt.Printf("  agent     %s\n", agent)
	if u := sum.Usage; u.Total() > 0 {
		fmt.Printf("  tokens    %s output · %s input · %s cache read · %s cache write\n",
			formatTokens(u.Output), formatTokens(u.Input), formatTokens(u.CacheRead), formatTokens(u.CacheWrite))
	}
	if s.CostUSD != nil {
		fmt.Printf("  cost      %s %s\n", formatCost(*s.CostUSD), dim("(as reported by the agent)"))
	}
	if w := r.Web(); w.Fetches > 0 {
		fmt.Printf("  web       %s\n", w)
	}
}

// printFiles lists the net changes, with how many times each file was
// written when there is a timeline. A file edited over and over is often
// where an agent got stuck.
func printFiles(r *report.Report) {
	if len(r.Files) == 0 {
		return
	}
	edits := r.EditCounts()
	width := 0
	for _, f := range r.Files {
		width = max(width, len(f.Path))
	}
	fmt.Println()
	for _, f := range r.Files {
		line := fmt.Sprintf("  %s  %-*s  %s", statusLabel(f.Status), width, f.Path, lineStat(f.Insertions, f.Deletions))
		if n := edits[f.Path]; n > 1 {
			line += dim(fmt.Sprintf("   %d edits", n))
		}
		fmt.Println(line)
	}
}

// printRules lists the repo rules (.tracelet.yml) the session broke.
func printRules(r *report.Report) {
	if r.RulesErr != nil {
		fmt.Printf("\n%s\n", yellow("Rules not checked: "+r.RulesErr.Error()))
		return
	}
	if len(r.Rules) == 0 {
		return
	}
	fmt.Printf("\n%s %s\n", bold("Broken rules"), dim("("+rules.File+")"))
	for _, f := range r.Rules {
		fmt.Printf("  %s %s\n", ruleMark(), f)
		msg := f.Rule
		if f.Message != "" {
			msg += ": " + f.Message
		}
		fmt.Printf("      %s\n", dim(msg))
	}
}

func printLoops(r *report.Report) {
	if r.LoopErr != nil {
		fmt.Printf("\n%s\n", dim(r.LoopErr.Error()))
		return
	}
	if len(r.Loops.Findings) > 0 {
		fmt.Printf("\n%s\n", bold("Possible loops"))
		for _, g := range r.Loops.Groups() {
			fmt.Printf("  %s %s\n", severityMark(g.Severity), g.Subject)
			for _, f := range g.Findings {
				fmt.Printf("      %s\n", f.Message)
			}
		}
	}
	if r.Loops.Incomplete {
		fmt.Println(dim("  (some checks skipped: earlier file contents are no longer in the repo)"))
	}
}

// printTurns prints a compact per-turn breakdown (prompt, assistant plan/reply,
// files changed, tokens and cost) when the session has prompts or assistant replies.
func printTurns(r *report.Report) {
	turns := r.Turns()
	hasNarrative := false
	for _, t := range turns {
		if t.Prompt != nil || len(t.Replies) > 0 || len(t.Thoughts) > 0 {
			hasNarrative = true
			break
		}
	}
	if !hasNarrative {
		return
	}
	fmt.Printf("\n%s\n", bold("Turns"))
	for _, t := range turns {
		title := "(no prompt)"
		if t.Prompt != nil {
			title = "“" + truncate(t.Prompt.Summary, 64) + "”"
		}
		var meta []string
		if d := t.Duration(); d > 0 {
			meta = append(meta, formatDuration(d))
		}
		if len(t.Files) > 0 {
			meta = append(meta, fmt.Sprintf("%d %s", len(t.Files), plural(len(t.Files), "file", "files")))
		}
		if t.FailedCmds > 0 {
			meta = append(meta, red(fmt.Sprintf("%d failed", t.FailedCmds)))
		}
		if t.Usage.Output > 0 {
			meta = append(meta, formatTokens(t.Usage.Output)+" out")
		}
		if t.CostUSD != nil {
			prefix := ""
			if t.CostEstimated {
				prefix = "~"
			}
			meta = append(meta, prefix+formatCost(*t.CostUSD))
		}
		line := fmt.Sprintf("  %s  %s", bold(fmt.Sprintf("#%d", t.Number)), title)
		if len(meta) > 0 {
			line += "  " + dim("· "+strings.Join(meta, " · "))
		}
		fmt.Println(line)
		if len(t.Replies) > 0 {
			last := t.Replies[len(t.Replies)-1]
			fmt.Printf("      %s %s\n", dim("said:"), truncate(last.Summary, 88))
		}
	}
}

const maxTextWidth = 72

func printTimeline(r *report.Report, verbose bool) {
	rows := r.Timeline(verbose)
	if len(rows) == 0 {
		return
	}
	texts := make([]string, len(rows))
	width := 0
	for i, row := range rows {
		texts[i] = rowText(row)
		width = max(width, runeLen(texts[i]))
	}
	s := r.Session
	fmt.Printf("\n%s\n", bold("Timeline"))
	for i, row := range rows {
		mark := " "
		switch {
		case row.Rule:
			mark = ruleMark()
		case row.Mark > 0:
			mark = severityMark(row.Mark)
		}
		line := fmt.Sprintf("%s %s  %s  %s", mark,
			dim(fmt.Sprintf("%8s", format.Offset(row.At.Sub(s.StartedAt), s.Duration()))), rowLabel(row), texts[i])
		if note := rowNote(row); note != "" {
			line += strings.Repeat(" ", width-runeLen(texts[i])) + "  " + note
		}
		fmt.Println(line)
		if row.Action != nil && row.Action.Failed && row.Action.Output != "" {
			printFailureSnippet(row.Action.Output, row.Action.ExitCode != nil)
		}
	}
}

// printFailureSnippet prints up to 3 lines of a failed action's output below
// its timeline row so the reason for a failure is visible at a glance.
func printFailureSnippet(out string, hasExitCode bool) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if hasExitCode && len(lines) > 1 && strings.HasPrefix(lines[0], "Exit code ") {
		lines = lines[1:]
	}
	const maxLines = 3
	shown := 0
	for _, l := range lines {
		l = strings.TrimRight(l, "\r")
		if strings.TrimSpace(l) == "" {
			continue
		}
		if shown == maxLines {
			fmt.Printf("                      %s\n", dim("… (open in `tracelet tui` or `tracelet view` for full output)"))
			return
		}
		fmt.Printf("                      %s\n", dim(truncate(l, 100)))
		shown++
	}
}

func rowText(row report.Row) string {
	t := truncate(row.Text, maxTextWidth)
	if row.Kind == transcript.Prompt {
		t = "“" + truncate(row.Text, maxTextWidth-2) + "”"
	}
	return t
}

func rowLabel(row report.Row) string {
	switch {
	case row.IsFile():
		return kindLabel(row.Kind)
	case row.Kind == transcript.Prompt:
		return cyan("prompt  ")
	case row.Kind == transcript.Reply:
		return cyan("said    ")
	case row.Kind == transcript.Thought:
		return dim("thought ")
	case row.Kind == transcript.Command:
		return "ran     "
	default:
		return dim(fmt.Sprintf("%-8s", row.Kind))
	}
}

func rowNote(row report.Row) string {
	if row.IsFile() {
		return lineStat(row.Event.Insertions, row.Event.Deletions)
	}
	if row.Action == nil {
		return ""
	}
	var out string
	switch {
	case row.Kind == transcript.Command:
		out = commandResult(row.Action.ExitCode, row.Action.Failed, row.Action.Duration)
	case row.Action.Failed:
		out = red("✗ failed")
	}
	if row.Action.Subagent != "" {
		if out != "" {
			out += dim(" · subagent")
		} else {
			out = dim("subagent")
		}
	}
	return out
}
