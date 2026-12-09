package transcript

import "testing"

func TestIsWebTool(t *testing.T) {
	yes := []string{"WebFetch", "WebSearch", "mcp__context__web-scrape", "mcp__context__web-search",
		"mcp__context__web-crawl", "mcp__foo__web_map", "web-answers"}
	for _, n := range yes {
		if !IsWebTool(n) {
			t.Errorf("%q should be a web tool", n)
		}
	}
	no := []string{"Bash", "Grep", "mcp__context__get-brand", "mcp__other__read_file", "scholar-search", ""}
	for _, n := range no {
		if IsWebTool(n) {
			t.Errorf("%q should not be a web tool", n)
		}
	}
}

func TestWebTarget(t *testing.T) {
	cases := []struct{ tool, summary, want string }{
		{"WebFetch", "WebFetch https://Example.com/a/", "https://example.com/a"},
		{"WebFetch", "WebFetch https://example.com/a#frag", "https://example.com/a"},
		{"mcp__context__web-scrape", "mcp__context__web-scrape https://docs.rs/foo", "https://docs.rs/foo"},
		{"WebSearch", "WebSearch golang http client", "golang http client"},
		{"WebSearch", "WebSearch", ""},
		{"mcp__context__web-search", "mcp__context__web-search  Foo   Bar", "foo bar"},
	}
	for _, c := range cases {
		if got := WebTarget(c.tool, c.summary); got != c.want {
			t.Errorf("WebTarget(%q, %q) = %q, want %q", c.tool, c.summary, got, c.want)
		}
	}
	if got := WebHost("https://docs.github.com/en/rest"); got != "docs.github.com" {
		t.Errorf("WebHost = %q", got)
	}
	if got := WebHost("golang http client"); got != "" {
		t.Errorf("query should have no host, got %q", got)
	}
}
