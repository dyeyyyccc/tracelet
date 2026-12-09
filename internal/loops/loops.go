// Package loops looks for signs that an agent got stuck, using a session's
// file-change timeline and (when present) its transcript.
//
// Six patterns are detected:
//
//   - revert:    a file returns to content it had earlier (the agent undid itself)
//   - rewrite:   several edits in a row change the same lines of a file
//   - ping-pong: the agent keeps alternating between the same two files
//   - churn:     many lines change across edits but the file barely moves
//   - failing:   the same command, search or tool fails again and again
//   - refetch:   the same URL or query is fetched again and again
//
// None of these prove the agent was stuck. Iterating on a file is normal;
// the thresholds aim to flag only patterns worth a second look.
package loops

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

// Step is one timeline event, as recorded by the watcher.
type Step struct {
	Seq        int
	At         time.Time
	Path       string
	Kind       string // created, modified, deleted
	Blob       string // content after the step; "" when deleted
	Insertions int    // -1 for binary
	Deletions  int
}

// Command is a shell command, search or other tool call from a transcript.
type Command struct {
	Seq      int // action sequence number
	At       time.Time
	Text     string // command line, or "ToolName argument"
	Tool     string // tool name as the agent calls it, e.g. "WebFetch"
	Failed   bool
	ExitCode *int
	Output   string
}

// Severity ranks how strongly a finding suggests a loop.
type Severity int

const (
	Medium Severity = iota + 1
	High
)

// Finding is one suspected loop.
type Finding struct {
	Kind     string // revert, rewrite, ping-pong, churn, failing, refetch
	Severity Severity
	Paths    []string  // files, or the command for "failing"
	Steps    []int     // Seq of the file-change steps involved
	Actions  []int     // Seq of the transcript actions involved
	At       time.Time // when the pattern started
	Message  string    // what happened, without the subject (see Subject)
}

// Subject names what the finding is about: a file, or "a ↔ b" for ping-pong.
func (f Finding) Subject() string { return strings.Join(f.Paths, " ↔ ") }

// String is the one-line form, e.g. "login.go: line 5 rewritten 3 times ...".
func (f Finding) String() string { return f.Subject() + ": " + f.Message }

// Group is the findings for one subject, most severe first.
type Group struct {
	Subject  string
	Severity Severity // highest in the group
	Findings []Finding
}

// Groups collects findings by subject, ordered by severity, then by the
// first step involved.
func (r Result) Groups() []Group {
	var groups []Group
	index := map[string]int{}
	for _, f := range r.Findings { // already sorted by severity, then step
		i, ok := index[f.Subject()]
		if !ok {
			i = len(groups)
			index[f.Subject()] = i
			groups = append(groups, Group{Subject: f.Subject(), Severity: f.Severity})
		}
		groups[i].Findings = append(groups[i].Findings, f)
	}
	return groups
}

// Hunk is a changed region from `git diff -U0`, in 1-based line numbers.
type Hunk struct {
	OldStart, OldLines int
	NewStart, NewLines int
}

// Source supplies file contents for the checks that need them.
type Source interface {
	// Baseline returns the blob a file had before the session, or "" if it
	// did not exist.
	Baseline(path string) string
	// Hunks returns the changed regions between two blobs ("" = empty file).
	Hunks(from, to string) ([]Hunk, error)
}

// Config holds detection thresholds. Zero values use the defaults.
type Config struct {
	MinRewrites   int // edits in a row on overlapping lines (default 3)
	MinFailures   int // failures of the same command (default 3)
	MinFetches    int // lookups of the same URL or query (default 3)
	MinPingPong   int // round trips between two files (default 3)
	MinChurnEdits int // edits to a file before churn is considered (default 4)
	ChurnRatio    int // total lines changed ÷ net lines changed (default 4)
	Slack         int // lines apart that still count as "the same lines" (default 2)
}

func (c Config) withDefaults() Config {
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&c.MinRewrites, 3)
	def(&c.MinFailures, 3)
	def(&c.MinFetches, 3)
	def(&c.MinPingPong, 3)
	def(&c.MinChurnEdits, 4)
	def(&c.ChurnRatio, 4)
	def(&c.Slack, 2)
	return c
}

// Result is the outcome of Detect.
type Result struct {
	Findings []Finding
	// Incomplete is set when some file contents were unavailable (e.g. a
	// session recorded before contents were pinned and since gc'd), so the
	// rewrite and churn checks could not run on every file.
	Incomplete bool
}

// HasHigh reports whether any finding is high severity.
func (r Result) HasHigh() bool {
	for _, f := range r.Findings {
		if f.Severity == High {
			return true
		}
	}
	return false
}

// Detect runs every check over a session's file steps and commands (both
// in time order). cmds may be nil when there is no transcript.
func Detect(steps []Step, cmds []Command, src Source, cfg Config) Result {
	cfg = cfg.withDefaults()
	d := &detector{cfg: cfg, src: src, byPath: map[string][]Step{}}
	for _, s := range steps {
		if _, ok := d.byPath[s.Path]; !ok {
			d.paths = append(d.paths, s.Path)
		}
		d.byPath[s.Path] = append(d.byPath[s.Path], s)
	}

	var res Result
	for _, path := range d.paths {
		hist := d.byPath[path]
		if f, ok := d.revert(path, hist); ok {
			res.Findings = append(res.Findings, f)
		}
		res.Findings = append(res.Findings, d.rewrites(path, hist)...)
		if f, ok := d.churn(path, hist); ok {
			res.Findings = append(res.Findings, f)
		}
	}
	res.Findings = append(res.Findings, d.pingPong(steps)...)
	res.Findings = append(res.Findings, d.failing(cmds, steps)...)
	res.Findings = append(res.Findings, d.refetch(cmds)...)
	res.Incomplete = d.incomplete

	at := map[int]time.Time{}
	for _, s := range steps {
		at[s.Seq] = s.At
	}
	for i := range res.Findings {
		if f := &res.Findings[i]; f.At.IsZero() && len(f.Steps) > 0 {
			f.At = at[f.Steps[0]]
		}
	}
	sort.SliceStable(res.Findings, func(i, j int) bool {
		a, b := res.Findings[i], res.Findings[j]
		if a.Severity != b.Severity {
			return a.Severity > b.Severity
		}
		return a.At.Before(b.At)
	})
	return res
}

// failing finds commands, searches and tool calls that failed MinFailures
// times or more. It is high severity when the call never passed afterwards:
// the session ended stuck.
func (d *detector) failing(cmds []Command, steps []Step) []Finding {
	type group struct {
		text  string
		runs  []Command
		fails []Command
	}
	var order []string
	groups := map[string]*group{}
	for _, c := range cmds {
		key := strings.Join(strings.Fields(c.Text), " ")
		if key == "" {
			continue
		}
		g, ok := groups[key]
		if !ok {
			g = &group{text: key}
			groups[key] = g
			order = append(order, key)
		}
		g.runs = append(g.runs, c)
		if c.Failed {
			g.fails = append(g.fails, c)
		}
	}

	var out []Finding
	for _, key := range order {
		g := groups[key]
		if len(g.fails) < d.cfg.MinFailures {
			continue
		}
		first, last := g.fails[0], g.fails[len(g.fails)-1]
		passedAfter := false
		for _, r := range g.runs {
			if !r.Failed && r.At.After(last.At) {
				passedAfter = true
			}
		}

		// Mark the runs from the first failure to the last, and the run that
		// ended the streak by passing. Later runs are not part of the loop.
		var seqs []int
		for _, r := range g.runs {
			if r.At.Before(first.At) {
				continue
			}
			if r.At.After(last.At) {
				seqs = append(seqs, r.Seq) // runs after the last failure all passed
				break
			}
			seqs = append(seqs, r.Seq)
		}
		msg := fmt.Sprintf("failed %d times", len(g.fails))
		var meta []string
		if codes := exitCodes(g.fails); codes != "" {
			meta = append(meta, codes)
		}
		if sameOutput(g.fails) {
			meta = append(meta, "same error")
		}
		if len(meta) > 0 {
			msg += " (" + strings.Join(meta, ", ") + ")"
		}
		sev := High
		if passedAfter {
			msg += ", then passed"
			sev = Medium
		} else {
			msg += " and never passed"
		}
		if files := editedBetween(steps, first.At, last.At); files != "" {
			msg += "; edits to " + files + " in between"
		}
		out = append(out, Finding{
			Kind: "failing", Severity: sev, Paths: []string{"`" + shorten(g.text, 60) + "`"},
			Actions: seqs, At: first.At, Message: msg,
		})
	}
	return out
}

// refetch finds web lookups of the same URL or query MinFetches times or
// more. Failures of the same tool line are already a "failing" finding, so
// those are skipped; this catches repeated successful fetches and the same
// page hit via different tools (WebFetch vs an MCP scrape).
func (d *detector) refetch(cmds []Command) []Finding {
	type group struct {
		target string
		runs   []Command
	}
	var order []string
	groups := map[string]*group{}
	for _, c := range cmds {
		if !transcript.IsWebTool(c.Tool) {
			continue
		}
		target := transcript.WebTarget(c.Tool, c.Text)
		if target == "" {
			continue
		}
		g, ok := groups[target]
		if !ok {
			g = &group{target: target}
			groups[target] = g
			order = append(order, target)
		}
		g.runs = append(g.runs, c)
	}

	var out []Finding
	for _, key := range order {
		g := groups[key]
		if len(g.runs) < d.cfg.MinFetches {
			continue
		}
		if failingCovers(g.runs, d.cfg.MinFailures) {
			continue
		}
		var seqs []int
		var failed int
		for _, r := range g.runs {
			seqs = append(seqs, r.Seq)
			if r.Failed {
				failed++
			}
		}
		msg := fmt.Sprintf("fetched %d times", len(g.runs))
		sev := Medium
		if failed == len(g.runs) {
			msg += " and never succeeded"
			sev = High
		} else if failed > 0 {
			msg += fmt.Sprintf(", %d failed", failed)
		}
		out = append(out, Finding{
			Kind: "refetch", Severity: sev, Paths: []string{"`" + shorten(g.target, 60) + "`"},
			Actions: seqs, At: g.runs[0].At, Message: msg,
		})
	}
	return out
}

// failingCovers reports whether these lookups are already a failing-command
// finding: they all share one command line and failed often enough.
func failingCovers(runs []Command, minFail int) bool {
	if len(runs) == 0 {
		return false
	}
	key := strings.Join(strings.Fields(runs[0].Text), " ")
	fails := 0
	for _, r := range runs {
		if strings.Join(strings.Fields(r.Text), " ") != key {
			return false
		}
		if r.Failed {
			fails++
		}
	}
	return fails >= minFail
}

func exitCodes(fails []Command) string {
	seen := map[int]bool{}
	var codes []string
	for _, f := range fails {
		if f.ExitCode != nil && !seen[*f.ExitCode] {
			seen[*f.ExitCode] = true
			codes = append(codes, strconv.Itoa(*f.ExitCode))
		}
	}
	if len(codes) == 0 {
		return ""
	}
	return "exit " + strings.Join(codes, ", ")
}

// sameOutput reports whether every failure recorded the same non-empty output.
func sameOutput(fails []Command) bool {
	if len(fails) < 2 {
		return false
	}
	first := strings.TrimSpace(fails[0].Output)
	if first == "" {
		return false
	}
	for _, f := range fails[1:] {
		if strings.TrimSpace(f.Output) != first {
			return false
		}
	}
	return true
}

// editedBetween names the files changed between two times, e.g.
// "login.go, token.go and 2 more".
func editedBetween(steps []Step, from, to time.Time) string {
	var files []string
	seen := map[string]bool{}
	for _, s := range steps {
		if s.At.After(from) && s.At.Before(to) && !seen[s.Path] {
			seen[s.Path] = true
			files = append(files, s.Path)
		}
	}
	switch {
	case len(files) == 0:
		return ""
	case len(files) <= 3:
		return strings.Join(files, ", ")
	default:
		return fmt.Sprintf("%s and %d more", strings.Join(files[:2], ", "), len(files)-2)
	}
}

func shorten(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

type detector struct {
	cfg        Config
	src        Source
	byPath     map[string][]Step
	paths      []string // in order of first appearance
	incomplete bool
}

// revert finds steps that bring a file back to content it had before
// (other than the version right before it, which the watcher never records).
// Going back to "doesn't exist" is not counted: deleting a scratch file the
// agent created is cleanup, not a loop.
func (d *detector) revert(path string, hist []Step) (Finding, bool) {
	type version struct {
		blob string
		seq  int // 0 = before the session
	}
	var seen []version
	if b := d.src.Baseline(path); b != "" {
		seen = append(seen, version{b, 0})
	}

	var steps []int
	var first struct{ seq, matches int }
	for _, s := range hist {
		if s.Blob != "" {
			for _, v := range seen {
				if v.blob == s.Blob {
					if len(steps) == 0 {
						first.seq, first.matches = s.Seq, v.seq
					}
					steps = append(steps, s.Seq)
					break
				}
			}
		}
		seen = append(seen, version{s.Blob, s.Seq})
	}
	if len(steps) == 0 {
		return Finding{}, false
	}

	earlier := fmt.Sprintf("the version from step %d", first.matches)
	if first.matches == 0 {
		earlier = "its original content"
	}
	msg := fmt.Sprintf("step %d went back to %s, undoing the edits in between", first.seq, earlier)
	if len(steps) > 1 {
		msg = fmt.Sprintf("returned to an earlier version %d times (steps %s)", len(steps), joinInts(steps))
	}
	return Finding{Kind: "revert", Severity: High, Paths: []string{path}, Steps: steps, Message: msg}, true
}

// rewrites finds runs of consecutive edits to a file whose changes overlap
// the lines the previous edit just wrote.
func (d *detector) rewrites(path string, hist []Step) []Finding {
	type edit struct {
		seq   int
		hunks []Hunk
	}
	var out []Finding
	var run []edit

	flush := func() {
		if len(run) >= d.cfg.MinRewrites {
			seqs := make([]int, len(run))
			for i, e := range run {
				seqs[i] = e.seq
			}
			sev := Medium
			if len(run) > d.cfg.MinRewrites {
				sev = High
			}
			var hunks []Hunk
			for _, e := range run {
				hunks = append(hunks, e.hunks...)
			}
			out = append(out, Finding{
				Kind: "rewrite", Severity: sev, Paths: []string{path}, Steps: seqs,
				Message: fmt.Sprintf("%s rewritten %d times in a row (steps %s)",
					describeLines(hunks), len(run), joinInts(seqs)),
			})
		}
		run = nil
	}

	prev := d.src.Baseline(path)
	for _, s := range hist {
		from := prev
		prev = s.Blob
		// Creating a file "changes" every line, and deleting it ends the
		// story, so neither can be part of a run of rewrites.
		if s.Kind != "modified" || s.Insertions < 0 {
			flush()
			continue
		}
		hunks, err := d.src.Hunks(from, s.Blob)
		if err != nil || len(hunks) == 0 {
			d.incomplete = d.incomplete || err != nil
			flush()
			continue
		}
		cur := edit{s.Seq, hunks}
		if len(run) > 0 && !overlaps(run[len(run)-1].hunks, cur.hunks, d.cfg.Slack) {
			flush()
		}
		run = append(run, cur)
	}
	flush()
	return out
}

// overlaps reports whether the lines next changed (in its "old" coordinates)
// touch the lines prev produced (its "new" coordinates). Both refer to the
// same version of the file.
func overlaps(prev, next []Hunk, slack int) bool {
	for _, p := range prev {
		ps, pe := span(p.NewStart, p.NewLines)
		for _, n := range next {
			ns, ne := span(n.OldStart, n.OldLines)
			if ns <= pe+slack && ps <= ne+slack {
				return true
			}
		}
	}
	return false
}

// span turns a hunk range into inclusive [start, end] lines. A zero-length
// range (pure insertion or deletion) sits at a single line.
func span(start, lines int) (int, int) {
	if lines == 0 {
		return start, start
	}
	return start, start + lines - 1
}

// describeLines summarizes the region a run of edits touched. Line numbers
// shift a little between versions, so this is approximate; pure deletions
// (zero-length ranges) only count when nothing else was written.
func describeLines(hunks []Hunk) string {
	var written []Hunk
	for _, h := range hunks {
		if h.NewLines > 0 {
			written = append(written, h)
		}
	}
	if len(written) > 0 {
		hunks = written
	}
	lo, hi := -1, -1
	for _, h := range hunks {
		s, e := span(h.NewStart, h.NewLines)
		if lo < 0 || s < lo {
			lo = s
		}
		if e > hi {
			hi = e
		}
	}
	switch {
	case lo <= 0:
		return "the start of the file"
	case lo == hi:
		return fmt.Sprintf("line %d", lo)
	default:
		return fmt.Sprintf("lines %d–%d", lo, hi)
	}
}

// churn flags files edited many times whose total change dwarfs their net
// change: lots of motion, little progress.
func (d *detector) churn(path string, hist []Step) (Finding, bool) {
	var edits []int
	total := 0
	for _, s := range hist {
		if s.Kind != "modified" {
			continue
		}
		if s.Insertions < 0 {
			return Finding{}, false // binary file
		}
		edits = append(edits, s.Seq)
		total += s.Insertions + s.Deletions
	}
	if len(edits) < d.cfg.MinChurnEdits || total == 0 {
		return Finding{}, false
	}

	last := hist[len(hist)-1]
	if last.Kind == "deleted" {
		return Finding{}, false
	}
	start := d.src.Baseline(path)
	if hist[0].Kind == "created" {
		start = hist[0].Blob
	}
	hunks, err := d.src.Hunks(start, last.Blob)
	if err != nil {
		d.incomplete = true
		return Finding{}, false
	}
	net := 0
	for _, h := range hunks {
		net += h.OldLines + h.NewLines
	}
	// net == 0 means the file ended where it started, which the revert
	// check already reports.
	if net == 0 || net*d.cfg.ChurnRatio > total {
		return Finding{}, false
	}
	return Finding{
		Kind: "churn", Severity: Medium, Paths: []string{path}, Steps: edits,
		Message: fmt.Sprintf("%d lines changed across %d edits, but only %d %s from where it started",
			total, len(edits), net, plural(net, "line differs", "lines differ")),
	}, true
}

// pingPong finds stretches where the agent alternates between two files:
// A, B, A, B, ... (consecutive steps on the same file count as one visit).
func (d *detector) pingPong(steps []Step) []Finding {
	type visit struct {
		path string
		seqs []int
	}
	var visits []visit
	for _, s := range steps {
		if n := len(visits); n > 0 && visits[n-1].path == s.Path {
			visits[n-1].seqs = append(visits[n-1].seqs, s.Seq)
			continue
		}
		visits = append(visits, visit{s.Path, []int{s.Seq}})
	}

	var out []Finding
	need := 2 * d.cfg.MinPingPong // A,B counts as one round trip
	for i := 0; i+1 < len(visits); {
		a, b := visits[i].path, visits[i+1].path
		j := i + 2
		for j < len(visits) && visits[j].path == visits[j-2].path {
			j++
		}
		if n := j - i; n >= need {
			var seqs []int
			for _, v := range visits[i:j] {
				seqs = append(seqs, v.seqs...)
			}
			out = append(out, Finding{
				Kind: "ping-pong", Severity: Medium, Paths: []string{a, b}, Steps: seqs,
				Message: fmt.Sprintf("switched back and forth %d times (steps %d–%d)",
					n/2, seqs[0], seqs[len(seqs)-1]),
			})
			i = j - 1
			continue
		}
		i++
	}
	return out
}

func joinInts(xs []int) string {
	if len(xs) > 6 {
		return fmt.Sprintf("%s, … %d", joinInts(xs[:5]), xs[len(xs)-1])
	}
	parts := make([]string, len(xs))
	for i, x := range xs {
		parts[i] = strconv.Itoa(x)
	}
	return strings.Join(parts, ", ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// GitSource reads contents from a repo: the baseline from the session's
// "before" snapshot, and hunks from the blobs the watcher stored.
type GitSource struct {
	root      string
	baseline  map[string]string
	emptyBlob string
	cache     map[[2]string][]Hunk
}

// NewGitSource loads the file list of the before-snapshot commit.
func NewGitSource(root, before string) (*GitSource, error) {
	g := &GitSource{root: root, baseline: map[string]string{}, cache: map[[2]string][]Hunk{}}
	out, err := gitx.Run(root, nil, nil, "ls-tree", "-r", "-z", before)
	if err != nil {
		return nil, err
	}
	for _, rec := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		meta, path, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if ok && len(f) == 3 && f[1] == "blob" {
			g.baseline[path] = f[2]
		}
	}
	empty, err := gitx.Run(root, nil, strings.NewReader(""), "hash-object", "-w", "--stdin")
	if err != nil {
		return nil, err
	}
	g.emptyBlob = strings.TrimSpace(empty)
	return g, nil
}

// Baseline implements Source.
func (g *GitSource) Baseline(path string) string { return g.baseline[path] }

var hunkHeader = regexp.MustCompile(`(?m)^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// Hunks implements Source.
func (g *GitSource) Hunks(from, to string) ([]Hunk, error) {
	if from == "" {
		from = g.emptyBlob
	}
	if to == "" {
		to = g.emptyBlob
	}
	key := [2]string{from, to}
	if h, ok := g.cache[key]; ok {
		return h, nil
	}
	out, err := gitx.Run(g.root, nil, nil, "diff", "-U0", "--no-color", "--no-ext-diff", from, to)
	if err != nil {
		return nil, err
	}
	var hunks []Hunk
	for _, m := range hunkHeader.FindAllStringSubmatch(out, -1) {
		hunks = append(hunks, Hunk{
			OldStart: atoi(m[1]), OldLines: count(m[2]),
			NewStart: atoi(m[3]), NewLines: count(m[4]),
		})
	}
	g.cache[key] = hunks
	return hunks, nil
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

// count parses a hunk length; git omits it when it is 1.
func count(s string) int {
	if s == "" {
		return 1
	}
	return atoi(s)
}
