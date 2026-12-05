package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
	"github.com/dyeyyyccc/tracelet/internal/snapshot"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

func init() { refreshEvery = time.Nanosecond } // ticks fire at once; the driver drops them

// driver feeds messages to the model and runs the commands it returns
// synchronously, the way the Bubble Tea runtime would.
type driver struct {
	t    *testing.T
	m    Model
	quit bool
}

func newDriver(t *testing.T, st *store.Store, repo string, openID int64) *driver {
	d := &driver{t: t, m: New(st, repo, openID)}
	d.send(tea.WindowSizeMsg{Width: 100, Height: 20})
	d.run(d.m.Init())
	return d
}

func (d *driver) send(msg tea.Msg) {
	model, cmd := d.m.Update(msg)
	d.m = model.(Model)
	d.run(cmd)
}

func (d *driver) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case nil, tickMsg: // ticks are sent explicitly by tests that want one
	case tea.BatchMsg:
		for _, c := range msg {
			d.run(c)
		}
	case tea.QuitMsg:
		d.quit = true
	default:
		d.send(msg)
	}
}

// key presses a key by its name as KeyPressMsg.String() reports it.
func (d *driver) key(names ...string) {
	for _, name := range names {
		var k tea.KeyPressMsg
		switch name {
		case "enter":
			k.Code = tea.KeyEnter
		case "esc":
			k.Code = tea.KeyEscape
		case "tab":
			k.Code = tea.KeyTab
		case "down":
			k.Code = tea.KeyDown
		case "up":
			k.Code = tea.KeyUp
		default:
			r := []rune(name)
			if len(r) != 1 {
				d.t.Fatalf("unknown key %q", name)
			}
			k.Code, k.Text = r[0], name
		}
		if k.String() != name {
			d.t.Fatalf("key %q reads as %q", name, k.String())
		}
		d.send(k)
	}
}

// screen is the rendered view without colors.
func (d *driver) screen() string { return ansi.Strip(d.m.View().Content) }

// selected is the line holding the cursor.
func (d *driver) selected() string {
	for _, l := range strings.Split(d.screen(), "\n") {
		if strings.HasPrefix(l, "▸") {
			return l
		}
	}
	return ""
}

func (d *driver) expect(want ...string) {
	d.t.Helper()
	s := d.screen()
	for _, w := range want {
		if !strings.Contains(s, w) {
			d.t.Fatalf("screen lacks %q:\n%s", w, s)
		}
	}
}

// fixture: a repo with two sessions. #1 is empty; #2 edits a.go, runs a
// failing command, then creates b.go.
func fixture(t *testing.T) (*store.Store, string) {
	t.Helper()
	repo := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	os.WriteFile(filepath.Join(repo, "a.go"), []byte("one\ntwo\n"), 0o644)
	git("add", ".")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "init")
	before, err := snapshot.Take(repo, "before")
	if err != nil {
		t.Fatal(err)
	}
	blob := func(content string) string {
		sha, err := gitx.Run(repo, nil, strings.NewReader(content), "hash-object", "-w", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(sha)
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	start := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	at := func(sec int) time.Time { return start.Add(time.Duration(sec) * time.Second) }
	zero, one := 0, 1

	s1 := &store.Session{Repo: repo, Cwd: repo, Command: []string{"agent", "first"}, StartedAt: start, BeforeSHA: before}
	if err := st.Start(s1); err != nil {
		t.Fatal(err)
	}
	end1 := at(1)
	s1.EndedAt, s1.ExitCode, s1.AfterSHA = &end1, &zero, before
	if err := st.Finish(s1, nil, nil); err != nil {
		t.Fatal(err)
	}

	s2 := &store.Session{Repo: repo, Cwd: repo, Command: []string{"agent", "second"}, StartedAt: at(10), BeforeSHA: before}
	if err := st.Start(s2); err != nil {
		t.Fatal(err)
	}
	end2 := at(20)
	s2.EndedAt, s2.ExitCode, s2.AfterSHA = &end2, &one, before
	events := []store.Event{
		{At: at(12), Path: "a.go", Kind: "modified", Insertions: 1, Deletions: 1, Blob: blob("one\nTWO\n")},
		{At: at(16), Path: "b.go", Kind: "created", Insertions: 1, Blob: blob("bee\n")},
	}
	files := []store.File{{Path: "a.go", Status: "M", Insertions: 1, Deletions: 1}}
	if err := st.Finish(s2, files, events); err != nil {
		t.Fatal(err)
	}
	actions := []store.Action{
		{Agent: "x", At: at(11), Kind: "prompt", Summary: "fix the bug"},
		{Agent: "x", At: at(13), Kind: "read", Path: "a.go", Summary: "a.go"},
		{Agent: "x", At: at(14), Kind: "command", Tool: "Bash", Summary: "go test ./...", Failed: true, ExitCode: &one, Output: "--- FAIL: TestA", Subagent: "helper-1"},
	}
	if err := st.SaveTranscripts(s2.ID, []store.Transcript{{Agent: "x", File: "f"}}, actions); err != nil {
		t.Fatal(err)
	}
	return st, repo
}

func TestBrowseSessionAndStepDiff(t *testing.T) {
	st, repo := fixture(t)
	d := newDriver(t, st, repo, 0)

	d.expect("2 sessions", "agent second", "agent first")
	if !strings.Contains(d.selected(), "#2") {
		t.Fatalf("newest session should be selected, got %q", d.selected())
	}

	d.key("enter")
	d.expect("Session #2", "Timeline (4)", "fix the bug", "go test ./...", "b.go")
	if strings.Contains(d.screen(), "read") {
		t.Fatalf("reads should be hidden until v:\n%s", d.screen())
	}

	// Cursor starts on the prompt; the second row is the a.go step.
	d.key("j")
	if !strings.Contains(d.selected(), "a.go") {
		t.Fatalf("expected a.go step selected, got %q", d.selected())
	}
	d.key("enter")
	d.expect("step 1 · modified a.go", "--- a/a.go", "+++ b/a.go", "-two", "+TWO")
	if strings.Contains(d.screen(), "…") {
		t.Fatalf("diff lines should not be truncated:\n%s", d.screen())
	}

	d.key("esc")
	d.expect("Timeline (4)")

	// A command opens its details, including subagent and failure output.
	d.key("j", "enter")
	d.expect("subagent   helper-1", "exit       1", "go test ./...", "output:", "--- FAIL: TestA")
	d.key("esc")

	// v shows reads and keeps the cursor on the command.
	d.key("v")
	d.expect("Timeline (5)")
	if !strings.Contains(d.selected(), "go test") {
		t.Fatalf("cursor should stay on the command after v, got %q", d.selected())
	}

	// Files tab opens the session diff of that file.
	d.key("tab")
	d.expect("Files (1)")
	d.key("enter")
	d.expect("session diff · a.go")
	d.key("esc", "q")
	d.expect("2 sessions")

	d.key("q")
	if !d.quit {
		t.Fatal("q on the list should quit")
	}
}

func TestOpenFromCommandLine(t *testing.T) {
	st, repo := fixture(t)
	d := newDriver(t, st, repo, 1)
	d.expect("Session #1", "agent first")
	d.key("esc")
	if !strings.Contains(d.selected(), "#1") {
		t.Fatalf("the opened session should be selected in the list, got %q", d.selected())
	}
}

func TestRefreshKeepsSelection(t *testing.T) {
	st, repo := fixture(t)
	d := newDriver(t, st, repo, 0)
	d.key("down") // select #1
	if !strings.Contains(d.selected(), "#1") {
		t.Fatalf("got %q", d.selected())
	}

	s := &store.Session{Repo: repo, Cwd: repo, Command: []string{"agent", "third"}, StartedAt: time.Now()}
	if err := st.Start(s); err != nil {
		t.Fatal(err)
	}
	d.send(tickMsg(time.Now()))
	d.expect("3 sessions", "agent third")
	if !strings.Contains(d.selected(), "#1") {
		t.Fatalf("selection moved after refresh: %q", d.selected())
	}
}

func TestRulesTab(t *testing.T) {
	st, repo := fixture(t)
	d := newDriver(t, st, repo, 2)
	d.key("3")
	d.expect("Rules (0)", "No .tracelet.yml in this repo")

	// Rules added after the session still apply to it.
	rules := "rules:\n  - name: protect-a\n    paths: [a.go]\n    message: a.go is generated\n"
	if err := os.WriteFile(filepath.Join(repo, ".tracelet.yml"), []byte(rules), 0o644); err != nil {
		t.Fatal(err)
	}
	d.key("esc", "enter", "3")
	d.expect("1 broken rule · a.go: modified", "Rules (1)", "a.go: modified  protect-a: a.go is generated")

	d.key("enter") // jumps to the step that broke it
	d.expect("Timeline (4)")
	if sel := d.selected(); !strings.HasPrefix(sel, "▸!") || !strings.Contains(sel, "a.go") {
		t.Fatalf("expected the a.go step selected and marked !, got %q", sel)
	}
}

func TestFollowRunningSession(t *testing.T) {
	st, repo := fixture(t)
	before, err := snapshot.Take(repo, "before")
	if err != nil {
		t.Fatal(err)
	}
	blob := func(content string) string {
		sha, err := gitx.Run(repo, nil, strings.NewReader(content), "hash-object", "-w", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(sha)
	}
	s := &store.Session{Repo: repo, Cwd: repo, Command: []string{"agent", "live"}, StartedAt: time.Now().Add(-5 * time.Second), BeforeSHA: before}
	if err := st.Start(s); err != nil {
		t.Fatal(err)
	}
	st.Heartbeat(s.ID)

	d := newDriver(t, st, repo, 0)
	d.expect("agent live", "● recording")
	d.key("enter")
	d.expect("Session #3", "Recording. Steps appear here as the agent works.")

	step := func(seq int, path, content string) {
		t.Helper()
		kind := "modified"
		if path != "a.go" {
			kind = "created"
		}
		if err := st.AddEvent(s.ID, seq, store.Event{At: time.Now(), Path: path, Kind: kind, Insertions: 1, Blob: blob(content)}); err != nil {
			t.Fatal(err)
		}
		st.Heartbeat(s.ID)
		d.send(tickMsg(time.Now()))
	}

	step(1, "a.go", "one\nTWO\n")
	d.expect("Timeline (1)", "Files (1)")
	step(2, "c.go", "see\n")
	d.expect("Timeline (2)", "Files (2)")
	if !strings.Contains(d.selected(), "c.go") {
		t.Fatalf("the cursor should follow the newest step, got %q", d.selected())
	}

	// Once the user moves off the newest step, new steps don't move the cursor.
	d.key("k")
	step(3, "d.go", "dee\n")
	d.expect("Timeline (3)")
	if !strings.Contains(d.selected(), "a.go") {
		t.Fatalf("the cursor should stay put, got %q", d.selected())
	}

	// Finishing ends the live view.
	end, zero := time.Now(), 0
	s.EndedAt, s.ExitCode, s.AfterSHA = &end, &zero, before
	events, _ := st.Events(s.ID)
	if err := st.Finish(s, []store.File{{Path: "a.go", Status: "M", Insertions: 1, Deletions: 1}}, events); err != nil {
		t.Fatal(err)
	}
	d.send(tickMsg(time.Now()))
	d.expect("Timeline (3)", "Files (1)")
	d.key("esc")
	if strings.Contains(d.screen(), "● recording") {
		t.Fatalf("finished session still shown as recording:\n%s", d.screen())
	}
}

func TestOpeningAnotherSessionResetsCursors(t *testing.T) {
	st, repo := fixture(t)
	d := newDriver(t, st, repo, 0)
	d.key("enter", "j", "j", "tab") // #2: third step, then the Files tab
	d.expect("Files (1)")
	d.key("esc", "down", "enter") // open #1, which has nothing
	d.expect("Session #1", "Timeline (0)")
	d.key("j", "enter", "tab", "enter") // must not panic on stale cursors
}

func TestTitleBarTruncatesLongContext(t *testing.T) {
	m := Model{width: 60}
	longRepo := "~/very/deeply/nested/workspace/directory/that/exceeds/the/terminal/width"
	right := styleDim.Render("2 sessions ")

	got := ansi.Strip(m.titleBar(longRepo, right))
	if !strings.Contains(got, "2 sessions") {
		t.Fatalf("right-side status dropped:\n%q", got)
	}
	if !strings.Contains(got, "…") {
		t.Fatalf("expected long context to be truncated:\n%q", got)
	}
	if w := ansi.StringWidth(got); w > m.width-1 {
		t.Fatalf("title bar width %d exceeds limit %d: %q", w, m.width-1, got)
	}

	// Ultra-narrow terminal where brand + right alone cannot fit still renders without panicking.
	narrow := Model{width: 20}
	if got := ansi.Strip(narrow.titleBar(longRepo, right)); !strings.Contains(got, "tracelet") {
		t.Fatalf("narrow title bar missing brand: %q", got)
	}
}

func TestSplitPaneLivePreview(t *testing.T) {
	st, repo := fixture(t)
	d := newDriver(t, st, repo, 2)
	d.send(tea.WindowSizeMsg{Width: 140, Height: 24})

	// Wide terminal opens split preview automatically on the selected prompt.
	d.expect("│", "prompt", "fix the bug")

	// Moving to a file step updates the right-hand preview with its diff.
	d.key("j")
	d.expect("│", "step 1 · modified a.go", "--- a/a.go", "-two", "+TWO")

	// Moving to a command updates the right-hand preview with action details.
	d.key("j")
	d.expect("│", "command", "subagent   helper-1", "--- FAIL: TestA")

	// Switching to Files previews the session diff for the selected file.
	d.key("tab")
	d.expect("│", "session diff · a.go", "(no changes)")

	// p toggles split preview off and back on.
	d.key("p")
	if strings.Contains(d.screen(), "│") {
		t.Fatalf("expected split preview off after p:\n%s", d.screen())
	}
	d.key("p")
	d.expect("│", "session diff · a.go", "(no changes)")

	// enter still opens the full-screen diff, and esc returns to the split detail view.
	d.key("enter")
	if strings.Contains(d.screen(), "│") {
		t.Fatalf("full-screen diff should not show split divider:\n%s", d.screen())
	}
	d.expect("session diff · a.go")
	d.key("esc")
	d.expect("│", "session diff · a.go")
}

func TestSplitPaneToggleAndScroll(t *testing.T) {
	st, repo := fixture(t)
	d := newDriver(t, st, repo, 2) // 100 cols: below auto-split threshold
	if strings.Contains(d.screen(), "│") {
		t.Fatalf("100-col terminal should start single-pane:\n%s", d.screen())
	}

	// Manual toggle works down to 80 columns.
	d.key("p")
	d.expect("│", "prompt", "fix the bug")

	// Below 80 columns, split hides cleanly and p reports the minimum width.
	d.send(tea.WindowSizeMsg{Width: 70, Height: 20})
	if strings.Contains(d.screen(), "│") {
		t.Fatalf("70-col terminal should disable split preview:\n%s", d.screen())
	}
	d.key("p")
	d.expect("at least 80 columns")

	// Resizing wide activates split; J/K scroll the preview without moving list cursor.
	d.send(tea.WindowSizeMsg{Width: 140, Height: 12})
	d.key("j") // select a.go step
	d.expect("│", "step 1 · modified a.go")
	leftOf := func(line string) string { l, _, _ := strings.Cut(line, "│"); return l }
	beforeLeft, beforeLine := leftOf(d.selected()), d.selected()
	d.key("J")
	if leftOf(d.selected()) != beforeLeft {
		t.Fatalf("J should not move list cursor: before=%q after=%q", beforeLeft, leftOf(d.selected()))
	}
	if d.selected() == beforeLine {
		t.Fatalf("J should scroll the preview pane: still %q", d.selected())
	}
	d.key("K")
	if d.selected() != beforeLine {
		t.Fatalf("K should scroll preview back: got %q, want %q", d.selected(), beforeLine)
	}
}

func TestTurnsTab(t *testing.T) {
	st, repo := fixture(t)
	d := newDriver(t, st, repo, 2)
	d.send(tea.WindowSizeMsg{Width: 140, Height: 24})

	d.key("5")
	d.expect("Turns (1)", "│", "turn #1", "fix the bug", "a.go")

	d.key("enter")
	d.expect("turn #1", "fix the bug", "file changes:")
}

func TestPreviewCacheBounded(t *testing.T) {
	var m Model
	for i := 0; i < maxPreviewCache+20; i++ {
		m.cachePreview(string(rune('a'+i%26))+strings.Repeat("x", i), "diff")
	}
	if len(m.previewCache) != maxPreviewCache {
		t.Fatalf("cache len = %d, want %d", len(m.previewCache), maxPreviewCache)
	}
	if _, evicted := m.previewCache["a"]; evicted {
		t.Error("oldest cache entry should have been evicted")
	}
}
