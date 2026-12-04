// Command tracelet records what coding agents do to your codebase.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/dyeyyyccc/tracelet/cmd"
)

func main() {
	err := cmd.Execute()
	var exit *cmd.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		// The wrapped command failed; pass its exit code through.
		os.Exit(exit.Code)
	default:
		fmt.Fprintln(os.Stderr, "tracelet:", err)
		os.Exit(1)
	}
}
