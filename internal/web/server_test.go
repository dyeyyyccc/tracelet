package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

// fixture records one finished session in a temp repo: a.go edited three
// times in a row on the same line (a rewrite loop) and b.go created, plus
// a running session that has created c.go so far.
func fixture(t *testing.T) (*store.Store, string) {
	t.Helper()
	repo := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "init")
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

	start := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	at := func(sec int) time.Time { return start.Add(time.Duration(sec) * time.Second) }
	s := &store.Session{Repo: repo, Cwd: repo, Command: []string{"agent", "--fast"}, Label: "fix two", StartedAt: start, BeforeSHA: before}
	if err := st.Start(s); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("one\nTWO3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "b.go"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	after, err := snapshot.Take(repo, "after")
	if err != nil {
		t.Fatal(err)
	}
	end, code := at(10), 1
	s.EndedAt, s.ExitCode, s.AfterSHA = &end, &code, after
	files := []store.File{{Path: "a.go", Status: "M", Insertions: 1, Deletions: 1}, {Path: "b.go", Status: "A", Insertions: 1}}
	events := []store.Event{
		{At: at(2), Path: "a.go", Kind: "modified", Insertions: 1, Deletions: 1, Blob: blob("one\nTWO1\n")},
		{At: at(4), Path: "a.go", Kind: "modified", Insertions: 1, Deletions: 1, Blob: blob("one\nTWO2\n")},
		{At: at(6), Path: "a.go", Kind: "modified", Insertions: 1, Deletions: 1, Blob: blob("one\nTWO3\n")},
		{At: at(8), Path: "b.go", Kind: "created", Insertions: 1, Blob: blob("b\n")},
	}
	if err := st.Finish(s, files, events); err != nil {
		t.Fatal(err)
	}
	exit1 := 1
	actions := []store.Action{
		{Agent: "x", At: at(1), Kind: "prompt", Summary: "fix <two>"},
		{Agent: "x", At: at(3), Kind: "command", Summary: "go test", Failed: true, ExitCode: &exit1, Duration: 1500 * time.Millisecond, Output: "FAIL TestTwo", Subagent: "sub-1"},
		{Agent: "x", At: at(5), Kind: "read", Path: "a.go", Summary: "a.go"},
	}
	if err := st.SaveTranscripts(s.ID, []store.Transcript{{Agent: "x", File: "f", Models: []string{"m"}, Output: 5}}, actions); err != nil {
		t.Fatal(err)
	}

	running := &store.Session{Repo: repo, Cwd: repo, Command: []string{"agent"}, StartedAt: time.Now(), BeforeSHA: before}
	if err := st.Start(running); err != nil {
		t.Fatal(err)
	}
	if err := st.Heartbeat(running.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.AddEvent(running.ID, 1, store.Event{At: time.Now(), Path: "c.go", Kind: "created", Insertions: 2, Blob: blob("c\nc\n")}); err != nil {
		t.Fatal(err)
	}
	return st, repo
}

func get[T any](t *testing.T, h http.Handler, path string, wantCode int) T {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Host = "127.0.0.1:4317"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != wantCode {
		t.Fatalf("GET %s: status %d, want %d: %s", path, rec.Code, wantCode, rec.Body)
	}
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("GET %s: %v: %s", path, err, rec.Body)
	}
	return v
}

func TestList(t *testing.T) {
	st, repo := fixture(t)
	h := New(st, repo, "test").Handler()

	l := get[listJSON](t, h, "/api/sessions", 200)
	if l.Repo != repo || len(l.Sessions) != 2 {
		t.Fatalf("got repo %q, %d sessions", l.Repo, len(l.Sessions))
	}
	running, done := l.Sessions[0], l.Sessions[1]
	if running.EndedAt != nil || !running.Running || running.Loops == nil || *running.Loops != 0 ||
		running.FilesChanged != 1 || running.Insertions != 2 {
		t.Errorf("running session: %+v; want running, checked, with its changes so far", running)
	}
	if done.Running {
		t.Errorf("finished session reported as running")
	}
	if done.Label != "fix two" || done.Loops == nil || *done.Loops == 0 || done.Rules == nil || *done.Rules != 0 {
		t.Errorf("finished session: %+v; want a loop and no rules", done)
	}

	other := get[listJSON](t, New(st, "/elsewhere", "test").Handler(), "/api/sessions", 200)
	if len(other.Sessions) != 0 {
		t.Errorf("another repo lists %d sessions, want 0", len(other.Sessions))
	}
	all := get[listJSON](t, New(st, "/elsewhere", "test").Handler(), "/api/sessions?all=1", 200)
	if all.Repo != "" || len(all.Sessions) != 2 {
		t.Errorf("?all=1: repo %q, %d sessions; want every repo", all.Repo, len(all.Sessions))
	}
}

func TestDetail(t *testing.T) {
	st, repo := fixture(t)
	h := New(st, repo, "test").Handler()

	d := get[detailJSON](t, h, "/api/sessions/1", 200)
	if len(d.Files) != 2 || d.Files[0].Edits != 3 {
		t.Errorf("files: %+v", d.Files)
	}
	// prompt, 3 edits, command, created; the read is hidden.
	if len(d.Timeline) != 6 || d.Hidden != 1 {
		t.Fatalf("timeline has %d rows, %d hidden; want 6 and 1", len(d.Timeline), d.Hidden)
	}
	first := d.Timeline[0]
	if first.Kind != "prompt" || first.Action == nil || first.Action.Summary != "fix <two>" || first.OffsetMs != 1000 {
		t.Errorf("first row: %+v", first)
	}
	if r := d.Timeline[1]; r.Step == nil || r.Step.Seq != 1 || r.Loop == "" {
		t.Errorf("second row should be step 1, marked as a loop: %+v", r)
	}
	if c := d.Timeline[2].Action; c == nil || c.ExitCode == nil || *c.ExitCode != 1 || c.DurationMs != 1500 || c.Output != "FAIL TestTwo" || c.Subagent != "sub-1" {
		t.Errorf("command row: %+v", c)
	}
	if len(d.Turns) != 1 || d.Turns[0].Prompt != "fix <two>" || len(d.Turns[0].Steps) != 4 {
		t.Errorf("turns: %+v", d.Turns)
	}
	if len(d.Loops) == 0 || d.Loops[0].Subject != "a.go" || d.Loops[0].Findings[0].Kind != "rewrite" {
		t.Errorf("loops: %+v", d.Loops)
	}
	if d.RulesFrom != "" || d.RulesError != "" {
		t.Errorf("repo has no rules file, got from %q err %q", d.RulesFrom, d.RulesError)
	}

	v := get[detailJSON](t, h, "/api/sessions/1?verbose=1", 200)
	if len(v.Timeline) != 7 || v.Hidden != 0 {
		t.Errorf("verbose timeline has %d rows, %d hidden; want 7 and 0", len(v.Timeline), v.Hidden)
	}

	get[map[string]string](t, h, "/api/sessions/99", 404)
	get[map[string]string](t, h, "/api/sessions/x", 400)
	get[map[string]string](t, h, "/api/nope", 404)
}

func TestRunningSessionDetail(t *testing.T) {
	st, repo := fixture(t)
	h := New(st, repo, "test").Handler()
	d := get[detailJSON](t, h, "/api/sessions/2", 200)
	if !d.Session.Running || len(d.Timeline) != 1 || len(d.Files) != 1 || d.Files[0].Path != "c.go" {
		t.Fatalf("running session detail: %+v", d)
	}

	// More steps show up on the next request.
	if err := st.AddEvent(2, 2, store.Event{At: time.Now(), Path: "a.go", Kind: "deleted", Deletions: 2}); err != nil {
		t.Fatal(err)
	}
	d = get[detailJSON](t, h, "/api/sessions/2", 200)
	if len(d.Timeline) != 2 || len(d.Files) != 2 {
		t.Fatalf("after a new step: %d rows, %d files", len(d.Timeline), len(d.Files))
	}
}

func TestUnfinishedSession(t *testing.T) {
	st, repo := fixture(t)
	// Started but never heard from again, as when the recorder is killed.
	s := &store.Session{Repo: repo, Cwd: repo, Command: []string{"agent"}, StartedAt: time.Now()}
	if err := st.Start(s); err != nil {
		t.Fatal(err)
	}
	l := get[listJSON](t, New(st, repo, "test").Handler(), "/api/sessions", 200)
	if got := l.Sessions[0]; got.ID != s.ID || got.Running || got.EndedAt != nil || got.DurationMs != 0 {
		t.Fatalf("unfinished session: %+v", got)
	}
}

func TestDiff(t *testing.T) {
	st, repo := fixture(t)
	h := New(st, repo, "test").Handler()

	step := get[diffJSON](t, h, "/api/sessions/1/diff?step=2", 200)
	if step.Error != "" || !strings.Contains(step.Diff, "-TWO1\n+TWO2\n") || !strings.Contains(step.Diff, "+++ b/a.go") {
		t.Errorf("step diff: %+v", step)
	}
	file := get[diffJSON](t, h, "/api/sessions/1/diff?path=b.go", 200)
	if file.Error != "" || !strings.Contains(file.Diff, "+b\n") || strings.Contains(file.Diff, "a.go") {
		t.Errorf("file diff: %+v", file)
	}
	full := get[diffJSON](t, h, "/api/sessions/1/diff", 200)
	if !strings.Contains(full.Diff, "a.go") || !strings.Contains(full.Diff, "b.go") {
		t.Errorf("full diff: %+v", full)
	}
	// A running session has no after-snapshot yet: the reason comes back
	// in the body for the UI to show.
	run := get[diffJSON](t, h, "/api/sessions/2/diff", 200)
	if run.Error == "" {
		t.Errorf("running session diff: want an error, got %+v", run)
	}
	get[map[string]string](t, h, "/api/sessions/1/diff?step=x", 400)
}

func TestLocalOnly(t *testing.T) {
	st, repo := fixture(t)
	h := New(st, repo, "test").Handler()
	for host, want := range map[string]int{
		"127.0.0.1:4317":    200,
		"localhost:4317":    200,
		"[::1]:4317":        200,
		"localhost":         200,
		"evil.example:4317": 403,
		"127.0.0.1.nip.io":  403,
		"":                  403,
	} {
		req := httptest.NewRequest("GET", "/api/info", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Host %q: status %d, want %d", host, rec.Code, want)
		}
	}
}

func TestServesUI(t *testing.T) {
	st, repo := fixture(t)
	h := New(st, repo, "test").Handler()
	for _, path := range []string{"/", "/app.js", "/app.css", "/theme.js"} {
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "localhost"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 || rec.Body.Len() == 0 {
			t.Errorf("GET %s: status %d, %d bytes", path, rec.Code, rec.Body.Len())
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
			t.Errorf("GET %s: CSP %q", path, csp)
		}
	}
}
