package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/snapshot"
)

func newDiffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "diff [session-id] [-- paths...]",
		Short: "Show the full diff of what a session changed (default: latest)",
		Example: `  tracelet diff
  tracelet diff 12
  tracelet diff 12 -- internal/auth`,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Args after "--" are path filters; anything before is the session ID.
			idArgs, paths := args, []string(nil)
			if dash := cmd.ArgsLenAtDash(); dash >= 0 {
				idArgs, paths = args[:dash], args[dash:]
			}
			if len(idArgs) > 1 {
				return fmt.Errorf("expected at most one session ID, got %d (put paths after --)", len(idArgs))
			}

			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			s, err := resolveSession(st, idArgs)
			if err != nil {
				return err
			}
			if s.AfterSHA == "" {
				return fmt.Errorf("session #%d did not finish recording, so there is no diff", s.ID)
			}
			if !snapshot.Exists(s.Repo, s.BeforeSHA) || !snapshot.Exists(s.Repo, s.AfterSHA) {
				return fmt.Errorf("snapshots for session #%d are missing from %s", s.ID, s.Repo)
			}
			return snapshot.Diff(s.Repo, s.BeforeSHA, s.AfterSHA, paths, os.Stdout, os.Stderr)
		},
	}
}
