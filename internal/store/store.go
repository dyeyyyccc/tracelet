// Package store persists recorded sessions in a local SQLite database.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver: keeps tracelet a single static binary
)

// ErrNotFound is returned when a session does not exist.
var ErrNotFound = errors.New("session not found")

// Session is one recorded agent run.
type Session struct {
	ID        int64
	Repo      string   // absolute path of the git work tree
	Cwd       string   // directory the command ran in
	Command   []string // argv of the wrapped command
	Label     string   // optional human description, e.g. "fix login bug"
	StartedAt time.Time
	EndedAt   *time.Time // nil while running, or if tracelet was killed
	ExitCode  *int
	BeforeSHA string
	AfterSHA  string

	FilesChanged int
	Insertions   int
	Deletions    int
}

// Duration is how long the session ran, or 0 if it never finished.
func (s *Session) Duration() time.Duration {
	if s.EndedAt == nil {
		return 0
	}
	return s.EndedAt.Sub(s.StartedAt)
}

// File is one file changed during a session.
type File struct {
	Path       string
	Status     string
	Insertions int // -1 for binary
	Deletions  int // -1 for binary
}

// Event is one step in a session's file-change timeline.
type Event struct {
	Seq        int
	At         time.Time
	Path       string
	Kind       string // created, modified, deleted
	Insertions int    // -1 for binary
	Deletions  int    // -1 for binary
	Blob       string // git blob after the change; "" when deleted
}

// Store wraps the SQLite database.
type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	repo          TEXT    NOT NULL,
	cwd           TEXT    NOT NULL,
	command       TEXT    NOT NULL,          -- JSON array
	label         TEXT    NOT NULL DEFAULT '',
	started_at    INTEGER NOT NULL,          -- unix ms
	ended_at      INTEGER,                   -- unix ms, NULL until finished
	exit_code     INTEGER,
	before_sha    TEXT    NOT NULL,
	after_sha     TEXT    NOT NULL DEFAULT '',
	files_changed INTEGER NOT NULL DEFAULT 0,
	insertions    INTEGER NOT NULL DEFAULT 0,
	deletions     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS sessions_repo ON sessions(repo, id);

CREATE TABLE IF NOT EXISTS files (
	session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	path       TEXT    NOT NULL,
	status     TEXT    NOT NULL,
	insertions INTEGER NOT NULL,
	deletions  INTEGER NOT NULL,
	PRIMARY KEY (session_id, path)
);

CREATE TABLE IF NOT EXISTS events (
	session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	seq        INTEGER NOT NULL,
	at         INTEGER NOT NULL,          -- unix ms
	path       TEXT    NOT NULL,
	kind       TEXT    NOT NULL,
	insertions INTEGER NOT NULL,
	deletions  INTEGER NOT NULL,
	blob       TEXT    NOT NULL DEFAULT '',
	PRIMARY KEY (session_id, seq)
);
`

// DefaultPath returns where the database lives: $TRACELET_DB if set,
// otherwise $XDG_DATA_HOME/tracelet/tracelet.db (~/.local/share by default).
func DefaultPath() (string, error) {
	if p := os.Getenv("TRACELET_DB"); p != "" {
		return p, nil
	}
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "tracelet", "tracelet.db"), nil
}

// Open opens (and if needed creates) the database at path.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Start inserts a new, unfinished session and sets its ID.
func (s *Store) Start(sess *Session) error {
	cmd, err := json.Marshal(sess.Command)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(
		`INSERT INTO sessions (repo, cwd, command, label, started_at, before_sha) VALUES (?, ?, ?, ?, ?, ?)`,
		sess.Repo, sess.Cwd, string(cmd), sess.Label, sess.StartedAt.UnixMilli(), sess.BeforeSHA,
	)
	if err != nil {
		return err
	}
	sess.ID, err = res.LastInsertId()
	return err
}

// Finish records the outcome of a session, the files it changed and its
// file-change timeline (events may be nil if watching was disabled).
func (s *Store) Finish(sess *Session, files []File, events []Event) error {
	if sess.EndedAt == nil || sess.ExitCode == nil {
		return errors.New("finish: EndedAt and ExitCode must be set")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	sess.FilesChanged, sess.Insertions, sess.Deletions = len(files), 0, 0
	for _, f := range files {
		if f.Insertions > 0 {
			sess.Insertions += f.Insertions
		}
		if f.Deletions > 0 {
			sess.Deletions += f.Deletions
		}
		if _, err := tx.Exec(
			`INSERT OR REPLACE INTO files (session_id, path, status, insertions, deletions) VALUES (?, ?, ?, ?, ?)`,
			sess.ID, f.Path, f.Status, f.Insertions, f.Deletions,
		); err != nil {
			return err
		}
	}
	for i, e := range events {
		if _, err := tx.Exec(
			`INSERT OR REPLACE INTO events (session_id, seq, at, path, kind, insertions, deletions, blob)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			sess.ID, i+1, e.At.UnixMilli(), e.Path, e.Kind, e.Insertions, e.Deletions, e.Blob,
		); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(
		`UPDATE sessions SET ended_at = ?, exit_code = ?, after_sha = ?,
		        files_changed = ?, insertions = ?, deletions = ?
		 WHERE id = ?`,
		sess.EndedAt.UnixMilli(), *sess.ExitCode, sess.AfterSHA,
		sess.FilesChanged, sess.Insertions, sess.Deletions, sess.ID,
	); err != nil {
		return err
	}
	return tx.Commit()
}

const selectSession = `SELECT id, repo, cwd, command, label, started_at, ended_at, exit_code,
	before_sha, after_sha, files_changed, insertions, deletions FROM sessions`

// Get returns one session by ID.
func (s *Store) Get(id int64) (*Session, error) {
	sess, err := scanSession(s.db.QueryRow(selectSession+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return sess, err
}

// Latest returns the most recent session in repo.
func (s *Store) Latest(repo string) (*Session, error) {
	sess, err := scanSession(s.db.QueryRow(selectSession+` WHERE repo = ? ORDER BY id DESC LIMIT 1`, repo))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return sess, err
}

// List returns the newest sessions first. An empty repo lists all repos.
func (s *Store) List(repo string, limit int) ([]*Session, error) {
	q, args := selectSession, []any{}
	if repo != "" {
		q += ` WHERE repo = ?`
		args = append(args, repo)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// Files returns the files changed in a session, sorted by path.
func (s *Store) Files(sessionID int64) ([]File, error) {
	rows, err := s.db.Query(
		`SELECT path, status, insertions, deletions FROM files WHERE session_id = ? ORDER BY path`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []File
	for rows.Next() {
		var f File
		if err := rows.Scan(&f.Path, &f.Status, &f.Insertions, &f.Deletions); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Events returns a session's file-change timeline in order.
func (s *Store) Events(sessionID int64) ([]Event, error) {
	rows, err := s.db.Query(
		`SELECT seq, at, path, kind, insertions, deletions, blob FROM events WHERE session_id = ? ORDER BY seq`,
		sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var atMs int64
		if err := rows.Scan(&e.Seq, &atMs, &e.Path, &e.Kind, &e.Insertions, &e.Deletions, &e.Blob); err != nil {
			return nil, err
		}
		e.At = time.UnixMilli(atMs)
		out = append(out, e)
	}
	return out, rows.Err()
}

type scanner interface{ Scan(dest ...any) error }

func scanSession(row scanner) (*Session, error) {
	var (
		sess      Session
		cmd       string
		startedMs int64
		endedMs   sql.NullInt64
		exitCode  sql.NullInt64
	)
	if err := row.Scan(&sess.ID, &sess.Repo, &sess.Cwd, &cmd, &sess.Label, &startedMs, &endedMs, &exitCode,
		&sess.BeforeSHA, &sess.AfterSHA, &sess.FilesChanged, &sess.Insertions, &sess.Deletions); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(cmd), &sess.Command); err != nil {
		return nil, fmt.Errorf("session %d: bad command: %w", sess.ID, err)
	}
	sess.StartedAt = time.UnixMilli(startedMs)
	if endedMs.Valid {
		t := time.UnixMilli(endedMs.Int64)
		sess.EndedAt = &t
	}
	if exitCode.Valid {
		c := int(exitCode.Int64)
		sess.ExitCode = &c
	}
	return &sess, nil
}
