// Package web serves `tracelet view`: a local web UI over the session store.
// The UI is TypeScript in web/ at the repo root, built into dist/ and
// embedded in the binary, so the binary needs nothing else at run time.
package web

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

//go:embed all:dist
var dist embed.FS

// listLimit is how many sessions the list shows, as in the TUI.
const listLimit = 200

// Server answers the UI's API calls and serves its files.
type Server struct {
	st      *store.Store
	repo    string // the repo `view` was started in; "" outside one
	version string

	mu    sync.Mutex
	flags map[int64]flags // loop and rule counts of finished sessions
}

type flags struct{ loops, rules *int }

// New returns a server over st. repo is the repo the sessions list starts
// on; "" lists every repo.
func New(st *store.Store, repo, version string) *Server {
	return &Server{st: st, repo: repo, version: version, flags: map[int64]flags{}}
}

// Handler routes the API and the UI's files.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/info", s.info)
	mux.HandleFunc("GET /api/sessions", s.list)
	mux.HandleFunc("GET /api/sessions/{id}", s.detail)
	mux.HandleFunc("GET /api/sessions/{id}/diff", s.diff)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such endpoint")
	})

	files, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // dist is embedded at build time
	}
	mux.Handle("/", http.FileServerFS(files))
	return localOnly(mux)
}

// localOnly refuses requests whose Host is not a loopback name, so a web
// page elsewhere can't read sessions through DNS rebinding, and sets
// headers that keep the UI to its own files.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			http.Error(w, "tracelet view only answers on localhost", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func isLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) info(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]string{"repo": s.repo, "version": s.version})
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	repo := s.repo
	if r.URL.Query().Get("all") == "1" {
		repo = ""
	}
	sessions, err := s.st.List(repo, listLimit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := listJSON{Repo: repo, Sessions: make([]sessionJSON, len(sessions))}
	f := s.flagsFor(sessions)
	for i, sess := range sessions {
		out.Sessions[i] = toSession(sess)
		out.Sessions[i].Loops, out.Sessions[i].Rules = f[i].loops, f[i].rules
	}
	writeJSON(w, out)
}

// flagsFor counts the possible loops and broken rules of each session.
// Finished sessions are checked once and remembered; unfinished ones are
// checked on every call, which also fills in their changes so far.
func (s *Server) flagsFor(sessions []*store.Session) []flags {
	out := make([]flags, len(sessions))
	var todo []int
	s.mu.Lock()
	for i, sess := range sessions {
		if f, ok := s.flags[sess.ID]; ok {
			out[i] = f
		} else {
			todo = append(todo, i)
		}
	}
	s.mu.Unlock()

	// Each check reads from git, so run a few at once.
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, i := range todo {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer func() { <-sem; wg.Done() }()
			rep, err := report.Load(s.st, sessions[i])
			if err != nil {
				return
			}
			d := toDetail(rep, false)
			out[i] = flags{d.Session.Loops, d.Session.Rules}
			s.remember(sessions[i], out[i])
		}(i)
	}
	wg.Wait()
	return out
}

func (s *Server) remember(sess *store.Session, f flags) {
	if sess.EndedAt == nil {
		return
	}
	s.mu.Lock()
	s.flags[sess.ID] = f
	s.mu.Unlock()
}

func (s *Server) load(w http.ResponseWriter, r *http.Request) (*report.Report, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid session ID")
		return nil, false
	}
	sess, err := s.st.Get(id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "session #"+strconv.FormatInt(id, 10)+" not found")
		return nil, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return nil, false
	}
	rep, err := report.Load(s.st, sess)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return nil, false
	}
	return rep, true
}

func (s *Server) detail(w http.ResponseWriter, r *http.Request) {
	rep, ok := s.load(w, r)
	if !ok {
		return
	}
	d := toDetail(rep, r.URL.Query().Get("verbose") == "1")
	s.remember(rep.Session, flags{d.Session.Loops, d.Session.Rules})
	writeJSON(w, d)
}

// diff returns one step's diff (?step=N), the session's net change to one
// file (?path=P), or the whole session's diff. A diff that can't be made
// (snapshots pruned, session still running) is reported in the body, not
// as an HTTP error, so the UI can show why.
func (s *Server) diff(w http.ResponseWriter, r *http.Request) {
	rep, ok := s.load(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	var (
		out string
		err error
	)
	switch {
	case q.Has("step"):
		seq, perr := strconv.Atoi(q.Get("step"))
		if perr != nil {
			writeError(w, http.StatusBadRequest, "invalid step")
			return
		}
		out, err = rep.StepDiff(seq)
	case q.Has("path"):
		out, err = rep.FileDiff(q.Get("path"))
	default:
		out, err = rep.FullDiff()
	}
	res := diffJSON{Diff: out}
	if err != nil {
		res.Error = err.Error()
	}
	writeJSON(w, res)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
