package prsummary

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/rules"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

var start = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func at(sec int) time.Time { return start.Add(time.Duration(sec) * time.Second) }

func exitCode(n int) *int { return &n }

// sample is a session that broke a rule, rewrote a line in a loop, and ran
// the tests until they passed, plus a lint command that never passed.
func sample() *report.Report {
	end := at(300)
	cost := 1.25
	return &report.Report{
		Session: &store.Session{
			ID: 7, Repo: "/r", Command: []string{"claude"}, Label: "fix @alice's #42 bug | now",
			StartedAt: start, EndedAt: &end, ExitCode: exitCode(0), CostUSD: &cost,
			FilesChanged: 2, Insertions: 10, Deletions: 3,
		},
		Files: []store.File{{Path: "cart.go", Status: "M", Insertions: 4, Deletions: 3}, {Path: "cart_test.go", Status: "M", Insertions: 6}},
		Events: []store.Event{
			{Seq: 1, At: at(20), Path: "cart.go", Kind: "modified", Insertions: 1, Deletions: 1},
			{Seq: 2, At: at(60), Path: "cart_test.go", Kind: "modified", Insertions: 6},
		},
		Actions: []store.Action{
			{Seq: 1, At: at(1), Kind: "prompt", Summary: "fix the rounding bug, ask @bob <b>first</b>"},
			{Seq: 2, At: at(30), Kind: "command", Summary: "go test ./...", Failed: true, ExitCode: exitCode(1)},
			{Seq: 3, At: at(40), Kind: "command", Summary: "go test ./...", Failed: true, ExitCode: exitCode(1)},
			{Seq: 4, At: at(50), Kind: "command", Summary: "go test ./...", ExitCode: exitCode(0)},
			{Seq: 5, At: at(70), Kind: "command", Summary: "golangci-lint run | tee lint.txt", Failed: true, ExitCode: exitCode(2)},
			{Seq: 6, At: at(80), Kind: "command", Summary: "go vet ./...", ExitCode: exitCode(0)},
		},
		Transcripts: []store.Transcript{{Agent: "claude-code", Models: []string{"model-x"}}},
		Loops: loops.Result{Findings: []loops.Finding{
			{Kind: "rewrite", Severity: loops.High, Paths: []string{"cart.go"}, Steps: []int{1}, Message: "line 9 rewritten 4 times in a row"},
			{Kind: "failing", Severity: loops.Medium, Paths: []string{"`go test ./...`"}, Actions: []int{2, 3}, Message: "failed 2 times"},
		}},
		Rules:     []rules.Finding{{Rule: "tests-are-the-spec", Paths: []string{"cart_test.go"}, Detail: "modified", Message: "Fix the code, not the tests.", Steps: []int{2}}},
		RulesFrom: "session start",
	}
}

func TestMarkdown(t *testing.T) {
	md := Markdown([]*report.Report{sample()}, Options{Branch: "fix-rounding", Version: "v1.2.3"})

	for _, want := range []string{
		Marker,
		"**1 agent session** on `fix-rounding` · 5m00s · $1.25 · claude-code (model-x) · 2 files touched (+10 −3)",
		"> [!CAUTION]\n> **1 broken repo rule** (`.tracelet.yml`)",
		"> - `tests-are-the-spec`: `cart_test.go`: modified — _Fix the code, not the tests._ <sub>session 7</sub>",
		"- **↻** `cart.go`: line 9 rewritten 4 times in a row <sub>session 7</sub>",
		"- ✓ `go test ./...` failed 2 times before passing <sub>session 7</sub>",
		"- ✗ `golangci-lint run | tee lint.txt` failed once and never passed <sub>session 7</sub>",
		// The label's @mention and #reference are code, and its pipe is escaped.
		"| 7 | fix `@alice`'s `#42` bug \\| now | claude-code (model-x) | 5m00s | 2 files +10 −3 | 5 (3 failed) | ✓ 0 | $1.25 |",
		"<summary>Session 7 timeline (8 steps)</summary>",
		"|  | +0:01 | prompt | “fix the rounding bug, ask `@bob` &lt;b&gt;first&lt;/b&gt;” |",
		"| ↻ | +0:20 | modified `cart.go` | +1 −1 |",
		"| ! | +1:00 | modified `cart_test.go` | +6 −0 |",
		"| ↻ | +0:30 | ran `go test ./...` | ✗ exit 1 |",
		"|  | +1:10 | ran `golangci-lint run \\| tee lint.txt` | ✗ exit 2 |",
		"[tracelet](https://github.com/dyeyyyccc/tracelet) v1.2.3",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in:\n%s", want, md)
		}
	}
	// The failing-command loop is reported as a retry, not twice.
	if strings.Count(md, "go test ./...` failed") != 1 {
		t.Errorf("go test reported more than once:\n%s", md)
	}
	// Session numbers must never read as issue references.
	if regexp.MustCompile(`(^|[^\w` + "`" + `])#\d`).MatchString(strings.ReplaceAll(md, "`#42`", "")) {
		t.Errorf("found a bare #N, which GitHub links to an issue:\n%s", md)
	}
}

// The same finding in two sessions is one line, and an agent is named once.
func TestMergesAcrossSessions(t *testing.T) {
	second := sample()
	s := *second.Session
	s.ID = 9
	second.Session = &s
	second.Transcripts = []store.Transcript{{Agent: "claude-code"}} // no model this time
	md := Markdown([]*report.Report{sample(), second}, Options{})

	for _, want := range []string{
		"· claude-code (model-x) ·",
		"> - `tests-are-the-spec`: `cart_test.go`: modified — _Fix the code, not the tests._ <sub>sessions 7, 9</sub>",
		"- ✓ `go test ./...` failed 2 times before passing <sub>sessions 7, 9</sub>",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in:\n%s", want, md)
		}
	}
	if n := strings.Count(md, "`tests-are-the-spec`"); n != 1 {
		t.Errorf("rule listed %d times:\n%s", n, md)
	}
}

func TestHidePrompts(t *testing.T) {
	md := Markdown([]*report.Report{sample()}, Options{HidePrompts: true})
	for _, leak := range []string{"rounding bug", "alice", "bob"} {
		if strings.Contains(md, leak) {
			t.Errorf("hidden prompt text %q leaked:\n%s", leak, md)
		}
	}
	if !strings.Contains(md, "| prompt | _(hidden)_ |") || !strings.Contains(md, "| 7 | claude |") {
		t.Errorf("expected the prompt hidden and the command as the task:\n%s", md)
	}
}

func TestNoSessions(t *testing.T) {
	md := Markdown(nil, Options{})
	if !strings.HasPrefix(md, Marker) || !strings.Contains(md, "No agent sessions were recorded for this branch.") {
		t.Errorf("got:\n%s", md)
	}
}

func TestStaysUnderGitHubsLimit(t *testing.T) {
	var reps []*report.Report
	for i := 0; i < 40; i++ {
		r := sample()
		s := *r.Session
		s.ID = int64(i + 1)
		r.Session = &s
		for j := 0; j < 200; j++ {
			r.Actions = append(r.Actions, storeCmd(j, strings.Repeat("x", 150)))
		}
		reps = append(reps, r)
	}
	md := Markdown(reps, Options{})
	if len(md) > MaxLen {
		t.Fatalf("summary is %d bytes, over %d", len(md), MaxLen)
	}
	if !strings.Contains(md, "| 40 |") {
		t.Errorf("the newest session should still be listed")
	}
}

func storeCmd(i int, s string) store.Action {
	return store.Action{Seq: 100 + i, At: at(100 + i), Kind: "command", Summary: fmt.Sprintf("%s %d", s, i), ExitCode: exitCode(0)}
}

func TestCode(t *testing.T) {
	for in, want := range map[string]string{
		"go test":         "`go test`",
		"echo `date`":     "`` echo `date` ``", // padded on both sides, which Markdown strips
		"a ``b`` c":       "```a ``b`` c```",
		"multi\n  line  ": "`multi line`",
	} {
		if got := code(in, false); got != want {
			t.Errorf("code(%q) = %q, want %q", in, got, want)
		}
	}
	if got := code("a | b", true); got != "`a \\| b`" {
		t.Errorf("in a table: %q", got)
	}
}

// ---- selecting sessions ----

func TestOnBranch(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(msg string) string {
		os.WriteFile(filepath.Join(repo, "f"), []byte(msg), 0o644)
		git("add", ".")
		git("commit", "-qm", msg)
		return git("rev-parse", "HEAD")
	}
	// A snapshot as tracelet takes it: a commit whose parent is HEAD.
	snapshotOf := func(parent string) string {
		tree := git("write-tree")
		out, err := gitx.Run(repo, []string{"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t"}, nil,
			"commit-tree", tree, "-p", parent, "-m", "snap")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}

	git("init", "-q", "-b", "main")
	oldMain := commit("old main")
	forkPoint := commit("fork point")
	git("checkout", "-qb", "feature")
	onFeature := commit("feature work")
	git("checkout", "-q", "main")
	laterMain := commit("later main")
	git("checkout", "-q", "feature")

	sessions := []*store.Session{
		{ID: 1, Repo: repo, Branch: "feature"},                                     // by name
		{ID: 2, Repo: repo, Branch: "other"},                                       // another branch
		{ID: 3, Repo: repo, BeforeSHA: snapshotOf(onFeature)},                      // old session on the branch
		{ID: 4, Repo: repo, BeforeSHA: snapshotOf(forkPoint)},                      // old session right where it forked
		{ID: 5, Repo: repo, BeforeSHA: snapshotOf(oldMain)},                        // before the fork
		{ID: 6, Repo: repo, BeforeSHA: snapshotOf(laterMain)},                      // on main after the fork
		{ID: 7, Repo: "/elsewhere", Branch: "feature"},                             // another repo
		{ID: 8, Repo: repo, BeforeSHA: "0000000000000000000000000000000000000000"}, // snapshot gone
	}
	got := OnBranch(sessions, Branch{Repo: repo, Name: "feature", MergeBase: forkPoint})
	var ids []int64
	for _, s := range got {
		ids = append(ids, s.ID)
	}
	if fmt.Sprint(ids) != "[1 3 4]" {
		t.Fatalf("got sessions %v, want [1 3 4]", ids)
	}
}
