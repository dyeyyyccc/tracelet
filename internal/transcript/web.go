package transcript

import (
	"net/url"
	"regexp"
	"strings"
)

// IsWebTool reports whether name is a web fetch or search: Claude Code's
// built-in WebFetch/WebSearch, or an MCP tool whose last segment starts
// with "web-" (web-scrape, web-search, web-crawl, …).
func IsWebTool(name string) bool {
	if name == "WebFetch" || name == "WebSearch" {
		return true
	}
	n := name
	if i := strings.LastIndex(n, "__"); i >= 0 {
		n = n[i+2:]
	}
	n = strings.ToLower(strings.ReplaceAll(n, "_", "-"))
	return strings.HasPrefix(n, "web-") || n == "webfetch" || n == "websearch"
}

var httpURL = regexp.MustCompile(`https?://[^\s<>"'\\]+`)

// WebTarget is the URL or query a web tool was called with, taken from
// its summary (e.g. "WebFetch https://example.com/a" → "https://example.com/a").
// URLs are host-lowercased with fragment and trailing slash stripped so the
// same page groups together. "" if nothing identifiable is in the summary.
func WebTarget(tool, summary string) string {
	if m := httpURL.FindString(summary); m != "" {
		m = strings.TrimRight(m, ".,);]")
		return canonicalURL(m)
	}
	q := strings.TrimSpace(summary)
	if tool != "" {
		q = strings.TrimSpace(strings.TrimPrefix(q, tool))
	}
	q = strings.Join(strings.Fields(strings.ToLower(q)), " ")
	if q == "" || strings.EqualFold(q, tool) {
		return ""
	}
	return q
}

// WebHost is the host of a URL target, or "" for a search query.
func WebHost(target string) string {
	u, err := url.Parse(target)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return strings.ToLower(u.Host)
}

func canonicalURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return strings.TrimRight(s, "/")
	}
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	u.Path = strings.TrimSuffix(u.Path, "/")
	return u.String()
}
