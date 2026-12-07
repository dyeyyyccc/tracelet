// Package prsummary writes a pull-request comment describing the agent
// sessions behind a change: what they cost, which repo rules they broke,
// where they looped, which commands failed before passing, and a short
// timeline of each.
//
// The output is GitHub-flavored Markdown. Text that came from the agent or
// the user (prompts, commands, file names) is escaped so it can't break the
// layout, ping people with @mentions or link unrelated issues.
package prsummary

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/format"
	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/rules"
	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

// Marker starts every summary, so a later run can find and update its own
// comment instead of adding another.
const Marker = "<!-- tracelet:pr-summary -->"

// MaxLen keeps the comment under GitHub's 65,536-character limit with room
// to spare. Longer summaries drop timeline rows, then timelines.
const MaxLen = 60_000

// Options shape the summary.
type Options struct {
	Branch  string // the PR's branch, for the headline; "" to leave it out
	Version string // tracelet's version, for the footer
	// HidePrompts leaves out what the user asked the agent: prompt text
	// and session labels.
	HidePrompts bool
	// MaxSteps caps each session's timeline; 0 means the default (30).
	MaxSteps int
}

const defaultMaxSteps = 30

// Markdown renders the summary for the given sessions, oldest first.
func Markdown(reps []*report.Report, o Options) string {
	reps = append([]*report.Report(nil), reps...)
	sort.SliceStable(reps, func(i, j int) bool { return reps[i].Session.StartedAt.Before(reps[j].Session.StartedAt) })
	steps := o.MaxSteps
	if steps <= 0 {
		steps = defaultMaxSteps
	}
	// Shrink until it fits: fewer timeline rows, then no timelines.
	for _, n := range []int{steps, min(steps, 10), 0} {
		out := render(reps, o, n)
		if len(out) <= MaxLen {
			return out
		}
	}
	return render(reps[max(0, len(reps)-20):], o, 0)
}

func render(reps []*report.Report, o Options, maxSteps int) string {
	var b strings.Builder
	b.WriteString(Marker + "\n")
	b.WriteString("### tracelet: how this change was made\n\n")
	if len(reps) == 0 {
		b.WriteString("No agent sessions were recorded for this branch.\n")
		footer(&b, o)
		return b.String()
	}
	b.WriteString(headline(reps, o) + "\n\n")

	ruleLines, loopLines, retryLines := findings(reps)
	if len(ruleLines) > 0 {
		fmt.Fprintf(&b, "> [!CAUTION]\n> **%d broken repo %s** (`%s`)\n", len(ruleLines), format.Plural(len(ruleLines), "rule", "rules"), rules.File)
		for _, l := range ruleLines {
			b.WriteString("> - " + l + "\n")
		}
		b.WriteString("\n")
	}
	if len(loopLines) > 0 || len(retryLines) > 0 {
		b.WriteString("**Worth a look**\n\n")
		for _, l := range loopLines {
			b.WriteString("- " + l + "\n")
		}
		for _, l := range retryLines {
			b.WriteString("- " + l + "\n")
		}
		if len(loopLines) > 0 {
			b.WriteString("\n<sub>↻ possible loops are hints, not verdicts: iterating is normal.</sub>\n")
		}
		b.WriteString("\n")
	}

	b.WriteString("| Session | Task | Agent | Time | Changes | Commands | Exit | Cost |\n")
	b.WriteString("|---|---|---|--:|---|---|---|--:|\n")
	for _, r := range reps {
		b.WriteString(sessionRow(r, o) + "\n")
	}
	b.WriteString("\n")

	if maxSteps > 0 {
		for _, r := range reps {
			timeline(&b, r, o, maxSteps)
		}
	}
	footer(&b, o)
	return b.String()
}

func headline(reps []*report.Report, o Options) string {
	var (
		total     time.Duration
		cost      float64
		priced    bool
		files     = map[string]bool{}
		ins, dels int
		agents    []string                // in first-seen order
		models    = map[string][]string{} // agent → its models
	)
	for _, r := range reps {
		s := r.Session
		total += s.Duration()
		if s.CostUSD != nil {
			cost += *s.CostUSD
			priced = true
		}
		for _, f := range r.Files {
			files[f.Path] = true
		}
		ins += max(s.Insertions, 0)
		dels += max(s.Deletions, 0)
		if sum := r.Summary(); len(sum.Agents) > 0 {
			a := strings.Join(sum.Agents, ", ")
			if _, ok := models[a]; !ok {
				agents = append(agents, a)
				models[a] = nil
			}
			for _, m := range sum.Models {
				if !slices.Contains(models[a], m) {
					models[a] = append(models[a], m)
				}
			}
		}
	}
	parts := []string{fmt.Sprintf("**%d agent %s**", len(reps), format.Plural(len(reps), "session", "sessions"))}
	if o.Branch != "" {
		parts[0] += " on " + code(o.Branch, false)
	}
	parts = append(parts, format.Duration(total))
	if priced {
		parts = append(parts, format.Cost(cost))
	}
	if len(agents) > 0 {
		names := make([]string, len(agents))
		for i, a := range agents {
			names[i] = withModels(a, models[a])
		}
		parts = append(parts, text(strings.Join(names, ", ")))
	}
	parts = append(parts, fmt.Sprintf("%d %s touched (+%d −%d)", len(files), format.Plural(len(files), "file", "files"), ins, dels))
	return strings.Join(parts, " · ")
}

// findings gathers the lines for the broken-rules, loops and retries
// sections, each naming its session.
//
// The same finding in several sessions (a rule broken again, a command
// that failed in each) is one line naming all of them.
func findings(reps []*report.Report) (ruleLines, loopLines, retryLines []string) {
	var rules, loopsL, retries lines
	for _, r := range reps {
		id := r.Session.ID
		for _, f := range r.Rules {
			l := fmt.Sprintf("%s: %s: %s", code(f.Rule, false), codeList(f.Paths), text(f.Detail))
			if f.Message != "" {
				l += " — _" + text(strings.TrimSpace(f.Message)) + "_"
			}
			rules.add(l, id)
		}
		if r.RulesErr != nil {
			rules.add("rules not checked: "+text(r.RulesErr.Error()), id)
		}
		for _, g := range r.Loops.Groups() {
			// The failing-command detector is covered by the retries lines.
			var msgs []string
			for _, f := range g.Findings {
				if f.Kind != "failing" {
					msgs = append(msgs, text(f.Message))
				}
			}
			if len(msgs) == 0 {
				continue
			}
			mark := "↻"
			if g.Severity == loops.High {
				mark = "**↻**"
			}
			loopsL.add(fmt.Sprintf("%s %s: %s", mark, code(g.Subject, false), strings.Join(msgs, "; ")), id)
		}
		for _, c := range commandStats(r.Actions) {
			if c.Failures == 0 {
				continue
			}
			var what string
			switch {
			case c.LastFailed && c.Failures == c.Runs:
				what = fmt.Sprintf("failed %s and never passed", times(c.Failures))
			case c.LastFailed:
				what = fmt.Sprintf("failed %s, and was still failing at the end", times(c.Failures))
			default:
				what = fmt.Sprintf("failed %s before passing", times(c.Failures))
			}
			mark := "✗"
			if !c.LastFailed {
				mark = "✓"
			}
			retries.add(fmt.Sprintf("%s %s %s", mark, code(format.Truncate(c.Text, 100), false), what), id)
		}
	}
	return rules.render(), loopsL.render(), retries.render()
}

// lines are finding lines in first-seen order, each with the sessions it
// was found in.
type lines struct {
	order    []string
	sessions map[string][]int64
}

func (l *lines) add(line string, session int64) {
	if l.sessions == nil {
		l.sessions = map[string][]int64{}
	}
	ids, seen := l.sessions[line]
	if !seen {
		l.order = append(l.order, line)
	}
	if !slices.Contains(ids, session) {
		l.sessions[line] = append(ids, session)
	}
}

func (l *lines) render() []string {
	out := make([]string, len(l.order))
	for i, line := range l.order {
		out[i] = line + " " + sessionRef(l.sessions[line])
	}
	return out
}

// sessionRef is "<sub>session 3</sub>" or "<sub>sessions 3, 5</sub>".
// Never "#3": GitHub would link it to issue or PR 3.
func sessionRef(ids []int64) string {
	strs := make([]string, len(ids))
	for i, id := range ids {
		strs[i] = strconv.FormatInt(id, 10)
	}
	return fmt.Sprintf("<sub>%s %s</sub>", format.Plural(len(ids), "session", "sessions"), strings.Join(strs, ", "))
}

func times(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}

// CommandStat is how one command fared across a session.
type CommandStat struct {
	Text       string
	Runs       int
	Failures   int
	LastFailed bool
}

// commandStats groups a session's commands by their text, in order of
// first run.
func commandStats(actions []store.Action) []CommandStat {
	var out []CommandStat
	index := map[string]int{}
	for _, a := range actions {
		if a.Kind != transcript.Command || a.Subagent != "" {
			continue
		}
		t := oneLine(a.Summary)
		if t == "" {
			continue
		}
		i, ok := index[t]
		if !ok {
			i = len(out)
			index[t] = i
			out = append(out, CommandStat{Text: t})
		}
		failed := a.Failed || (a.ExitCode != nil && *a.ExitCode != 0)
		out[i].Runs++
		if failed {
			out[i].Failures++
		}
		out[i].LastFailed = failed
	}
	return out
}

func sessionRow(r *report.Report, o Options) string {
	s := r.Session
	task := strings.Join(s.Command, " ")
	if s.Label != "" && !o.HidePrompts {
		task = s.Label
	}
	agent := agentName(r)
	if agent == "" {
		agent = "—"
	} else {
		agent = text(agent)
	}
	changes := fmt.Sprintf("%d %s +%d −%d", s.FilesChanged, format.Plural(s.FilesChanged, "file", "files"), s.Insertions, s.Deletions)
	if s.EndedAt == nil && s.FilesChanged == 0 {
		changes = "—"
	}
	cmds := "—"
	if stats := commandStats(r.Actions); len(stats) > 0 {
		runs, failed := 0, 0
		for _, c := range stats {
			runs += c.Runs
			failed += c.Failures
		}
		cmds = fmt.Sprintf("%d", runs)
		if failed > 0 {
			cmds += fmt.Sprintf(" (%d failed)", failed)
		}
	}
	cost := "—"
	if s.CostUSD != nil {
		cost = format.Cost(*s.CostUSD)
	}
	exit := format.Exit(s)
	if exit == "● recording" {
		exit = "recording"
	}
	cells := []string{
		fmt.Sprintf("%d", s.ID),
		text(format.Truncate(task, 80)),
		agent,
		format.Duration(s.Duration()),
		changes,
		cmds,
		exit,
		cost,
	}
	return "| " + strings.Join(cells, " | ") + " |"
}

func timeline(b *strings.Builder, r *report.Report, o Options, maxSteps int) {
	s := r.Session
	rows := r.Timeline(false)
	if len(rows) == 0 {
		return
	}
	title := fmt.Sprintf("Session %d timeline (%d %s)", s.ID, len(rows), format.Plural(len(rows), "step", "steps"))
	fmt.Fprintf(b, "<details>\n<summary>%s</summary>\n\n", title)
	b.WriteString("| | When | What | |\n|---|---|---|---|\n")
	total := s.Duration()
	shown := rows
	if len(rows) > maxSteps {
		shown = rows[:maxSteps]
	}
	for _, row := range shown {
		mark := ""
		switch {
		case row.Rule:
			mark = "!"
		case row.Mark > 0:
			mark = "↻"
		}
		what, note := rowCells(row, o)
		fmt.Fprintf(b, "| %s | %s | %s | %s |\n", mark, format.Offset(row.At.Sub(s.StartedAt), total), what, note)
	}
	if len(rows) > len(shown) {
		fmt.Fprintf(b, "\n…and %d more. See them with `tracelet show %d`.\n", len(rows)-len(shown), s.ID)
	}
	b.WriteString("\n</details>\n\n")
}

func rowCells(row report.Row, o Options) (what, note string) {
	if e := row.Event; e != nil {
		stat := "binary"
		if e.Insertions >= 0 {
			stat = fmt.Sprintf("+%d −%d", e.Insertions, e.Deletions)
		}
		return row.Kind + " " + code(e.Path, true), stat
	}
	a := row.Action
	switch a.Kind {
	case transcript.Prompt:
		if o.HidePrompts {
			return "prompt", "_(hidden)_"
		}
		return "prompt", "“" + text(format.Truncate(oneLine(a.Summary), 160)) + "”"
	case transcript.Command:
		res := "✓"
		if a.Failed || (a.ExitCode != nil && *a.ExitCode != 0) {
			res = "✗"
			if a.ExitCode != nil {
				res += fmt.Sprintf(" exit %d", *a.ExitCode)
			}
		}
		if a.Duration > 0 {
			res += " · " + format.Duration(a.Duration)
		}
		return "ran " + code(format.Truncate(oneLine(a.Summary), 100), true), res
	default:
		return a.Kind + " " + code(format.Truncate(oneLine(a.Summary), 100), true), ""
	}
}

// agentName is the session's agent and models, "" if unknown.
func agentName(r *report.Report) string {
	sum := r.Summary()
	if len(sum.Agents) == 0 {
		return ""
	}
	return withModels(strings.Join(sum.Agents, ", "), sum.Models)
}

// withModels is "claude-code (model-x, model-y)".
func withModels(agent string, models []string) string {
	if len(models) == 0 {
		return agent
	}
	return agent + " (" + strings.Join(models, ", ") + ")"
}

func footer(b *strings.Builder, o Options) {
	v := ""
	if o.Version != "" && o.Version != "dev" {
		v = " " + o.Version
	}
	fmt.Fprintf(b, "<sub>Recorded with [tracelet](https://github.com/dyeyyyccc/tracelet)%s. Sessions stay on the author's machine; this comment is regenerated by `tracelet pr --post`.</sub>\n", v)
}

// ---- escaping ----

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

var mdSpecial = strings.NewReplacer(
	`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`,
	"<", "&lt;", ">", "&gt;", "&", "&amp;", "|", `\|`, "~", `\~`,
)

// refRE finds @mentions and #123 issue references.
var refRE = regexp.MustCompile(`(^|[^\w])([@#][\w][\w.-]*)`)

// text makes s safe as inline Markdown: one line, Markdown and HTML
// escaped, and @mentions and #references put in code so GitHub doesn't
// notify people or link issues.
func text(s string) string {
	s = mdSpecial.Replace(oneLine(s))
	return refRE.ReplaceAllString(s, "$1`$2`")
}

// code wraps s as an inline code span. In a table cell, pipes must be
// escaped even inside code.
func code(s string, inTable bool) string {
	s = oneLine(s)
	if s == "" {
		return ""
	}
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	if inTable {
		s = strings.ReplaceAll(s, "|", `\|`)
	}
	return fence + s + fence
}

func codeList(paths []string) string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = code(p, false)
	}
	return strings.Join(out, ", ")
}
