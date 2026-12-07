package otlp

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/rules"
	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

func TestRecordSpanTree(t *testing.T) {
	start := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	end := start.Add(3 * time.Minute)
	exit := 1
	cost := 0.37
	cmdExit := 1
	rep := &report.Report{
		Session: &store.Session{
			ID: 7, Repo: "/repos/demo", Cwd: "/repos/demo",
			Command: []string{"claude", "--print"}, Label: "fix login bug",
			StartedAt: start, EndedAt: &end, ExitCode: &exit, Branch: "fix-login",
			FilesChanged: 1, Insertions: 4, Deletions: 1, CostUSD: &cost,
		},
		Files: []store.File{{Path: "login.go", Status: "modified", Insertions: 4, Deletions: 1}},
		Events: []store.Event{{
			Seq: 1, At: start.Add(10*time.Second + 500*time.Millisecond),
			Path: "login.go", Kind: "modified", Insertions: 4, Deletions: 1,
			Blob: "BLOB_SHOULD_NOT_EXPORT",
		}},
		Actions: []store.Action{
			{Seq: 1, Agent: "claude-code", At: start.Add(time.Second), Kind: transcript.Prompt, Summary: "fix the expired-token bug"},
			{Seq: 2, Agent: "claude-code", At: start.Add(5 * time.Second), Kind: transcript.Thought, Summary: "the check ignores expiry"},
			{Seq: 3, Agent: "claude-code", At: start.Add(10 * time.Second), Kind: transcript.Edit, Tool: "Edit", Path: "login.go",
				Summary: "updated login.go\n--- a/login.go\n+++ b/login.go\n@@ -1 +1 @@\n-old\n+new", Duration: time.Second},
			{Seq: 4, Agent: "claude-code", At: start.Add(20 * time.Second), Kind: transcript.Command, Tool: "Bash",
				Summary: "go test ./...", Failed: true, ExitCode: &cmdExit, Duration: 4 * time.Second,
				Output: "FAIL\n" + strings.Repeat("x", 5000) + "TAIL_SENTINEL"},
			{Seq: 5, Agent: "claude-code", At: start.Add(60 * time.Second), Kind: transcript.Prompt, Summary: "try again"},
			{Seq: 6, Agent: "claude-code", At: start.Add(70 * time.Second), Kind: transcript.Read, Tool: "Read", Path: "login.go",
				Summary: "login.go", Subagent: "tester", Output: "FULL_FILE_CONTENTS_SHOULD_NOT_EXPORT\npackage main"},
			{Seq: 7, Agent: "claude-code", At: start.Add(80 * time.Second), Kind: transcript.Reply, Summary: "re-ran the tests",
				OutputTokens: 1400, InputTokens: 35, CacheReadTokens: 100, CacheWriteTokens: 7},
		},
		Transcripts: []store.Transcript{{
			Agent: "claude-code", Models: []string{"claude-sonnet"},
			Input: 35, Output: 1400, CacheRead: 100, CacheWrite: 7, CostUSD: &cost,
		}},
		Loops: loops.Result{Findings: []loops.Finding{{
			Kind: "rewrite", Severity: loops.Medium, Paths: []string{"login.go"},
			Steps: []int{1}, At: start.Add(10 * time.Second), Message: "line 3 rewritten 3 times",
		}}},
		Rules: []rules.Finding{{
			Rule: "fixtures", Paths: []string{"login.go"}, Detail: "modified", Message: "Don't edit fixtures", Steps: []int{1},
		}},
	}
	// loops.RewriteKind may not exist. I'll set Kind directly if the helper isn't there.
	_ = rep

	spans := recordSpans(t, rep)
	root := mustOne(t, spans, "invoke_agent claude-code")
	if root.StartTime != start || root.EndTime != end {
		t.Fatalf("session span %s–%s, want %s–%s", root.StartTime, root.EndTime, start, end)
	}
	if root.Status.Code != codes.Error || root.Status.Description != "exit 1" {
		t.Fatalf("session status = %+v", root.Status)
	}
	if got := attrInt(t, root, "tracelet.session.id"); got != 7 {
		t.Fatalf("session id = %d", got)
	}
	if attrString(t, root, "gen_ai.operation.name") != "invoke_agent" {
		t.Fatal("session operation")
	}
	if attrString(t, root, "gen_ai.provider.name") != "anthropic" {
		t.Fatal("provider")
	}
	if attrString(t, root, "gen_ai.request.model") != "claude-sonnet" {
		t.Fatal("model")
	}
	if attrString(t, root, "gen_ai.conversation.id") != "tracelet-7" {
		t.Fatal("conversation")
	}
	if attrString(t, root, "tracelet.session.label") != "fix login bug" {
		t.Fatal("label")
	}
	if attrString(t, root, "tracelet.repo") != "/repos/demo" || attrString(t, root, "tracelet.branch") != "fix-login" {
		t.Fatal("repo or branch")
	}
	if attrString(t, root, "vcs.ref.head.name") != "fix-login" {
		t.Fatal("vcs ref")
	}
	if attrInt(t, root, "gen_ai.usage.input_tokens") != 35+100+7 {
		t.Fatalf("input tokens = %d", attrInt(t, root, "gen_ai.usage.input_tokens"))
	}
	if attrInt(t, root, "tracelet.tokens.input") != 35 || attrInt(t, root, "gen_ai.usage.output_tokens") != 1400 {
		t.Fatal("token split")
	}
	if attrInt(t, root, "gen_ai.usage.cache_read.input_tokens") != 100 || attrInt(t, root, "gen_ai.usage.cache_creation.input_tokens") != 7 {
		t.Fatal("cache tokens")
	}
	if attrFloat(t, root, "tracelet.cost.usd") != cost {
		t.Fatal("cost")
	}
	if attrInt(t, root, "tracelet.files_changed") != 1 || attrInt(t, root, "tracelet.insertions") != 4 {
		t.Fatal("file counts")
	}
	if !hasEvent(root, eventLoop) || !hasEvent(root, eventRule) {
		t.Fatalf("session events = %+v", eventNames(root))
	}

	turns := childrenOf(spans, root)
	if len(turns) != 2 {
		t.Fatalf("turns = %d", len(turns))
	}
	turn1, turn2 := turns[0], turns[1]
	if !turn1.StartTime.Before(turn2.StartTime) {
		turn1, turn2 = turn2, turn1
	}
	if attrInt(t, turn1, "tracelet.turn.index") != 1 || attrInt(t, turn2, "tracelet.turn.index") != 2 {
		t.Fatal("turn index")
	}
	if !strings.Contains(attrString(t, turn1, "gen_ai.input.messages"), "fix the expired-token bug") {
		t.Fatal("prompt missing")
	}
	if !strings.Contains(attrString(t, turn2, "gen_ai.output.messages"), "re-ran the tests") {
		t.Fatal("reply missing")
	}
	if !hasEvent(turn1, eventThought) {
		t.Fatal("thought event missing")
	}

	edit := mustOne(t, childrenOf(spans, turn1), "execute_tool Edit")
	file := mustOne(t, childrenOf(spans, edit), "edit login.go")
	if attrString(t, file, "tracelet.file.path") != "login.go" || attrString(t, file, "tracelet.file.change") != "modified" {
		t.Fatal("file attributes")
	}
	if attrInt(t, file, "tracelet.file.insertions") != 4 || attrInt(t, file, "tracelet.file.deletions") != 1 {
		t.Fatal("file line counts")
	}
	if attrString(t, file, "tracelet.step.via") != "Edit" {
		t.Fatal("via")
	}
	if !hasEvent(file, eventLoop) || !hasEvent(file, eventRule) {
		t.Fatalf("file events = %+v", eventNames(file))
	}
	if args := attrString(t, edit, "gen_ai.tool.call.arguments"); args != "updated login.go" {
		t.Fatalf("edit arguments = %q", args)
	}

	cmd := mustOne(t, childrenOf(spans, turn1), "execute_tool Bash go")
	if cmd.StartTime != start.Add(20*time.Second) || cmd.EndTime != start.Add(24*time.Second) {
		t.Fatalf("command time %s–%s", cmd.StartTime, cmd.EndTime)
	}
	if cmd.Status.Code != codes.Error {
		t.Fatalf("command status = %+v", cmd.Status)
	}
	if attrInt(t, cmd, "process.exit.code") != 1 || attrString(t, cmd, "error.type") != "1" {
		t.Fatal("exit")
	}
	if attrString(t, cmd, "process.command_line") != "go test ./..." || attrString(t, cmd, "process.executable.name") != "go" {
		t.Fatal("command line")
	}
	out := attrString(t, cmd, "gen_ai.tool.call.result")
	if !strings.HasPrefix(out, "FAIL\n") || strings.Contains(out, "TAIL_SENTINEL") || len([]rune(out)) > maxOutput {
		t.Fatalf("output len=%d prefix=%q", len([]rune(out)), out[:min(20, len(out))])
	}

	sub := mustOne(t, childrenOf(spans, turn2), "invoke_agent tester")
	read := mustOne(t, childrenOf(spans, sub), "execute_tool Read")
	if _, ok := findAttr(read, "gen_ai.tool.call.result"); ok {
		t.Fatal("read output was exported")
	}
	if attrString(t, read, "tracelet.file.path") != "login.go" {
		t.Fatal("read path")
	}

	for _, sp := range spans {
		walkValues(sp, func(s string) {
			for _, bad := range []string{"BLOB_SHOULD_NOT_EXPORT", "FULL_FILE_CONTENTS_SHOULD_NOT_EXPORT", "--- a/login.go", "TAIL_SENTINEL"} {
				if strings.Contains(s, bad) {
					t.Errorf("span %s exported %q", sp.Name, bad)
				}
			}
		})
	}
}

func TestRecordExtendsParentsPastALongCommand(t *testing.T) {
	start := time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Second) // command outlives the recorded session end
	code := 0
	rep := &report.Report{
		Session: &store.Session{ID: 1, StartedAt: start, EndedAt: &end, ExitCode: &code, Command: []string{"watch"}},
		Actions: []store.Action{{
			Seq: 1, At: start, Kind: transcript.Command, Tool: "Bash", Summary: "sleep 5", Duration: 5 * time.Second,
		}},
	}
	spans := recordSpans(t, rep)
	root := mustOne(t, spans, "invoke_agent")
	if root.EndTime.Before(start.Add(5 * time.Second)) {
		t.Fatalf("session ended at %s, command runs until %s", root.EndTime, start.Add(5*time.Second))
	}
}

func TestRecordSessionWithoutTranscript(t *testing.T) {
	start := time.Date(2026, 4, 3, 0, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Second)
	code := 0
	rep := &report.Report{
		Session: &store.Session{ID: 3, Repo: "/r", StartedAt: start, EndedAt: &end, ExitCode: &code, Label: "watch"},
	}
	spans := recordSpans(t, rep)
	if len(spans) != 1 {
		t.Fatalf("spans = %d", len(spans))
	}
	if spans[0].Name != "invoke_agent" || spans[0].Status.Code != codes.Ok {
		t.Fatalf("span %+v", spans[0].Name)
	}
}

func recordSpans(t *testing.T, rep *report.Report) tracetest.SpanStubs {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	if _, err := Record(context.Background(), tp.Tracer("test"), rep); err != nil {
		t.Fatal(err)
	}
	return exp.GetSpans()
}

func mustOne(t *testing.T, spans tracetest.SpanStubs, name string) tracetest.SpanStub {
	t.Helper()
	var found []tracetest.SpanStub
	for _, sp := range spans {
		if sp.Name == name {
			found = append(found, sp)
		}
	}
	if len(found) != 1 {
		var names []string
		for _, sp := range spans {
			names = append(names, sp.Name)
		}
		t.Fatalf("spans named %q: got %d (%s)", name, len(found), strings.Join(names, ", "))
	}
	return found[0]
}

func childrenOf(spans tracetest.SpanStubs, parent tracetest.SpanStub) tracetest.SpanStubs {
	var out tracetest.SpanStubs
	for _, sp := range spans {
		if sp.Parent.SpanID() == parent.SpanContext.SpanID() {
			out = append(out, sp)
		}
	}
	return out
}

func findAttr(sp tracetest.SpanStub, key string) (attribute.KeyValue, bool) {
	for _, kv := range sp.Attributes {
		if string(kv.Key) == key {
			return kv, true
		}
	}
	return attribute.KeyValue{}, false
}

func attrString(t *testing.T, sp tracetest.SpanStub, key string) string {
	t.Helper()
	kv, ok := findAttr(sp, key)
	if !ok {
		t.Fatalf("span %s missing %s", sp.Name, key)
	}
	return kv.Value.AsString()
}

func attrInt(t *testing.T, sp tracetest.SpanStub, key string) int64 {
	t.Helper()
	kv, ok := findAttr(sp, key)
	if !ok {
		t.Fatalf("span %s missing %s", sp.Name, key)
	}
	return kv.Value.AsInt64()
}

func attrFloat(t *testing.T, sp tracetest.SpanStub, key string) float64 {
	t.Helper()
	kv, ok := findAttr(sp, key)
	if !ok {
		t.Fatalf("span %s missing %s", sp.Name, key)
	}
	return kv.Value.AsFloat64()
}

func hasEvent(sp tracetest.SpanStub, name string) bool {
	for _, ev := range sp.Events {
		if ev.Name == name {
			return true
		}
	}
	return false
}

func eventNames(sp tracetest.SpanStub) []string {
	var names []string
	for _, ev := range sp.Events {
		names = append(names, ev.Name)
	}
	return names
}

func walkValues(sp tracetest.SpanStub, fn func(string)) {
	fn(sp.Name)
	for _, kv := range sp.Attributes {
		walkAttr(kv, fn)
	}
	for _, ev := range sp.Events {
		fn(ev.Name)
		for _, kv := range ev.Attributes {
			walkAttr(kv, fn)
		}
	}
}

func walkAttr(kv attribute.KeyValue, fn func(string)) {
	switch kv.Value.Type() {
	case attribute.STRING:
		fn(kv.Value.AsString())
	case attribute.STRINGSLICE:
		for _, s := range kv.Value.AsStringSlice() {
			fn(s)
		}
	}
}
