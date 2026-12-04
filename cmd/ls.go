package cmd

import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

func newLsCmd() *cobra.Command {
	var all bool
	var limit int
	c := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List recorded sessions in this repo",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()

			repo := ""
			if !all {
				if repo, err = currentRepo(); err != nil {
					return fmt.Errorf("%w; use --all to list every repo", err)
				}
			}
			sessions, err := st.List(repo, limit)
			if err != nil {
				return err
			}
			if len(sessions) == 0 {
				fmt.Fprintln(os.Stderr, "No sessions yet. Record one with: tracelet run -- <agent>")
				return nil
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			header := "ID\tSTARTED\tDURATION\tEXIT\tCHANGES\tCOST\tCOMMAND"
			if all {
				header += "\tREPO"
			}
			fmt.Fprintln(w, header)
			for _, s := range sessions {
				task := strings.Join(s.Command, " ")
				if s.Label != "" {
					task = s.Label + "  (" + task + ")"
				}
				cost := "-"
				if s.CostUSD != nil {
					cost = formatCost(*s.CostUSD)
				}
				line := fmt.Sprintf("#%d\t%s\t%s\t%s\t%s\t%s\t%s",
					s.ID, timeAgo(s.StartedAt), formatDuration(s.Duration()),
					exitLabel(s, false), changeSummary(s), cost, truncate(task, 60))
				if all {
					line += "\t" + s.Repo
				}
				fmt.Fprintln(w, line)
			}
			return w.Flush()
		},
	}
	c.Flags().BoolVarP(&all, "all", "a", false, "list sessions from every repo")
	c.Flags().IntVarP(&limit, "limit", "n", 20, "maximum number of sessions to show")
	return c
}
