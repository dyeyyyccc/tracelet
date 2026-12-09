package report

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
	"github.com/dyeyyyccc/tracelet/internal/snapshot"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

// fixture builds a repo with a.go committed, a before-snapshot, and a store
// session whose timeline edits a.go twice, creates b.go and deletes a.go.
func fixture(t *testing.T) (*store.Store, *store.Session) {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	os.WriteFile(filepath.Join(repo, "a.go"), []byte("one\ntwo\n"), 0o644)
	run("add", ".")
	run("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "init")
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
	start := time.Now().Truncate(time.Millisecond)
	s := &store.Session{Repo: repo, Cwd: repo, Command: []string{"agent"}, StartedAt: start, BeforeSHA: before}
	if err := st.Start(s); err != nil {
		t.Fatal(err)
	}
	at := func(sec int) time.Time { return start.Add(time.Duration(sec) * time.Second) }
	end, code := at(10), 1
	s.EndedAt, s.ExitCode, s.AfterSHA = &end, &code, before
	events := []store.Event{
		{At: at(2), Path: "a.go", Kind: "modified", Insertions: 1, Deletions: 1, Blob: blob("one\nTWO\n")},
		{At: at(4), Path: "a.go", Kind: "modified", Insertions: 1, Deletions: 0, Blob: blob("one\nTWO\nthree\n")},
		{At: at(6), Path: "b.go", Kind: "created", Insertions: 1, Deletions: 0, Blob: blob("b\n")},
		{At: at(8), Path: "a.go", Kind: "deleted", Insertions: 0, Deletions: 3},
	}
	if err := st.Finish(s, nil, events); err != nil {
		t.Fatal(err)
	}
	exit1 := 1
	actions := []store.Action{
		{Agent: "x", At: at(1), Kind: "prompt", Summary: "do it"},
		{Agent: "x", At: at(2), Kind: "edit", Path: "a.go", Summary: "a.go"},
		{Agent: "x", At: at(3), Kind: "command", Summary: "go test", Failed: true, ExitCode: &exit1},
		{Agent: "x", At: at(5), Kind: "read", Path: "a.go", Summary: "a.go"},
	}
	if err := st.SaveTranscripts(s.ID, []store.Transcript{{Agent: "x", File: "f", Models: []string{"m"}, Output: 5}}, actions); err != nil {
		t.Fatal(err)
	}
	return st, s
}

func TestStepDiff(t *testing.T) {
	st, s := fixture(t)
	r, err := Load(st, s)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[int][]string{
		1: {"--- a/a.go", "-two", "+TWO"},   // against the session start
		2: {"--- a/a.go", " TWO", "+three"}, // against step 1
		3: {"--- a/b.go", "+b"},             // created
		4: {"-one", "-TWO", "-three"},       // deleted, against step 2
	}
	for seq, want := range cases {
		out, err := r.StepDiff(seq)
		if err != nil {
			t.Fatalf("step %d: %v", seq, err)
		}
		for _, w := range want {
			if !strings.Contains(out, w+"\n") {
				t.Errorf("step %d: missing %q in\n%s", seq, w, out)
			}
		}
		if strings.Contains(out, "index ") {
			t.Errorf("step %d: blob header should be replaced:\n%s", seq, out)
		}
	}
	if _, err := r.StepDiff(9); err == nil {
		t.Error("want error for unknown step")
	}
}

func TestTimelineMergesAndFilters(t *testing.T) {
	st, s := fixture(t)
	r, err := Load(st, s)
	if err != nil {
		t.Fatal(err)
	}
	kinds := func(rows []Row) string {
		var k []string
		for _, row := range rows {
			k = append(k, row.Kind)
		}
		return strings.Join(k, " ")
	}
	// The agent's edit call is hidden (the watcher recorded the real change),
	// and so is the read; at the same instant, the action sorts first.
	if got := kinds(r.Timeline(false)); got != "prompt modified command modified created deleted" {
		t.Errorf("timeline: %s", got)
	}
	if got := kinds(r.Timeline(true)); got != "prompt edit modified command modified read created deleted" {
		t.Errorf("verbose timeline: %s", got)
	}
	rows := r.Timeline(false)
	if !rows[1].IsFile() || rows[1].Event.Seq != 1 || rows[2].Action == nil {
		t.Errorf("rows should point at their event/action: %+v", rows[:3])
	}
	if sum := r.Summary(); len(sum.Agents) != 1 || sum.Usage.Output != 5 {
		t.Errorf("summary: %+v", sum)
	}
	if n := r.EditCounts()["a.go"]; n != 3 {
		t.Errorf("a.go edit count = %d, want 3", n)
	}
}

func TestWebStats(t *testing.T) {
	r := &Report{Actions: []store.Action{
		{Kind: "search", Tool: "WebFetch", Summary: "WebFetch https://example.com/a"},
		{Kind: "search", Tool: "WebFetch", Summary: "WebFetch https://example.com/b", Failed: true},
		{Kind: "tool", Tool: "mcp__context__web-scrape", Summary: "mcp__context__web-scrape https://docs.rs/foo"},
		{Kind: "search", Tool: "WebSearch", Summary: "WebSearch rust async"},
		{Kind: "search", Tool: "Grep", Summary: "Grep foo"},
		{Kind: "command", Tool: "Bash", Summary: "curl https://example.com"},
	}}
	w := r.Web()
	if w.Fetches != 4 || w.Failed != 1 {
		t.Fatalf("Web() = %+v, want 4 fetches / 1 failed", w)
	}
	if got := strings.Join(w.Domains, " "); got != "example.com docs.rs" {
		t.Errorf("domains = %q", got)
	}
	if w.String() != "4 fetches · 1 failed · example.com, docs.rs" {
		t.Errorf("String = %q", w.String())
	}
	if (&Report{}).Web().String() != "" {
		t.Error("no web tools should print nothing")
	}
}
