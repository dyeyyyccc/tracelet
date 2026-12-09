package loops

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
)

// session builds a timeline the way the watcher would: each op sets a file's
// content (or deletes it with del), and line counts come from real git diffs.
type session struct {
	t     *testing.T
	repo  string
	src   *GitSource
	cur   map[string]string // path -> current blob
	steps []Step
	cmds  []Command
}

const del = "\x00delete"

func newSession(t *testing.T, initial map[string]string) *session {
	t.Helper()
	repo := t.TempDir()
	mustGit(t, repo, "init", "-q")
	for name, content := range initial {
		path := filepath.Join(repo, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustGit(t, repo, "add", "-A")
	mustGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "base")
	src, err := NewGitSource(repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	s := &session{t: t, repo: repo, src: src, cur: map[string]string{}}
	for name := range initial {
		s.cur[name] = src.Baseline(name)
	}
	return s
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (s *session) set(path, content string) *session {
	s.t.Helper()
	prev, existed := s.cur[path]
	step := Step{Seq: len(s.steps) + 1, Path: path, At: base.Add(time.Duration(len(s.steps)+1) * time.Second)}
	if content == del {
		step.Kind = "deleted"
		delete(s.cur, path)
	} else {
		sha, err := gitx.Run(s.repo, nil, strings.NewReader(content), "hash-object", "-w", "--stdin")
		if err != nil {
			s.t.Fatal(err)
		}
		step.Blob = strings.TrimSpace(sha)
		step.Kind = "modified"
		if !existed {
			step.Kind = "created"
		}
		s.cur[path] = step.Blob
	}
	hunks, err := s.src.Hunks(prev, step.Blob)
	if err != nil {
		s.t.Fatal(err)
	}
	for _, h := range hunks {
		step.Insertions += h.NewLines
		step.Deletions += h.OldLines
	}
	s.steps = append(s.steps, step)
	return s
}

func (s *session) detect() Result { return Detect(s.steps, s.cmds, s.src, Config{}) }

// base is the session start; step N happens N seconds in.
var base = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

// run records a command at a given second (steps happen at whole seconds,
// so use half seconds to place a command between steps).
func (s *session) run(sec float64, text string, exit int) *session {
	code := exit
	s.cmds = append(s.cmds, Command{Seq: len(s.cmds) + 1, At: base.Add(time.Duration(sec * float64(time.Second))),
		Text: text, Failed: exit != 0, ExitCode: &code})
	return s
}

// lines returns n numbered lines, with overrides for specific line numbers.
func lines(n int, overrides map[int]string) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if v, ok := overrides[i]; ok {
			b.WriteString(v + "\n")
		} else {
			fmt.Fprintf(&b, "line %d\n", i)
		}
	}
	return b.String()
}

func kinds(r Result) string {
	var ks []string
	for _, f := range r.Findings {
		ks = append(ks, f.Kind)
	}
	return strings.Join(ks, ",")
}

func requireFinding(t *testing.T, r Result, kind string) Finding {
	t.Helper()
	for _, f := range r.Findings {
		if f.Kind == kind {
			return f
		}
	}
	t.Fatalf("no %s finding; got [%s]", kind, kinds(r))
	return Finding{}
}

func TestRevertToOriginal(t *testing.T) {
	orig := lines(5, nil)
	s := newSession(t, map[string]string{"login.go": orig})
	s.set("login.go", lines(5, map[int]string{2: "try A"}))
	s.set("login.go", lines(5, map[int]string{2: "try B"}))
	s.set("login.go", orig)

	f := requireFinding(t, s.detect(), "revert")
	if f.Severity != High || fmt.Sprint(f.Steps) != "[3]" {
		t.Errorf("got %+v", f)
	}
	if !strings.Contains(f.Message, "step 3 went back to its original content") {
		t.Errorf("message: %s", f.Message)
	}
}

func TestNoChurnWhenFileEndsWhereItStarted(t *testing.T) {
	orig := lines(10, nil)
	s := newSession(t, map[string]string{"a.go": orig})
	for _, v := range []string{"x", "y", "z"} {
		s.set("a.go", lines(10, map[int]string{1: v, 2: v, 3: v}))
	}
	s.set("a.go", orig)
	r := s.detect()
	requireFinding(t, r, "revert")
	if strings.Contains(kinds(r), "churn") {
		t.Errorf("churn is redundant with the revert here: [%s]", kinds(r))
	}
}

func TestGroupsBySubject(t *testing.T) {
	s := newSession(t, map[string]string{"a.go": lines(10, nil)})
	for _, v := range []string{"1", "2", "3", "4"} {
		s.set("a.go", lines(10, map[int]string{5: v}))
		s.set("b.go", v+"\n")
	}
	groups := s.detect().Groups()
	var subjects []string
	for _, g := range groups {
		subjects = append(subjects, fmt.Sprintf("%s(%d)", g.Subject, len(g.Findings)))
	}
	// a.go: rewrite (high) + churn; then ping-pong (first step 1) before
	// b.go's own rewrite run (first step 4), since both are medium.
	if got := strings.Join(subjects, " "); got != "a.go(2) a.go ↔ b.go(1) b.go(1)" {
		t.Errorf("groups: %s", got)
	}
	if groups[0].Severity != High {
		t.Error("4 rewrites of a.go should make its group high severity")
	}
}

func TestFlipFlopBetweenTwoVersions(t *testing.T) {
	a, b := lines(5, map[int]string{3: "A"}), lines(5, map[int]string{3: "B"})
	s := newSession(t, nil)
	s.set("x.go", a).set("x.go", b).set("x.go", a).set("x.go", b)

	f := requireFinding(t, s.detect(), "revert")
	if fmt.Sprint(f.Steps) != "[3 4]" || !strings.Contains(f.Message, "returned to an earlier version 2 times") {
		t.Errorf("got %+v", f)
	}
}

func TestRewritingSameLines(t *testing.T) {
	s := newSession(t, map[string]string{"auth.go": lines(20, nil)})
	for i := 1; i <= 3; i++ {
		s.set("auth.go", lines(20, map[int]string{10: fmt.Sprintf("attempt %d", i)}))
	}
	f := requireFinding(t, s.detect(), "rewrite")
	if f.Severity != Medium || !strings.Contains(f.Message, "line 10 rewritten 3 times in a row (steps 1, 2, 3)") {
		t.Errorf("got %+v", f)
	}

	s.set("auth.go", lines(20, map[int]string{10: "attempt 4", 11: "extra"}))
	f = requireFinding(t, s.detect(), "rewrite")
	if f.Severity != High || !strings.Contains(f.Message, "lines 10–11 rewritten 4 times") {
		t.Errorf("4 rewrites should be high severity: %+v", f)
	}
}

func TestEditsInDifferentPlacesAreFine(t *testing.T) {
	s := newSession(t, map[string]string{"big.go": lines(40, nil)})
	s.set("big.go", lines(40, map[int]string{2: "a"}))
	s.set("big.go", lines(40, map[int]string{2: "a", 20: "b"}))
	s.set("big.go", lines(40, map[int]string{2: "a", 20: "b", 38: "c"}))
	if r := s.detect(); len(r.Findings) != 0 {
		t.Errorf("want no findings, got [%s]: %+v", kinds(r), r.Findings)
	}
}

func TestCreationDoesNotStartARewriteRun(t *testing.T) {
	s := newSession(t, nil)
	s.set("new.go", lines(5, nil))
	s.set("new.go", lines(5, map[int]string{3: "x"}))
	s.set("new.go", lines(5, map[int]string{3: "y"}))
	if r := s.detect(); len(r.Findings) != 0 {
		t.Errorf("create + 2 edits should not be a loop, got [%s]", kinds(r))
	}
}

func TestPingPong(t *testing.T) {
	s := newSession(t, nil)
	for i := 1; i <= 3; i++ {
		s.set("auth.go", lines(30, map[int]string{i * 9: "impl"}))
		s.set("auth.go", lines(30, map[int]string{i * 9: "impl", 1: fmt.Sprint(i)})) // same visit
		s.set("auth_test.go", lines(30, map[int]string{i * 9: "test"}))
	}
	f := requireFinding(t, s.detect(), "ping-pong")
	if f.String() != "auth.go ↔ auth_test.go: switched back and forth 3 times (steps 1–9)" {
		t.Errorf("got %s", f)
	}

	short := newSession(t, nil)
	short.set("a.go", "1\n").set("b.go", "1\n").set("a.go", "2\n").set("b.go", "2\n")
	if r := short.detect(); strings.Contains(kinds(r), "ping-pong") {
		t.Error("2 round trips should not be flagged")
	}
}

func TestChurnWithoutProgress(t *testing.T) {
	base := lines(10, nil)
	block := func(tag string) string {
		o := map[int]string{}
		for i := 1; i <= 10; i++ {
			o[i] = fmt.Sprintf("%s %d", tag, i)
		}
		return lines(10, o)
	}
	s := newSession(t, map[string]string{"svc.go": base})
	s.set("svc.go", block("x")).set("svc.go", block("y")).set("svc.go", block("z"))
	s.set("svc.go", lines(10, map[int]string{5: "the only real change"}))

	f := requireFinding(t, s.detect(), "churn")
	if !strings.Contains(f.Message, "80 lines changed across 4 edits, but only 2 lines differ") {
		t.Errorf("got %s", f.Message)
	}
}

func TestHealthySession(t *testing.T) {
	s := newSession(t, map[string]string{"a.go": lines(10, nil), "b.go": lines(10, nil)})
	s.set("a.go", lines(10, map[int]string{3: "fix"}))
	s.set("c.go", "package c\n")
	s.set("b.go", lines(10, map[int]string{7: "use fix"}))
	s.set("a_test.go", "package a\n")
	s.set("scratch.txt", "notes\n").set("scratch.txt", del) // cleanup is not a revert
	if r := s.detect(); len(r.Findings) != 0 || r.Incomplete {
		t.Errorf("want clean result, got [%s] incomplete=%v", kinds(r), r.Incomplete)
	}
}

func TestMissingContentsMarksIncomplete(t *testing.T) {
	s := newSession(t, map[string]string{"gone.go": "x\n"})
	s.steps = append(s.steps, Step{Seq: 1, Path: "gone.go", Kind: "modified",
		Blob: "1111111111111111111111111111111111111111", Insertions: 1, Deletions: 1})
	if r := s.detect(); !r.Incomplete {
		t.Error("want Incomplete when blobs are missing")
	}
}

func TestFindingsSortedBySeverityThenStep(t *testing.T) {
	s := newSession(t, map[string]string{"f.go": lines(20, nil)})
	for _, v := range []string{"a", "b", "c"} { // medium rewrite at steps 1-3
		s.set("f.go", lines(20, map[int]string{10: v}))
	}
	s.set("g.go", "1\n").set("g.go", "2\n").set("g.go", "1\n") // high revert at step 6
	r := s.detect()
	if len(r.Findings) < 2 || r.Findings[0].Kind != "revert" {
		t.Errorf("high severity should come first, got [%s]", kinds(r))
	}
}

func TestFailingCommandNeverPassed(t *testing.T) {
	s := newSession(t, map[string]string{"login.go": lines(40, nil)})
	s.run(0.5, "go test ./...", 1)
	s.set("login.go", lines(40, map[int]string{3: "a"}))
	s.run(1.5, "go  test   ./...", 1) // whitespace differences don't matter
	s.set("login.go", lines(40, map[int]string{3: "a", 30: "b"}))
	s.set("token.go", "t\n")
	s.run(3.5, "go test ./...", 2)
	s.run(4.0, "go vet ./...", 0)

	f := requireFinding(t, s.detect(), "failing")
	if f.Severity != High || f.String() != "`go test ./...`: failed 3 times (exit 1, 2) and never passed; edits to login.go, token.go in between" {
		t.Errorf("got %s (severity %d)", f, f.Severity)
	}
	if fmt.Sprint(f.Actions) != "[1 2 3]" {
		t.Errorf("actions: %v", f.Actions)
	}
}

func TestFailingCommandThatEventuallyPassed(t *testing.T) {
	s := newSession(t, nil)
	s.run(1, "npm test", 1).run(2, "npm test", 1).run(3, "npm test", 1).run(4, "npm test", 0)
	s.run(5, "npm test", 0) // a later passing run is not part of the loop
	f := requireFinding(t, s.detect(), "failing")
	if f.Severity != Medium || !strings.HasSuffix(f.Message, "then passed") || fmt.Sprint(f.Actions) != "[1 2 3 4]" {
		t.Errorf("got %s (severity %d, actions %v)", f, f.Severity, f.Actions)
	}
}

func TestTwoFailuresAreNormal(t *testing.T) {
	s := newSession(t, nil)
	s.run(1, "make", 2).run(2, "make", 2).run(3, "make", 0)
	if r := s.detect(); len(r.Findings) != 0 {
		t.Errorf("fail, fail, pass is normal iteration: [%s]", kinds(r))
	}
}

func TestFailingToolCall(t *testing.T) {
	t0 := time.Now()
	cmds := []Command{
		{Seq: 1, At: t0.Add(time.Second), Text: "WebFetch https://example.com", Tool: "WebFetch", Failed: true, Output: "timeout"},
		{Seq: 2, At: t0.Add(2 * time.Second), Text: "WebFetch https://example.com", Tool: "WebFetch", Failed: true, Output: "timeout"},
		{Seq: 3, At: t0.Add(3 * time.Second), Text: "WebFetch https://example.com", Tool: "WebFetch", Failed: true, Output: "timeout"},
	}
	r := Detect(nil, cmds, nil, Config{})
	f := requireFinding(t, r, "failing")
	if f.Severity != High || !strings.Contains(f.Message, "failed 3 times") || !strings.Contains(f.Message, "same error") {
		t.Errorf("got %s (severity %d)", f, f.Severity)
	}
	for _, f := range r.Findings {
		if f.Kind == "refetch" {
			t.Errorf("failing already covers this URL, should not also flag refetch: %s", f)
		}
	}
}

func TestRefetchSameURLAcrossTools(t *testing.T) {
	t0 := time.Now()
	cmds := []Command{
		{Seq: 1, At: t0.Add(time.Second), Text: "WebFetch https://example.com/docs", Tool: "WebFetch"},
		{Seq: 2, At: t0.Add(2 * time.Second), Text: "mcp__context__web-scrape https://example.com/docs/", Tool: "mcp__context__web-scrape"},
		{Seq: 3, At: t0.Add(3 * time.Second), Text: "WebFetch https://example.com/docs#top", Tool: "WebFetch"},
	}
	f := requireFinding(t, Detect(nil, cmds, nil, Config{}), "refetch")
	if f.Severity != Medium || f.String() != "`https://example.com/docs`: fetched 3 times" {
		t.Errorf("got %s (severity %d)", f, f.Severity)
	}
	if fmt.Sprint(f.Actions) != "[1 2 3]" {
		t.Errorf("actions: %v", f.Actions)
	}
}

func TestRefetchSuccessfulRepeats(t *testing.T) {
	t0 := time.Now()
	cmds := []Command{
		{Seq: 1, At: t0.Add(time.Second), Text: "WebSearch rust async", Tool: "WebSearch"},
		{Seq: 2, At: t0.Add(2 * time.Second), Text: "WebSearch rust async", Tool: "WebSearch"},
		{Seq: 3, At: t0.Add(3 * time.Second), Text: "WebSearch rust  async", Tool: "WebSearch"},
	}
	f := requireFinding(t, Detect(nil, cmds, nil, Config{}), "refetch")
	if f.Message != "fetched 3 times" || f.Subject() != "`rust async`" {
		t.Errorf("got %s", f)
	}
}

func TestTwoFetchesAreNormal(t *testing.T) {
	t0 := time.Now()
	cmds := []Command{
		{Seq: 1, At: t0.Add(time.Second), Text: "WebFetch https://example.com", Tool: "WebFetch"},
		{Seq: 2, At: t0.Add(2 * time.Second), Text: "WebFetch https://example.com", Tool: "WebFetch"},
	}
	if r := Detect(nil, cmds, nil, Config{}); len(r.Findings) != 0 {
		t.Errorf("two fetches are normal: [%s]", kinds(r))
	}
}

func TestFailingCommandSameErrorOutput(t *testing.T) {
	exit1 := 1
	t0 := time.Now()
	cmds := []Command{
		{Seq: 1, At: t0.Add(time.Second), Text: "go test ./...", Failed: true, ExitCode: &exit1, Output: "FAIL TestLogin"},
		{Seq: 2, At: t0.Add(2 * time.Second), Text: "go test ./...", Failed: true, ExitCode: &exit1, Output: "FAIL TestLogin"},
		{Seq: 3, At: t0.Add(3 * time.Second), Text: "go test ./...", Failed: true, ExitCode: &exit1, Output: "FAIL TestLogin"},
	}
	f := requireFinding(t, Detect(nil, cmds, nil, Config{}), "failing")
	if !strings.Contains(f.Message, "exit 1, same error") {
		t.Errorf("expected same error note, got %q", f.Message)
	}

	// Distinct error outputs don't claim "same error".
	cmds[2].Output = "FAIL TestLogout"
	f = requireFinding(t, Detect(nil, cmds, nil, Config{}), "failing")
	if strings.Contains(f.Message, "same error") {
		t.Errorf("different outputs should not say same error: %q", f.Message)
	}
}
