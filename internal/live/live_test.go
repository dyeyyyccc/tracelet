package live

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/snapshot"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
	"github.com/dyeyyyccc/tracelet/internal/watch"
)

type harness struct {
	t      *testing.T
	repo   string
	events string
	mon    *Monitor
	alerts []Alert
	at     time.Time
}

// newHarness makes a repo with files (path -> content) committed to a
// before snapshot, and a monitor over it that collects alerts.
func newHarness(t *testing.T, files map[string]string) *harness {
	t.Helper()
	h := &harness{t: t, repo: t.TempDir(), at: time.Now().Add(-time.Minute)}
	git := exec.Command("git", "init", "-q")
	git.Dir = h.repo
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for p, c := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(h.repo, p)), 0o755)
		os.WriteFile(filepath.Join(h.repo, p), []byte(c), 0o644)
	}
	before, err := snapshot.Take(h.repo, "before")
	if err != nil {
		t.Fatal(err)
	}
	h.events = filepath.Join(t.TempDir(), "events.jsonl")
	os.WriteFile(h.events, nil, 0o644)
	h.mon, err = New(Config{
		Repo: h.repo, Before: before, Start: h.at,
		Readers: []transcript.Reader{transcript.Events{File: h.events}},
		Notify:  func(a Alert) { h.alerts = append(h.alerts, a) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// step records a change to path as the watcher would.
func (h *harness) step(path, content string) {
	h.t.Helper()
	sha, err := gitx.Run(h.repo, nil, strings.NewReader(content), "hash-object", "-w", "--stdin")
	if err != nil {
		h.t.Fatal(err)
	}
	h.at = h.at.Add(time.Second)
	h.mon.AddStep(watch.Event{At: h.at, Path: path, Kind: watch.Modified, Blob: strings.TrimSpace(sha), Insertions: 1, Deletions: 1})
}

// command appends a command to the events file.
func (h *harness) command(text string, exit int) {
	h.at = h.at.Add(time.Second)
	f, _ := os.OpenFile(h.events, os.O_APPEND|os.O_WRONLY, 0o644)
	fmt.Fprintf(f, `{"at":%q,"kind":"command","summary":%q,"exit_code":%d}`+"\n", h.at.Format(time.RFC3339Nano), text, exit)
	f.Close()
}

// tool appends a search or other tool call to the events file.
func (h *harness) tool(kind, tool, summary string, failed bool) {
	h.at = h.at.Add(time.Second)
	f, _ := os.OpenFile(h.events, os.O_APPEND|os.O_WRONLY, 0o644)
	fmt.Fprintf(f, `{"at":%q,"kind":%q,"tool":%q,"summary":%q,"failed":%t}`+"\n",
		h.at.Format(time.RFC3339Nano), kind, tool, summary, failed)
	f.Close()
}

// check runs a check and returns the alerts it raised.
func (h *harness) check() []Alert {
	n := len(h.alerts)
	h.mon.Check()
	return h.alerts[n:]
}

func lines(n int, changed map[int]string) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if v, ok := changed[i]; ok {
			b.WriteString(v + "\n")
		} else {
			fmt.Fprintf(&b, "line %d\n", i)
		}
	}
	return b.String()
}

func TestLoopAlertsOnceAndEscalates(t *testing.T) {
	h := newHarness(t, map[string]string{"cart.go": lines(20, nil)})
	h.step("cart.go", lines(20, map[int]string{9: "a"}))
	h.step("cart.go", lines(20, map[int]string{9: "b"}))
	if got := h.check(); len(got) != 0 {
		t.Fatalf("two edits are normal, got %v", got)
	}
	h.step("cart.go", lines(20, map[int]string{9: "c"}))
	got := h.check()
	if len(got) != 1 || got[0].Severity != loops.Medium || !strings.Contains(got[0].Text, "rewritten 3 times") {
		t.Fatalf("got %+v", got)
	}
	if got := h.check(); len(got) != 0 {
		t.Fatalf("nothing changed, so nothing new: %v", got)
	}
	h.step("cart.go", lines(20, map[int]string{9: "d"}))
	got = h.check()
	if len(got) == 0 || got[0].Severity != loops.High || !strings.Contains(got[0].Text, "rewritten 4 times") {
		t.Fatalf("a worse loop is reported again: %+v", got)
	}
}

func TestFailingCommandFromTranscript(t *testing.T) {
	h := newHarness(t, map[string]string{"a.go": "a\n"})
	h.command("go test ./...", 1)
	h.command("go test ./...", 1)
	if got := h.check(); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	h.command("go test ./...", 1)
	got := h.check()
	if len(got) != 1 || got[0].Text != "`go test ./...`: failed 3 times (exit 1) and never passed" {
		t.Fatalf("got %+v", got)
	}
}

func TestFailingWebFetchFromTranscript(t *testing.T) {
	h := newHarness(t, map[string]string{"a.go": "a\n"})
	h.tool("search", "WebFetch", "WebFetch https://example.com", true)
	h.tool("search", "WebFetch", "WebFetch https://example.com", true)
	if got := h.check(); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	h.tool("search", "WebFetch", "WebFetch https://example.com", true)
	got := h.check()
	if len(got) != 1 || !strings.Contains(got[0].Text, "WebFetch https://example.com") || !strings.Contains(got[0].Text, "failed 3 times") {
		t.Fatalf("got %+v", got)
	}
}

func TestRefetchLive(t *testing.T) {
	h := newHarness(t, map[string]string{"a.go": "a\n"})
	h.tool("search", "WebSearch", "WebSearch rust async", false)
	h.tool("search", "WebSearch", "WebSearch rust async", false)
	if got := h.check(); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	h.tool("search", "WebSearch", "WebSearch rust async", false)
	got := h.check()
	if len(got) != 1 || got[0].Text != "`rust async`: fetched 3 times" {
		t.Fatalf("got %+v", got)
	}
}

func TestRulesLive(t *testing.T) {
	rulesFile := `rules:
  - name: gate
    paths: [suite.ts]
    lowered: 'min: ([0-9.]+)'
    message: keep the gates
  - name: tested
    paths: [rag.ts]
    unless_ran: 'npm test'
`
	h := newHarness(t, map[string]string{".tracelet.yml": rulesFile, "suite.ts": "{ min: 0.83 }\n", "rag.ts": "x\n"})

	h.step("rag.ts", "y\n") // unless_ran rules wait for the session to end
	if got := h.check(); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	h.step("suite.ts", "{ min: 0.80 }\n")
	got := h.check()
	if len(got) != 1 || got[0].Rule != "gate" || got[0].Message != "keep the gates" ||
		got[0].Join() != "suite.ts: lowered 0.83 → 0.80: { min: 0.80 } — keep the gates" {
		t.Fatalf("got %+v", got)
	}

	// Put back as it was, then lowered again: a new alert for the new value.
	// That is a revert (a loop alert), but no rule is broken any more.
	h.step("suite.ts", "{ min: 0.83 }\n")
	if got := ruleAlerts(h.check()); len(got) != 0 {
		t.Fatalf("restored, got %v", got)
	}
	h.step("suite.ts", "{ min: 0.5 }\n")
	if got := ruleAlerts(h.check()); len(got) != 1 || !strings.Contains(got[0].Text, "0.83 → 0.5") {
		t.Fatalf("got %+v", got)
	}
}

func TestStartStop(t *testing.T) {
	h := newHarness(t, map[string]string{"cart.go": lines(20, nil)})
	h.mon.cfg.Every = 10 * time.Millisecond
	done := make(chan Alert, 10)
	h.mon.cfg.Notify = func(a Alert) { done <- a }
	h.mon.Start()
	defer h.mon.Stop()
	for _, v := range []string{"a", "b", "c"} {
		h.step("cart.go", lines(20, map[int]string{9: v}))
	}
	select {
	case a := <-done:
		if !strings.Contains(a.Text, "rewritten 3 times") {
			t.Fatalf("got %+v", a)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no alert from the background loop")
	}
	h.mon.Stop()
	h.mon.Stop() // idempotent
}

func ruleAlerts(as []Alert) []Alert {
	var out []Alert
	for _, a := range as {
		if a.Rule != "" {
			out = append(out, a)
		}
	}
	return out
}
