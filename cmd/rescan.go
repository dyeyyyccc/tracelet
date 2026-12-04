package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func newRescanCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rescan [session-id]",
		Short: "Look for agent transcripts again for a session (default: latest)",
		Long: "Re-reads Claude Code transcripts for a session's time window and replaces what\n" +
			"was saved before. Useful for sessions recorded with an older tracelet, or when\n" +
			"a transcript was written after the session ended. Events reported through\n" +
			"$TRACELET_EVENTS are kept.",
		Args: cobra.MaximumNArgs(1),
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
			actions, warnings, err := collectTranscripts(st, s, "",
				func(agent string) bool { return agent != "claude-code" })
			for _, w := range warnings {
				fmt.Fprintf(os.Stderr, "tracelet: warning: %s\n", w)
			}
			if err != nil {
				return err
			}
			ts, err := st.Transcripts(s.ID)
			if err != nil {
				return err
			}
			fmt.Printf("Session #%d: %d %s, %d %s\n", s.ID,
				len(ts), plural(len(ts), "transcript", "transcripts"),
				len(actions), plural(len(actions), "action", "actions"))
			return nil
		},
	}
}
