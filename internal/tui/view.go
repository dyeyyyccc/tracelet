package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/dyeyyyccc/tracelet/internal/format"
	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/rules"
	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

// Plain ANSI colors, so the UI follows the terminal's own theme.
var (
	styleBold     = lipgloss.NewStyle().Bold(true)
	styleDim      = lipgloss.NewStyle().Faint(true)
	styleRed      = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	styleGreen    = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	styleYellow   = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	styleCyan     = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	styleSelected = lipgloss.NewStyle().Reverse(true)
	styleBrand    = lipgloss.NewStyle().Bold(true).Reverse(true)
	styleTabOn    = lipgloss.NewStyle().Bold(true).Underline(true)
)

// Lines each screen uses besides its scrolling body.
const (
	listChrome   = 3 // title, column header, footer
	detailChrome = 6 // title, info, loops summary, blank, tabs, footer
	diffChrome   = 2 // title, footer
)

// View implements tea.Model.
func (m Model) View() tea.View {
	var content string
	switch {
	case m.width == 0:
		content = "loading…"
	case m.screen == screenDetail && m.rep != nil:
		content = m.viewDetail()
	case m.screen == screenDiff:
		content = m.viewDiff()
	default:
		content = m.viewList()
	}
	v := tea.NewView(content)
	v.AltScreen = true
	v.WindowTitle = "tracelet"
	return v
}

// fit truncates each line to one less than the terminal width: writing the
// last column puts terminals into a pending-wrap state they don't all handle
// the same way, which can leave stale text behind on redraw.
func (m Model) fit(lines []string) string {
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, max(1, m.width-1), "…")
	}
	return strings.Join(lines, "\n")
}

func (m Model) titleBar(context, right string) string {
	prefix := styleBrand.Render(" tracelet ") + "  "
	if right == "" {
		return prefix + context
	}
	avail := m.width - 1
	prefixW := lipgloss.Width(prefix)
	rightW := lipgloss.Width(right)
	gap := avail - prefixW - lipgloss.Width(context) - rightW
	if gap < 1 {
		// Keep the right-side status visible by truncating the middle context.
		maxCtx := avail - prefixW - rightW - 2
		if maxCtx < 1 {
			return prefix + context
		}
		context = ansi.Truncate(context, maxCtx, "…")
		gap = avail - prefixW - lipgloss.Width(context) - rightW
		if gap < 1 {
			return prefix + context
		}
	}
	return prefix + context + strings.Repeat(" ", gap) + right
}

func (m Model) footer(help string) string {
	switch {
	case m.status != "":
		return styleYellow.Render(m.status)
	case m.loading:
		return styleDim.Render("loading…")
	}
	return styleDim.Render(help)
}

// window returns the visible slice [top, top+h) of n items so that cur is
// on screen, keeping the cursor about a third from the top when scrolling.
func window(cur, n, h int) (int, int) {
	if h <= 0 || n <= h {
		return 0, n
	}
	top := cur - h/3
	top = max(0, min(top, n-h))
	return top, top + h
}

// ---- list screen ----

func (m Model) viewList() string {
	scope := "all repos"
	if m.repo != "" {
		scope = shortPath(m.repo)
	}
	right := fmt.Sprintf("%d %s ", len(m.sessions), format.Plural(len(m.sessions), "session", "sessions"))
	lines := []string{m.titleBar(scope, styleDim.Render(right))}

	bodyH := m.height - listChrome
	if !m.loaded {
		lines = append(lines, "", "  loading sessions…")
	} else if len(m.sessions) == 0 {
		lines = append(lines, "", "  No sessions yet. Record one with: tracelet run -- <agent>")
	} else {
		idW := len(fmt.Sprintf("#%d", m.sessions[0].ID))
		for _, s := range m.sessions {
			idW = max(idW, len(fmt.Sprintf("#%d", s.ID)))
		}
		cols := fmt.Sprintf("  %-*s %-9s %-9s %-11s %-16s %-7s %s", idW, "ID", "STARTED", "DURATION", "EXIT", "CHANGES", "COST", "TASK")
		lines = append(lines, styleDim.Render(cols))
		top, end := window(m.listCur, len(m.sessions), bodyH)
		for i := top; i < end; i++ {
			lines = append(lines, m.listRow(m.sessions[i], idW, i == m.listCur))
		}
	}
	for len(lines) < m.height-1 {
		lines = append(lines, "")
	}
	lines = append(lines, m.footer("↑↓ select · enter open · a all repos · r refresh · q quit"))
	return m.fit(lines)
}

func (m Model) listRow(s *store.Session, idW int, selected bool) string {
	exit := format.Exit(s)
	cost := "-"
	if s.CostUSD != nil {
		cost = format.Cost(*s.CostUSD)
	}
	task := taskText(s)
	cells := []string{
		fmt.Sprintf("%-*s", idW, fmt.Sprintf("#%d", s.ID)),
		fmt.Sprintf("%-9s", format.TimeAgo(s.StartedAt)),
		fmt.Sprintf("%-9s", format.Duration(s.Duration())),
		fmt.Sprintf("%-11s", exit),
		fmt.Sprintf("%-16s", format.Changes(s)),
		fmt.Sprintf("%-7s", cost),
		task,
	}
	if selected {
		return styleSelected.Render("▸ " + strings.Join(cells, " ") + " ")
	}
	switch {
	case s.EndedAt == nil:
		cells[3] = styleYellow.Render(cells[3])
	case *s.ExitCode == 0:
		cells[3] = styleGreen.Render(cells[3])
	default:
		cells[3] = styleRed.Render(cells[3])
	}
	return "  " + strings.Join(cells, " ")
}

// ---- detail screen ----

func (m Model) viewDetail() string {
	r, s := m.rep, m.rep.Session
	title := fmt.Sprintf("Session #%d · %s", s.ID, taskText(s))
	exit := format.Exit(s)
	switch {
	case s.ExitCode == nil:
		exit = styleYellow.Render(exit)
	case *s.ExitCode == 0:
		exit = styleGreen.Render(exit)
	default:
		exit = styleRed.Render(exit)
	}

	info := []string{format.Duration(s.Duration()), format.Changes(s)}
	sum := r.Summary()
	if len(sum.Agents) > 0 {
		agent := strings.Join(sum.Agents, ", ")
		if len(sum.Models) > 0 {
			agent += " (" + strings.Join(sum.Models, ", ") + ")"
		}
		info = append([]string{agent}, info...)
	}
	if sum.Usage.Output > 0 {
		info = append(info, format.Tokens(sum.Usage.Output)+" output tokens")
	}
	if s.CostUSD != nil {
		info = append(info, format.Cost(*s.CostUSD))
	}

	var loopLine string
	switch n := len(r.Loops.Findings); {
	case r.LoopErr != nil:
		loopLine = styleDim.Render(r.LoopErr.Error())
	case n == 0:
		loopLine = styleDim.Render("no loops detected")
	default:
		top := r.Loops.Findings[0]
		loopLine = mark(top.Severity) + " " + styleBold.Render(fmt.Sprintf("%d possible %s", n, format.Plural(n, "loop", "loops"))) +
			styleDim.Render(" · ") + top.String()
	}

	tabs := []string{
		fmt.Sprintf("Timeline (%d)", len(m.rows)),
		fmt.Sprintf("Files (%d)", len(r.Files)),
		fmt.Sprintf("Rules (%d)", len(r.Rules)),
		fmt.Sprintf("Loops (%d)", len(r.Loops.Findings)),
	}
	for i := range tabs {
		if tab(i) == m.tab {
			tabs[i] = styleTabOn.Render(tabs[i])
		} else {
			tabs[i] = styleDim.Render(tabs[i])
		}
	}

	lines := []string{
		m.titleBar(title, exit+" "),
		"  " + styleDim.Render(strings.Join(info, " · ")),
		"  " + m.summaryLine(loopLine),
		"",
		"  " + strings.Join(tabs, "   "),
	}

	var body []string
	switch m.tab {
	case tabTimeline:
		body = m.timelineLines()
	case tabFiles:
		body = m.fileLines()
	case tabRules:
		body = m.ruleLines()
	default:
		body = m.loopLines()
	}
	lines = append(lines, body...)
	for len(lines) < m.height-1 {
		lines = append(lines, "")
	}

	verbose := "off"
	if m.verbose {
		verbose = "on"
	}
	help := map[tab]string{
		tabTimeline: "↑↓ move · enter diff/details · d full diff · v all tools: " + verbose + " · tab switch · esc back",
		tabFiles:    "↑↓ move · enter file diff · d full diff · tab switch · esc back",
		tabRules:    "↑↓ move · enter jump to timeline · tab switch · esc back",
		tabLoops:    "↑↓ move · enter jump to timeline · tab switch · esc back",
	}[m.tab]
	lines = append(lines, m.footer(help))
	return m.fit(lines)
}

func mark(sev loops.Severity) string {
	switch sev {
	case loops.High:
		return styleRed.Render("↻")
	case loops.Medium:
		return styleYellow.Render("↻")
	}
	return " "
}

func (m Model) bodyHeight() int { return m.height - detailChrome }

func (m Model) timelineLines() []string {
	if len(m.rows) == 0 {
		if m.rep.Session.Running() {
			return []string{"", styleDim.Render("  Recording. Steps appear here as the agent works.")}
		}
		return []string{"", styleDim.Render("  Nothing recorded. Sessions run with --no-watch and no transcript have no timeline.")}
	}
	s := m.rep.Session
	// Text column: as wide as the longest visible text, leaving room for notes.
	textW := 10
	for _, row := range m.rows {
		textW = max(textW, len([]rune(rowText(row))))
	}
	textW = min(textW, max(10, m.width-3-8-2-8-2-2-18))

	top, end := window(m.cur[tabTimeline], len(m.rows), m.bodyHeight())
	var out []string
	for i := top; i < end; i++ {
		row := m.rows[i]
		offset := fmt.Sprintf("%8s", format.Offset(row.At.Sub(s.StartedAt), s.Duration()))
		text := format.Truncate(rowText(row), textW)
		label, note := rowLabel(row), rowNote(row)
		pad := strings.Repeat(" ", textW-len([]rune(text)))
		if i == m.cur[tabTimeline] {
			plain := fmt.Sprintf("▸%s %s  %-8s  %s%s  %s ", markChar(row), offset, displayKind(row.Kind), text, pad, ansi.Strip(note))
			out = append(out, styleSelected.Render(plain))
			continue
		}
		out = append(out, fmt.Sprintf(" %s %s  %s  %s%s  %s", rowMark(row), styleDim.Render(offset), label, text, pad, note))
	}
	return out
}

// rowMark is the timeline's mark column: ! for a broken rule, else ↻ for
// a possible loop.
func rowMark(row report.Row) string {
	if row.Rule {
		return ruleMark
	}
	return mark(row.Mark)
}

func markChar(row report.Row) string {
	switch {
	case row.Rule:
		return "!"
	case row.Mark > 0:
		return "↻"
	}
	return " "
}

var ruleMark = styleRed.Bold(true).Render("!")

// summaryLine is the line under the session info: broken rules first, as
// they matter more than possible loops.
func (m Model) summaryLine(loopLine string) string {
	r := m.rep
	switch {
	case r.RulesErr != nil:
		return styleYellow.Render("rules not checked: "+r.RulesErr.Error()) + styleDim.Render(" · ") + loopLine
	case len(r.Rules) == 0:
		return loopLine
	}
	n := len(r.Rules)
	line := ruleMark + " " + styleBold.Render(fmt.Sprintf("%d broken %s", n, format.Plural(n, "rule", "rules")))
	if k := len(r.Loops.Findings); k > 0 {
		line += styleDim.Render(fmt.Sprintf(" · %d possible %s", k, format.Plural(k, "loop", "loops")))
	}
	return line + styleDim.Render(" · ") + r.Rules[0].String()
}

func (m Model) ruleLines() []string {
	r := m.rep
	switch {
	case r.RulesErr != nil:
		return []string{"", styleYellow.Render("  Rules not checked: " + r.RulesErr.Error())}
	case r.RulesFrom == "":
		return []string{"", styleDim.Render("  No " + rules.File + " in this repo. Add one to flag changes agents shouldn't make;"),
			styleDim.Render("  `tracelet rules` checks it.")}
	case len(r.Rules) == 0:
		return []string{"", styleDim.Render("  No rules broken.")}
	}
	top, end := window(m.cur[tabRules], len(r.Rules), m.bodyHeight())
	var out []string
	for i := top; i < end; i++ {
		f := r.Rules[i]
		why := f.Rule
		if f.Message != "" {
			why += ": " + f.Message
		}
		if i == m.cur[tabRules] {
			out = append(out, styleSelected.Render(fmt.Sprintf("▸ ! %s  %s ", f, why)))
			continue
		}
		out = append(out, fmt.Sprintf("  %s %s  %s", ruleMark, f, styleDim.Render(why)))
	}
	return out
}

func rowText(row report.Row) string {
	if row.Kind == transcript.Prompt {
		return "“" + row.Text + "”"
	}
	return row.Text
}

// displayKind is the label shown for a row kind; commands read as "ran",
// matching `tracelet show`.
func displayKind(kind string) string {
	if kind == transcript.Command {
		return "ran"
	}
	return kind
}

func rowLabel(row report.Row) string {
	k := fmt.Sprintf("%-8s", displayKind(row.Kind))
	switch row.Kind {
	case "created":
		return styleGreen.Render(k)
	case "deleted":
		return styleRed.Render(k)
	case "modified":
		return styleYellow.Render(k)
	case transcript.Prompt:
		return styleCyan.Render(k)
	case transcript.Command:
		return k
	}
	return styleDim.Render(k)
}

func rowNote(row report.Row) string {
	if row.IsFile() {
		return lineStat(row.Event.Insertions, row.Event.Deletions)
	}
	if row.Action == nil {
		return ""
	}
	a := row.Action
	var out string
	switch {
	case row.Kind == transcript.Command:
		switch {
		case a.ExitCode != nil && *a.ExitCode == 0 && !a.Failed:
			out = styleGreen.Render("✓")
		case a.ExitCode != nil:
			out = styleRed.Render(fmt.Sprintf("✗ exit %d", *a.ExitCode))
		case a.Failed:
			out = styleRed.Render("✗ failed")
		}
		if a.Duration.Seconds() >= 1 {
			out += styleDim.Render(" · " + format.Duration(a.Duration))
		}
	case a.Failed:
		out = styleRed.Render("✗ failed")
	}
	if a.Subagent != "" {
		if out != "" {
			out += styleDim.Render(" · subagent")
		} else {
			out = styleDim.Render("subagent")
		}
	}
	return out
}

func lineStat(ins, del int) string {
	if ins < 0 {
		return styleDim.Render("binary")
	}
	return styleGreen.Render(fmt.Sprintf("+%d", ins)) + " " + styleRed.Render(fmt.Sprintf("-%d", del))
}

func (m Model) fileLines() []string {
	files := m.rep.Files
	if len(files) == 0 {
		return []string{"", styleDim.Render("  No files changed.")}
	}
	edits := m.rep.EditCounts()
	pathW := 0
	for _, f := range files {
		pathW = max(pathW, len([]rune(f.Path)))
	}
	pathW = min(pathW, max(10, m.width-40))
	top, end := window(m.cur[tabFiles], len(files), m.bodyHeight())
	var out []string
	for i := top; i < end; i++ {
		f := files[i]
		kind := map[string]string{"A": "created", "D": "deleted", "M": "modified"}[f.Status]
		if kind == "" {
			kind = f.Status
		}
		path := format.Truncate(f.Path, pathW)
		pad := strings.Repeat(" ", pathW-len([]rune(path)))
		count := ""
		if n := edits[f.Path]; n > 1 {
			count = fmt.Sprintf("   %d edits", n)
		}
		if i == m.cur[tabFiles] {
			out = append(out, styleSelected.Render(fmt.Sprintf("▸ %-8s  %s%s  %s%s ", kind, path, pad, ansi.Strip(lineStat(f.Insertions, f.Deletions)), count)))
			continue
		}
		label := rowLabel(report.Row{Kind: kind})
		out = append(out, fmt.Sprintf("  %s  %s%s  %s%s", label, path, pad, lineStat(f.Insertions, f.Deletions), styleDim.Render(count)))
	}
	return out
}

func (m Model) loopLines() []string {
	fs := m.rep.Loops.Findings
	if len(fs) == 0 {
		msg := "  No loops detected."
		if m.rep.Loops.Incomplete {
			msg += " Some checks were skipped: earlier file contents are no longer in the repo."
		}
		return []string{"", styleDim.Render(msg)}
	}
	top, end := window(m.cur[tabLoops], len(fs), m.bodyHeight())
	var out []string
	for i := top; i < end; i++ {
		f := fs[i]
		if i == m.cur[tabLoops] {
			out = append(out, styleSelected.Render(fmt.Sprintf("▸ ↻ %s: %s ", f.Subject(), f.Message)))
			continue
		}
		out = append(out, fmt.Sprintf("  %s %s%s %s", mark(f.Severity), styleBold.Render(f.Subject()), styleDim.Render(":"), f.Message))
	}
	return out
}

// ---- diff screen ----

func (m Model) viewDiff() string {
	pct := fmt.Sprintf("%3.0f%% ", m.vp.ScrollPercent()*100)
	lines := []string{m.titleBar(m.diffTitle, styleDim.Render(pct))}
	lines = append(lines, strings.Split(m.vp.View(), "\n")...)
	for len(lines) < m.height-1 {
		lines = append(lines, "")
	}
	lines = lines[:max(1, m.height-1)]
	lines = append(lines, m.footer("↑↓ pgup/pgdn scroll · ←→ pan · esc back · ctrl+c quit"))
	return m.fit(lines)
}

// styleDiff colors a unified diff.
func styleDiff(diff string) string {
	lines := strings.Split(strings.TrimRight(diff, "\n"), "\n")
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"),
			strings.HasPrefix(l, "diff --git"), strings.HasPrefix(l, "index "):
			lines[i] = styleBold.Render(l)
		case strings.HasPrefix(l, "@@"):
			lines[i] = styleCyan.Render(l)
		case strings.HasPrefix(l, "+"):
			lines[i] = styleGreen.Render(l)
		case strings.HasPrefix(l, "-"):
			lines[i] = styleRed.Render(l)
		}
	}
	if len(lines) == 1 && lines[0] == "" {
		return styleDim.Render("(no changes)")
	}
	return strings.Join(lines, "\n")
}

// shortPath replaces the home directory with ~.
func shortPath(p string) string {
	if home := homeDir(); home != "" && strings.HasPrefix(p, home) {
		return "~" + p[len(home):]
	}
	return p
}

// taskText is what a session was for: its label, else the command it ran.
func taskText(s *store.Session) string {
	if s.Label != "" {
		return s.Label
	}
	return strings.Join(s.Command, " ")
}
