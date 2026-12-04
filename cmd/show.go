package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

func newShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show [session-id]",
		Short: "Show a session's details and the files it changed (default: latest)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			s, err := resolveSession(st, args)
			if err != nil {
				return err
			}
			files, err := st.Files(s.ID)
			if err != nil {
				return err
			}

			title := fmt.Sprintf("Session #%d", s.ID)
			if s.Label != "" {
				title += "  " + s.Label
			}
			fmt.Println(bold(title))
			fmt.Printf("  command   %s\n", strings.Join(s.Command, " "))
			fmt.Printf("  repo      %s\n", s.Repo)
			fmt.Printf("  started   %s (%s)\n", s.StartedAt.Format("2006-01-02 15:04:05"), timeAgo(s.StartedAt))
			fmt.Printf("  duration  %s\n", formatDuration(s.Duration()))
			fmt.Printf("  exit      %s\n", exitLabel(s, true))
			fmt.Printf("  changes   %s\n", changeSummary(s))

			if len(files) == 0 {
				return nil
			}
			fmt.Println()
			width := 0
			for _, f := range files {
				width = max(width, len(f.Path))
			}
			for _, f := range files {
				stat := "binary"
				if f.Insertions >= 0 {
					stat = green(fmt.Sprintf("+%d", f.Insertions)) + " " + red(fmt.Sprintf("-%d", f.Deletions))
				}
				fmt.Printf("  %s  %-*s  %s\n", statusLabel(f.Status), width, f.Path, stat)
			}
			if s.EndedAt != nil {
				fmt.Fprintf(os.Stderr, "\nFull diff: tracelet diff %d\n", s.ID)
			}
			return nil
		},
	}
}
