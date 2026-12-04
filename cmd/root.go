// Package cmd implements the tracelet command-line interface.
package cmd

import (
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/snapshot"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

// Version is set at build time with -ldflags "-X github.com/dyeyyyccc/tracelet/cmd.Version=v0.1.0".
var Version = "dev"

// ExitError carries the wrapped command's exit code back to main.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "tracelet",
		Short:         "See what your coding agent actually did to your codebase",
		Long:          "tracelet wraps a coding agent session, snapshots your repo before and after,\nand lets you inspect every file it changed.",
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newRunCmd(), newLsCmd(), newShowCmd(), newDiffCmd(), newRescanCmd(), newRulesCmd(), newHookCmd(), newTuiCmd(), newViewCmd())
	return root
}

// Execute runs the root command.
func Execute() error { return newRootCmd().Execute() }

func openStore() (*store.Store, error) {
	path, err := store.DefaultPath()
	if err != nil {
		return nil, err
	}
	return store.Open(path)
}

// currentRepo returns the git work tree containing the working directory.
func currentRepo() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	root, err := snapshot.RepoRoot(wd)
	if errors.Is(err, snapshot.ErrNotRepo) {
		return "", errors.New("not inside a git repository (run `git init` first)")
	}
	return root, err
}

// resolveSession loads the session named by args[0], or the latest session in
// the current repo when no ID is given.
func resolveSession(st *store.Store, args []string) (*store.Session, error) {
	if len(args) > 0 {
		id, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid session ID %q", args[0])
		}
		sess, err := st.Get(id)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("session #%d not found", id)
		}
		return sess, err
	}
	repo, err := currentRepo()
	if err != nil {
		return nil, err
	}
	sess, err := st.Latest(repo)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errors.New("no sessions recorded in this repo yet (try `tracelet run -- <agent>`)")
	}
	return sess, err
}
