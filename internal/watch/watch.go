// Package watch records a timeline of file changes in a git work tree while
// an agent runs.
//
// Raw filesystem events are noisy: editors and agents write through temp files,
// truncate then write, or touch a file many times in a burst. The recorder
// waits until a path has been quiet for Options.Settle, then compares its
// content with the last version it saw (stored as a git blob). Only real
// content changes become events, each with its own +/- line counts.
//
// .git and gitignored paths are skipped; ignored directories such as
// node_modules are never watched at all.
package watch

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
)

// Kind is what happened to a file.
type Kind string

const (
	Created  Kind = "created"
	Modified Kind = "modified"
	Deleted  Kind = "deleted"
)

// Event is one settled change to one file.
type Event struct {
	At         time.Time
	Path       string // repo-relative, forward slashes
	Kind       Kind
	Insertions int    // -1 for binary files
	Deletions  int    // -1 for binary files
	Blob       string // git blob of the content after the change; "" when deleted
}

// Options tunes the recorder.
type Options struct {
	// Settle is how long a path must be quiet before its change is recorded.
	// Default 300ms.
	Settle time.Duration
	// OnEvent, if set, is called with each change as it is recorded, from
	// the recorder's goroutine. It must not block.
	OnEvent func(Event)
}

// Recorder watches a work tree. All mutable state is owned by the loop
// goroutine; Start and Stop are the only methods callers use.
type Recorder struct {
	root      string
	settle    time.Duration
	onEvent   func(Event)
	w         *fsnotify.Watcher
	emptyBlob string

	known       map[string]string    // path -> blob of last seen content
	ignoredDirs map[string]bool      // repo-relative dirs known to be gitignored
	started     bool                 // initial walk done; new dirs need a git check
	pending     map[string]time.Time // path -> time of its latest raw event
	events      []Event
	warnings    []string

	stop chan struct{}
	done chan struct{}
}

// Start begins watching root. baseline is the commit (the "before" snapshot)
// describing the files that already exist, so the first edit to an existing
// file is reported as modified with correct line counts.
func Start(root, baseline string, opts Options) (*Recorder, error) {
	if opts.Settle <= 0 {
		opts.Settle = 300 * time.Millisecond
	}
	r := &Recorder{
		root:        root,
		settle:      opts.Settle,
		onEvent:     opts.OnEvent,
		known:       map[string]string{},
		ignoredDirs: map[string]bool{},
		pending:     map[string]time.Time{},
		stop:        make(chan struct{}),
		done:        make(chan struct{}),
	}

	var err error
	if r.emptyBlob, err = gitx.Run(root, nil, strings.NewReader(""), "hash-object", "-w", "--stdin"); err != nil {
		return nil, err
	}
	r.emptyBlob = strings.TrimSpace(r.emptyBlob)
	if err := r.loadBaseline(baseline); err != nil {
		return nil, err
	}
	if err := r.loadIgnoredDirs(); err != nil {
		return nil, err
	}

	if r.w, err = fsnotify.NewWatcher(); err != nil {
		return nil, err
	}
	if err := r.addTree(root, false); err != nil {
		r.w.Close()
		return nil, fmt.Errorf("watch %s: %w", root, err)
	}
	r.started = true
	go r.loop()
	return r, nil
}

// Stop waits for in-flight changes to settle, stops watching and returns the
// recorded events in order, plus any warnings (e.g. dropped events).
func (r *Recorder) Stop() ([]Event, []string) {
	close(r.stop)
	<-r.done
	r.w.Close()
	return r.events, r.warnings
}

func (r *Recorder) loop() {
	defer close(r.done)
	tick := time.NewTicker(max(r.settle/3, 10*time.Millisecond))
	defer tick.Stop()

	events, errs := r.w.Events, r.w.Errors
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			r.handle(ev)
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			r.warn(err)
		case <-tick.C:
			r.flush(false)
		case <-r.stop:
			// Give events already in flight one settle period to arrive.
			deadline := time.After(r.settle)
		drain:
			for {
				select {
				case ev, ok := <-events:
					if !ok {
						break drain
					}
					r.handle(ev)
				case <-deadline:
					break drain
				}
			}
			r.flush(true)
			return
		}
	}
}

func (r *Recorder) handle(ev fsnotify.Event) {
	rel, ok := r.rel(ev.Name)
	if !ok {
		return
	}
	if ev.Has(fsnotify.Create) {
		if info, err := os.Lstat(ev.Name); err == nil && info.IsDir() {
			// A new (or renamed-in) directory: watch it, and queue the files
			// already inside, since they may have been written before the
			// watch was in place.
			if err := r.addTree(ev.Name, true); err != nil {
				r.warn(err)
			}
			return
		}
	}
	r.pending[rel] = time.Now()
}

// flush records every pending path that has been quiet for the settle
// period, or all of them when force is set.
func (r *Recorder) flush(force bool) {
	now := time.Now()
	var ready []string
	for path, last := range r.pending {
		if force || now.Sub(last) >= r.settle {
			ready = append(ready, path)
		}
	}
	if len(ready) == 0 {
		return
	}
	sort.Slice(ready, func(i, j int) bool {
		if !r.pending[ready[i]].Equal(r.pending[ready[j]]) {
			return r.pending[ready[i]].Before(r.pending[ready[j]])
		}
		return ready[i] < ready[j]
	})

	type change struct {
		path string
		at   time.Time
		gone bool
	}
	var changes []change
	var newFiles []string // files not in the baseline, which may be gitignored
	for _, path := range ready {
		at := r.pending[path]
		delete(r.pending, path)

		info, err := os.Lstat(filepath.Join(r.root, filepath.FromSlash(path)))
		switch {
		case err == nil && info.Mode().IsRegular():
			changes = append(changes, change{path: path, at: at})
			if _, ok := r.known[path]; !ok {
				newFiles = append(newFiles, path)
			}
		case err == nil:
			// Directories and symlinks: nothing to record directly.
		case errors.Is(err, fs.ErrNotExist):
			// The path is gone. It was either a file, or a directory that was
			// deleted or renamed away, taking every file under it.
			for _, p := range r.knownUnder(path) {
				changes = append(changes, change{path: p, at: at, gone: true})
			}
		default:
			r.warn(err)
		}
	}

	ignored, err := r.ignored(newFiles)
	if err != nil {
		r.warn(err)
	}
	var toHash []string
	for _, c := range changes {
		if !c.gone && !ignored[c.path] {
			toHash = append(toHash, c.path)
		}
	}
	blobs, err := r.hash(toHash)
	if err != nil {
		r.warn(err)
		return
	}

	for _, c := range changes {
		old, existed := r.known[c.path]
		ev := Event{At: c.at, Path: c.path}
		var from, to string
		switch {
		case c.gone:
			ev.Kind, from, to = Deleted, old, r.emptyBlob
			delete(r.known, c.path)
		case ignored[c.path]:
			continue
		default:
			blob, ok := blobs[c.path]
			if !ok || blob == old {
				continue // vanished while hashing, or content unchanged (e.g. touch)
			}
			ev.Kind, ev.Blob, from, to = Modified, blob, old, blob
			if !existed {
				ev.Kind, from = Created, r.emptyBlob
			}
			r.known[c.path] = blob
		}
		ev.Insertions, ev.Deletions = r.numstat(from, to)
		r.events = append(r.events, ev)
		if r.onEvent != nil {
			r.onEvent(ev)
		}
	}
}

// addTree watches dir and every non-ignored directory below it. With
// queueFiles, files found along the way are queued as pending changes.
func (r *Recorder) addTree(dir string, queueFiles bool) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // removed while we walked
			}
			return err
		}
		rel, ok := r.rel(path)
		if !ok && path != r.root {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != r.root && r.isIgnoredDir(rel) {
				return filepath.SkipDir
			}
			return r.w.Add(path)
		}
		if queueFiles {
			r.pending[rel] = time.Now()
		}
		return nil
	})
}

// rel converts an absolute path to a repo-relative slash path. It returns
// false for the root itself and for anything inside .git.
func (r *Recorder) rel(abs string) (string, bool) {
	rel, err := filepath.Rel(r.root, abs)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if rel == ".git" || strings.HasPrefix(rel, ".git/") {
		return "", false
	}
	return rel, true
}

// isIgnoredDir reports whether dir (or one of its parents) is gitignored.
// At startup, loadIgnoredDirs already listed every ignored directory, so the
// map is enough. Directories created later are checked with git and cached.
func (r *Recorder) isIgnoredDir(dir string) bool {
	for p := dir; p != "." && p != ""; p = parent(p) {
		if r.ignoredDirs[p] {
			return true
		}
	}
	if !r.started {
		return false
	}
	// Trailing slash so directory-only patterns like "build/" match.
	_, err := gitx.Run(r.root, nil, nil, "check-ignore", "-q", "--", dir+"/")
	if err == nil {
		r.ignoredDirs[dir] = true
		return true
	}
	return false
}

// ignored returns which of paths are gitignored, using one git call.
func (r *Recorder) ignored(paths []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(paths) == 0 {
		return out, nil
	}
	stdin := strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	res, err := gitx.Run(r.root, nil, stdin, "check-ignore", "-z", "--stdin")
	var gerr *gitx.Error
	if errors.As(err, &gerr) && gerr.ExitCode == 1 {
		return out, nil // exit 1: none of the paths are ignored
	}
	if err != nil {
		return out, err
	}
	for _, p := range strings.Split(strings.TrimSuffix(res, "\x00"), "\x00") {
		out[p] = true
	}
	return out, nil
}

// hash stores each file's current content as a git blob and returns the SHAs.
// Files that disappear before they can be read are left out.
func (r *Recorder) hash(paths []string) (map[string]string, error) {
	out := map[string]string{}
	if len(paths) == 0 {
		return out, nil
	}
	res, err := gitx.Run(r.root, nil, strings.NewReader(strings.Join(paths, "\n")+"\n"),
		"hash-object", "-w", "--stdin-paths")
	if err != nil {
		// A file vanished mid-batch; fall back to one call per file.
		for _, p := range paths {
			if sha, err := gitx.Run(r.root, nil, nil, "hash-object", "-w", "--", p); err == nil {
				out[p] = strings.TrimSpace(sha)
			}
		}
		return out, nil
	}
	shas := strings.Fields(res)
	if len(shas) != len(paths) {
		return nil, fmt.Errorf("hash-object returned %d hashes for %d files", len(shas), len(paths))
	}
	for i, p := range paths {
		out[p] = shas[i]
	}
	return out, nil
}

// numstat counts lines added and removed between two blobs (-1 if binary).
func (r *Recorder) numstat(from, to string) (int, int) {
	res, err := gitx.Run(r.root, nil, nil, "diff", "--numstat", from, to)
	if err != nil {
		r.warn(err)
		return 0, 0
	}
	fields := strings.Fields(res)
	if len(fields) < 2 {
		return 0, 0 // identical content
	}
	ins, err1 := strconv.Atoi(fields[0])
	del, err2 := strconv.Atoi(fields[1])
	if err1 != nil || err2 != nil {
		return -1, -1
	}
	return ins, del
}

func (r *Recorder) loadBaseline(commit string) error {
	res, err := gitx.Run(r.root, nil, nil, "ls-tree", "-r", "-z", commit)
	if err != nil {
		return err
	}
	// Each record: "<mode> <type> <sha>\t<path>"
	for _, rec := range strings.Split(strings.TrimSuffix(res, "\x00"), "\x00") {
		meta, path, ok := strings.Cut(rec, "\t")
		fields := strings.Fields(meta)
		if ok && len(fields) == 3 && fields[1] == "blob" {
			r.known[path] = fields[2]
		}
	}
	return nil
}

func (r *Recorder) loadIgnoredDirs() error {
	res, err := gitx.Run(r.root, nil, nil, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return err
	}
	for _, p := range strings.Split(res, "\x00") {
		if dir, ok := strings.CutSuffix(p, "/"); ok {
			r.ignoredDirs[dir] = true
		}
	}
	return nil
}

// knownUnder returns path itself if it is a known file, plus every known
// file below it if it was a directory, sorted.
func (r *Recorder) knownUnder(path string) []string {
	var out []string
	prefix := path + "/"
	for p := range r.known {
		if p == path || strings.HasPrefix(p, prefix) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func (r *Recorder) warn(err error) {
	msg := err.Error()
	if errors.Is(err, fsnotify.ErrEventOverflow) {
		msg = "too many changes at once; some steps may be missing from the timeline"
	}
	for _, w := range r.warnings {
		if w == msg {
			return
		}
	}
	r.warnings = append(r.warnings, msg)
}

func parent(p string) string {
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return "."
	}
	return p[:i]
}
