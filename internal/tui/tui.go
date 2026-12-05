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

	"github.com/dyeyyyccc/tracelet/internal/format"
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
	tabTurns
	numTabs
)

type previewMode int

const (
	previewAuto previewMode = iota // on when terminal is wide enough
	previewOn                      // forced on with 'p'
	previewOff                     // forced off with 'p'
)

const (
	splitAutoWidth      = 120 // enable split preview automatically at or above this width
	splitMinManualWidth = 80  // minimum width when toggled on manually with 'p'
	maxPreviewCache     = 64  // bound cached raw diffs per session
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
	turns      []report.Turn
	tab        tab
	cur        [numTabs]int
	verbose    bool
	loading    bool
	refreshing bool // a reload of a running session is in flight

	// split-pane live preview on detail screen
	preview        previewMode
	previewVP      viewport.Model
	previewKey     string // identifies what is currently shown/loading
	previewTitle   string
	previewLoading bool
	previewErr     string
	previewCache   map[string]string // previewKey -> raw diff body
	previewOrder   []string          // insertion order for FIFO cache eviction

	// diff screen
	vp        viewport.Model
	diffTitle string
}

// New creates the model. See Run.
func New(st *store.Store, repo string, openID int64) Model {
	return Model{
		st: st, repo: repo, allRepo: repo, openID: openID,
		vp: viewport.New(), previewVP: viewport.New(),
		previewCache: map[string]string{},
	}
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
	previewMsg struct {
		key, title, body string
		err              error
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
		m.resizePreview()
		return m.syncPreview()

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
			return m.applyRefresh(msg)
		}
		m.loading = false
		if msg.err != nil {
			m.status = "error: " + msg.err.Error()
			return m, nil
		}
		m.rep, m.screen, m.status = msg.rep, screenDetail, ""
		m.rows = m.rep.Timeline(m.verbose)
		m.turns = m.rep.Turns()
		m.tab, m.cur = tabTimeline, [numTabs]int{}
		m.previewCache = map[string]string{}
		m.previewOrder = nil
		m.previewKey, m.previewTitle, m.previewErr, m.previewLoading = "", "", "", false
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
		m.resizePreview()
		return m.syncPreview()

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

	case previewMsg:
		if msg.err == nil && msg.key != "" {
			m.cachePreview(msg.key, msg.body)
		}
		if msg.key != m.previewKey {
			return m, nil // selection moved while loading
		}
		m.previewLoading = false
		m.previewTitle = msg.title
		if msg.err != nil {
			m.previewErr = msg.err.Error()
			return m, nil
		}
		m.previewErr = ""
		m.previewVP.SetContent(styleDiff(msg.body))
		m.previewVP.GotoTop()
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
			return m.syncPreview()
		case "shift+tab", "[":
			m.tab = (m.tab + numTabs - 1) % numTabs
			return m.syncPreview()
		case "1", "2", "3", "4", "5":
			m.tab = tab(key[0] - '1')
			return m.syncPreview()
		case "p":
			if m.splitActive() {
				m.preview = previewOff
				return m, nil
			}
			if m.width < splitMinManualWidth {
				m.status = fmt.Sprintf("terminal needs at least %d columns for split preview", splitMinManualWidth)
				return m, nil
			}
			m.preview = previewOn
			m.resizePreview()
			return m.syncPreview()
		case "J", "ctrl+d":
			if m.splitActive() {
				delta := 1
				if key == "ctrl+d" {
					delta = max(1, m.previewVP.Height()/2)
				}
				m.previewVP.ScrollDown(delta)
			}
			return m, nil
		case "K", "ctrl+u":
			if m.splitActive() {
				delta := 1
				if key == "ctrl+u" {
					delta = max(1, m.previewVP.Height()/2)
				}
				m.previewVP.ScrollUp(delta)
			}
			return m, nil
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
			return m.syncPreview()
		case "d":
			return m.openFullDiff()
		case "enter", "right", "l":
			return m.openSelected()
		}

	case screenDiff:
		switch key {
		case "esc", "q", "backspace":
			m.screen = screenDetail
			return m.syncPreview()
		}
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		return m, cmd
	}

	switch key {
	case "up", "k":
		m = m.move(-1)
		return m.syncPreview()
	case "down", "j":
		m = m.move(1)
		return m.syncPreview()
	case "pgup":
		m = m.move(-m.pageSize())
		return m.syncPreview()
	case "pgdown", "space":
		m = m.move(m.pageSize())
		return m.syncPreview()
	case "home", "g":
		m = m.move(-1 << 30)
		return m.syncPreview()
	case "end", "G":
		m = m.move(1 << 30)
		return m.syncPreview()
	}
	return m, nil
}

// applyRefresh swaps in a reloaded report of the open session, keeping the
// tab and the selection. A cursor on the newest step follows new steps.
func (m Model) applyRefresh(msg reportMsg) (tea.Model, tea.Cmd) {
	m.refreshing = false
	if msg.err != nil || m.rep == nil || m.screen != screenDetail || msg.rep.Session.ID != m.rep.Session.ID {
		return m, nil // gone back to the list, or opened another session meanwhile
	}
	following := len(m.rows) == 0 || m.cur[tabTimeline] == len(m.rows)-1
	var at report.Row
	if len(m.rows) > 0 {
		at = m.rows[m.cur[tabTimeline]]
	}
	// Net file diffs and in-flight actions can change as new steps land.
	for k := range m.previewCache {
		if strings.HasPrefix(k, "file:") {
			delete(m.previewCache, k)
		}
	}
	if len(m.previewOrder) > 0 {
		kept := m.previewOrder[:0]
		for _, k := range m.previewOrder {
			if _, ok := m.previewCache[k]; ok {
				kept = append(kept, k)
			}
		}
		m.previewOrder = kept
	}
	if strings.HasPrefix(m.previewKey, "file:") || strings.HasPrefix(m.previewKey, "action:") || strings.HasPrefix(m.previewKey, "turn:") {
		m.previewKey = ""
	}
	m.rep = msg.rep
	m.rows = m.rep.Timeline(m.verbose)
	m.turns = m.rep.Turns()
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
	return m.syncPreview()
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
	case tabTurns:
		return len(m.turns)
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
			title := fmt.Sprintf("step %d · %s %s", seq, row.Kind, path)
			key := fmt.Sprintf("step:%d:%d", rep.Session.ID, seq)
			if cached, ok := m.previewCache[key]; ok {
				return m.showText(title, styleDiff(cached)), nil
			}
			m.loading = true
			return m, func() tea.Msg {
				body, err := rep.StepDiff(seq)
				return diffMsg{title, body, err}
			}
		}
		return m.showText(actionTitle(row), actionDetails(rep.Session, row.Action)), nil

	case tabFiles:
		path := rep.Files[m.cur[tabFiles]].Path
		title := "session diff · " + path
		key := fmt.Sprintf("file:%d:%s", rep.Session.ID, path)
		if cached, ok := m.previewCache[key]; ok {
			return m.showText(title, styleDiff(cached)), nil
		}
		m.loading = true
		return m, func() tea.Msg {
			body, err := rep.FileDiff(path)
			return diffMsg{title, body, err}
		}

	case tabRules:
		// Jump to the first step that broke the rule; without a timeline,
		// open the file's diff instead.
		f := rep.Rules[m.cur[tabRules]]
		for i, row := range m.rows {
			if row.Event != nil && contains(f.Steps, row.Event.Seq) {
				m.tab, m.cur[tabTimeline] = tabTimeline, i
				return m.syncPreview()
			}
		}
		path := f.Paths[0]
		m.loading = true
		return m, func() tea.Msg {
			body, err := rep.FileDiff(path)
			return diffMsg{"session diff · " + path, body, err}
		}

	case tabTurns:
		turn := m.turns[m.cur[tabTurns]]
		return m.showText(fmt.Sprintf("turn #%d", turn.Number), turnDetails(rep, turn)), nil

	default:
		// Jump to the first timeline row involved in the finding.
		f := rep.Loops.Findings[m.cur[tabLoops]]
		for i, row := range m.rows {
			if (row.Event != nil && contains(f.Steps, row.Event.Seq)) ||
				(row.Action != nil && contains(f.Actions, row.Action.Seq)) {
				m.tab, m.cur[tabTimeline] = tabTimeline, i
				return m.syncPreview()
			}
		}
		m.status = "the steps for this finding are hidden; press v to show all"
		return m, nil
	}
}

// splitActive reports whether the detail screen should render side by side.
func (m Model) splitActive() bool {
	if m.screen != screenDetail || m.rep == nil {
		return false
	}
	if m.tab != tabTimeline && m.tab != tabFiles && m.tab != tabTurns {
		return false
	}
	switch m.preview {
	case previewOff:
		return false
	case previewOn:
		return m.width >= splitMinManualWidth
	default:
		return m.width >= splitAutoWidth
	}
}

func (m Model) splitWidths() (leftW, rightW int) {
	usable := max(1, m.width-1)
	leftW = max(36, min(68, usable*44/100))
	rightW = max(1, usable-leftW-3) // 3 cols for " │ "
	return leftW, rightW
}

func (m *Model) resizePreview() {
	_, rightW := m.splitWidths()
	m.previewVP.SetWidth(rightW)
	m.previewVP.SetHeight(max(1, m.bodyHeight()-1)) // 1 line for preview header
}

// syncPreview keeps the split-pane preview aligned with the current selection.
func (m Model) syncPreview() (tea.Model, tea.Cmd) {
	if !m.splitActive() {
		return m, nil
	}
	rep := m.rep
	switch m.tab {
	case tabTimeline:
		if len(m.rows) == 0 {
			m.previewKey, m.previewTitle, m.previewErr, m.previewLoading = "", "", "", false
			return m, nil
		}
		row := m.rows[m.cur[tabTimeline]]
		if row.IsFile() {
			seq, path := row.Event.Seq, row.Event.Path
			key := fmt.Sprintf("step:%d:%d", rep.Session.ID, seq)
			title := fmt.Sprintf("step %d · %s %s", seq, row.Kind, path)
			return m.loadPreviewDiff(key, title, func() (string, error) { return rep.StepDiff(seq) })
		}
		key := fmt.Sprintf("action:%d:%d", rep.Session.ID, row.Action.Seq)
		if key == m.previewKey && !m.previewLoading {
			return m, nil
		}
		m.previewKey = key
		m.previewTitle = actionTitle(row)
		m.previewLoading, m.previewErr = false, ""
		m.previewVP.SetContent(actionDetails(rep.Session, row.Action))
		m.previewVP.GotoTop()
		return m, nil

	case tabFiles:
		if len(rep.Files) == 0 {
			m.previewKey, m.previewTitle, m.previewErr, m.previewLoading = "", "", "", false
			return m, nil
		}
		path := rep.Files[m.cur[tabFiles]].Path
		key := fmt.Sprintf("file:%d:%s", rep.Session.ID, path)
		title := "session diff · " + path
		return m.loadPreviewDiff(key, title, func() (string, error) { return rep.FileDiff(path) })

	case tabTurns:
		if len(m.turns) == 0 {
			m.previewKey, m.previewTitle, m.previewErr, m.previewLoading = "", "", "", false
			return m, nil
		}
		turn := m.turns[m.cur[tabTurns]]
		key := fmt.Sprintf("turn:%d:%d", rep.Session.ID, turn.Number)
		if key == m.previewKey && !m.previewLoading {
			return m, nil
		}
		m.previewKey = key
		m.previewTitle = fmt.Sprintf("turn #%d", turn.Number)
		m.previewLoading, m.previewErr = false, ""
		m.previewVP.SetContent(turnDetails(rep, turn))
		m.previewVP.GotoTop()
		return m, nil
	}
	return m, nil
}

func (m *Model) cachePreview(key, body string) {
	if m.previewCache == nil {
		m.previewCache = map[string]string{}
	}
	if _, exists := m.previewCache[key]; exists {
		m.previewCache[key] = body
		return
	}
	for len(m.previewCache) >= maxPreviewCache && len(m.previewOrder) > 0 {
		evict := m.previewOrder[0]
		m.previewOrder = m.previewOrder[1:]
		delete(m.previewCache, evict)
	}
	m.previewCache[key] = body
	m.previewOrder = append(m.previewOrder, key)
}

func (m Model) loadPreviewDiff(key, title string, fetch func() (string, error)) (tea.Model, tea.Cmd) {
	if key == m.previewKey && !m.previewLoading {
		return m, nil
	}
	m.previewKey = key
	m.previewTitle = title
	if cached, ok := m.previewCache[key]; ok {
		m.previewLoading, m.previewErr = false, ""
		m.previewVP.SetContent(styleDiff(cached))
		m.previewVP.GotoTop()
		return m, nil
	}
	m.previewLoading, m.previewErr = true, ""
	return m, func() tea.Msg {
		body, err := fetch()
		return previewMsg{key: key, title: title, body: body, err: err}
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
	case transcript.Reply:
		return "assistant"
	case transcript.Thought:
		return "thought"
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
	if total := a.InputTokens + a.OutputTokens + a.CacheReadTokens + a.CacheWriteTokens; total > 0 {
		field("tokens", fmt.Sprintf("%s out · %s in · %s cache",
			format.Tokens(a.OutputTokens), format.Tokens(a.InputTokens), format.Tokens(a.CacheReadTokens)))
	}
	if a.CostUSD != nil {
		field("cost", format.Cost(*a.CostUSD))
	}
	field("path", a.Path)
	b.WriteString("\n" + a.Summary + "\n")
	if a.Output != "" && a.Output != a.Summary {
		label := "output"
		if a.Kind == transcript.Reply || a.Kind == transcript.Thought {
			label = "full text"
		}
		b.WriteString("\n" + label + ":\n" + a.Output + "\n")
	}
	return b.String()
}

// turnDetails formats a full per-turn breakdown for the detail/preview pane.
func turnDetails(rep *report.Report, t report.Turn) string {
	var b strings.Builder
	field := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%-10s %s\n", k, v)
		}
	}
	field("turn", fmt.Sprintf("#%d", t.Number))
	if d := t.Duration(); d > 0 {
		field("duration", format.Duration(d))
	}
	if t.Usage.Total() > 0 {
		field("tokens", fmt.Sprintf("%s out · %s in · %s cache read · %s cache write",
			format.Tokens(t.Usage.Output), format.Tokens(t.Usage.Input),
			format.Tokens(t.Usage.CacheRead), format.Tokens(t.Usage.CacheWrite)))
	}
	if t.CostUSD != nil {
		c := format.Cost(*t.CostUSD)
		if t.CostEstimated {
			c = "~" + c + " (estimated by token share)"
		}
		field("cost", c)
	}
	if len(t.Files) > 0 {
		field("files", strings.Join(t.Files, ", "))
	}

	if t.Prompt != nil {
		b.WriteString("\nprompt:\n" + t.Prompt.Summary + "\n")
	}
	if len(t.Replies) > 0 {
		b.WriteString("\nassistant:\n")
		for _, r := range t.Replies {
			txt := r.Output
			if txt == "" {
				txt = r.Summary
			}
			b.WriteString(txt + "\n\n")
		}
	}
	if len(t.Thoughts) > 0 {
		b.WriteString("\nthinking:\n")
		for _, th := range t.Thoughts {
			b.WriteString("· " + th.Summary + "\n")
		}
	}
	if len(t.Steps) > 0 {
		b.WriteString("\nfile changes:\n")
		for _, e := range t.Steps {
			via := ""
			if c := rep.StepCause(e); c != nil {
				via = "  (via " + c.Tool + ")"
			}
			fmt.Fprintf(&b, "  step %-3d %-8s %s%s\n", e.Seq, e.Kind, e.Path, via)
		}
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
