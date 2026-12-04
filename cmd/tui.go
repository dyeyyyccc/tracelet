package cmd

import (
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/tui"
)

func newTuiCmd() *cobra.Command {
	var all bool
	c := &cobra.Command{
		Use:   "tui [session-id]",
		Short: "Browse sessions interactively",
		Long: "Browse recorded sessions, walk a session's timeline, and open the diff of\n" +
			"any step. The session list refreshes while it is open, so sessions recorded\n" +
			"in another terminal appear on their own.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !isatty.IsTerminal(os.Stdout.Fd()) || !isatty.IsTerminal(os.Stdin.Fd()) {
				return errors.New("tui needs an interactive terminal; use `tracelet show` instead")
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()

			repo := ""
			if !all {
				if repo, err = currentRepo(); err != nil {
					return fmt.Errorf("%w; use --all to browse every repo", err)
				}
			}
			var openID int64
			if len(args) == 1 {
				if openID, err = strconv.ParseInt(args[0], 10, 64); err != nil {
					return fmt.Errorf("invalid session ID %q", args[0])
				}
				if _, err := st.Get(openID); errors.Is(err, store.ErrNotFound) {
					return fmt.Errorf("session #%d not found", openID)
				}
			}
			return tui.Run(st, repo, openID)
		},
	}
	c.Flags().BoolVarP(&all, "all", "a", false, "browse sessions from every repo")
	return c
}
