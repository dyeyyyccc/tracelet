package otlp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/semconv/v1.41.0/genaiconv"
	"go.opentelemetry.io/otel/trace"

	"github.com/dyeyyyccc/tracelet/internal/loops"
	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

// metricClient is what Export needs from an OTLP metric exporter.
type metricClient interface {
	Temporality(sdkmetric.InstrumentKind) metricdata.Temporality
	Aggregation(sdkmetric.InstrumentKind) sdkmetric.Aggregation
	Export(context.Context, *metricdata.ResourceMetrics) error
	Shutdown(context.Context) error
}

// exportMetrics sends one snapshot of the session: token usage, how long it
// ran, what it cost, and how many commands failed. Durations and token counts
// use the gen_ai client semantic conventions.
func exportMetrics(ctx context.Context, res *resource.Resource, r *report.Report, client metricClient) error {
	reader := sdkmetric.NewManualReader(
		sdkmetric.WithTemporalitySelector(client.Temporality),
		sdkmetric.WithAggregationSelector(client.Aggregation),
	)
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader), sdkmetric.WithResource(res))
	defer provider.Shutdown(ctx)

	if err := recordMetrics(ctx, provider.Meter("github.com/dyeyyyccc/tracelet"), r); err != nil {
		return err
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		return err
	}
	if err := client.Export(ctx, &rm); err != nil {
		return err
	}
	return client.Shutdown(ctx)
}

func recordMetrics(ctx context.Context, meter metric.Meter, r *report.Report) error {
	agent := sessionAgent(r)
	model, _ := sessionModels(r)
	provider := providerOf(agent)
	if provider == "" {
		provider = "unknown"
	}
	prov := genaiconv.ProviderNameAttr(provider)

	usage, err := genaiconv.NewClientTokenUsage(meter, metric.WithExplicitBucketBoundaries(
		1, 100, 1_000, 10_000, 50_000, 100_000, 500_000, 1_000_000,
	))
	if err != nil {
		return err
	}
	duration, err := genaiconv.NewClientOperationDuration(meter, metric.WithExplicitBucketBoundaries(
		1, 5, 15, 30, 60, 120, 300, 600, 1800, 3600, 7200,
	))
	if err != nil {
		return err
	}
	var extra []attribute.KeyValue
	if model != "" {
		extra = append(extra, usage.AttrRequestModel(model))
	}
	if agent != "" {
		extra = append(extra, attribute.String("gen_ai.agent.name", agent))
	}
	u := sessionUsage(r)
	recordTokens(ctx, usage, u, prov, extra)

	secs := r.Session.Duration().Seconds()
	if secs < 0 {
		secs = 0
	}
	duration.Record(ctx, secs, genaiconv.OperationNameInvokeAgent, prov, extra...)

	sessions, err := meter.Int64Counter("tracelet.sessions",
		metric.WithDescription("Coding-agent sessions exported by tracelet."))
	if err != nil {
		return err
	}
	sessions.Add(ctx, 1, metric.WithAttributes(extra...))

	if r.Session.CostUSD != nil {
		cost, err := meter.Float64Counter("tracelet.session.cost",
			metric.WithUnit("usd"),
			metric.WithDescription("Cost reported by the coding agent, in US dollars."))
		if err != nil {
			return err
		}
		cost.Add(ctx, *r.Session.CostUSD, metric.WithAttributes(extra...))
	}
	if r.Session.FilesChanged > 0 {
		files, err := meter.Int64Counter("tracelet.session.files",
			metric.WithDescription("Files changed during an exported coding-agent session."))
		if err != nil {
			return err
		}
		files.Add(ctx, int64(r.Session.FilesChanged), metric.WithAttributes(extra...))
	}

	var failedN, okN int64
	for _, a := range r.Actions {
		if a.Kind != transcript.Command {
			continue
		}
		if failed(a) {
			failedN++
		} else {
			okN++
		}
	}
	if failedN+okN > 0 {
		cmds, err := meter.Int64Counter("tracelet.commands",
			metric.WithDescription("Shell commands a coding agent ran during an exported session."))
		if err != nil {
			return err
		}
		if okN > 0 {
			cmds.Add(ctx, okN, metric.WithAttributes(append(extra, attribute.Bool("tracelet.command.failed", false))...))
		}
		if failedN > 0 {
			cmds.Add(ctx, failedN, metric.WithAttributes(append(extra, attribute.Bool("tracelet.command.failed", true))...))
		}
	}
	return nil
}

func recordTokens(ctx context.Context, usage genaiconv.ClientTokenUsage, u transcript.Usage, provider genaiconv.ProviderNameAttr, extra []attribute.KeyValue) {
	type pair struct {
		n    int64
		kind genaiconv.TokenTypeAttr
	}
	// Input here is the uncached prompt count. Cached tokens are recorded
	// separately so a sum of gen_ai.token.type=input is not mixed with cache.
	for _, p := range []pair{
		{u.Input, genaiconv.TokenTypeInput},
		{u.Output, genaiconv.TokenTypeOutput},
		{u.CacheRead, genaiconv.TokenTypeAttr("cache_read")},
		{u.CacheWrite, genaiconv.TokenTypeAttr("cache_write")},
	} {
		if p.n <= 0 {
			continue
		}
		usage.Record(ctx, p.n, genaiconv.OperationNameInvokeAgent, provider, p.kind, extra...)
	}
}

// logClient is what Export needs from an OTLP log exporter.
type logClient interface {
	Export(context.Context, []sdklog.Record) error
	Shutdown(context.Context) error
	ForceFlush(context.Context) error
}

type logCapture struct {
	logClient
	err error
}

func (c *logCapture) Export(ctx context.Context, records []sdklog.Record) error {
	err := c.logClient.Export(ctx, records)
	if err != nil {
		c.err = err
	}
	return err
}

// exportLogs writes one record per loop and broken rule, plus a one-line
// summary of the session. Records carry the session span's trace id so a
// backend can jump from the log to the trace.
func exportLogs(ctx context.Context, res *resource.Resource, sc trace.SpanContext, r *report.Report, client logClient) error {
	cap := &logCapture{logClient: client}
	provider := sdklog.NewLoggerProvider(
		sdklog.WithResource(res),
		sdklog.WithProcessor(sdklog.NewSimpleProcessor(cap)),
	)
	logger := provider.Logger("github.com/dyeyyyccc/tracelet")
	ctx = trace.ContextWithSpanContext(ctx, sc)
	emitSummary(ctx, logger, r)
	for _, f := range r.Loops.Findings {
		emitLog(ctx, logger, f.At, loopSeverity(f.Severity), f.String(), loopAttrs(f), r)
	}
	for _, f := range r.Rules {
		body := f.Rule + ": " + f.String()
		emitLog(ctx, logger, time.Time{}, log.SeverityWarn, body, ruleAttrs(f), r)
	}
	err := provider.Shutdown(ctx)
	if cap.err != nil {
		err = fmt.Errorf("%w", errorsJoin(err, cap.err))
	}
	return err
}

func emitSummary(ctx context.Context, logger log.Logger, r *report.Report) {
	s := r.Session
	var b strings.Builder
	fmt.Fprintf(&b, "session #%d", s.ID)
	if s.Label != "" {
		fmt.Fprintf(&b, " %s", truncate(s.Label, 120))
	}
	if s.ExitCode != nil {
		fmt.Fprintf(&b, " finished, exit %d", *s.ExitCode)
	} else {
		b.WriteString(" exported while unfinished")
	}
	if s.FilesChanged > 0 {
		fmt.Fprintf(&b, ", %d files %+d -%d", s.FilesChanged, s.Insertions, s.Deletions)
	}
	if s.CostUSD != nil {
		fmt.Fprintf(&b, ", $%.4f", *s.CostUSD)
	}
	var extra []attribute.KeyValue
	if agent := sessionAgent(r); agent != "" {
		extra = append(extra, attribute.String("gen_ai.agent.name", agent))
	}
	emitLog(ctx, logger, s.StartedAt, log.SeverityInfo, b.String(), extra, r)
}

func emitLog(ctx context.Context, logger log.Logger, at time.Time, sev log.Severity, body string, attrs []attribute.KeyValue, r *report.Report) {
	var rec log.Record
	if at.IsZero() {
		at = r.Session.StartedAt
	}
	rec.SetTimestamp(at)
	rec.SetSeverity(sev)
	rec.SetSeverityText(severityText(sev))
	rec.SetBody(attribute.StringValue(truncate(body, maxText)))
	rec.AddAttributes(attribute.Int64("tracelet.session.id", r.Session.ID))
	if r.Session.Label != "" {
		rec.AddAttributes(attribute.String("tracelet.session.label", truncate(r.Session.Label, maxText)))
	}
	rec.AddAttributes(attrs...)
	logger.Emit(ctx, rec)
}

func loopSeverity(s loops.Severity) log.Severity {
	if s == loops.High {
		return log.SeverityError
	}
	return log.SeverityWarn
}

func severityText(s log.Severity) string {
	switch {
	case s >= log.SeverityError:
		return "ERROR"
	case s >= log.SeverityWarn:
		return "WARN"
	default:
		return "INFO"
	}
}

func errorsJoin(errs ...error) error {
	var out error
	for _, err := range errs {
		if err == nil {
			continue
		}
		if out == nil {
			out = err
		} else {
			out = fmt.Errorf("%v; %w", out, err)
		}
	}
	return out
}
