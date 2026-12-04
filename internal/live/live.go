// Package live checks a session while the agent is still running, so a loop
// or a broken repo rule is reported when it happens rather than after the
// agent exits.
//
// The Monitor collects file-change steps from the watcher, re-reads the
// agent's transcripts as they grow, and re-runs loop detection and the repo
// rules whenever something changed. Each finding is reported once; a loop
// is reported again if its severity rises.
package live

import (
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/rules"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
	"github.com/dyeyyyccc/tracelet/internal/watch"
)

// Alert is one new finding.
type Alert struct {
	At       time.Time      // when it was raised
	Rule     string         // the broken rule's name; "" for a loop
	Severity loops.Severity // loops only
	Text     string         // one line, e.g. "cart.go: line 9 rewritten 3 times in a row (steps 1, 2, 3)"
	Message  string         // the rule's message
}

// Config sets up a Monitor.
type Config struct {
	Repo    string
	Before  string    // the before-snapshot commit
	Start   time.Time // session start
	Readers []transcript.Reader
	// Notify is called with each new alert, from the monitor's goroutine.
	Notify func(Alert)
	// Every is how often to look for changes. Default 1s.
	Every time.Duration
}

// Monitor watches a running session. Create it with New, feed it steps with
// AddStep, and call Stop when the agent exits.
type Monitor struct {
	cfg   Config
	src   *loops.GitSource
	rules *rules.Config

	mu       sync.Mutex
	steps    []loops.Step
	newSteps bool

	parsed  map[string]parsed // transcript file -> last parse
	sent    map[string]loops.Severity
	stop    chan struct{}
	done    chan struct{}
	stopped sync.Once
}

type parsed struct {
	size  int64
	mod   time.Time
	trans *transcript.Transcript
}

// New prepares a monitor; it doesn't start checking until Start.
func New(cfg Config) (*Monitor, error) {
	if cfg.Every <= 0 {
		cfg.Every = time.Second
	}
	src, err := loops.NewGitSource(cfg.Repo, cfg.Before)
	if err != nil {
		return nil, err
	}
	// A broken rules file is reported when the session ends; live checks
	// just run without rules.
	rc, _ := rules.Load(cfg.Repo, cfg.Before)
	return &Monitor{
		cfg: cfg, src: src, rules: rc,
		parsed: map[string]parsed{},
		sent:   map[string]loops.Severity{},
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}, nil
}

// AddStep records a change from the watcher. Safe to call from any goroutine.
func (m *Monitor) AddStep(e watch.Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.steps = append(m.steps, loops.Step{
		Seq: len(m.steps) + 1, At: e.At, Path: e.Path, Kind: string(e.Kind), Blob: e.Blob,
		Insertions: e.Insertions, Deletions: e.Deletions,
	})
	m.newSteps = true
}

// Start begins checking in the background.
func (m *Monitor) Start() {
	go func() {
		defer close(m.done)
		tick := time.NewTicker(m.cfg.Every)
		defer tick.Stop()
		for {
			select {
			case <-m.stop:
				return
			case <-tick.C:
				m.Check()
			}
		}
	}()
}

// Stop ends checking. Findings that only show up in the final state are
// left to the end-of-session report.
func (m *Monitor) Stop() {
	m.stopped.Do(func() {
		close(m.stop)
		<-m.done
	})
}

// Check looks for new findings now. Start calls it periodically; it is
// exported for tests. It must not run concurrently with itself.
func (m *Monitor) Check() {
	m.mu.Lock()
	steps := append([]loops.Step(nil), m.steps...)
	changed := m.newSteps
	m.newSteps = false
	m.mu.Unlock()

	cmds, hasTranscript, grew := m.commands()
	if !changed && !grew {
		return
	}
	now := time.Now()

	res := loops.Detect(steps, cmds, m.src, loops.Config{})
	for _, f := range res.Findings {
		key := "loop\x00" + f.Kind + "\x00" + f.Subject()
		if m.sent[key] >= f.Severity {
			continue
		}
		m.sent[key] = f.Severity
		m.cfg.Notify(Alert{At: now, Severity: f.Severity, Text: f.String()})
	}

	if m.rules == nil {
		return
	}
	in := m.rulesInput(steps, hasTranscript)
	for _, f := range rules.Check(m.rules, in) {
		key := "rule\x00" + f.Rule + "\x00" + f.String()
		if m.sent[key] > 0 {
			continue
		}
		m.sent[key] = 1
		m.cfg.Notify(Alert{At: now, Rule: f.Rule, Text: f.String(), Message: f.Message})
	}
}

// commands re-reads transcripts that changed since the last check and
// returns every command found so far. grew reports whether any changed.
func (m *Monitor) commands() (cmds []loops.Command, hasTranscript, grew bool) {
	w := transcript.Window{Repo: m.cfg.Repo, Start: m.cfg.Start, End: time.Now()}
	var all []transcript.Action
	for _, r := range m.cfg.Readers {
		files, err := r.Find(w)
		if err != nil {
			continue
		}
		for _, f := range files {
			info, err := os.Stat(f)
			if err != nil {
				continue
			}
			p, ok := m.parsed[f]
			if !ok || p.size != info.Size() || !p.mod.Equal(info.ModTime()) {
				t, err := r.Parse(f, w)
				if err != nil {
					continue // e.g. a line half written; try again next time
				}
				p = parsed{info.Size(), info.ModTime(), t}
				m.parsed[f] = p
				grew = true
			}
			if p.trans != nil && !p.trans.Empty() {
				hasTranscript = true
				all = append(all, p.trans.Actions...)
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].At.Before(all[j].At) })
	for i, a := range all {
		if a.Kind == transcript.Command {
			cmds = append(cmds, loops.Command{Seq: i + 1, At: a.At, Text: a.Summary, Failed: a.Failed, ExitCode: a.ExitCode})
		}
	}
	return cmds, hasTranscript, grew
}

// rulesInput describes the session so far as the rules see it: each file's
// net change from its state before the session to its latest step.
func (m *Monitor) rulesInput(steps []loops.Step, hasTranscript bool) rules.Input {
	last := map[string]loops.Step{}
	var order []string
	for _, s := range steps {
		if _, ok := last[s.Path]; !ok {
			order = append(order, s.Path)
		}
		last[s.Path] = s
	}
	in := rules.Input{HasTranscript: hasTranscript, Running: true}
	for _, path := range order {
		s, base := last[path], m.src.Baseline(path)
		switch {
		case s.Kind == string(watch.Deleted) && base == "":
			continue // created and deleted again
		case s.Kind == string(watch.Deleted):
			in.Changes = append(in.Changes, rules.Change{Path: path, Status: "D"})
		case s.Blob == base:
			continue // back to how it started
		case base == "":
			in.Changes = append(in.Changes, rules.Change{Path: path, Status: "A"})
		default:
			in.Changes = append(in.Changes, rules.Change{Path: path, Status: "M"})
		}
	}
	for _, s := range steps {
		in.Steps = append(in.Steps, rules.Step{Seq: s.Seq, At: s.At, Path: s.Path})
	}
	blob := func(sha string) (string, bool) {
		if sha == "" {
			return "", false
		}
		out, err := gitx.Run(m.cfg.Repo, nil, nil, "cat-file", "-p", sha)
		return out, err == nil
	}
	in.Before = func(path string) (string, bool) { return blob(m.src.Baseline(path)) }
	in.After = func(path string) (string, bool) {
		if s, ok := last[path]; ok && s.Kind != string(watch.Deleted) {
			return blob(s.Blob)
		}
		return "", false
	}
	return in
}

// Join is a helper for notifiers: the alert as one line, with the rule's
// message if any.
func (a Alert) Join() string {
	if a.Message == "" {
		return a.Text
	}
	return a.Text + " — " + strings.TrimSpace(a.Message)
}
