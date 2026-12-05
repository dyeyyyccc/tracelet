// Package tui is tracelet's interactive terminal UI: browse sessions, walk a
// session's timeline, and open the diff of any step.
//
// Three screens:
//
//	list    sessions in the repo (refreshes while open)
//	detail  one session: timeline, files and loops tabs
//	diff    a scrollable diff or details view for the selected item
package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

// Run starts the TUI. repo limits the list to one repository; "" lists all.
// If openID is non-zero, that session opens first.
func Run(st *store.Store, repo string, openID int64) error {
	_, err := tea.NewProgram(New(st, repo, openID)).Run()
	return err
}

type screen int

const (
	screenList screen = iota
	screenDetail
	screenDiff
)

type tab int

const (
	tabTimeline tab = iota
	tabFiles
	tabRules
	tabLoops
	numTabs
)

// refreshEvery is how often the session list reloads, so sessions recorded
// in another terminal show up without restarting the TUI.
var refreshEvery = time.Second // a var so tests can shorten it

// Model is the Bubble Tea model.
type Model struct {
	st      *store.Store
	repo    string // "" = all repos
	allRepo string // the repo to return to when toggling "all" off
	openID  int64

	width, height int
	screen        screen
	status        string // one-line message (errors, notices) shown in the footer

	// list screen
	sessions []*store.Session
	listCur  int
	loaded   bool

	// detail screen
	rep        *report.Report
	rows       []report.Row
	tab        tab
	cur        [numTabs]int
	verbose    bool
	loading    bool
	refreshing bool // a reload of a running session is in flight

	// diff screen
	vp        viewport.Model
	diffTitle string
}

// New creates the model. See Run.
func New(st *store.Store, repo string, openID int64) Model {
	return Model{st: st, repo: repo, allRepo: repo, openID: openID, vp: viewport.New()}
}

// Messages produced by commands.
type (
	sessionsMsg struct {
		sessions []*store.Session
		err      error
	}
	reportMsg struct {
		rep     *report.Report
		err     error
		refresh bool // a reload of the open session, not a newly opened one
	}
	diffMsg struct {
		title, body string
		err         error
	}
	tickMsg time.Time
)

func (m Model) loadSessions() tea.Cmd {
	st, repo := m.st, m.repo
	return func() tea.Msg {
		s, err := st.List(repo, 500)
		return sessionsMsg{s, err}
	}
}

func (m Model) loadReport(id int64, refresh bool) tea.Cmd {
	st := m.st
	return func() tea.Msg {
		s, err := st.Get(id)
		if err != nil {
			return reportMsg{err: err, refresh: refresh}
		}
		r, err := report.Load(st, s)
		return reportMsg{r, err, refresh}
	}
}

func tick() tea.Cmd {
	return tea.Tick(refreshEvery, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.loadSessions(), tick()}
	if m.openID != 0 {
		cmds = append(cmds, m.loadReport(m.openID, false))
	}
	return tea.Batch(cmds...)
}

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.vp.SetWidth(max(1, msg.Width-1)) // fit() keeps the last column free
		m.vp.SetHeight(max(1, msg.Height-diffChrome))
		return m, nil

	case sessionsMsg:
		if msg.err != nil {
			m.status = "error: " + msg.err.Error()
			return m, nil
		}
		// Keep the same session selected when new ones arrive above it.
		var selected int64
		if m.listCur < len(m.sessions) {
			selected = m.sessions[m.listCur].ID
		}
		m.sessions, m.loaded = msg.sessions, true
		m.listCur = clamp(m.listCur, len(m.sessions))
		for i, s := range m.sessions {
			if s.ID == selected {
				m.listCur = i
				break
			}
		}
		return m, nil

	case tickMsg:
		switch {
		case m.screen == screenList:
			return m, tea.Batch(m.loadSessions(), tick())
		case m.screen == screenDetail && m.rep != nil && m.rep.Session.Running() && !m.refreshing:
			// A session still being recorded: reload it to follow along.
			m.refreshing = true
			return m, tea.Batch(m.loadReport(m.rep.Session.ID, true), tick())
		}
		return m, tick()

	case reportMsg:
		if msg.refresh {
			return m.applyRefresh(msg), nil
		}
		m.loading = false
		if msg.err != nil {
			m.status = "error: " + msg.err.Error()
			return m, nil
		}
		m.rep, m.screen, m.status = msg.rep, screenDetail, ""
		m.rows = m.rep.Timeline(m.verbose)
		m.tab, m.cur = tabTimeline, [numTabs]int{}
		if m.rep.Session.Running() {
			m.cur[tabTimeline] = max(0, len(m.rows)-1) // follow the newest step
		}
		if m.openID != 0 { // opened from the command line: select it in the list too
			for i, s := range m.sessions {
				if s.ID == m.openID {
					m.listCur = i
				}
			}
			m.openID = 0
		}
		return m, nil

	case diffMsg:
		m.loading = false
		if msg.err != nil {
			m.status = "error: " + msg.err.Error()
			return m, nil
		}
		m.diffTitle = msg.title
		m.vp.SetContent(styleDiff(msg.body))
		m.vp.GotoTop()
		m.screen = screenDiff
		return m, nil

	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}

	if m.screen == screenDiff {
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	m.status = ""

	switch m.screen {
	case screenList:
		switch key {
		case "q":
			return m, tea.Quit
		case "enter", "right", "l":
			if len(m.sessions) > 0 && !m.loading {
				m.loading = true
				return m, m.loadReport(m.sessions[m.listCur].ID, false)
			}
		case "r":
			return m, m.loadSessions()
		case "a":
			if m.repo == "" {
				m.repo = m.allRepo
			} else {
				m.repo = ""
			}
			if m.repo == "" && m.allRepo == "" {
				m.status = "already showing every repo"
			}
			m.listCur = 0
			return m, m.loadSessions()
		}

	case screenDetail:
		switch key {
		case "esc", "q", "left", "h", "backspace":
			m.screen, m.rep = screenList, nil
			return m, m.loadSessions()
		case "tab", "]":
			m.tab = (m.tab + 1) % numTabs
		case "shift+tab", "[":
			m.tab = (m.tab + numTabs - 1) % numTabs
		case "1", "2", "3", "4":
			m.tab = tab(key[0] - '1')
		case "v":
			// Keep the cursor on the same step or action. If it was on a row
			// that is now hidden, stay on the nearest earlier visible row.
			var at report.Row
			if len(m.rows) > 0 {
				at = m.rows[m.cur[tabTimeline]]
			}
			m.verbose = !m.verbose
			m.rows = m.rep.Timeline(m.verbose)
			m.cur[tabTimeline] = 0
			for i, row := range m.rows {
				if sameRow(row, at) {
					m.cur[tabTimeline] = i
					break
				}
				if !row.At.After(at.At) {
					m.cur[tabTimeline] = i
				}
			}
		case "d":
			return m.openFullDiff()
		case "enter", "right", "l":
			return m.openSelected()
		}

	case screenDiff:
		switch key {
		case "esc", "q", "backspace":
			m.screen = screenDetail
			return m, nil
		}
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		return m, cmd
	}

	switch key {
	case "up", "k":
		return m.move(-1), nil
	case "down", "j":
		return m.move(1), nil
	case "pgup":
		return m.move(-m.pageSize()), nil
	case "pgdown", "space":
		return m.move(m.pageSize()), nil
	case "home", "g":
		return m.move(-1 << 30), nil
	case "end", "G":
		return m.move(1 << 30), nil
	}
	return m, nil
}

// applyRefresh swaps in a reloaded report of the open session, keeping the
// tab and the selection. A cursor on the newest step follows new steps.
func (m Model) applyRefresh(msg reportMsg) Model {
	m.refreshing = false
	if msg.err != nil || m.rep == nil || m.screen != screenDetail || msg.rep.Session.ID != m.rep.Session.ID {
		return m // gone back to the list, or opened another session meanwhile
	}
	following := len(m.rows) == 0 || m.cur[tabTimeline] == len(m.rows)-1
	var at report.Row
	if len(m.rows) > 0 {
		at = m.rows[m.cur[tabTimeline]]
	}
	m.rep = msg.rep
	m.rows = m.rep.Timeline(m.verbose)
	if following {
		m.cur[tabTimeline] = max(0, len(m.rows)-1)
	} else {
		for i, row := range m.rows {
			if sameRow(row, at) {
				m.cur[tabTimeline] = i
				break
			}
		}
	}
	for t := tab(0); t < numTabs; t++ {
		m.cur[t] = clamp(m.cur[t], m.tabLen(t))
	}
	return m
}

// move shifts the cursor of the current list by delta, clamped.
func (m Model) move(delta int) Model {
	switch m.screen {
	case screenList:
		m.listCur = clamp(m.listCur+delta, len(m.sessions))
	case screenDetail:
		m.cur[m.tab] = clamp(m.cur[m.tab]+delta, m.tabLen(m.tab))
	case screenDiff:
		if delta < 0 {
			m.vp.ScrollUp(-delta)
		} else {
			m.vp.ScrollDown(delta)
		}
	}
	return m
}

func (m Model) tabLen(t tab) int {
	if m.rep == nil {
		return 0
	}
	switch t {
	case tabTimeline:
		return len(m.rows)
	case tabFiles:
		return len(m.rep.Files)
	case tabRules:
		return len(m.rep.Rules)
	default:
		return len(m.rep.Loops.Findings)
	}
}

// openSelected acts on the selected item of the current tab.
func (m Model) openSelected() (tea.Model, tea.Cmd) {
	if m.rep == nil || m.tabLen(m.tab) == 0 {
		return m, nil
	}
	rep := m.rep
	switch m.tab {
	case tabTimeline:
		row := m.rows[m.cur[tabTimeline]]
		if row.IsFile() {
			seq, path := row.Event.Seq, row.Event.Path
			m.loading = true
			return m, func() tea.Msg {
				body, err := rep.StepDiff(seq)
				return diffMsg{fmt.Sprintf("step %d · %s %s", seq, row.Kind, path), body, err}
			}
		}
		return m.showText(actionTitle(row), actionDetails(rep.Session, row.Action)), nil

	case tabFiles:
		path := rep.Files[m.cur[tabFiles]].Path
		m.loading = true
		return m, func() tea.Msg {
			body, err := rep.FileDiff(path)
			return diffMsg{"session diff · " + path, body, err}
		}

	case tabRules:
		// Jump to the first step that broke the rule; without a timeline,
		// open the file's diff instead.
		f := rep.Rules[m.cur[tabRules]]
		for i, row := range m.rows {
			if row.Event != nil && contains(f.Steps, row.Event.Seq) {
				m.tab, m.cur[tabTimeline] = tabTimeline, i
				return m, nil
			}
		}
		path := f.Paths[0]
		m.loading = true
		return m, func() tea.Msg {
			body, err := rep.FileDiff(path)
			return diffMsg{"session diff · " + path, body, err}
		}

	default:
		// Jump to the first timeline row involved in the finding.
		f := rep.Loops.Findings[m.cur[tabLoops]]
		for i, row := range m.rows {
			if (row.Event != nil && contains(f.Steps, row.Event.Seq)) ||
				(row.Action != nil && contains(f.Actions, row.Action.Seq)) {
				m.tab, m.cur[tabTimeline] = tabTimeline, i
				return m, nil
			}
		}
		m.status = "the steps for this finding are hidden; press v to show all"
		return m, nil
	}
}

func (m Model) openFullDiff() (tea.Model, tea.Cmd) {
	rep := m.rep
	m.loading = true
	return m, func() tea.Msg {
		body, err := rep.FullDiff()
		return diffMsg{fmt.Sprintf("session #%d · full diff", rep.Session.ID), body, err}
	}
}

func (m Model) showText(title, body string) Model {
	m.diffTitle = title
	m.vp.SetContent(body)
	m.vp.GotoTop()
	m.screen = screenDiff
	return m
}

func actionTitle(row report.Row) string {
	switch row.Kind {
	case transcript.Prompt:
		return "prompt"
	case transcript.Command:
		return "command"
	}
	return row.Kind
}

// actionDetails is the text shown when opening a prompt, command or tool call.
func actionDetails(s *store.Session, a *store.Action) string {
	var b strings.Builder
	field := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%-10s %s\n", k, v)
		}
	}
	field("agent", a.Agent)
	field("subagent", a.Subagent)
	field("tool", a.Tool)
	field("at", fmt.Sprintf("%s (+%s)", a.At.Format("15:04:05"), a.At.Sub(s.StartedAt).Round(100*time.Millisecond)))
	if a.Duration > 0 {
		field("took", a.Duration.Round(100*time.Millisecond).String())
	}
	if a.Kind == transcript.Command {
		switch {
		case a.ExitCode != nil:
			field("exit", fmt.Sprint(*a.ExitCode))
		case a.Failed:
			field("result", "failed")
		}
	} else if a.Failed {
		field("result", "failed")
	}
	field("path", a.Path)
	b.WriteString("\n" + a.Summary + "\n")
	if a.Output != "" {
		b.WriteString("\noutput:\n" + a.Output + "\n")
	}
	return b.String()
}

func (m Model) pageSize() int { return max(1, m.height-10) }

// sameRow reports whether two timeline rows are the same step or action.
func sameRow(a, b report.Row) bool {
	switch {
	case a.Event != nil && b.Event != nil:
		return a.Event.Seq == b.Event.Seq
	case a.Action != nil && b.Action != nil:
		return a.Action.Seq == b.Action.Seq
	}
	return false
}

func clamp(i, n int) int {
	if n == 0 || i < 0 {
		return 0
	}
	if i >= n {
		return n - 1
	}
	return i
}

func contains(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
