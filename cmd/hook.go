package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/gitx"
	"github.com/dyeyyyccc/tracelet/internal/live"
)

// hookEvents are the Claude Code events tracelet's hook answers: after each
// tool call, and when the user sends a prompt (for alerts raised after the
// agent's last tool call).
var hookEvents = []string{"PostToolUse", "UserPromptSubmit"}

func newHookCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "hook",
		Short: "Claude Code hook: tell the agent about loops and broken rules",
		Long: "Run by Claude Code as a hook, not by hand. During `tracelet run`, it passes\n" +
			"new alerts (possible loops, broken repo rules) to the agent as context, so\n" +
			"the agent can change course on its own. Outside a tracelet session it does\n" +
			"nothing.\n\n" +
			"Set it up once with `tracelet hook install`.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// A hook must never get in the agent's way: errors are swallowed.
			_ = runHook(os.Stdin, os.Stdout, os.Getenv(live.InboxEnv))
			return nil
		},
	}
	var user, project bool
	install := &cobra.Command{
		Use:   "install",
		Short: "Register the hook with Claude Code (default: this repo, just for you)",
		Long: "Adds `tracelet hook` to Claude Code's settings. By default it goes in\n" +
			".claude/settings.local.json in this repo, which is personal and not shared;\n" +
			"--project uses .claude/settings.json (shared with the team), --user uses\n" +
			"~/.claude/settings.json (every repo).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := settingsPath(user, project)
			if err != nil {
				return err
			}
			changed, err := installHook(path, hookCommand())
			if err != nil {
				return err
			}
			if !changed {
				fmt.Printf("Already installed in %s\n", path)
				return nil
			}
			fmt.Printf("Installed in %s\n", path)
			fmt.Println("Agents run with `tracelet run -- claude` will now be told about loops and broken rules.")
			if !user && !project {
				warnIfTracked(path)
			}
			return nil
		},
	}
	uninstall := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove the hook from Claude Code's settings",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := settingsPath(user, project)
			if err != nil {
				return err
			}
			changed, err := uninstallHook(path)
			if err != nil {
				return err
			}
			if changed {
				fmt.Printf("Removed from %s\n", path)
			} else {
				fmt.Printf("Not installed in %s\n", path)
			}
			return nil
		},
	}
	for _, sub := range []*cobra.Command{install, uninstall} {
		sub.Flags().BoolVar(&user, "user", false, "use ~/.claude/settings.json (every repo)")
		sub.Flags().BoolVar(&project, "project", false, "use .claude/settings.json (shared with the team)")
		sub.MarkFlagsMutuallyExclusive("user", "project")
	}
	c.AddCommand(install, uninstall)
	return c
}

// runHook answers one hook call: it claims new alerts from the session's
// inbox and prints them as context for the agent.
func runHook(stdin io.Reader, stdout io.Writer, inbox string) error {
	var in struct {
		Event string `json:"hook_event_name"`
	}
	data, _ := io.ReadAll(io.LimitReader(stdin, 4<<20))
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	if inbox == "" || !contains(hookEvents, in.Event) {
		return nil
	}
	alerts, err := live.Claim(inbox)
	if err != nil || len(alerts) == 0 {
		return err
	}
	return json.NewEncoder(stdout).Encode(map[string]any{
		"hookSpecificOutput": map[string]string{
			"hookEventName":     in.Event,
			"additionalContext": live.AgentMessage(alerts),
		},
	})
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func settingsPath(user, project bool) (string, error) {
	if user {
		dir := os.Getenv("CLAUDE_CONFIG_DIR")
		if dir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			dir = filepath.Join(home, ".claude")
		}
		return filepath.Join(dir, "settings.json"), nil
	}
	repo, err := currentRepo()
	if err != nil {
		return "", fmt.Errorf("%w; use --user to install for every repo", err)
	}
	name := "settings.local.json"
	if project {
		name = "settings.json"
	}
	return filepath.Join(repo, ".claude", name), nil
}

// hookCommand is the command Claude Code should run: plain `tracelet hook`
// if this binary is the tracelet on PATH, else its full path.
func hookCommand() string {
	self, err := os.Executable()
	if err != nil {
		return "tracelet hook"
	}
	self, _ = filepath.EvalSymlinks(self)
	if onPath, err := exec.LookPath("tracelet"); err == nil {
		if p, _ := filepath.EvalSymlinks(onPath); p == self {
			return "tracelet hook"
		}
	}
	if strings.ContainsAny(self, " \t") {
		self = `"` + self + `"`
	}
	return self + " hook"
}

// isTraceletHook recognizes a hook command installed by tracelet.
func isTraceletHook(cmd string) bool {
	f := strings.Fields(cmd)
	if len(f) < 2 || f[len(f)-1] != "hook" {
		return false
	}
	// The settings file may come from another OS, so split on both separators.
	exe := strings.Trim(strings.Join(f[:len(f)-1], " "), `"'`)
	base := exe[strings.LastIndexAny(exe, `/\`)+1:]
	return base == "tracelet" || strings.EqualFold(base, "tracelet.exe")
}

// readSettings loads a Claude Code settings file as generic JSON, so keys
// tracelet doesn't know about are kept as they are.
func readSettings(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	settings := map[string]any{}
	if len(bytes.TrimSpace(data)) == 0 {
		return settings, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&settings); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return settings, nil
}

func writeSettings(path string, settings map[string]any) error {
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tracelet.tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// eventGroups returns settings.hooks[event] as a list, creating the hooks
// object if needed.
func eventGroups(settings map[string]any, event string) (map[string]any, []any, error) {
	hooks, ok := settings["hooks"].(map[string]any)
	if settings["hooks"] != nil && !ok {
		return nil, nil, errors.New(`"hooks" is not an object`)
	}
	if hooks == nil {
		hooks = map[string]any{}
	}
	groups, ok := hooks[event].([]any)
	if hooks[event] != nil && !ok {
		return nil, nil, fmt.Errorf(`"hooks.%s" is not a list`, event)
	}
	return hooks, groups, nil
}

func groupHandlers(group any) []any {
	g, _ := group.(map[string]any)
	h, _ := g["hooks"].([]any)
	return h
}

func handlerCommand(h any) string {
	m, _ := h.(map[string]any)
	s, _ := m["command"].(string)
	return s
}

func installHook(path, command string) (bool, error) {
	settings, err := readSettings(path)
	if err != nil {
		return false, err
	}
	changed := false
	for _, event := range hookEvents {
		hooks, groups, err := eventGroups(settings, event)
		if err != nil {
			return false, fmt.Errorf("%s: %w", path, err)
		}
		installed := false
		for _, g := range groups {
			for _, h := range groupHandlers(g) {
				installed = installed || isTraceletHook(handlerCommand(h))
			}
		}
		if installed {
			continue
		}
		group := map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": command, "timeout": 10}},
		}
		if event == "PostToolUse" {
			group["matcher"] = "*"
		}
		hooks[event] = append(groups, group)
		settings["hooks"] = hooks
		changed = true
	}
	if !changed {
		return false, nil
	}
	return true, writeSettings(path, settings)
}

func uninstallHook(path string) (bool, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	settings, err := readSettings(path)
	if err != nil {
		return false, err
	}
	changed := false
	for _, event := range hookEvents {
		hooks, groups, err := eventGroups(settings, event)
		if err != nil {
			return false, fmt.Errorf("%s: %w", path, err)
		}
		var keep []any
		for _, g := range groups {
			var handlers []any
			for _, h := range groupHandlers(g) {
				if isTraceletHook(handlerCommand(h)) {
					changed = true
				} else {
					handlers = append(handlers, h)
				}
			}
			if len(handlers) == 0 && len(groupHandlers(g)) > 0 {
				continue // the group only held tracelet's hook
			}
			if m, ok := g.(map[string]any); ok && len(groupHandlers(g)) > 0 {
				m["hooks"] = handlers
			}
			keep = append(keep, g)
		}
		if len(keep) == 0 {
			delete(hooks, event)
		} else {
			hooks[event] = keep
		}
		if len(hooks) == 0 {
			delete(settings, "hooks")
		} else if settings["hooks"] != nil {
			settings["hooks"] = hooks
		}
	}
	if !changed {
		return false, nil
	}
	return true, writeSettings(path, settings)
}

// warnIfTracked notes when the personal settings file isn't gitignored, so
// it doesn't get committed by accident.
func warnIfTracked(path string) {
	dir := filepath.Dir(filepath.Dir(path))
	if _, err := gitx.Run(dir, nil, nil, "check-ignore", "-q", path); err != nil {
		fmt.Printf("Note: %s isn't gitignored; add it to .gitignore so it isn't committed.\n",
			filepath.Join(".claude", filepath.Base(path)))
	}
}
