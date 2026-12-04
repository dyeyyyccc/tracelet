package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/live"
)

const alertsHelp = "where to report loops and broken rules while the agent runs: " +
	"auto (desktop notification if available, else stderr), stderr, notify, or off; combine with commas"

// alertSink turns the --alerts value into a function that delivers live
// alerts, or nil when they are off.
func alertSink(spec string, start time.Time) (func(live.Alert), error) {
	var toStderr, toDesktop bool
	desktop := desktopNotifier()
	for _, part := range strings.Split(spec, ",") {
		switch p := strings.TrimSpace(part); p {
		case "auto":
			if desktop != nil {
				toDesktop = true
			} else {
				toStderr = true
			}
		case "stderr":
			toStderr = true
		case "notify":
			if desktop == nil {
				return nil, errors.New("--alerts notify: no desktop notifier found " +
					"(needs notify-send and a display on Linux, or macOS)")
			}
			toDesktop = true
		case "off", "none", "":
		default:
			return nil, fmt.Errorf("--alerts: unknown value %q (want auto, stderr, notify or off)", p)
		}
	}
	if !toStderr && !toDesktop {
		return nil, nil
	}
	return func(a live.Alert) {
		if toStderr {
			// \r\n: the agent may have put the terminal in raw mode, where
			// \n alone doesn't return to the first column.
			fmt.Fprintf(os.Stderr, "\r\ntracelet (+%s): %s\r\n", formatDuration(a.At.Sub(start)), alertLine(a))
		}
		if toDesktop {
			title := "tracelet: possible loop"
			if a.Rule != "" {
				title = "tracelet: broke rule " + a.Rule
			}
			desktop(title, a.Join())
		}
	}, nil
}

func alertLine(a live.Alert) string {
	if a.Rule != "" {
		line := fmt.Sprintf("%s broke rule %s: %s", ruleMark(), bold(a.Rule), a.Text)
		if a.Message != "" {
			line += dim(" · " + a.Message)
		}
		return line
	}
	return fmt.Sprintf("%s possible loop in %s", severityMark(a.Severity), a.Text)
}

// desktopNotifier returns a function that shows a desktop notification, or
// nil if this machine has no way to show one.
func desktopNotifier() func(title, body string) {
	switch runtime.GOOS {
	case "darwin":
		if _, err := exec.LookPath("osascript"); err == nil {
			return func(title, body string) {
				startQuietly("osascript", "-e", fmt.Sprintf("display notification %s with title %s",
					appleScriptString(body), appleScriptString(title)))
			}
		}
	case "linux", "freebsd", "openbsd", "netbsd":
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return nil
		}
		if _, err := exec.LookPath("notify-send"); err == nil {
			return func(title, body string) { startQuietly("notify-send", "-a", "tracelet", title, body) }
		}
	}
	return nil
}

// startQuietly runs a helper without waiting for it or showing its output.
func startQuietly(name string, args ...string) {
	c := exec.Command(name, args...)
	if c.Start() == nil {
		go c.Wait()
	}
}

func appleScriptString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
