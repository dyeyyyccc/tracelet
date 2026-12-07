package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/live"
	"github.com/dyeyyyccc/tracelet/internal/otlp"
	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/snapshot"
	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
	"github.com/dyeyyyccc/tracelet/internal/watch"
)

func newRunCmd() *cobra.Command {
	var label string
	var noWatch bool
	var alerts string
	otlpFlags := &otlpFlagSet{}
	c := &cobra.Command{
		Use:   "run [flags] -- <command> [args...]",
		Short: "Run a command (usually a coding agent) and record what it changed",
		Example: `  tracelet run -- claude
  tracelet run -l "fix login bug" -- aider --yes
  tracelet run --otlp -- claude`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			settings, err := otlpSettings(cmd, otlpFlags, false)
			if err != nil {
				return err
			}
			return runSession(label, !noWatch, alerts, args, settings)
		},
	}
	// Everything after the first positional argument belongs to the wrapped
	// command, so `tracelet run aider --yes` doesn't treat --yes as ours.
	c.Flags().SetInterspersed(false)
	c.Flags().StringVarP(&label, "label", "l", "", "short description of the task")
	c.Flags().BoolVar(&noWatch, "no-watch", false, "don't record a file-change timeline (only the before/after diff)")
	c.Flags().StringVar(&alerts, "alerts", "auto", alertsHelp)
	otlpFlags.add(c, false)
	return c
}

// pinStepsEvery is how often a running session pins its steps' contents.
var pinStepsEvery = 2 * time.Second

type sessionConfig struct {
	label      string
	watchFiles bool
	alerts     string
	command    []string // stored on store.Session.Command
	onStart    func(sess *store.Session)
	onEvent    func(sess *store.Session, e watch.Event)
	// wait blocks until the session should finish and returns its exit code.
	// env holds TRACELET_EVENTS, TRACELET_SESSION, and optionally TRACELET_INBOX.
	wait func(env []string) int
	otlp otlp.Settings
}

func runSession(label string, watchFiles bool, alerts string, argv []string, export otlp.Settings) error {
	return recordSession(sessionConfig{
		label:      label,
		watchFiles: watchFiles,
		alerts:     alerts,
		command:    argv,
		otlp:       export,
		onStart: func(sess *store.Session) {
			fmt.Fprintf(os.Stderr, "tracelet: recording session #%d\n", sess.ID)
		},
		wait: func(env []string) int {
			return runChild(argv, env)
		},
	})
}

func recordSession(cfg sessionConfig) error {
	repo, err := currentRepo()
	if err != nil {
		return err
	}
	// Check --alerts before starting anything. The sink needs the session's
	// start time, so it is built later.
	if _, err := alertSink(cfg.alerts, time.Time{}); err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()

	before, err := snapshot.Take(repo, "tracelet: before session")
	if err != nil {
		return fmt.Errorf("snapshot before: %w", err)
	}

	// The timeline is best-effort: if the watcher can't start (e.g. the OS
	// watch limit is too low for a huge repo), still record the session.
	// Steps reach the live monitor through mon once it exists; the watcher
	// starts first so it is ready before the agent is.
	var mon atomic.Pointer[live.Monitor]
	// Steps are also saved as they happen, so `tracelet tui` can follow the
	// session live. They are numbered here, in the order recorded, which is
	// how Finish numbers them too.
	type liveStep struct {
		seq int
		ev  watch.Event
	}
	liveSteps := make(chan liveStep, 4096)
	var nSteps int
	// Each step's content is a git object that nothing refers to, so git
	// may prune it. They are pinned as the session goes, not only when it
	// ends, so a session that is killed keeps its timeline and a `git
	// prune` while the agent works can't remove it.
	var stepBlobs struct {
		sync.Mutex
		list []string
	}
	var rec *watch.Recorder
	if cfg.watchFiles {
		opts := watch.Options{OnEvent: func(e watch.Event) {
			if m := mon.Load(); m != nil {
				m.AddStep(e)
			}
			nSteps++ // only the recorder's goroutine calls OnEvent
			if e.Blob != "" {
				stepBlobs.Lock()
				stepBlobs.list = append(stepBlobs.list, e.Blob)
				stepBlobs.Unlock()
			}
			select {
			case liveSteps <- liveStep{nSteps, e}:
			default: // the viewer falls behind; Finish saves every step anyway
			}
		}}
		if rec, err = watch.Start(repo, before, opts); err != nil {
			fmt.Fprintf(os.Stderr, "tracelet: timeline disabled: %v\n", err)
			rec = nil
		}
	}
	stopWatching := func() {
		if rec != nil {
			rec.Stop()
		}
	}

	// Any agent or hook can report actions, tokens and cost by appending
	// JSON lines to this file (see internal/transcript/events.go).
	eventsFile, err := os.CreateTemp("", "tracelet-events-*.jsonl")
	if err != nil {
		stopWatching()
		return err
	}
	eventsFile.Close()
	defer os.Remove(eventsFile.Name())

	// StartedAt is taken after setup so durations and timeline offsets
	// measure the agent, not tracelet.
	sess := &store.Session{
		Repo: repo, Cwd: cwd, Command: cfg.command, Label: cfg.label,
		StartedAt: time.Now(), BeforeSHA: before, Branch: snapshot.Branch(repo),
	}
	if err := st.Start(sess); err != nil {
		stopWatching()
		return err
	}
	if err := snapshot.Pin(repo, fmt.Sprintf("refs/tracelet/%d/before", sess.ID), before); err != nil {
		stopWatching()
		return err
	}
	if cfg.onStart != nil {
		cfg.onStart(sess)
	}

	// Keep viewers up to date: a heartbeat, and each step as it lands.
	// Steps' contents are pinned on a timer too (see stepBlobs).
	timelineRef := fmt.Sprintf("refs/tracelet/%d/timeline", sess.ID)
	pinned := 0
	pinSteps := func() {
		stepBlobs.Lock()
		blobs := slices.Clone(stepBlobs.list)
		stepBlobs.Unlock()
		if len(blobs) == pinned {
			return
		}
		// A failure here is retried on the next tick; the pin when the
		// session ends reports errors.
		if snapshot.PinBlobs(repo, timelineRef, blobs, fmt.Sprintf("tracelet: timeline of session %d (so far)", sess.ID)) == nil {
			pinned = len(blobs)
		}
	}
	_ = st.Heartbeat(sess.ID)
	stopBeat := make(chan struct{})
	beatDone := make(chan struct{})
	go func() {
		defer close(beatDone)
		beat := time.NewTicker(store.HeartbeatEvery)
		defer beat.Stop()
		pin := time.NewTicker(pinStepsEvery)
		defer pin.Stop()
		for {
			select {
			case <-stopBeat:
				return
			case <-beat.C:
				_ = st.Heartbeat(sess.ID)
			case <-pin.C:
				pinSteps()
			}
		}
	}()
	stepsSaved := make(chan struct{})
	go func() {
		defer close(stepsSaved)
		for ls := range liveSteps {
			e := ls.ev
			_ = st.AddEvent(sess.ID, ls.seq, store.Event{At: e.At, Path: e.Path, Kind: string(e.Kind),
				Insertions: e.Insertions, Deletions: e.Deletions, Blob: e.Blob})
			if cfg.onEvent != nil {
				cfg.onEvent(sess, e)
			}
		}
	}()
	stopLive := sync.OnceFunc(func() {
		close(stopBeat)
		<-beatDone
		close(liveSteps) // only once the recorder has stopped calling OnEvent
		<-stepsSaved
	})
	defer stopLive()

	// Live alerts are best-effort: the full report still comes at the end.
	// Each alert goes to the user (per --alerts) and to an inbox the agent
	// reads through `tracelet hook`.
	var inbox *live.Inbox
	if dir, err := os.MkdirTemp("", "tracelet-alerts-*"); err == nil {
		inbox = &live.Inbox{Dir: dir}
		defer os.RemoveAll(dir)
	}
	userSink, _ := alertSink(cfg.alerts, sess.StartedAt)
	notify := func(a live.Alert) {
		if userSink != nil {
			userSink(a)
		}
		if inbox != nil {
			_ = inbox.Put(a)
		}
	}
	m, err := live.New(live.Config{
		Repo: repo, Before: before, Start: sess.StartedAt, Notify: notify,
		Readers: []transcript.Reader{transcript.ClaudeCode{}, transcript.Events{File: eventsFile.Name()}},
		OnTranscripts: func(found []*transcript.Transcript) {
			ts, actions := toStore(found)
			sortActions(actions)
			_ = st.SaveTranscripts(sess.ID, ts, actions)
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "tracelet: live alerts off: %v\n", err)
	} else {
		mon.Store(m)
		m.Start()
		defer m.Stop()
	}

	env := []string{
		transcript.EventsEnv + "=" + eventsFile.Name(),
		fmt.Sprintf("%s=%d", transcript.SessionEnv, sess.ID),
	}
	if inbox != nil {
		env = append(env, live.InboxEnv+"="+inbox.Dir)
	}
	code := cfg.wait(env)
	end := time.Now()
	if m := mon.Load(); m != nil {
		m.Stop() // the end-of-session report takes over
	}

	var events []store.Event
	if rec != nil {
		watched, warnings := rec.Stop()
		for _, w := range warnings {
			fmt.Fprintf(os.Stderr, "tracelet: warning: %s\n", w)
		}
		events = make([]store.Event, len(watched))
		for i, e := range watched {
			events[i] = store.Event{Seq: i + 1, At: e.At, Path: e.Path, Kind: string(e.Kind),
				Insertions: e.Insertions, Deletions: e.Deletions, Blob: e.Blob}
		}
	}
	stopLive() // the recorder has stopped, so no more steps can arrive

	sess.EndedAt, sess.ExitCode = &end, &code
	after, err := snapshot.Take(repo, fmt.Sprintf("tracelet: after session %d", sess.ID))
	if err != nil {
		return fmt.Errorf("snapshot after: %w", err)
	}
	sess.AfterSHA = after
	if err := snapshot.Pin(repo, fmt.Sprintf("refs/tracelet/%d/after", sess.ID), after); err != nil {
		return err
	}
	changes, err := snapshot.Changes(repo, before, after)
	if err != nil {
		return err
	}
	files := make([]store.File, len(changes))
	for i, c := range changes {
		files[i] = store.File{Path: c.Path, Status: c.Status, Insertions: c.Insertions, Deletions: c.Deletions}
	}
	if err := st.Finish(sess, files, events); err != nil {
		return err
	}
	blobs := make([]string, len(events))
	for i, e := range events {
		blobs[i] = e.Blob
	}
	if err := snapshot.PinBlobs(repo, timelineRef, blobs,
		fmt.Sprintf("tracelet: timeline of session %d", sess.ID)); err != nil {
		fmt.Fprintf(os.Stderr, "tracelet: warning: could not pin timeline contents: %v\n", err)
	}

	actions, warnings, err := collectTranscripts(st, sess, eventsFile.Name(), nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tracelet: warning: transcripts not saved: %v\n", err)
	}
	for _, w := range warnings {
		fmt.Fprintf(os.Stderr, "tracelet: warning: %s\n", w)
	}
	if sess, err = st.Get(sess.ID); err != nil { // reload for the cost total
		return err
	}

	// Repo rules first: a broken rule matters more than a possible loop.
	ts, _ := st.Transcripts(sess.ID)
	broken, _, err := report.CheckRules(sess, files, events, actions, len(ts) > 0)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tracelet: warning: rules not checked: %v\n", err)
	}
	for _, f := range broken {
		fmt.Fprintf(os.Stderr, "tracelet: %s broke rule %s: %s\n", ruleMark(), bold(f.Rule), f)
	}

	res, err := report.DetectLoops(sess, events, actions)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tracelet: warning: %v\n", err)
	}
	// One line per subject (file or command): its most severe finding.
	groups := res.Groups()
	for i, g := range groups {
		if i == 3 {
			fmt.Fprintf(os.Stderr, "tracelet: … and %d more\n", len(groups)-3)
			break
		}
		fmt.Fprintf(os.Stderr, "tracelet: %s possible loop in %s\n", severityMark(g.Severity), g.Findings[0])
	}

	extra := ""
	if rec != nil {
		extra += fmt.Sprintf(" · %d %s", len(events), plural(len(events), "step", "steps"))
	}
	if n := countKind(actions, transcript.Command); n > 0 {
		extra += fmt.Sprintf(" · %d %s", n, plural(n, "command", "commands"))
	}
	if sess.CostUSD != nil {
		extra += " · " + formatCost(*sess.CostUSD)
	}
	if inbox != nil {
		if n := inbox.Delivered(); n > 0 {
			fmt.Fprintf(os.Stderr, "tracelet: told the agent about %d %s while it ran\n", n, plural(n, "finding", "findings"))
		}
	}
	fmt.Fprintf(os.Stderr, "tracelet: session #%d · %s · %s%s · exit %d   (tracelet show %d)\n",
		sess.ID, formatDuration(sess.Duration()), changeSummary(sess), extra, code, sess.ID)
	if cfg.otlp.Enabled {
		// Export is best-effort: the session is already saved, and the
		// wrapped command's exit code still has to come through.
		if err := exportSession(st, sess.ID, cfg.otlp); err != nil {
			fmt.Fprintf(os.Stderr, "tracelet: %v\n", err)
		}
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// runChild runs argv attached to the terminal, with extra environment
// variables, and returns its exit code.
func runChild(argv, env []string) int {
	child := exec.Command(argv[0], argv[1:]...)
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
	child.Env = append(os.Environ(), env...)

	// Ctrl+C reaches the child directly (same foreground process group), so
	// tracelet just survives it to take the "after" snapshot. SIGTERM aimed
	// at tracelet is forwarded so the agent can shut down cleanly.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)

	if err := child.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "tracelet: %v\n", err)
		return 127
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case sig := <-sigs:
				if sig == syscall.SIGTERM {
					_ = child.Process.Signal(sig)
				}
			case <-done:
				return
			}
		}
	}()

	err := child.Wait()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exitErr):
		if code := exitErr.ExitCode(); code >= 0 {
			return code
		}
		// Killed by a signal: report 128+N like a shell does (143 for SIGTERM).
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return 128
	default:
		fmt.Fprintf(os.Stderr, "tracelet: %v\n", err)
		return 1
	}
}
