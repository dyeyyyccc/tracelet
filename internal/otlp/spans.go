package otlp

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/semconv/v1.41.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/rules"
	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

// Span and event names. GenAI operations follow the OpenTelemetry semantic
// conventions; tracelet.* is the session data those conventions don't cover.
const (
	eventLoop    = "tracelet.loop"
	eventRule    = "tracelet.rule_violation"
	eventThought = "tracelet.thought"
)

// Record writes one session onto tracer: the session is the root span, each
// turn is a child, and commands, tool calls, subagent runs and file edits hang
// under the turn they belong to. Loops and broken repo rules are span events.
//
// File contents and diffs are left out. Prompts, command lines and outputs
// are truncated.
func Record(ctx context.Context, tracer trace.Tracer, r *report.Report) (trace.SpanContext, error) {
	if r == nil || r.Session == nil {
		return trace.SpanContext{}, fmt.Errorf("otlp: no session to export")
	}
	root := build(r)
	root.normalize()
	root.clampEvents()
	return emit(ctx, tracer, root), nil
}

type spanEvent struct {
	name  string
	at    time.Time
	attrs []attribute.KeyValue
}

type spanNode struct {
	name      string
	kind      trace.SpanKind
	start     time.Time
	end       time.Time
	attrs     []attribute.KeyValue
	status    codes.Code
	statusMsg string
	events    []spanEvent
	children  []spanNode
	order     int
	actionSeq int
	stepSeq   int
}

func (n *spanNode) normalize() {
	sort.SliceStable(n.children, func(i, j int) bool {
		if !n.children[i].start.Equal(n.children[j].start) {
			return n.children[i].start.Before(n.children[j].start)
		}
		return n.children[i].order < n.children[j].order
	})
	for i := range n.children {
		n.children[i].normalize()
		if n.children[i].start.Before(n.start) {
			n.start = n.children[i].start
		}
		if n.children[i].end.After(n.end) {
			n.end = n.children[i].end
		}
	}
	if !n.end.After(n.start) {
		n.end = n.start.Add(time.Millisecond)
	}
}

func (n *spanNode) clampEvents() {
	for i := range n.events {
		at := n.events[i].at
		if at.IsZero() || at.Before(n.start) || at.After(n.end) {
			n.events[i].at = n.start
		}
	}
	for i := range n.children {
		n.children[i].clampEvents()
	}
}

func (n *spanNode) walk(fn func(*spanNode)) {
	fn(n)
	for i := range n.children {
		n.children[i].walk(fn)
	}
}

// nodeOrder keeps sibling spans in the order they were recorded when two of
// them share a start time. It only needs to increase, including across exports.
var nodeOrder atomic.Int64

func nextOrder() int { return int(nodeOrder.Add(1)) }

func emit(ctx context.Context, tracer trace.Tracer, n spanNode) trace.SpanContext {
	opts := []trace.SpanStartOption{
		trace.WithTimestamp(n.start),
		trace.WithSpanKind(n.kind),
	}
	if len(n.attrs) > 0 {
		opts = append(opts, trace.WithAttributes(n.attrs...))
	}
	ctx, span := tracer.Start(ctx, n.name, opts...)
	sc := span.SpanContext()
	switch n.status {
	case codes.Error:
		span.SetStatus(codes.Error, n.statusMsg)
	case codes.Ok:
		span.SetStatus(codes.Ok, "")
	}
	for _, ev := range n.events {
		span.AddEvent(ev.name, trace.WithTimestamp(ev.at), trace.WithAttributes(ev.attrs...))
	}
	for _, ch := range n.children {
		emit(ctx, tracer, ch)
	}
	span.End(trace.WithTimestamp(n.end))
	return sc
}

func build(r *report.Report) spanNode {
	agent := sessionAgent(r)
	model, models := sessionModels(r)
	provider := providerOf(agent)
	turns := r.Turns()

	actions := map[int]spanNode{}
	for i := range r.Actions {
		a := r.Actions[i]
		if !isStep(a.Kind) {
			continue
		}
		actions[a.Seq] = actionSpan(a, agent, model, provider, conversationID(r.Session))
	}
	loose := map[int][]spanNode{} // turn number → file steps with no parent tool
	for _, e := range r.Events {
		cause := r.StepCause(e)
		file := fileSpan(e, cause)
		if cause != nil {
			if parent, ok := actions[cause.Seq]; ok {
				parent.children = append(parent.children, file)
				actions[cause.Seq] = parent
				continue
			}
		}
		n := turnNumberOf(turns, e.At)
		loose[n] = append(loose[n], file)
	}

	var children []spanNode
	for _, t := range turns {
		children = append(children, turnSpan(r, t, agent, model, provider, actions, loose[t.Number]))
	}

	start, end := sessionBounds(r.Session)
	root := spanNode{
		name:     sessionSpanName(agent),
		kind:     trace.SpanKindInternal,
		start:    start,
		end:      end,
		attrs:    sessionAttrs(r, agent, model, models, provider),
		children: children,
		order:    nextOrder(),
	}
	if r.Session.ExitCode != nil && *r.Session.ExitCode != 0 {
		root.status = codes.Error
		root.statusMsg = fmt.Sprintf("exit %d", *r.Session.ExitCode)
	} else if r.Session.ExitCode != nil {
		root.status = codes.Ok
	}
	attachFindings(&root, r)
	return root
}

func turnNumberOf(turns []report.Turn, at time.Time) int {
	if len(turns) == 0 {
		return 0
	}
	n := turns[len(turns)-1].Number
	for i := range turns {
		if i+1 < len(turns) && at.Before(turns[i+1].StartedAt) {
			return turns[i].Number
		}
	}
	return n
}

func turnSpan(r *report.Report, t report.Turn, agent, model, provider string, actions map[int]spanNode, loose []spanNode) spanNode {
	type sub struct {
		name     string
		id       string
		raw      string
		start    time.Time
		end      time.Time
		children []spanNode
		events   []spanEvent
		thoughts int
	}
	subs := map[string]*sub{}
	var subOrder []string
	ensureSub := func(raw string, at time.Time) *sub {
		if s, ok := subs[raw]; ok {
			return s
		}
		name, id := subagentName(raw)
		s := &sub{name: name, id: id, raw: raw, start: at, end: at}
		subs[raw] = s
		subOrder = append(subOrder, raw)
		return s
	}

	var main []spanNode
	var events []spanEvent
	thoughts := 0
	for i := range t.Actions {
		a := t.Actions[i]
		switch {
		case isStep(a.Kind):
			n, ok := actions[a.Seq]
			if !ok {
				continue
			}
			if a.Subagent != "" {
				s := ensureSub(a.Subagent, n.start)
				s.children = append(s.children, n)
				if n.start.Before(s.start) {
					s.start = n.start
				}
				if n.end.After(s.end) {
					s.end = n.end
				}
			} else {
				main = append(main, n)
			}
		case a.Kind == transcript.Thought:
			ev := thoughtEvent(a)
			if a.Subagent != "" {
				s := ensureSub(a.Subagent, a.At)
				s.thoughts++
				s.events = append(s.events, ev)
				if a.At.Before(s.start) {
					s.start = a.At
				}
				if a.At.After(s.end) {
					s.end = a.At
				}
			} else {
				thoughts++
				events = append(events, ev)
			}
		}
	}

	var children []spanNode
	for _, raw := range subOrder {
		s := subs[raw]
		if len(s.children) == 0 && s.thoughts == 0 {
			continue
		}
		children = append(children, spanNode{
			name:     spanName("invoke_agent", s.name),
			kind:     trace.SpanKindInternal,
			start:    s.start,
			end:      s.end,
			attrs:    subagentAttrs(s.name, s.id, s.raw, conversationID(r.Session), s.thoughts),
			events:   capThoughts(s.events),
			children: s.children,
			order:    nextOrder(),
		})
	}
	children = append(children, main...)
	children = append(children, loose...)

	start, end := t.StartedAt, t.EndedAt
	if start.IsZero() {
		start = r.Session.StartedAt
	}
	if end.IsZero() || end.Before(start) {
		end = start
	}
	return spanNode{
		name:     turnSpanName(model),
		kind:     trace.SpanKindInternal,
		start:    start,
		end:      end,
		attrs:    turnAttrs(r, t, agent, model, provider, thoughts),
		events:   capThoughts(events),
		children: children,
		order:    nextOrder(),
	}
}

func sessionSpanName(agent string) string {
	if agent == "" {
		return "invoke_agent"
	}
	return spanName("invoke_agent", agent)
}

func turnSpanName(model string) string {
	if model == "" {
		return "chat"
	}
	return spanName("chat", model)
}

func spanName(parts ...string) string {
	return truncate(strings.Join(strings.Fields(strings.Join(parts, " ")), " "), maxSpanName)
}

func isStep(kind string) bool {
	switch kind {
	case transcript.Command, transcript.Edit, transcript.Read, transcript.Search, transcript.Tool:
		return true
	default:
		return false
	}
}

func actionSpan(a store.Action, sessionAgent, model, provider, conv string) spanNode {
	tool := a.Tool
	if tool == "" {
		switch a.Kind {
		case transcript.Command:
			tool = "command"
		case transcript.Edit:
			tool = "edit"
		case transcript.Read:
			tool = "read"
		case transcript.Search:
			tool = "search"
		default:
			tool = "tool"
		}
	}
	exec := ""
	if a.Kind == transcript.Command {
		exec = executable(a.Summary)
	}
	name := spanName("execute_tool", tool)
	if exec != "" {
		name = spanName("execute_tool", tool, exec)
	}
	end := a.At.Add(a.Duration)
	agent := sessionAgent
	if a.Subagent != "" {
		agent, _ = subagentName(a.Subagent)
	}
	n := spanNode{
		name:      name,
		kind:      trace.SpanKindInternal,
		start:     a.At,
		end:       end,
		attrs:     actionAttrs(a, tool, exec, agent, model, provider, conv),
		order:     nextOrder(),
		actionSeq: a.Seq,
	}
	if failed(a) {
		n.status = codes.Error
		n.statusMsg = failMessage(a)
	}
	return n
}

func fileSpan(e store.Event, cause *store.Action) spanNode {
	n := spanNode{
		name:    spanName("edit", e.Path),
		kind:    trace.SpanKindInternal,
		start:   e.At,
		end:     e.At,
		attrs:   fileAttrs(e, cause),
		order:   nextOrder(),
		stepSeq: e.Seq,
	}
	return n
}

type kv struct{ items []attribute.KeyValue }

func (k *kv) str(key attribute.Key, val string) {
	if val != "" {
		k.items = append(k.items, key.String(val))
	}
}
func (k *kv) i64(key attribute.Key, val int64) {
	k.items = append(k.items, key.Int64(val))
}
func (k *kv) i64nz(key attribute.Key, val int64) {
	if val != 0 {
		k.i64(key, val)
	}
}
func (k *kv) boolean(key attribute.Key, val bool) {
	k.items = append(k.items, key.Bool(val))
}
func (k *kv) f64(key attribute.Key, val float64) {
	k.items = append(k.items, key.Float64(val))
}
func (k *kv) strs(key attribute.Key, val []string) {
	if len(val) > 0 {
		k.items = append(k.items, key.StringSlice(val))
	}
}
func (k *kv) kv(v attribute.KeyValue) {
	if v.Key == "" || !v.Valid() {
		return
	}
	if v.Value.Type() == attribute.STRING && v.Value.AsString() == "" {
		return
	}
	k.items = append(k.items, v)
}

func sessionAttrs(r *report.Report, agent, model string, models []string, provider string) []attribute.KeyValue {
	s := r.Session
	var a kv
	a.kv(semconv.GenAIOperationNameInvokeAgent)
	a.str(semconv.GenAIAgentNameKey, agent)
	a.boolean(attribute.Key("gen_ai.agent.invocation.root"), true)
	a.str(semconv.GenAIProviderNameKey, provider)
	a.str(semconv.GenAIConversationIDKey, conversationID(s))
	if model != "" {
		a.str(semconv.GenAIRequestModelKey, model)
		a.str(semconv.GenAIResponseModelKey, model)
	}
	a.strs(attribute.Key("tracelet.models"), models)
	agents := r.Summary().Agents
	if len(agents) == 0 && agent != "" {
		agents = []string{agent}
	}
	a.strs(attribute.Key("tracelet.agents"), agents)

	a.i64(attribute.Key("tracelet.session.id"), s.ID)
	a.str(attribute.Key("tracelet.session.label"), truncate(s.Label, maxText))
	a.str(attribute.Key("tracelet.session.state"), sessionState(s))
	a.str(attribute.Key("tracelet.repo"), s.Repo)
	if s.Repo != "" {
		a.str(attribute.Key("tracelet.repo.name"), filepath.Base(s.Repo))
	}
	a.str(attribute.Key("tracelet.cwd"), s.Cwd)
	a.str(attribute.Key("tracelet.branch"), s.Branch)
	a.str(semconv.VCSRefHeadNameKey, s.Branch)
	a.str(attribute.Key("tracelet.command"), truncate(strings.Join(s.Command, " "), maxText))
	if s.ExitCode != nil {
		a.i64(attribute.Key("tracelet.exit_code"), int64(*s.ExitCode))
		if *s.ExitCode != 0 {
			a.str(semconv.ErrorTypeKey, strconv.Itoa(*s.ExitCode))
		}
	}
	a.i64(attribute.Key("tracelet.files_changed"), int64(s.FilesChanged))
	a.i64(attribute.Key("tracelet.insertions"), int64(s.Insertions))
	a.i64(attribute.Key("tracelet.deletions"), int64(s.Deletions))
	a.strs(attribute.Key("tracelet.files"), filePaths(r.Files))
	addUsage(&a, sessionUsage(r))
	if s.CostUSD != nil {
		a.f64(attribute.Key("tracelet.cost.usd"), *s.CostUSD)
	}
	return a.items
}

func turnAttrs(r *report.Report, t report.Turn, agent, model, provider string, thoughts int) []attribute.KeyValue {
	var a kv
	a.kv(semconv.GenAIOperationNameChat)
	a.str(semconv.GenAIAgentNameKey, agent)
	a.str(semconv.GenAIProviderNameKey, provider)
	a.str(semconv.GenAIConversationIDKey, conversationID(r.Session))
	if model != "" {
		a.str(semconv.GenAIRequestModelKey, model)
		a.str(semconv.GenAIResponseModelKey, model)
	}
	a.i64(attribute.Key("tracelet.turn.index"), int64(t.Number))
	a.i64(attribute.Key("tracelet.session.id"), r.Session.ID)
	if t.Prompt != nil {
		a.str(semconv.GenAIInputMessagesKey, messagesJSON("user", t.Prompt.Summary))
	}
	if reply := joinReplies(t.Replies); reply != "" {
		a.str(semconv.GenAIOutputMessagesKey, messagesJSON("assistant", reply))
	}
	addUsage(&a, t.Usage)
	if t.CostUSD != nil {
		a.f64(attribute.Key("tracelet.cost.usd"), *t.CostUSD)
		a.boolean(attribute.Key("tracelet.cost.estimated"), t.CostEstimated)
	}
	a.i64(attribute.Key("tracelet.turn.failed_commands"), int64(t.FailedCmds))
	if len(t.Files) > 0 {
		files := t.Files
		if len(files) > maxPaths {
			files = files[:maxPaths]
		}
		a.strs(attribute.Key("tracelet.turn.files"), files)
	}
	if thoughts > 0 {
		a.i64(attribute.Key("tracelet.turn.thoughts"), int64(thoughts))
	}
	return a.items
}

func subagentAttrs(name, id, raw, conv string, thoughts int) []attribute.KeyValue {
	var a kv
	a.kv(semconv.GenAIOperationNameInvokeAgent)
	a.str(semconv.GenAIAgentNameKey, name)
	a.str(semconv.GenAIConversationIDKey, conv)
	a.str(attribute.Key("tracelet.subagent"), raw)
	if id != "" {
		a.str(attribute.Key("tracelet.subagent.id"), id)
	}
	if thoughts > 0 {
		a.i64(attribute.Key("tracelet.turn.thoughts"), int64(thoughts))
	}
	return a.items
}

func actionAttrs(a store.Action, tool, exec, agent, model, provider, conv string) []attribute.KeyValue {
	var k kv
	k.kv(semconv.GenAIOperationNameExecuteTool)
	k.str(semconv.GenAIToolNameKey, tool)
	k.str(semconv.GenAIToolTypeKey, "function")
	k.str(semconv.GenAIAgentNameKey, agent)
	k.str(semconv.GenAIProviderNameKey, provider)
	k.str(semconv.GenAIConversationIDKey, conv)
	if model != "" {
		k.str(semconv.GenAIRequestModelKey, model)
	}
	k.i64(attribute.Key("tracelet.action.seq"), int64(a.Seq))
	k.str(attribute.Key("tracelet.action.kind"), a.Kind)
	if a.Subagent != "" {
		k.str(attribute.Key("tracelet.subagent"), a.Subagent)
	}
	if a.Path != "" {
		k.str(attribute.Key("tracelet.file.path"), a.Path)
	}
	switch a.Kind {
	case transcript.Command:
		k.str(semconv.ProcessExecutableNameKey, exec)
		k.str(semconv.ProcessCommandLineKey, truncate(a.Summary, maxText))
		if a.ExitCode != nil {
			k.i64(semconv.ProcessExitCodeKey, int64(*a.ExitCode))
		}
		if out := truncate(a.Output, maxOutput); out != "" {
			k.str(semconv.GenAIToolCallResultKey, out)
		}
	case transcript.Edit:
		if line := oneLine(a.Summary, maxEditLine); line != "" {
			k.str(semconv.GenAIToolCallArgumentsKey, line)
		}
	case transcript.Read:
		// Output of a read is the file. The path is enough.
		if line := oneLine(a.Summary, maxText); line != "" && line != a.Path {
			k.str(semconv.GenAIToolCallArgumentsKey, line)
		}
	case transcript.Search:
		if line := oneLine(fuller(a.Summary, ""), maxText); line != "" {
			k.str(semconv.GenAIToolCallArgumentsKey, line)
		}
	default:
		if line := oneLine(a.Summary, maxText); line != "" {
			k.str(semconv.GenAIToolCallArgumentsKey, line)
		}
		if out := truncate(a.Output, maxOutput); out != "" {
			k.str(semconv.GenAIToolCallResultKey, out)
		}
	}
	if failed(a) {
		k.str(semconv.ErrorTypeKey, errorType(a))
	}
	return k.items
}

func fileAttrs(e store.Event, cause *store.Action) []attribute.KeyValue {
	var a kv
	a.i64(attribute.Key("tracelet.step.seq"), int64(e.Seq))
	a.str(attribute.Key("tracelet.file.path"), e.Path)
	a.str(attribute.Key("tracelet.file.change"), e.Kind)
	if e.Insertions < 0 || e.Deletions < 0 {
		a.boolean(attribute.Key("tracelet.file.binary"), true)
	} else {
		a.i64(attribute.Key("tracelet.file.insertions"), int64(e.Insertions))
		a.i64(attribute.Key("tracelet.file.deletions"), int64(e.Deletions))
	}
	if cause != nil {
		via := cause.Tool
		if via == "" {
			via = cause.Kind
		}
		a.str(attribute.Key("tracelet.step.via"), via)
	}
	return a.items
}

func addUsage(a *kv, u transcript.Usage) {
	// gen_ai.usage.input_tokens includes cached tokens, per the semantic
	// conventions. The tracelet.tokens.* attributes keep the split tracelet
	// shows: uncached input, output, cache read, cache write.
	input := u.Input + u.CacheRead + u.CacheWrite
	a.i64nz(semconv.GenAIUsageInputTokensKey, input)
	a.i64nz(semconv.GenAIUsageOutputTokensKey, u.Output)
	a.i64nz(semconv.GenAIUsageCacheReadInputTokensKey, u.CacheRead)
	a.i64nz(semconv.GenAIUsageCacheCreationInputTokensKey, u.CacheWrite)
	a.i64nz(attribute.Key("tracelet.tokens.input"), u.Input)
	a.i64nz(attribute.Key("tracelet.tokens.output"), u.Output)
	a.i64nz(attribute.Key("tracelet.tokens.cache_read"), u.CacheRead)
	a.i64nz(attribute.Key("tracelet.tokens.cache_write"), u.CacheWrite)
}

func sessionUsage(r *report.Report) transcript.Usage {
	u := r.Summary().Usage
	if u.Total() > 0 {
		return u
	}
	for _, t := range r.Turns() {
		u.Add(t.Usage)
	}
	return u
}

func conversationID(s *store.Session) string {
	return fmt.Sprintf("tracelet-%d", s.ID)
}

func sessionState(s *store.Session) string {
	switch {
	case s.EndedAt != nil:
		return "finished"
	case s.Running():
		return "running"
	default:
		return "unfinished"
	}
}

func sessionBounds(s *store.Session) (time.Time, time.Time) {
	start := s.StartedAt
	if start.IsZero() {
		start = time.Now()
	}
	end := start
	if s.EndedAt != nil {
		end = *s.EndedAt
	}
	if end.Before(start) {
		end = start
	}
	return start, end
}

func sessionAgent(r *report.Report) string {
	if agents := r.Summary().Agents; len(agents) > 0 {
		return agents[0]
	}
	for _, a := range r.Actions {
		if a.Agent != "" {
			return a.Agent
		}
	}
	return ""
}

func sessionModels(r *report.Report) (string, []string) {
	models := r.Summary().Models
	if len(models) == 1 {
		return models[0], models
	}
	return "", models
}

func providerOf(agent string) string {
	a := strings.ToLower(agent)
	switch {
	case strings.Contains(a, "claude"), strings.Contains(a, "anthropic"):
		return "anthropic"
	case strings.Contains(a, "codex"), strings.Contains(a, "openai"):
		return "openai"
	case strings.Contains(a, "vertex"):
		return "gcp.vertex_ai"
	case strings.Contains(a, "gemini"):
		return "gcp.gemini"
	case strings.Contains(a, "bedrock"):
		return "aws.bedrock"
	case strings.Contains(a, "mistral"):
		return "mistral_ai"
	default:
		return ""
	}
}

// subagentName splits a transcript subagent tag into a low-cardinality
// gen_ai.agent.name and, when the tag is an id, the id itself.
func subagentName(raw string) (name, id string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "subagent", ""
	}
	if identLike(raw) {
		return raw, ""
	}
	return "subagent", raw
}

func identLike(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	digits := 0
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case i > 0 && (r == '_' || r == '-' || r == '.' || (r >= '0' && r <= '9')):
			if r >= '0' && r <= '9' {
				digits++
			}
		default:
			return false
		}
	}
	// A tag that is mostly digits is an instance id, not a role name.
	if digits >= 8 && digits*2 >= len(s) {
		return false
	}
	return true
}

func executable(command string) string {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return ""
	}
	return filepath.Base(fields[0])
}

func failed(a store.Action) bool {
	if a.Failed {
		return true
	}
	return a.ExitCode != nil && *a.ExitCode != 0
}

func failMessage(a store.Action) string {
	if a.ExitCode != nil && *a.ExitCode != 0 {
		return fmt.Sprintf("exit %d", *a.ExitCode)
	}
	return "failed"
}

func errorType(a store.Action) string {
	if a.ExitCode != nil && *a.ExitCode != 0 {
		return strconv.Itoa(*a.ExitCode)
	}
	return "_OTHER"
}

func filePaths(files []store.File) []string {
	if len(files) == 0 {
		return nil
	}
	n := len(files)
	if n > maxPaths {
		n = maxPaths
	}
	out := make([]string, n)
	for i := range n {
		out[i] = files[i].Path
	}
	return out
}

func joinReplies(replies []store.Action) string {
	var b strings.Builder
	for _, a := range replies {
		text := strings.TrimSpace(fuller(a.Output, a.Summary))
		if text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(text)
	}
	return b.String()
}

func messagesJSON(role, content string) string {
	content = truncate(strings.TrimSpace(content), maxText)
	if content == "" {
		return ""
	}
	body, err := json.Marshal([]map[string]any{{
		"role": role,
		"parts": []map[string]string{{
			"type":    "text",
			"content": content,
		}},
	}})
	if err != nil {
		return ""
	}
	return string(body)
}

func thoughtEvent(a store.Action) spanEvent {
	var k kv
	k.str(attribute.Key("tracelet.thought"), truncate(fuller(a.Output, a.Summary), maxThought))
	if a.Subagent != "" {
		k.str(attribute.Key("tracelet.subagent"), a.Subagent)
	}
	return spanEvent{name: eventThought, at: a.At, attrs: k.items}
}

func capThoughts(events []spanEvent) []spanEvent {
	n := 0
	out := make([]spanEvent, 0, len(events))
	for _, ev := range events {
		if ev.name == eventThought {
			n++
			if n > maxThoughts {
				continue
			}
		}
		out = append(out, ev)
	}
	return out
}

func attachFindings(root *spanNode, r *report.Report) {
	for _, f := range r.Loops.Findings {
		ev := spanEvent{name: eventLoop, at: f.At, attrs: loopAttrs(f)}
		root.events = append(root.events, ev)
		root.walk(func(n *spanNode) {
			if n == root {
				return
			}
			if (n.stepSeq != 0 && contains(f.Steps, n.stepSeq)) || (n.actionSeq != 0 && contains(f.Actions, n.actionSeq)) {
				n.events = append(n.events, ev)
			}
		})
	}
	for _, f := range r.Rules {
		ev := spanEvent{name: eventRule, at: time.Time{}, attrs: ruleAttrs(f)}
		root.events = append(root.events, ev)
		root.walk(func(n *spanNode) {
			if n == root {
				return
			}
			if n.stepSeq != 0 && contains(f.Steps, n.stepSeq) {
				cp := ev
				cp.at = n.start
				n.events = append(n.events, cp)
			}
		})
	}
}

func contains(nums []int, n int) bool {
	for _, v := range nums {
		if v == n {
			return true
		}
	}
	return false
}

func loopAttrs(f loops.Finding) []attribute.KeyValue {
	var a kv
	a.str(attribute.Key("tracelet.loop.kind"), f.Kind)
	a.str(attribute.Key("tracelet.loop.severity"), severity(f.Severity))
	a.str(attribute.Key("tracelet.loop.subject"), truncate(f.Subject(), maxText))
	a.str(attribute.Key("tracelet.loop.message"), truncate(f.Message, maxText))
	if len(f.Paths) > 0 {
		paths := f.Paths
		if len(paths) > maxPaths {
			paths = paths[:maxPaths]
		}
		a.strs(attribute.Key("tracelet.loop.paths"), paths)
	}
	return a.items
}

func ruleAttrs(f rules.Finding) []attribute.KeyValue {
	var a kv
	a.str(attribute.Key("tracelet.rule.name"), f.Rule)
	a.str(attribute.Key("tracelet.rule.detail"), truncate(f.Detail, maxText))
	a.str(attribute.Key("tracelet.rule.message"), truncate(f.Message, maxText))
	if len(f.Paths) > 0 {
		paths := f.Paths
		if len(paths) > maxPaths {
			paths = paths[:maxPaths]
		}
		a.strs(attribute.Key("tracelet.rule.paths"), paths)
	}
	return a.items
}

func severity(s loops.Severity) string {
	switch s {
	case loops.High:
		return "high"
	case loops.Medium:
		return "medium"
	default:
		return ""
	}
}
