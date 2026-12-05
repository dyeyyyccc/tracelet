package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "nested", "tracelet.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestSessionLifecycle(t *testing.T) {
	st := openTemp(t)
	start := time.Now().Add(-90 * time.Second).Truncate(time.Millisecond)
	sess := &Session{
		Repo: "/r", Cwd: "/r/sub", Command: []string{"aider", "--yes"}, Label: "fix login",
		StartedAt: start, BeforeSHA: "abc",
	}
	if err := st.Start(sess); err != nil {
		t.Fatal(err)
	}

	got, err := st.Get(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.EndedAt != nil || got.ExitCode != nil {
		t.Fatal("unfinished session should have nil EndedAt/ExitCode")
	}

	end, code := start.Add(90*time.Second), 1
	sess.EndedAt, sess.ExitCode, sess.AfterSHA = &end, &code, "def"
	files := []File{
		{Path: "b.go", Status: "M", Insertions: 5, Deletions: 2},
		{Path: "a.png", Status: "A", Insertions: -1, Deletions: -1},
	}
	events := []Event{
		{At: start.Add(time.Second), Path: "b.go", Kind: "modified", Insertions: 3, Deletions: 1, Blob: "b1"},
		{At: start.Add(2 * time.Second), Path: "b.go", Kind: "modified", Insertions: 2, Deletions: 1, Blob: "b2"},
		{At: start.Add(3 * time.Second), Path: "a.png", Kind: "created", Insertions: -1, Deletions: -1, Blob: "p1"},
	}
	if err := st.Finish(sess, files, events); err != nil {
		t.Fatal(err)
	}

	got, err = st.Get(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Duration() != 90*time.Second || *got.ExitCode != 1 || got.AfterSHA != "def" {
		t.Errorf("unexpected session: %+v", got)
	}
	if got.FilesChanged != 2 || got.Insertions != 5 || got.Deletions != 2 {
		t.Errorf("binary files should not count toward totals: %+v", got)
	}
	if len(got.Command) != 2 || got.Command[1] != "--yes" || got.Label != "fix login" {
		t.Errorf("command/label round-trip failed: %+v", got)
	}

	gotFiles, err := st.Files(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotFiles) != 2 || gotFiles[0].Path != "a.png" {
		t.Errorf("files should be sorted by path: %+v", gotFiles)
	}

	gotEvents, err := st.Events(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotEvents) != 3 {
		t.Fatalf("want 3 events, got %d", len(gotEvents))
	}
	for i, e := range gotEvents {
		want := events[i]
		want.Seq = i + 1
		if e != want {
			t.Errorf("event %d: got %+v, want %+v", i, e, want)
		}
	}
}

func TestListAndLatestFilterByRepo(t *testing.T) {
	st := openTemp(t)
	for _, repo := range []string{"/a", "/b", "/a"} {
		if err := st.Start(&Session{Repo: repo, Cwd: repo, Command: []string{"x"}, StartedAt: time.Now(), BeforeSHA: "s"}); err != nil {
			t.Fatal(err)
		}
	}
	a, err := st.List("/a", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 2 || a[0].ID != 3 {
		t.Errorf("want sessions 3,1 for /a, got %d sessions starting at %d", len(a), a[0].ID)
	}
	all, _ := st.List("", 10)
	if len(all) != 3 {
		t.Errorf("want 3 sessions total, got %d", len(all))
	}
	latest, err := st.Latest("/b")
	if err != nil || latest.ID != 2 {
		t.Errorf("latest /b: got %v, %v", latest, err)
	}
	if _, err := st.Latest("/none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
}

func TestTranscriptsAndActions(t *testing.T) {
	st := openTemp(t)
	sess := &Session{Repo: "/r", Cwd: "/r", Command: []string{"claude"}, StartedAt: time.Now(), BeforeSHA: "s"}
	if err := st.Start(sess); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Get(sess.ID); got.CostUSD != nil {
		t.Error("no transcripts: cost should be nil")
	}

	c1, c2, exit1 := 0.25, 0.5, 1
	at := time.Now().Truncate(time.Millisecond)
	ts := []Transcript{
		{Agent: "claude-code", File: "/a.jsonl", Models: []string{"m1", "m2"}, Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4, CostUSD: &c1},
		{Agent: "custom", File: "/b.jsonl", CostUSD: &c2},
		{Agent: "custom", File: "/c.jsonl"}, // unknown cost doesn't erase the total
	}
	actCost := 0.12
	actions := []Action{
		{Agent: "claude-code", At: at, Kind: "prompt", Summary: "fix it"},
		{Agent: "claude-code", At: at.Add(time.Second), Kind: "command", Tool: "Bash", Summary: "go test",
			Failed: true, ExitCode: &exit1, Duration: 1500 * time.Millisecond, Output: "FAIL TestLogin", Subagent: "agent-1",
			InputTokens: 100, OutputTokens: 50, CacheReadTokens: 200, CacheWriteTokens: 25, CostUSD: &actCost},
	}
	if err := st.SaveTranscripts(sess.ID, ts, actions); err != nil {
		t.Fatal(err)
	}

	got, err := st.Get(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CostUSD == nil || *got.CostUSD != 0.75 {
		t.Errorf("session cost = %v, want 0.75", got.CostUSD)
	}
	gotTs, _ := st.Transcripts(sess.ID)
	if len(gotTs) != 3 || len(gotTs[0].Models) != 2 || gotTs[0].CacheWrite != 4 || gotTs[2].CostUSD != nil {
		t.Errorf("transcripts: %+v", gotTs)
	}
	gotActions, _ := st.Actions(sess.ID)
	if len(gotActions) != 2 || gotActions[1].Seq != 2 || *gotActions[1].ExitCode != 1 ||
		gotActions[1].Duration != 1500*time.Millisecond || !gotActions[1].Failed || gotActions[0].ExitCode != nil ||
		gotActions[1].Output != "FAIL TestLogin" || gotActions[1].Subagent != "agent-1" ||
		gotActions[1].InputTokens != 100 || gotActions[1].OutputTokens != 50 ||
		gotActions[1].CacheReadTokens != 200 || gotActions[1].CacheWriteTokens != 25 ||
		gotActions[1].CostUSD == nil || *gotActions[1].CostUSD != 0.12 {
		t.Errorf("actions: %+v", gotActions)
	}

	// Saving again replaces everything.
	if err := st.SaveTranscripts(sess.ID, nil, actions[:1]); err != nil {
		t.Fatal(err)
	}
	gotActions, _ = st.Actions(sess.ID)
	gotTs, _ = st.Transcripts(sess.ID)
	if len(gotActions) != 1 || len(gotTs) != 0 {
		t.Errorf("after replace: %d actions, %d transcripts", len(gotActions), len(gotTs))
	}
}

func TestLiveSession(t *testing.T) {
	st := openTemp(t)
	sess := &Session{Repo: "/r", Cwd: "/r", Command: []string{"agent"}, StartedAt: time.Now().Add(-time.Minute)}
	if err := st.Start(sess); err != nil {
		t.Fatal(err)
	}
	got, _ := st.Get(sess.ID)
	if got.Running() || got.Duration() != 0 {
		t.Fatalf("no heartbeat yet: running=%v duration=%v", got.Running(), got.Duration())
	}

	if err := st.Heartbeat(sess.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Heartbeat(sess.ID); err != nil { // upserts
		t.Fatal(err)
	}
	got, _ = st.Get(sess.ID)
	if !got.Running() || got.Duration() < time.Minute {
		t.Fatalf("after a heartbeat: running=%v duration=%v", got.Running(), got.Duration())
	}

	// Steps show up as they're recorded; saving one again replaces it.
	at := time.Now().Truncate(time.Millisecond)
	st.AddEvent(sess.ID, 1, Event{At: at, Path: "a.go", Kind: "modified", Blob: "x"})
	st.AddEvent(sess.ID, 2, Event{At: at, Path: "b.go", Kind: "created", Blob: "y"})
	st.AddEvent(sess.ID, 1, Event{At: at, Path: "a.go", Kind: "modified", Blob: "x2"})
	events, err := st.Events(sess.ID)
	if err != nil || len(events) != 2 || events[0].Blob != "x2" || events[1].Path != "b.go" {
		t.Fatalf("live events: %+v %v", events, err)
	}

	// A recorder that went quiet is presumed gone.
	old := time.Now().Add(-time.Minute).UnixMilli()
	if _, err := st.db.Exec(`UPDATE live SET seen_at = ? WHERE session_id = ?`, old, sess.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ = st.Get(sess.ID); got.Running() {
		t.Fatal("stale heartbeat should not count as running")
	}

	// Finishing replaces the live steps and clears the heartbeat.
	st.Heartbeat(sess.ID)
	end, code := time.Now(), 0
	sess.EndedAt, sess.ExitCode = &end, &code
	if err := st.Finish(sess, nil, []Event{{At: at, Path: "a.go", Kind: "modified", Blob: "final"}}); err != nil {
		t.Fatal(err)
	}
	got, _ = st.Get(sess.ID)
	events, _ = st.Events(sess.ID)
	if got.Running() || got.SeenAt != nil || len(events) != 1 || events[0].Blob != "final" {
		t.Fatalf("after finish: running=%v seen=%v events=%+v", got.Running(), got.SeenAt, events)
	}
}

func TestMigrateOldActionsSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		CREATE TABLE sessions (
			id INTEGER PRIMARY KEY AUTOINCREMENT, repo TEXT NOT NULL, cwd TEXT NOT NULL,
			command TEXT NOT NULL, label TEXT NOT NULL DEFAULT '', started_at INTEGER NOT NULL,
			ended_at INTEGER, exit_code INTEGER, before_sha TEXT NOT NULL, after_sha TEXT NOT NULL DEFAULT '',
			files_changed INTEGER NOT NULL DEFAULT 0, insertions INTEGER NOT NULL DEFAULT 0, deletions INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE actions (
			session_id INTEGER NOT NULL, seq INTEGER NOT NULL, agent TEXT NOT NULL,
			at INTEGER NOT NULL, kind TEXT NOT NULL, tool TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '', path TEXT NOT NULL DEFAULT '',
			failed INTEGER NOT NULL DEFAULT 0, exit_code INTEGER, duration_ms INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (session_id, seq)
		);
		INSERT INTO sessions (id, repo, cwd, command, started_at, before_sha) VALUES (1, '/r', '/r', '["x"]', 1000, 'abc');
		INSERT INTO actions (session_id, seq, agent, at, kind, summary) VALUES (1, 1, 'claude-code', 1000, 'prompt', 'old row');
	`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}

	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open old db: %v", err)
	}
	defer st.Close()

	acts, err := st.Actions(1)
	if err != nil || len(acts) != 1 || acts[0].Summary != "old row" || acts[0].Output != "" || acts[0].Subagent != "" {
		t.Fatalf("migrated actions = %+v, err=%v", acts, err)
	}
}
