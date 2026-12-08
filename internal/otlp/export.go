package otlp

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/dyeyyyccc/tracelet/internal/report"
)

// Result is what one export did. A trace failure is the error from [Result.Err];
// metric and log failures are warnings, because a collector may accept traces
// only and the trace is the session.
type Result struct {
	Endpoint string
	Traces   error
	Metrics  error
	Logs     error
}

// Err is the trace export error, if the spans did not leave the process.
func (r Result) Err() error {
	if r.Traces == nil {
		return nil
	}
	return fmt.Errorf("traces: %w", r.Traces)
}

// Warnings are metric and log failures after the trace was accepted.
func (r Result) Warnings() []string {
	var out []string
	if r.Metrics != nil {
		out = append(out, "metrics: "+r.Metrics.Error())
	}
	if r.Logs != nil {
		out = append(out, "logs: "+r.Logs.Error())
	}
	return out
}

// Export sends r to an OTLP endpoint. Endpoint, headers, protocol and resource
// attributes come from s, filled by [Resolve], and from the standard
// OTEL_EXPORTER_OTLP_* / OTEL_RESOURCE_ATTRIBUTES / OTEL_SERVICE_NAME variables
// the SDK reads itself.
//
// http/json encodes traces as JSON. The metrics and logs exporters in the Go
// SDK speak protobuf only, so those two signals stay protobuf on HTTP.
func Export(ctx context.Context, rep *report.Report, s Settings) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	out := Result{Endpoint: s.Destination()}
	res, err := telemetryResource(ctx, s)
	if res == nil {
		out.Traces = err
		return out
	}
	sc, tracesErr := exportTraces(ctx, res, s, rep)
	out.Traces = tracesErr
	out.Metrics = exportMetricsSignal(ctx, res, s, rep)
	out.Logs = exportLogsSignal(ctx, res, sc, s, rep)
	return out
}

func telemetryResource(ctx context.Context, s Settings) (*resource.Resource, error) {
	name := s.DefaultService
	if name == "" {
		name = "tracelet"
	}
	attrs := []attribute.KeyValue{semconv.ServiceName(name)}
	if s.ServiceVersion != "" {
		attrs = append(attrs, semconv.ServiceVersion(s.ServiceVersion))
	}
	opts := []resource.Option{
		resource.WithAttributes(attrs...),
		resource.WithFromEnv(), // OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES
		resource.WithTelemetrySDK(),
	}
	if s.Service != "" {
		opts = append(opts, resource.WithAttributes(semconv.ServiceName(s.Service)))
	}
	res, err := resource.New(ctx, opts...)
	if res == nil {
		if err == nil {
			err = errors.New("otlp: empty resource")
		}
		return nil, err
	}
	return res, nil
}

type spanCapture struct {
	sdktrace.SpanExporter
	err error
}

func (c *spanCapture) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	err := c.SpanExporter.ExportSpans(ctx, spans)
	if err != nil {
		c.err = err
	}
	return err
}

func exportTraces(ctx context.Context, res *resource.Resource, s Settings, rep *report.Report) (trace.SpanContext, error) {
	exp, err := traceExporter(ctx, s)
	if err != nil {
		return trace.SpanContext{}, err
	}
	cap := &spanCapture{SpanExporter: exp}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithSyncer(cap),
	)
	tracer := tp.Tracer("github.com/dyeyyyccc/tracelet",
		trace.WithInstrumentationVersion(s.ServiceVersion),
		trace.WithSchemaURL(semconv.SchemaURL),
	)
	sc, recErr := Record(ctx, tracer, rep)
	shutErr := tp.Shutdown(ctx)
	err = errors.Join(recErr, cap.err, shutErr)
	return sc, err
}

func exportMetricsSignal(ctx context.Context, res *resource.Resource, s Settings, rep *report.Report) error {
	client, err := newMetricClient(ctx, s)
	if err != nil {
		return err
	}
	return exportMetrics(ctx, res, rep, client)
}

func exportLogsSignal(ctx context.Context, res *resource.Resource, sc trace.SpanContext, s Settings, rep *report.Report) error {
	client, err := newLogClient(ctx, s)
	if err != nil {
		return err
	}
	return exportLogs(ctx, res, sc, rep, client)
}

type wire struct {
	endpoint string
	headers  map[string]string
	json     bool
	grpc     bool
}

func (s Settings) wire(signalPath string) (wire, error) {
	w := wire{
		headers: s.Headers,
		grpc:    s.Protocol == ProtocolGRPC,
		json:    s.ProtocolExplicit && s.Protocol == ProtocolHTTPJSON,
	}
	if s.Endpoint == "" {
		return w, nil
	}
	if w.grpc {
		u, err := signalURL(s.Endpoint, "/v1/traces")
		if err != nil {
			return w, err
		}
		parsed, err := url.Parse(u)
		if err != nil {
			return w, err
		}
		parsed.Path, parsed.RawPath = "", ""
		w.endpoint = parsed.String()
		return w, nil
	}
	u, err := signalURL(s.Endpoint, signalPath)
	if err != nil {
		return w, err
	}
	w.endpoint = u
	return w, nil
}

func traceExporter(ctx context.Context, s Settings) (*otlptrace.Exporter, error) {
	w, err := s.wire("/v1/traces")
	if err != nil {
		return nil, err
	}
	if w.grpc {
		var opts []otlptracegrpc.Option
		if w.endpoint != "" {
			opts = append(opts, otlptracegrpc.WithEndpointURL(w.endpoint))
		}
		if len(w.headers) > 0 {
			opts = append(opts, otlptracegrpc.WithHeaders(w.headers))
		}
		opts = append(opts, otlptracegrpc.WithRetry(otlptracegrpc.RetryConfig{Enabled: false}))
		return otlptracegrpc.New(ctx, opts...)
	}
	var opts []otlptracehttp.Option
	if w.endpoint != "" {
		opts = append(opts, otlptracehttp.WithEndpointURL(w.endpoint))
	}
	if len(w.headers) > 0 {
		opts = append(opts, otlptracehttp.WithHeaders(w.headers))
	}
	if s.ProtocolExplicit {
		enc := otlptracehttp.EncodingProtobuf
		if w.json {
			enc = otlptracehttp.EncodingJSON
		}
		opts = append(opts, otlptracehttp.WithEncoding(enc))
	}
	opts = append(opts, otlptracehttp.WithRetry(otlptracehttp.RetryConfig{Enabled: false}))
	return otlptracehttp.New(ctx, opts...)
}

func newMetricClient(ctx context.Context, s Settings) (metricClient, error) {
	w, err := s.wire("/v1/metrics")
	if err != nil {
		return nil, err
	}
	if w.grpc {
		var opts []otlpmetricgrpc.Option
		if w.endpoint != "" {
			opts = append(opts, otlpmetricgrpc.WithEndpointURL(w.endpoint))
		}
		if len(w.headers) > 0 {
			opts = append(opts, otlpmetricgrpc.WithHeaders(w.headers))
		}
		opts = append(opts, otlpmetricgrpc.WithRetry(otlpmetricgrpc.RetryConfig{Enabled: false}))
		return otlpmetricgrpc.New(ctx, opts...)
	}
	var opts []otlpmetrichttp.Option
	if w.endpoint != "" {
		opts = append(opts, otlpmetrichttp.WithEndpointURL(w.endpoint))
	}
	if len(w.headers) > 0 {
		opts = append(opts, otlpmetrichttp.WithHeaders(w.headers))
	}
	opts = append(opts, otlpmetrichttp.WithRetry(otlpmetrichttp.RetryConfig{Enabled: false}))
	return otlpmetrichttp.New(ctx, opts...)
}

func newLogClient(ctx context.Context, s Settings) (logClient, error) {
	w, err := s.wire("/v1/logs")
	if err != nil {
		return nil, err
	}
	if w.grpc {
		var opts []otlploggrpc.Option
		if w.endpoint != "" {
			opts = append(opts, otlploggrpc.WithEndpointURL(w.endpoint))
		}
		if len(w.headers) > 0 {
			opts = append(opts, otlploggrpc.WithHeaders(w.headers))
		}
		opts = append(opts, otlploggrpc.WithRetry(otlploggrpc.RetryConfig{Enabled: false}))
		exp, err := otlploggrpc.New(ctx, opts...)
		if err != nil {
			return nil, err
		}
		return exp, nil
	}
	var opts []otlploghttp.Option
	if w.endpoint != "" {
		opts = append(opts, otlploghttp.WithEndpointURL(w.endpoint))
	}
	if len(w.headers) > 0 {
		opts = append(opts, otlploghttp.WithHeaders(w.headers))
	}
	opts = append(opts, otlploghttp.WithRetry(otlploghttp.RetryConfig{Enabled: false}))
	exp, err := otlploghttp.New(ctx, opts...)
	if err != nil {
		return nil, err
	}
	return exp, nil
}

// Confirm the log exporter satisfies the interface used by the processor.
var (
	_ sdklog.Exporter = (*otlploghttp.Exporter)(nil)
	_ sdklog.Exporter = (*otlploggrpc.Exporter)(nil)
)
