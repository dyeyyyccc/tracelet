package rules

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/snapshot"
)

const sample = `
rules:
  - name: gate-lowered
    paths: [eval/suite.ts]
    lowered: 'min:\s*([0-9.]+)'
    message: Don't lower a threshold to make a change pass.
  - name: help-articles
    paths: ["templates/*.json", "src/lib/articles.ts"]
    message: Don't edit a help article to make an eval pass.
  - name: retrieval
    paths: [src/lib/rag.ts, src/lib/escalate.ts]
    unless_ran: 'accounting\.test|npm test'
    message: Retrieval changes must pass both help centers.
`

func mustParse(t *testing.T, s string) *Config {
	t.Helper()
	cfg, err := Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	cfg.From = "session start"
	return cfg
}

func TestParseErrors(t *testing.T) {
	for _, tc := range []struct{ yaml, want string }{
		{"rules:\n  - paths: [a]\n", "rule 1: name is required"},
		{"rules:\n  - name: x\n", `rule "x": paths is required`},
		{"rules:\n  - name: x\n    paths: [a]\n  - name: x\n    paths: [b]\n", `rule "x": name is used twice`},
		{"rules:\n  - name: x\n    paths: [a]\n    lowered: 'min: [0-9]+'\n", "lowered needs a group"},
		{"rules:\n  - name: x\n    paths: [a]\n    unless_ran: '('\n", "unless_ran"},
		{"rules:\n  - name: x\n    path: [a]\n", "field path not found"},
	} {
		if _, err := Parse([]byte(tc.yaml)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: got %v, want %q", tc.yaml, err, tc.want)
		}
	}
	if cfg, err := Parse(nil); err != nil || len(cfg.Rules) != 0 {
		t.Errorf("empty file: %v, %v", cfg, err)
	}
}

func TestGlob(t *testing.T) {
	for _, tc := range []struct {
		glob, path string
		want       bool
	}{
		{"eval/*.csv", "eval/golden.csv", true},
		{"eval/*.csv", "eval/ci/golden.csv", false},
		{"eval/**/*.csv", "eval/ci/golden.csv", true},
		{"eval/**/*.csv", "eval/golden.csv", true},
		{"**/*.test.ts", "src/lib/rag.test.ts", true},
		{"./src/lib/rag.ts", "src/lib/rag.ts", true},
		{"src/lib/rag.ts", "src/lib/rag.tsx", false},
		{"src/lib/rag?ts", "src/lib/rag.ts", true},
		{"src/**", "src/a/b/c.ts", true},
	} {
		re, err := globRE(tc.glob)
		if err != nil {
			t.Fatal(err)
		}
		if got := re.MatchString(tc.path); got != tc.want {
			t.Errorf("%s ~ %s = %v, want %v", tc.glob, tc.path, got, tc.want)
		}
	}
}

// files is a tiny before/after file system for Check.
type files struct{ before, after map[string]string }

func (f files) input(changes ...Change) Input {
	get := func(m map[string]string) func(string) (string, bool) {
		return func(p string) (string, bool) { s, ok := m[p]; return s, ok }
	}
	return Input{Changes: changes, Before: get(f.before), After: get(f.after)}
}

const suiteBefore = `thresholds: [
  { name: "hit_at_1", min: 0.83 }, // 50/60
  { name: "hit_at_3", min: 0.91 }, // 55/60
]
attack: { min: 30 }
`

func TestLowered(t *testing.T) {
	cfg := mustParse(t, sample)
	after := strings.NewReplacer(
		`min: 0.83 }, // 50/60`, `min: 0.80 }, // 48/60`, // lowered, comment changed too
		`min: 0.91`, `min: 0.95`, // raised: fine
		`min: 30`, `min: 29`,
	).Replace(suiteBefore)
	fs := files{map[string]string{"eval/suite.ts": suiteBefore}, map[string]string{"eval/suite.ts": after}}
	got := Check(cfg, fs.input(Change{"eval/suite.ts", "M"}))
	if len(got) != 2 {
		t.Fatalf("want 2 findings, got %v", got)
	}
	if got[0].String() != `eval/suite.ts: lowered 0.83 → 0.80: { name: "hit_at_1", min: 0.80 }, // 48/60` ||
		got[0].Rule != "gate-lowered" || !strings.HasPrefix(got[0].Message, "Don't lower") {
		t.Errorf("got %+v", got[0])
	}
	if got[1].Detail != "lowered 30 → 29: attack: { min: 29 }" {
		t.Errorf("got %q", got[1].Detail)
	}

	// Raising a gate, or adding a new one, is fine.
	fs.after["eval/suite.ts"] = suiteBefore + `{ name: "new", min: 0.1 }` + "\n"
	if got := Check(cfg, fs.input(Change{"eval/suite.ts", "M"})); len(got) != 0 {
		t.Errorf("no gate lowered, got %v", got)
	}
	// Deleting the file drops every gate.
	if got := Check(cfg, fs.input(Change{"eval/suite.ts", "D"})); len(got) != 1 || got[0].Detail != "deleted" {
		t.Errorf("got %v", got)
	}
}

func TestTouchedPaths(t *testing.T) {
	cfg := mustParse(t, sample)
	in := files{}.input(Change{"templates/accounting.json", "M"}, Change{"src/lib/articles.ts", "M"}, Change{"README.md", "M"})
	in.Steps = []Step{{Seq: 1, Path: "README.md"}, {Seq: 2, Path: "src/lib/articles.ts"}, {Seq: 3, Path: "templates/accounting.json"}}
	got := Check(cfg, in)
	if len(got) != 1 || got[0].String() != "templates/accounting.json, src/lib/articles.ts: 2 files changed" ||
		len(got[0].Steps) != 2 || got[0].Steps[0] != 2 {
		t.Fatalf("got %+v", got)
	}
	in = files{}.input(Change{"templates/new.json", "A"})
	if got := Check(cfg, in); len(got) != 1 || got[0].Detail != "created" {
		t.Fatalf("got %+v", got)
	}
}

func TestUnlessRan(t *testing.T) {
	cfg := mustParse(t, sample)
	t0 := time.Now()
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	base := func(cmds ...Command) Input {
		in := files{}.input(Change{"src/lib/rag.ts", "M"})
		in.Steps = []Step{{Seq: 1, At: at(1), Path: "src/lib/rag.ts"}, {Seq: 2, At: at(5), Path: "src/lib/rag.ts"}}
		in.Commands, in.HasTranscript = cmds, true
		return in
	}
	for _, tc := range []struct {
		name string
		in   Input
		want string // "" = no finding
	}{
		{"passed after the last change", base(Command{at(6), "npm test", false}), ""},
		{"passed only before the last change", base(Command{at(3), "npm test", false}),
			"src/lib/rag.ts: modified; `accounting\\.test|npm test` didn't run after the last change"},
		{"failed after", base(Command{at(6), "npx tsx --test eval/accounting.test.ts", true}),
			"src/lib/rag.ts: modified; `accounting\\.test|npm test` failed after the last change"},
		{"other commands only", base(Command{at(6), "npx tsc --noEmit", false}),
			"src/lib/rag.ts: modified; `accounting\\.test|npm test` didn't run after the last change"},
	} {
		got := Check(cfg, tc.in)
		switch {
		case tc.want == "" && len(got) != 0:
			t.Errorf("%s: want nothing, got %v", tc.name, got)
		case tc.want != "" && (len(got) != 1 || got[0].String() != tc.want):
			t.Errorf("%s: got %v\nwant %s", tc.name, got, tc.want)
		}
	}

	in := base()
	in.HasTranscript = false
	if got := Check(cfg, in); len(got) != 1 || !strings.Contains(got[0].Detail, "no transcript") {
		t.Errorf("without a transcript: %v", got)
	}
}

func TestAgentEditsRulesFile(t *testing.T) {
	cfg := mustParse(t, sample)
	got := Check(cfg, files{}.input(Change{File, "M"}))
	if len(got) != 1 || got[0].Rule != "rules-file" {
		t.Fatalf("got %v", got)
	}
	cfg.From = "working tree" // the file didn't exist at the start: nothing to protect
	if got := Check(cfg, files{}.input(Change{File, "A"})); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestLoadPrefersSessionStart(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	write := func(s string) { os.WriteFile(filepath.Join(repo, File), []byte(s), 0o644) }

	if cfg, err := Load(repo, ""); cfg != nil || err != nil {
		t.Fatalf("no rules file: %v %v", cfg, err)
	}

	write("rules:\n  - name: original\n    paths: [a]\n")
	before, err := snapshot.Take(repo, "before")
	if err != nil {
		t.Fatal(err)
	}
	write("rules: []\n") // the agent empties the rules
	cfg, err := Load(repo, before)
	if err != nil || cfg.From != "session start" || len(cfg.Rules) != 1 || cfg.Rules[0].Name != "original" {
		t.Fatalf("got %+v, %v", cfg, err)
	}

	// A session from before the rules file existed uses the current one.
	os.Remove(filepath.Join(repo, File))
	empty, err := snapshot.Take(repo, "empty")
	if err != nil {
		t.Fatal(err)
	}
	write("rules:\n  - name: later\n    paths: [a]\n")
	cfg, err = Load(repo, empty)
	if err != nil || cfg.From != "working tree" || cfg.Rules[0].Name != "later" {
		t.Fatalf("got %+v, %v", cfg, err)
	}

	write("rules:\n  - name: broken\n")
	if _, err := Load(repo, empty); err == nil || !strings.Contains(err.Error(), File) {
		t.Fatalf("want an error naming the file, got %v", err)
	}
}
