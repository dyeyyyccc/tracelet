// Package store persists recorded sessions in a local SQLite database.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	// Branch is the git branch checked out when the session started; ""
	// for a detached HEAD or a session recorded before tracelet kept it.
	Branch string

	FilesChanged int
	Insertions   int
	Deletions    int

	// CostUSD is the total cost reported by the session's transcripts, or
	// nil if none reported one.
	CostUSD *float64

	// SeenAt is the recorder's latest heartbeat, nil if it never sent one.
	SeenAt *time.Time
}

// heartbeatEvery is how often a recording session reports that it is
// alive; staleAfter is when a silent one is presumed gone (e.g. killed).
const (
	heartbeatEvery = 2 * time.Second
	staleAfter     = 10 * time.Second
)

// HeartbeatEvery is how often `tracelet run` should call Heartbeat.
const HeartbeatEvery = heartbeatEvery

// Running reports whether the session is still being recorded: not
// finished, and its recorder was heard from recently.
func (s *Session) Running() bool {
	return s.EndedAt == nil && s.SeenAt != nil && time.Since(*s.SeenAt) < staleAfter
}

// Duration is how long the session ran: so far, if it is still running,
// or 0 if it never finished.
func (s *Session) Duration() time.Duration {
	switch {
	case s.EndedAt != nil:
		return s.EndedAt.Sub(s.StartedAt)
	case s.Running():
		return time.Since(s.StartedAt)
	}
	return 0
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

// Transcript is one agent transcript matched to a session.
type Transcript struct {
	Agent      string
	File       string
	Models     []string
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
	CostUSD    *float64
}

// Action is one prompt, command or tool call from a transcript.
type Action struct {
	Seq              int
	Agent            string
	At               time.Time
	Kind             string // prompt, reply, thought, command, edit, read, search, tool
	Tool             string
	Summary          string
	Path             string
	Failed           bool
	ExitCode         *int
	Duration         time.Duration
	Output           string
	Subagent         string
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	CostUSD          *float64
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

-- Heartbeats from sessions being recorded, so viewers can tell a running
-- session from one whose recorder died.
CREATE TABLE IF NOT EXISTS live (
	session_id INTEGER PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
	seen_at    INTEGER NOT NULL           -- unix ms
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

CREATE TABLE IF NOT EXISTS transcripts (
	session_id         INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	agent              TEXT    NOT NULL,
	file               TEXT    NOT NULL,
	models             TEXT    NOT NULL DEFAULT '',  -- comma-separated
	input_tokens       INTEGER NOT NULL DEFAULT 0,
	output_tokens      INTEGER NOT NULL DEFAULT 0,
	cache_read_tokens  INTEGER NOT NULL DEFAULT 0,
	cache_write_tokens INTEGER NOT NULL DEFAULT 0,
	cost_usd           REAL,                         -- NULL when unknown
	PRIMARY KEY (session_id, file)
);

CREATE TABLE IF NOT EXISTS actions (
	session_id         INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	seq                INTEGER NOT NULL,
	agent              TEXT    NOT NULL,
	at                 INTEGER NOT NULL,                    -- unix ms
	kind               TEXT    NOT NULL,
	tool               TEXT    NOT NULL DEFAULT '',
	summary            TEXT    NOT NULL DEFAULT '',
	path               TEXT    NOT NULL DEFAULT '',
	failed             INTEGER NOT NULL DEFAULT 0,
	exit_code          INTEGER,
	duration_ms        INTEGER NOT NULL DEFAULT 0,
	output             TEXT    NOT NULL DEFAULT '',
	subagent           TEXT    NOT NULL DEFAULT '',
	input_tokens       INTEGER NOT NULL DEFAULT 0,
	output_tokens      INTEGER NOT NULL DEFAULT 0,
	cache_read_tokens  INTEGER NOT NULL DEFAULT 0,
	cache_write_tokens INTEGER NOT NULL DEFAULT 0,
	cost_usd           REAL,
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
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	return &Store{db: db}, nil
}

// migrate adds columns introduced after the initial schema to existing DBs.
func migrate(db *sql.DB) error {
	add := []struct {
		table string
		col   string
		ddl   string
	}{
		{"sessions", "branch", `ALTER TABLE sessions ADD COLUMN branch TEXT NOT NULL DEFAULT ''`},
		{"actions", "output", `ALTER TABLE actions ADD COLUMN output TEXT NOT NULL DEFAULT ''`},
		{"actions", "subagent", `ALTER TABLE actions ADD COLUMN subagent TEXT NOT NULL DEFAULT ''`},
		{"actions", "input_tokens", `ALTER TABLE actions ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT 0`},
		{"actions", "output_tokens", `ALTER TABLE actions ADD COLUMN output_tokens INTEGER NOT NULL DEFAULT 0`},
		{"actions", "cache_read_tokens", `ALTER TABLE actions ADD COLUMN cache_read_tokens INTEGER NOT NULL DEFAULT 0`},
		{"actions", "cache_write_tokens", `ALTER TABLE actions ADD COLUMN cache_write_tokens INTEGER NOT NULL DEFAULT 0`},
		{"actions", "cost_usd", `ALTER TABLE actions ADD COLUMN cost_usd REAL`},
	}
	cols := map[string]map[string]bool{}
	for _, m := range add {
		if cols[m.table] == nil {
			c, err := tableColumns(db, m.table)
			if err != nil {
				return err
			}
			cols[m.table] = c
		}
		if cols[m.table][m.col] {
			continue
		}
		if _, err := db.Exec(m.ddl); err != nil {
			return err
		}
	}
	return nil
}

func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var (
			cid        int
			name, typ  string
			notNull    int
			dflt       sql.NullString
			primaryKey int
		)
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &primaryKey); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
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
		`INSERT INTO sessions (repo, cwd, command, label, started_at, before_sha, branch) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		sess.Repo, sess.Cwd, string(cmd), sess.Label, sess.StartedAt.UnixMilli(), sess.BeforeSHA, sess.Branch,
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
	// The final timeline replaces the steps saved while the session ran.
	if _, err := tx.Exec(`DELETE FROM events WHERE session_id = ?`, sess.ID); err != nil {
		return err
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
	if _, err := tx.Exec(`DELETE FROM live WHERE session_id = ?`, sess.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// Heartbeat marks a session as still being recorded.
func (s *Store) Heartbeat(sessionID int64) error {
	_, err := s.db.Exec(`INSERT INTO live (session_id, seen_at) VALUES (?, ?)
		ON CONFLICT(session_id) DO UPDATE SET seen_at = excluded.seen_at`, sessionID, time.Now().UnixMilli())
	return err
}

// AddEvent saves one timeline step while the session runs, so viewers see
// it right away. Finish saves the full timeline again with the same numbers.
func (s *Store) AddEvent(sessionID int64, seq int, e Event) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO events (session_id, seq, at, path, kind, insertions, deletions, blob)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, seq, e.At.UnixMilli(), e.Path, e.Kind, e.Insertions, e.Deletions, e.Blob)
	return err
}

const selectSession = `SELECT id, repo, cwd, command, label, started_at, ended_at, exit_code,
	before_sha, after_sha, files_changed, insertions, deletions, branch,
	(SELECT SUM(cost_usd) FROM transcripts t WHERE t.session_id = sessions.id),
	(SELECT seen_at FROM live l WHERE l.session_id = sessions.id)
	FROM sessions`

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

// SaveTranscripts replaces a session's transcripts and actions. Actions are
// renumbered in the order given.
func (s *Store) SaveTranscripts(sessionID int64, ts []Transcript, actions []Action) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"transcripts", "actions"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE session_id = ?`, sessionID); err != nil {
			return err
		}
	}
	for _, t := range ts {
		var cost any
		if t.CostUSD != nil {
			cost = *t.CostUSD
		}
		if _, err := tx.Exec(
			`INSERT OR REPLACE INTO transcripts (session_id, agent, file, models, input_tokens, output_tokens,
			   cache_read_tokens, cache_write_tokens, cost_usd) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sessionID, t.Agent, t.File, strings.Join(t.Models, ","), t.Input, t.Output, t.CacheRead, t.CacheWrite, cost,
		); err != nil {
			return err
		}
	}
	for i, a := range actions {
		var code, cost any
		if a.ExitCode != nil {
			code = *a.ExitCode
		}
		if a.CostUSD != nil {
			cost = *a.CostUSD
		}
		if _, err := tx.Exec(
			`INSERT INTO actions (session_id, seq, agent, at, kind, tool, summary, path, failed, exit_code, duration_ms,
			   output, subagent, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sessionID, i+1, a.Agent, a.At.UnixMilli(), a.Kind, a.Tool, a.Summary, a.Path, a.Failed, code,
			a.Duration.Milliseconds(), a.Output, a.Subagent,
			a.InputTokens, a.OutputTokens, a.CacheReadTokens, a.CacheWriteTokens, cost,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Transcripts returns the transcripts matched to a session.
func (s *Store) Transcripts(sessionID int64) ([]Transcript, error) {
	rows, err := s.db.Query(`SELECT agent, file, models, input_tokens, output_tokens, cache_read_tokens,
		cache_write_tokens, cost_usd FROM transcripts WHERE session_id = ? ORDER BY agent, file`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Transcript
	for rows.Next() {
		var t Transcript
		var models string
		var cost sql.NullFloat64
		if err := rows.Scan(&t.Agent, &t.File, &models, &t.Input, &t.Output, &t.CacheRead, &t.CacheWrite, &cost); err != nil {
			return nil, err
		}
		if models != "" {
			t.Models = strings.Split(models, ",")
		}
		if cost.Valid {
			t.CostUSD = &cost.Float64
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Actions returns a session's actions in order.
func (s *Store) Actions(sessionID int64) ([]Action, error) {
	rows, err := s.db.Query(`SELECT seq, agent, at, kind, tool, summary, path, failed, exit_code, duration_ms,
		output, subagent, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd
		FROM actions WHERE session_id = ? ORDER BY seq`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Action
	for rows.Next() {
		var a Action
		var atMs, durMs int64
		var code sql.NullInt64
		var cost sql.NullFloat64
		if err := rows.Scan(&a.Seq, &a.Agent, &atMs, &a.Kind, &a.Tool, &a.Summary, &a.Path, &a.Failed, &code, &durMs,
			&a.Output, &a.Subagent, &a.InputTokens, &a.OutputTokens, &a.CacheReadTokens, &a.CacheWriteTokens, &cost); err != nil {
			return nil, err
		}
		a.At = time.UnixMilli(atMs)
		a.Duration = time.Duration(durMs) * time.Millisecond
		if code.Valid {
			c := int(code.Int64)
			a.ExitCode = &c
		}
		if cost.Valid {
			c := cost.Float64
			a.CostUSD = &c
		}
		out = append(out, a)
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
		cost      sql.NullFloat64
		seenMs    sql.NullInt64
	)
	if err := row.Scan(&sess.ID, &sess.Repo, &sess.Cwd, &cmd, &sess.Label, &startedMs, &endedMs, &exitCode,
		&sess.BeforeSHA, &sess.AfterSHA, &sess.FilesChanged, &sess.Insertions, &sess.Deletions, &sess.Branch, &cost, &seenMs); err != nil {
		return nil, err
	}
	if seenMs.Valid {
		t := time.UnixMilli(seenMs.Int64)
		sess.SeenAt = &t
	}
	if cost.Valid {
		sess.CostUSD = &cost.Float64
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
