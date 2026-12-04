// Package report loads everything known about one session and derives the
// views the CLI and the TUI share: the merged timeline, loop findings,
// agent/usage summary and per-step diffs.
package report

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/rules"
	"github.com/dyeyyyccc/tracelet/internal/snapshot"
	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

// Report is one session with everything recorded about it.
type Report struct {
	Session     *store.Session
	Files       []store.File
	Events      []store.Event
	Actions     []store.Action
	Transcripts []store.Transcript
	Loops       loops.Result
	LoopErr     error // loop detection could not run (shown, not fatal)
	Rules       []rules.Finding
	RulesErr    error  // the repo's rules file could not be read (shown, not fatal)
	RulesFrom   string // which rules file was used; "" when the repo has none
}

// Load reads a session's data from the store and runs loop detection.
func Load(st *store.Store, s *store.Session) (*Report, error) {
	r := &Report{Session: s}
	var err error
	if r.Files, err = st.Files(s.ID); err != nil {
		return nil, err
	}
	if r.Events, err = st.Events(s.ID); err != nil {
		return nil, err
	}
	if r.Actions, err = st.Actions(s.ID); err != nil {
		return nil, err
	}
	if r.Transcripts, err = st.Transcripts(s.ID); err != nil {
		return nil, err
	}
	r.Loops, r.LoopErr = DetectLoops(s, r.Events, r.Actions)
	r.Rules, r.RulesFrom, r.RulesErr = CheckRules(s, r.Files, r.Events, r.Actions, len(r.Transcripts) > 0)
	return r, nil
}

// CheckRules runs the repo's .tracelet.yml rules over a session. from says
// which version of the rules file was used, "" when the repo has none.
func CheckRules(s *store.Session, files []store.File, events []store.Event, actions []store.Action,
	hasTranscript bool) (found []rules.Finding, from string, err error) {

	cfg, err := rules.Load(s.Repo, s.BeforeSHA)
	if err != nil || cfg == nil {
		return nil, "", err
	}
	content := func(sha string) func(string) (string, bool) {
		return func(path string) (string, bool) {
			if sha == "" {
				return "", false
			}
			out, err := gitx.Run(s.Repo, nil, nil, "cat-file", "-p", sha+":"+path)
			return out, err == nil
		}
	}
	in := rules.Input{HasTranscript: hasTranscript, Before: content(s.BeforeSHA), After: content(s.AfterSHA)}
	for _, f := range files {
		in.Changes = append(in.Changes, rules.Change{Path: f.Path, Status: f.Status})
	}
	for _, e := range events {
		in.Steps = append(in.Steps, rules.Step{Seq: e.Seq, At: e.At, Path: e.Path})
	}
	for _, a := range actions {
		if a.Kind == transcript.Command {
			in.Commands = append(in.Commands, rules.Command{At: a.At, Text: a.Summary, Failed: a.Failed})
		}
	}
	return rules.Check(cfg, in), cfg.From, nil
}

// DetectLoops runs loop detection over a session's file timeline and the
// commands from its transcripts.
func DetectLoops(s *store.Session, events []store.Event, actions []store.Action) (loops.Result, error) {
	steps := make([]loops.Step, len(events))
	for i, e := range events {
		steps[i] = loops.Step{Seq: e.Seq, At: e.At, Path: e.Path, Kind: e.Kind, Blob: e.Blob,
			Insertions: e.Insertions, Deletions: e.Deletions}
	}
	var cmds []loops.Command
	for _, a := range actions {
		if a.Kind == transcript.Command {
			cmds = append(cmds, loops.Command{Seq: a.Seq, At: a.At, Text: a.Summary, Failed: a.Failed, ExitCode: a.ExitCode})
		}
	}
	if len(steps) == 0 && len(cmds) == 0 {
		return loops.Result{}, nil
	}
	var src loops.Source = noContents{}
	if len(steps) > 0 {
		g, err := loops.NewGitSource(s.Repo, s.BeforeSHA)
		if err != nil {
			return loops.Result{}, fmt.Errorf("loop check skipped: %w", err)
		}
		src = g
	}
	return loops.Detect(steps, cmds, src, loops.Config{}), nil
}

// noContents is the Source for sessions without a file timeline.
type noContents struct{}

func (noContents) Baseline(string) string { return "" }
func (noContents) Hunks(string, string) ([]loops.Hunk, error) {
	return nil, errors.New("no file contents")
}

// Summary aggregates the transcripts: which agents and models, how many tokens.
type Summary struct {
	Agents []string
	Models []string
	Usage  transcript.Usage
}

// Summary implements the agent/tokens part of a session header.
func (r *Report) Summary() Summary {
	var s Summary
	seenA, seenM := map[string]bool{}, map[string]bool{}
	for _, t := range r.Transcripts {
		if !seenA[t.Agent] {
			seenA[t.Agent] = true
			s.Agents = append(s.Agents, t.Agent)
		}
		for _, m := range t.Models {
			if !seenM[m] {
				seenM[m] = true
				s.Models = append(s.Models, m)
			}
		}
		s.Usage.Add(transcript.Usage{Input: t.Input, Output: t.Output, CacheRead: t.CacheRead, CacheWrite: t.CacheWrite})
	}
	sort.Strings(s.Models)
	return s
}

// EditCounts is how many timeline steps touched each file.
func (r *Report) EditCounts() map[string]int {
	n := map[string]int{}
	for _, e := range r.Events {
		n[e.Path]++
	}
	return n
}

// Row is one line of the merged timeline: a file change or an action.
type Row struct {
	At     time.Time
	Mark   loops.Severity // 0 = not part of a loop finding
	Rule   bool           // the step broke one of the repo's rules
	Kind   string         // created/modified/deleted, or an action kind
	Text   string
	Event  *store.Event  // set for file changes
	Action *store.Action // set for transcript actions
}

// IsFile reports whether the row is a file change.
func (row Row) IsFile() bool { return row.Event != nil }

// Timeline merges file changes and transcript actions in time order.
// Without verbose, reads, searches and other tool calls are left out, as are
// the agent's own edit calls when the watcher recorded the real changes.
func (r *Report) Timeline(verbose bool) []Row {
	stepMarks, actionMarks := map[int]loops.Severity{}, map[int]loops.Severity{}
	for _, f := range r.Loops.Findings {
		for _, seq := range f.Steps {
			stepMarks[seq] = max(stepMarks[seq], f.Severity)
		}
		for _, seq := range f.Actions {
			actionMarks[seq] = max(actionMarks[seq], f.Severity)
		}
	}

	ruleSteps := map[int]bool{}
	for _, f := range r.Rules {
		for _, seq := range f.Steps {
			ruleSteps[seq] = true
		}
	}

	var rows []Row
	for i := range r.Actions {
		a := &r.Actions[i]
		switch a.Kind {
		case transcript.Prompt, transcript.Command:
		case transcript.Edit:
			if len(r.Events) > 0 && !verbose {
				continue
			}
		default:
			if !verbose {
				continue
			}
		}
		rows = append(rows, Row{At: a.At, Mark: actionMarks[a.Seq], Kind: a.Kind, Text: a.Summary, Action: a})
	}
	nActions := len(rows)
	for i := range r.Events {
		e := &r.Events[i]
		rows = append(rows, Row{At: e.At, Mark: stepMarks[e.Seq], Rule: ruleSteps[e.Seq], Kind: e.Kind, Text: e.Path, Event: e})
	}
	// At the same instant, the agent's action comes before the file change
	// it caused.
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].At.Equal(rows[j].At) {
			return rows[i].At.Before(rows[j].At)
		}
		return i < nActions && j >= nActions
	})
	return rows
}

// ErrContentsGone means the file contents for a step were pruned from the
// repo (sessions recorded before tracelet pinned them).
var ErrContentsGone = errors.New("file contents for this step are no longer in the repo")

// StepDiff returns the unified diff of one file-change step: from the file's
// previous version (an earlier step, or the session's start) to this step.
func (r *Report) StepDiff(seq int) (string, error) {
	var ev *store.Event
	prev, havePrev := "", false
	for i := range r.Events {
		e := &r.Events[i]
		if e.Seq == seq {
			ev = e
			break
		}
	}
	if ev == nil {
		return "", fmt.Errorf("session #%d has no step %d", r.Session.ID, seq)
	}
	for _, e := range r.Events {
		if e.Seq < seq && e.Path == ev.Path {
			prev, havePrev = e.Blob, true // "" if that step deleted it
		}
	}
	repo := r.Session.Repo
	if !havePrev {
		out, err := gitx.Run(repo, nil, nil, "rev-parse", "--verify", "--quiet", r.Session.BeforeSHA+":"+ev.Path)
		if err == nil {
			prev = strings.TrimSpace(out)
		}
	}

	empty, err := gitx.Run(repo, nil, strings.NewReader(""), "hash-object", "-w", "--stdin")
	if err != nil {
		return "", err
	}
	from, to := prev, ev.Blob
	if from == "" {
		from = strings.TrimSpace(empty)
	}
	if to == "" {
		to = strings.TrimSpace(empty)
	}
	out, err := gitx.Run(repo, nil, nil, "diff", "--no-color", "--no-ext-diff", from, to)
	if err != nil {
		var gerr *gitx.Error
		if errors.As(err, &gerr) && strings.Contains(gerr.Stderr, "bad object") {
			return "", ErrContentsGone
		}
		return "", err
	}
	return relabel(out, ev.Path), nil
}

// relabel replaces git's blob-to-blob header (which names SHAs) with the
// file's path.
func relabel(diff, path string) string {
	lines := strings.SplitAfter(diff, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "@@") || strings.HasPrefix(l, "Binary files") {
			if strings.HasPrefix(l, "Binary files") {
				return "Binary file " + path + " changed\n"
			}
			return "--- a/" + path + "\n+++ b/" + path + "\n" + strings.Join(lines[i:], "")
		}
	}
	return diff
}

// FullDiff returns the diff of everything the session changed.
func (r *Report) FullDiff() (string, error) { return r.diff(nil) }

// FileDiff returns the session's net change to one file.
func (r *Report) FileDiff(path string) (string, error) { return r.diff([]string{path}) }

func (r *Report) diff(paths []string) (string, error) {
	s := r.Session
	if s.AfterSHA == "" {
		return "", fmt.Errorf("session #%d did not finish recording, so there is no diff", s.ID)
	}
	if !snapshot.Exists(s.Repo, s.BeforeSHA) || !snapshot.Exists(s.Repo, s.AfterSHA) {
		return "", fmt.Errorf("snapshots for session #%d are missing from %s", s.ID, s.Repo)
	}
	var out, errOut bytes.Buffer
	if err := snapshot.Diff(s.Repo, s.BeforeSHA, s.AfterSHA, paths, &out, &errOut); err != nil {
		return "", fmt.Errorf("git diff: %s", strings.TrimSpace(errOut.String()))
	}
	return out.String(), nil
}
