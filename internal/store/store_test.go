package store

import (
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
