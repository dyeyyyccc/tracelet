package cmd

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// CommandRef describes one command for the website's command reference
// (site/content/commands.json, kept up to date by TestReference).
type CommandRef struct {
	Path    string    `json:"path"`              // "tracelet hook install"
	Usage   string    `json:"usage"`             // "tracelet run [flags] -- <command> [args...]"
	Short   string    `json:"short"`             // one line
	Long    string    `json:"long,omitempty"`    // paragraphs, hard-wrapped as in --help
	Example string    `json:"example,omitempty"` // shell lines, as in --help
	Aliases []string  `json:"aliases,omitempty"`
	Flags   []FlagRef `json:"flags,omitempty"`
}

// FlagRef is one flag of a command.
type FlagRef struct {
	Name      string `json:"name"`
	Shorthand string `json:"shorthand,omitempty"`
	Type      string `json:"type"`
	Default   string `json:"default,omitempty"`
	Usage     string `json:"usage"`
}

// Reference lists every command tracelet has, parents before their
// subcommands, in the order `tracelet --help` shows them.
func Reference() []CommandRef {
	var out []CommandRef
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Hidden || c.Name() == "help" || c.Name() == "completion" {
			return
		}
		if c.HasParent() { // the root is the introduction, not a reference entry
			out = append(out, commandRef(c))
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(newRootCmd())
	return out
}

func commandRef(c *cobra.Command) CommandRef {
	r := CommandRef{
		Path:    c.CommandPath(),
		Usage:   c.UseLine(),
		Short:   c.Short,
		Long:    c.Long,
		Example: dedent(c.Example),
		Aliases: c.Aliases,
	}
	c.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" {
			return
		}
		def := f.DefValue
		switch def { // zero values say nothing
		case "false", "0", "[]":
			def = ""
		}
		r.Flags = append(r.Flags, FlagRef{Name: f.Name, Shorthand: f.Shorthand, Type: f.Value.Type(), Default: def, Usage: f.Usage})
	})
	return r
}

// dedent removes the two-space indent cobra examples are written with.
func dedent(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimPrefix(l, "  ")
	}
	return strings.Join(lines, "\n")
}
