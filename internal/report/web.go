package report

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dyeyyyccc/tracelet/internal/format"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

// WebStats is how a session used web fetch and search tools.
type WebStats struct {
	Fetches int
	Failed  int
	Domains []string // most frequent hosts first, at most 3
}

// Web counts built-in WebFetch/WebSearch and MCP web tools in the session.
func (r *Report) Web() WebStats {
	var s WebStats
	if r == nil {
		return s
	}
	n := map[string]int{}
	for _, a := range r.Actions {
		if !transcript.IsWebTool(a.Tool) {
			continue
		}
		s.Fetches++
		if a.Failed {
			s.Failed++
		}
		if host := transcript.WebHost(transcript.WebTarget(a.Tool, a.Summary)); host != "" {
			n[host]++
		}
	}
	type dc struct {
		host string
		n    int
	}
	var ranked []dc
	for host, c := range n {
		ranked = append(ranked, dc{host, c})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].n != ranked[j].n {
			return ranked[i].n > ranked[j].n
		}
		return ranked[i].host < ranked[j].host
	})
	for i, d := range ranked {
		if i == 3 {
			break
		}
		s.Domains = append(s.Domains, d.host)
	}
	return s
}

// String is the one-line form used in `tracelet show` and the TUI:
// "5 fetches · 2 failed · example.com, docs.rs".
func (s WebStats) String() string {
	if s.Fetches == 0 {
		return ""
	}
	parts := []string{fmt.Sprintf("%d %s", s.Fetches, format.Plural(s.Fetches, "fetch", "fetches"))}
	if s.Failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", s.Failed))
	}
	if len(s.Domains) > 0 {
		parts = append(parts, strings.Join(s.Domains, ", "))
	}
	return strings.Join(parts, " · ")
}
