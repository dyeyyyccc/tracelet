// Package rules checks a session against a repository's own rules, written
// in .tracelet.yml at the repo root:
//
//	rules:
//	  - name: gate-lowered
//	    paths: [eval/suite.ts]
//	    lowered: 'min:\s*([0-9.]+)'
//	    message: Don't lower a threshold to make a change pass.
//	  - name: help-articles
//	    paths: ["templates/*.json"]
//	    message: Don't edit a help article to make an eval pass.
//	  - name: retrieval
//	    paths: [src/lib/rag.ts, src/lib/escalate.ts]
//	    unless_ran: 'npm test'
//	    message: Retrieval changes must pass both help centers.
//
// A rule fires when the session changed a file matching one of its paths.
// "lowered" narrows it to changes where a number captured by the regex went
// down; "unless_ran" skips it when a matching command passed after the last
// change to those files. Rules come from the repo as it was when the session
// started, so an agent can't switch a rule off by editing the file.
package rules

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
)

// File is the rules file, at the repo root.
const File = ".tracelet.yml"

// Rule is one entry in the rules file.
type Rule struct {
	Name      string   `yaml:"name"`
	Paths     []string `yaml:"paths"`
	Message   string   `yaml:"message"`
	Lowered   string   `yaml:"lowered"`
	UnlessRan string   `yaml:"unless_ran"`

	paths   []*regexp.Regexp
	lowered *regexp.Regexp
	ran     *regexp.Regexp
}

// Config is a parsed rules file.
type Config struct {
	Rules []Rule `yaml:"rules"`
	// From says which version of the file was used: "session start" or
	// "working tree" (the file didn't exist when the session started).
	From string `yaml:"-"`
}

// Parse reads and validates a rules file.
func Parse(data []byte) (*Config, error) {
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	// An empty file decodes as io.EOF: no rules.
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	seen := map[string]bool{}
	for i := range cfg.Rules {
		r := &cfg.Rules[i]
		where := fmt.Sprintf("rule %d", i+1)
		if r.Name != "" {
			where = fmt.Sprintf("rule %q", r.Name)
		}
		switch {
		case r.Name == "":
			return nil, fmt.Errorf("%s: name is required", where)
		case seen[r.Name]:
			return nil, fmt.Errorf("%s: name is used twice", where)
		case len(r.Paths) == 0:
			return nil, fmt.Errorf("%s: paths is required", where)
		}
		seen[r.Name] = true
		for _, p := range r.Paths {
			re, err := globRE(p)
			if err != nil {
				return nil, fmt.Errorf("%s: path %q: %w", where, p, err)
			}
			r.paths = append(r.paths, re)
		}
		if r.Lowered != "" {
			re, err := regexp.Compile(r.Lowered)
			if err != nil {
				return nil, fmt.Errorf("%s: lowered: %w", where, err)
			}
			if re.NumSubexp() < 1 {
				return nil, fmt.Errorf("%s: lowered needs a group around the number, e.g. 'min: ([0-9.]+)'", where)
			}
			r.lowered = re
		}
		if r.UnlessRan != "" {
			re, err := regexp.Compile(r.UnlessRan)
			if err != nil {
				return nil, fmt.Errorf("%s: unless_ran: %w", where, err)
			}
			r.ran = re
		}
	}
	return &cfg, nil
}

// Load reads the rules for a session in repo: the rules file as it was in
// the before snapshot, or, if it didn't exist then, the one in the working
// tree. It returns nil, nil when the repo has no rules file.
func Load(repo, beforeSHA string) (*Config, error) {
	if beforeSHA != "" {
		if out, err := gitx.Run(repo, nil, nil, "cat-file", "-p", beforeSHA+":"+File); err == nil {
			cfg, err := Parse([]byte(out))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", File, err)
			}
			cfg.From = "session start"
			return cfg, nil
		}
	}
	data, err := os.ReadFile(filepath.Join(repo, File))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", File, err)
	}
	cfg.From = "working tree"
	return cfg, nil
}

// Change is a file the session changed: its net change from start to end.
type Change struct {
	Path   string
	Status string // A, M or D
}

// Step is one file-change step of the timeline.
type Step struct {
	Seq  int
	At   time.Time
	Path string
	Kind string // created, modified, deleted (only NetChanges needs it)
	Blob string // content after the step; "" when deleted
}

// NetChanges is the net change to each file a timeline touched, from its
// state before the session (baseline gives its blob, "" if it didn't
// exist) to its latest step, in the order files were first touched. Files
// back to how they started are left out. It describes a session that is
// still running; a finished one has its changes saved.
func NetChanges(steps []Step, baseline func(path string) string) []Change {
	last := map[string]Step{}
	var order []string
	for _, s := range steps {
		if _, ok := last[s.Path]; !ok {
			order = append(order, s.Path)
		}
		last[s.Path] = s
	}
	var out []Change
	for _, path := range order {
		s, base := last[path], baseline(path)
		switch {
		case s.Kind == "deleted" && base == "":
			// created and deleted again
		case s.Kind == "deleted":
			out = append(out, Change{Path: path, Status: "D"})
		case s.Blob == base:
			// back to how it started
		case base == "":
			out = append(out, Change{Path: path, Status: "A"})
		default:
			out = append(out, Change{Path: path, Status: "M"})
		}
	}
	return out
}

// LastBlobs maps each file to its content after its latest step ("" when
// deleted).
func LastBlobs(steps []Step) map[string]string {
	m := map[string]string{}
	for _, s := range steps {
		m[s.Path] = s.Blob
	}
	return m
}

// Command is a command the agent ran, from its transcript.
type Command struct {
	At     time.Time
	Text   string
	Failed bool
}

// Input is what a session did.
type Input struct {
	Changes       []Change
	Steps         []Step
	Commands      []Command
	HasTranscript bool
	// Running means the session hasn't ended: rules with unless_ran are
	// skipped, since the agent may still be about to run the command.
	Running bool
	// Before and After return a file's content at the start and end of the
	// session; ok is false when it didn't exist.
	Before, After func(path string) (content string, ok bool)
}

// Finding is one rule the session broke.
type Finding struct {
	Rule    string
	Paths   []string
	Detail  string // what happened, e.g. "lowered 0.83 → 0.80: min: 0.80"
	Message string // the rule's message
	Steps   []int  // Seq of the file-change steps involved
}

// String is the one-line form, e.g. "eval/suite.ts: lowered 0.83 → 0.80 ...".
func (f Finding) String() string { return strings.Join(f.Paths, ", ") + ": " + f.Detail }

// Check runs the rules over a session.
func Check(cfg *Config, in Input) []Finding {
	if cfg == nil {
		return nil
	}
	var out []Finding
	for _, c := range in.Changes {
		if c.Path == File && cfg.From == "session start" {
			out = append(out, Finding{
				Rule: "rules-file", Paths: []string{File}, Detail: "the agent changed the rules file",
				Message: "This session was checked against the rules as they were when it started.",
				Steps:   in.stepsFor([]string{File}),
			})
		}
	}
	for i := range cfg.Rules {
		if in.Running && cfg.Rules[i].ran != nil {
			continue
		}
		out = append(out, cfg.Rules[i].check(in)...)
	}
	return out
}

func (r *Rule) matches(path string) bool {
	for _, re := range r.paths {
		if re.MatchString(path) {
			return true
		}
	}
	return false
}

func (r *Rule) check(in Input) []Finding {
	var changed []Change
	for _, c := range in.Changes {
		if r.matches(c.Path) {
			changed = append(changed, c)
		}
	}
	if len(changed) == 0 {
		return nil
	}

	var out []Finding
	if r.lowered != nil {
		for _, c := range changed {
			if c.Status == "D" {
				out = append(out, r.finding([]string{c.Path}, "deleted", in))
				continue
			}
			before, ok := in.Before(c.Path)
			if !ok {
				continue // a new file has nothing to lower
			}
			after, _ := in.After(c.Path)
			for _, l := range lowerings(r.lowered, before, after) {
				out = append(out, r.finding([]string{c.Path},
					fmt.Sprintf("lowered %s → %s: %s", l.from, l.to, shorten(l.line, 70)), in))
			}
		}
	} else {
		paths := make([]string, len(changed))
		for i, c := range changed {
			paths[i] = c.Path
		}
		detail := statusWord(changed[0].Status)
		if len(changed) > 1 {
			detail = fmt.Sprintf("%d files changed", len(changed))
		}
		out = append(out, r.finding(paths, detail, in))
	}

	if r.ran == nil || len(out) == 0 {
		return out
	}
	var paths []string
	for _, c := range changed {
		paths = append(paths, c.Path)
	}
	ran, note := in.ranAfter(r.ran, paths)
	if ran {
		return nil
	}
	for i := range out {
		out[i].Detail += "; " + note
	}
	return out
}

func (r *Rule) finding(paths []string, detail string, in Input) Finding {
	return Finding{Rule: r.Name, Paths: paths, Detail: detail, Message: r.Message, Steps: in.stepsFor(paths)}
}

func (in Input) stepsFor(paths []string) []int {
	var seqs []int
	for _, s := range in.Steps {
		for _, p := range paths {
			if s.Path == p {
				seqs = append(seqs, s.Seq)
			}
		}
	}
	sort.Ints(seqs)
	return seqs
}

// ranAfter reports whether a command matching re passed after the last
// change to any of paths. If not, note says what happened instead.
func (in Input) ranAfter(re *regexp.Regexp, paths []string) (bool, string) {
	if !in.HasTranscript {
		return false, fmt.Sprintf("no transcript, so tracelet can't tell whether `%s` ran", re)
	}
	var last time.Time // zero without a timeline: any run counts
	for _, s := range in.Steps {
		for _, p := range paths {
			if s.Path == p && s.At.After(last) {
				last = s.At
			}
		}
	}
	failed := false
	for _, c := range in.Commands {
		if !re.MatchString(c.Text) || c.At.Before(last) {
			continue
		}
		if !c.Failed {
			return true, ""
		}
		failed = true
	}
	if failed {
		return false, fmt.Sprintf("`%s` failed after the last change", re)
	}
	return false, fmt.Sprintf("`%s` didn't run after the last change", re)
}

type lowering struct{ from, to, line string }

// lowerings pairs the numbers re captures before and after by the text
// leading up to them on their line, e.g. `{ name: "hit_at_1", ` for
// `{ name: "hit_at_1", min: 0.83 }`, and returns the ones that went down.
func lowerings(re *regexp.Regexp, before, after string) []lowering {
	type val struct{ num, line string }
	collect := func(text string) (map[string][]val, []string) {
		m := map[string][]val{}
		var keys []string
		for _, line := range strings.Split(text, "\n") {
			for _, loc := range re.FindAllStringSubmatchIndex(line, -1) {
				if loc[2] < 0 {
					continue
				}
				key := strings.TrimSpace(line[:loc[2]])
				if _, ok := m[key]; !ok {
					keys = append(keys, key)
				}
				m[key] = append(m[key], val{line[loc[2]:loc[3]], strings.TrimSpace(line)})
			}
		}
		return m, keys
	}
	b, _ := collect(before)
	a, keys := collect(after)
	var out []lowering
	for _, k := range keys {
		for i, v := range a[k] {
			if i >= len(b[k]) {
				break
			}
			from, err1 := strconv.ParseFloat(b[k][i].num, 64)
			to, err2 := strconv.ParseFloat(v.num, 64)
			if err1 == nil && err2 == nil && to < from {
				out = append(out, lowering{b[k][i].num, v.num, v.line})
			}
		}
	}
	return out
}

// globRE turns a path pattern into a regexp: * matches within one folder,
// ** across folders, ? one character. Patterns are repo-relative.
func globRE(glob string) (*regexp.Regexp, error) {
	glob = strings.TrimPrefix(strings.TrimPrefix(glob, "./"), "/")
	if glob == "" {
		return nil, errors.New("empty pattern")
	}
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(glob); i++ {
		switch c := glob[i]; c {
		case '*':
			if i+1 < len(glob) && glob[i+1] == '*' {
				i++
				if i+1 < len(glob) && glob[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

func statusWord(s string) string {
	switch s {
	case "A":
		return "created"
	case "D":
		return "deleted"
	}
	return "modified"
}

func shorten(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
