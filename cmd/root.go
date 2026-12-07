// Package cmd implements the tracelet command-line interface.
package cmd

import (
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/snapshot"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

// Version is set at build time with -ldflags "-X github.com/dyeyyyccc/tracelet/cmd.Version=v0.1.0",
// as release builds and `make build` do. Other builds fall back to the
// version Go recorded: the module version for `go install ...@v0.1.0`, or
// one derived from git for a build in a clone.
var Version = "dev"

func init() {
	if Version != "dev" {
		return
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		Version = moduleVersion(info, Version)
	}
}

// moduleVersion is the main module's version from build info, or fallback
// when Go recorded none (e.g. `go run`, or a build outside a git checkout).
func moduleVersion(info *debug.BuildInfo, fallback string) string {
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	return fallback
}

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
	root.AddCommand(newRunCmd(), newWatchCmd(), newLsCmd(), newShowCmd(), newExportCmd(), newDiffCmd(), newPrCmd(), newRescanCmd(), newRulesCmd(), newHookCmd(), newTuiCmd(), newViewCmd())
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
