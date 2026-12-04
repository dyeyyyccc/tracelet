// Package gitx runs git commands.
package gitx

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Error is a failed git command.
type Error struct {
	Args     []string
	ExitCode int
	Stderr   string
}

func (e *Error) Error() string {
	msg := e.Stderr
	if msg == "" {
		msg = fmt.Sprintf("exit status %d", e.ExitCode)
	}
	return fmt.Sprintf("git %s: %s", e.Args[0], msg)
}

// Run runs git in dir with extra env vars and optional stdin, returning stdout.
func Run(dir string, env []string, stdin io.Reader, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		gerr := &Error{Args: args, ExitCode: -1, Stderr: strings.TrimSpace(stderr.String())}
		if exitErr, ok := err.(*exec.ExitError); ok {
			gerr.ExitCode = exitErr.ExitCode()
		} else if gerr.Stderr == "" {
			gerr.Stderr = err.Error()
		}
		return "", gerr
	}
	return stdout.String(), nil
}
