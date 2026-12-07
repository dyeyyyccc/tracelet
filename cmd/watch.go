package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/format"
	"github.com/dyeyyyccc/tracelet/internal/otlp"
	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/watch"
)

func newWatchCmd() *cobra.Command {
	var label string
	var alerts string
	otlpFlags := &otlpFlagSet{}
	c := &cobra.Command{
		Use:   "watch [flags]",
		Short: "Watch this repo and record changes until Ctrl+C (for GUI/IDE agents)",
		Long: "Records a session in this repository without wrapping a command — useful for\n" +
			"Claude Desktop, Cursor, Windsurf, or any agent you don't start from the CLI.\n\n" +
			"Takes a before snapshot, watches file changes live, reads matching Claude Code\n" +
			"transcripts, and reports broken rules and possible loops while running. Press\n" +
			"Ctrl+C (or send SIGTERM) to finish the session and print its summary.",
		Example: `  tracelet watch
  tracelet watch -l "claude desktop refactor"
  tracelet watch --alerts stderr
  tracelet watch --otlp`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			settings, err := otlpSettings(cmd, otlpFlags, false)
			if err != nil {
				return err
			}
			return watchSession(cmd.Context(), label, alerts, settings, nil, nil)
		},
	}
	c.Flags().StringVarP(&label, "label", "l", "", "short description of the task")
	c.Flags().StringVar(&alerts, "alerts", "auto", alertsHelp)
	otlpFlags.add(c, false)
	return c
}

func watchSession(ctx context.Context, label, alerts string, export otlp.Settings,
	onStart func(*store.Session), onEvent func(*store.Session, watch.Event)) error {

	if ctx == nil {
		ctx = context.Background()
	}
	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	return recordSession(sessionConfig{
		label:      label,
		watchFiles: true,
		alerts:     alerts,
		otlp:       export,
		command:    []string{"watch"},
		onStart: func(sess *store.Session) {
			fmt.Fprintf(os.Stderr, "tracelet: watching session #%d (%s) — press Ctrl+C to finish\n",
				sess.ID, filepath.Base(sess.Repo))
			fmt.Fprintf(os.Stderr, "tracelet: live view: tracelet tui %d\n", sess.ID)
			if onStart != nil {
				onStart(sess)
			}
		},
		onEvent: func(sess *store.Session, e watch.Event) {
			d := e.At.Sub(sess.StartedAt)
			total := max(d, time.Since(sess.StartedAt))
			fmt.Fprintf(os.Stderr, "  %s  %s  %s  %s\n",
				dim(fmt.Sprintf("%8s", format.Offset(d, total))),
				kindLabel(string(e.Kind)), e.Path, lineStat(e.Insertions, e.Deletions))
			if onEvent != nil {
				onEvent(sess, e)
			}
		},
		wait: func([]string) int {
			<-sigCtx.Done()
			stop() // restore default signal handling so a second Ctrl+C exits immediately
			if ctx.Err() == nil {
				fmt.Fprintln(os.Stderr)
			}
			return 0
		},
	})
}
