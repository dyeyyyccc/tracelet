package live

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// InboxEnv names the folder where a running session's alerts wait for the
// agent. `tracelet run` sets it for the agent; `tracelet hook`, run by the
// agent, reads it.
const InboxEnv = "TRACELET_ALERTS"

// Inbox is a folder of alerts for the agent, one file each. Claude Code may
// run several hooks at once, so each alert is claimed by renaming its file:
// only one claimer can win the rename, so no alert is delivered twice.
type Inbox struct {
	Dir string

	mu sync.Mutex
	n  int
}

// Put adds an alert. It is written to a temporary name first so a reader
// never sees half a file.
func (b *Inbox) Put(a Alert) error {
	b.mu.Lock()
	b.n++
	name := fmt.Sprintf("%06d", b.n)
	b.mu.Unlock()
	data, err := json.Marshal(a)
	if err != nil {
		return err
	}
	tmp := filepath.Join(b.Dir, name+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(b.Dir, name+".json"))
}

// Delivered counts the alerts the agent has been given.
func (b *Inbox) Delivered() int {
	sent, _ := filepath.Glob(filepath.Join(b.Dir, "*.sent"))
	return len(sent)
}

// Claim takes every undelivered alert in dir, oldest first.
func Claim(dir string) ([]Alert, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var out []Alert
	for _, f := range files {
		sent := strings.TrimSuffix(f, ".json") + ".sent"
		if os.Rename(f, sent) != nil {
			continue // another hook claimed it first
		}
		data, err := os.ReadFile(sent)
		if err != nil {
			continue
		}
		var a Alert
		if json.Unmarshal(data, &a) == nil {
			out = append(out, a)
		}
	}
	return out, nil
}

// AgentMessage is what the agent is told about new alerts.
func AgentMessage(alerts []Alert) string {
	var loopsSeen, rulesSeen bool
	var b strings.Builder
	b.WriteString("tracelet, which is recording this session, noticed:\n")
	for _, a := range alerts {
		if a.Rule != "" {
			rulesSeen = true
			fmt.Fprintf(&b, "- Broke the repo rule %q (.tracelet.yml): %s", a.Rule, a.Text)
			if a.Message != "" {
				fmt.Fprintf(&b, ". The rule says: %s", strings.TrimSpace(a.Message))
			}
			b.WriteString("\n")
			continue
		}
		loopsSeen = true
		fmt.Fprintf(&b, "- Possible loop: %s\n", a.Text)
	}
	if loopsSeen {
		b.WriteString("If you are repeating the same fix, stop and re-read the error, check your assumptions, " +
			"or try a different approach before editing again.\n")
	}
	if rulesSeen {
		b.WriteString("Undo changes that break a repo rule unless the user asked for them, and tell the user if the rule blocks the task.\n")
	}
	return b.String()
}
