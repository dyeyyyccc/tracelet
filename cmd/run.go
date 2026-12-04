package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/snapshot"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

func newRunCmd() *cobra.Command {
	var label string
	c := &cobra.Command{
		Use:   "run [flags] -- <command> [args...]",
		Short: "Run a command (usually a coding agent) and record what it changed",
		Example: `  tracelet run -- claude
  tracelet run -l "fix login bug" -- aider --model sonnet`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSession(label, args)
		},
	}
	// Everything after the first positional argument belongs to the wrapped
	// command, so `tracelet run aider --yes` doesn't treat --yes as ours.
	c.Flags().SetInterspersed(false)
	c.Flags().StringVarP(&label, "label", "l", "", "short description of the task")
	return c
}

func runSession(label string, argv []string) error {
	repo, err := currentRepo()
	if err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()

	before, err := snapshot.Take(repo, "tracelet: before session")
	if err != nil {
		return fmt.Errorf("snapshot before: %w", err)
	}
	sess := &store.Session{
		Repo: repo, Cwd: cwd, Command: argv, Label: label,
		StartedAt: time.Now(), BeforeSHA: before,
	}
	if err := st.Start(sess); err != nil {
		return err
	}
	if err := snapshot.Pin(repo, fmt.Sprintf("refs/tracelet/%d/before", sess.ID), before); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "tracelet: recording session #%d\n", sess.ID)

	code := runChild(argv)

	end := time.Now()
	sess.EndedAt, sess.ExitCode = &end, &code
	after, err := snapshot.Take(repo, fmt.Sprintf("tracelet: after session %d", sess.ID))
	if err != nil {
		return fmt.Errorf("snapshot after: %w", err)
	}
	sess.AfterSHA = after
	if err := snapshot.Pin(repo, fmt.Sprintf("refs/tracelet/%d/after", sess.ID), after); err != nil {
		return err
	}
	changes, err := snapshot.Changes(repo, before, after)
	if err != nil {
		return err
	}
	files := make([]store.File, len(changes))
	for i, c := range changes {
		files[i] = store.File{Path: c.Path, Status: c.Status, Insertions: c.Insertions, Deletions: c.Deletions}
	}
	if err := st.Finish(sess, files); err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "tracelet: session #%d · %s · %s · exit %d   (tracelet show %d)\n",
		sess.ID, formatDuration(sess.Duration()), changeSummary(sess), code, sess.ID)
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// runChild runs argv attached to the terminal and returns its exit code.
func runChild(argv []string) int {
	child := exec.Command(argv[0], argv[1:]...)
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr

	// Ctrl+C reaches the child directly (same foreground process group), so
	// tracelet just survives it to take the "after" snapshot. SIGTERM aimed
	// at tracelet is forwarded so the agent can shut down cleanly.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)

	if err := child.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "tracelet: %v\n", err)
		return 127
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case sig := <-sigs:
				if sig == syscall.SIGTERM {
					_ = child.Process.Signal(sig)
				}
			case <-done:
				return
			}
		}
	}()

	err := child.Wait()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exitErr):
		if code := exitErr.ExitCode(); code >= 0 {
			return code
		}
		// Killed by a signal: report 128+N like a shell does (143 for SIGTERM).
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return 128
	default:
		fmt.Fprintf(os.Stderr, "tracelet: %v\n", err)
		return 1
	}
}
