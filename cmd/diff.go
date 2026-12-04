package cmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/snapshot"
)

func newDiffCmd() *cobra.Command {
	var step int
	c := &cobra.Command{
		Use:   "diff [session-id] [-- paths...]",
		Short: "Show what a session changed, or one step of it (default: latest)",
		Example: `  tracelet diff
  tracelet diff 12
  tracelet diff 12 -- internal/auth
  tracelet diff 12 --step 3      # just the change recorded at step 3`,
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

			if step > 0 {
				if len(paths) > 0 {
					return errors.New("--step already names one file; drop the paths")
				}
				r, err := report.Load(st, s)
				if err != nil {
					return err
				}
				out, err := r.StepDiff(step)
				if err != nil {
					return err
				}
				fmt.Print(colorDiff(out))
				return nil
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
	c.Flags().IntVar(&step, "step", 0, "show only the file change at this timeline step (see `tracelet show`)")
	return c
}
