package cmd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/web"
)

const defaultViewPort = 4317

func newViewCmd() *cobra.Command {
	var (
		all    bool
		port   int
		noOpen bool
	)
	c := &cobra.Command{
		Use:   "view [session-id]",
		Short: "Browse sessions in a local web UI",
		Long: "Start a web UI on localhost for browsing sessions, timelines, loops, rules\n" +
			"and diffs. It only listens on 127.0.0.1 and stops with Ctrl+C.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			path := "/"
			if len(args) == 1 {
				id, err := strconv.ParseInt(args[0], 10, 64)
				if err != nil {
					return fmt.Errorf("invalid session ID %q", args[0])
				}
				if _, err := st.Get(id); errors.Is(err, store.ErrNotFound) {
					return fmt.Errorf("session #%d not found", id)
				}
				path = fmt.Sprintf("/#/s/%d", id)
			}

			ln, err := listen(port, cmd.Flags().Changed("port"))
			if err != nil {
				return err
			}
			url := fmt.Sprintf("http://%s%s", ln.Addr(), path)
			srv := &http.Server{Handler: web.New(st, repo, Version).Handler(), ReadHeaderTimeout: 10 * time.Second}

			fmt.Fprintf(cmd.OutOrStdout(), "tracelet view on %s  (Ctrl+C to stop)\n", url)
			if !noOpen {
				openBrowser(url)
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			errc := make(chan error, 1)
			go func() { errc <- srv.Serve(ln) }()
			select {
			case err := <-errc:
				return err
			case <-ctx.Done():
			}
			shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return srv.Shutdown(shutdown)
		},
	}
	c.Flags().BoolVarP(&all, "all", "a", false, "browse sessions from every repo")
	c.Flags().IntVarP(&port, "port", "p", defaultViewPort, "port to listen on (0 picks a free one)")
	c.Flags().BoolVar(&noOpen, "no-open", false, "don't open a browser")
	return c
}

// listen binds to the loopback address. When the default port is taken
// (another `tracelet view`, say), it picks a free one instead; a port
// asked for explicitly is not swapped.
func listen(port int, explicit bool) (net.Listener, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil && !explicit {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	return ln, err
}

// openBrowser opens url in the default browser, ignoring failures: the URL
// is printed either way.
func openBrowser(url string) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", url)
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		c = exec.Command("xdg-open", url)
	}
	if c.Start() == nil {
		go c.Wait()
	}
}
