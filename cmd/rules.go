package cmd

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/rules"
)

func newRulesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rules",
		Short: "Check and list this repo's rules (" + rules.File + ")",
		Long: "Repo rules flag changes an agent shouldn't make, such as lowering a test\n" +
			"threshold or editing fixtures. They live in " + rules.File + " at the repo root and\n" +
			"are checked by run, show and tui. This command validates the file and\n" +
			"lists its rules.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			repo, err := currentRepo()
			if err != nil {
				return err
			}
			cfg, err := rules.Load(repo, "")
			if err != nil {
				return err
			}
			if cfg == nil {
				fmt.Printf("No %s in %s. See the README's \"Repo rules\" section for the format.\n",
					rules.File, repo)
				return nil
			}
			fmt.Printf("%s: %d %s\n", filepath.Join(repo, rules.File), len(cfg.Rules),
				plural(len(cfg.Rules), "rule", "rules"))
			width := 0
			for _, r := range cfg.Rules {
				width = max(width, runeLen(r.Name))
			}
			for _, r := range cfg.Rules {
				when := "changed"
				if r.Lowered != "" {
					when = fmt.Sprintf("a number matching `%s` goes down", r.Lowered)
				}
				if r.UnlessRan != "" {
					when += fmt.Sprintf(", unless `%s` passes afterwards", r.UnlessRan)
				}
				pad := strings.Repeat(" ", width-runeLen(r.Name))
				fmt.Printf("  %s%s  %s %s\n", bold(r.Name), pad, strings.Join(r.Paths, ", "), dim("· "+when))
				if r.Message != "" {
					fmt.Printf("  %s  %s\n", strings.Repeat(" ", width), dim(r.Message))
				}
			}
			return nil
		},
	}
}
