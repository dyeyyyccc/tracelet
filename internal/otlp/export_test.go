package otlp

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	colotlp "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetric "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

type collector struct {
	mu        sync.Mutex
	traces    int
	metrics   int
	logs      int
	auth      string
	jsonBody  string
	spans     []*coltrace.ExportTraceServiceRequest
	metricReq *colmetric.ExportMetricsServiceRequest
	logReq    *colotlp.ExportLogsServiceRequest
}

func (c *collector) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := readRequest(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if auth := r.Header.Get("Authorization"); auth != "" {
			c.auth = auth
		}
		switch r.URL.Path {
		case "/v1/traces":
			c.traces++
			if r.Header.Get("Content-Type") == "application/json" {
				c.jsonBody = string(body)
				break
			}
			var req coltrace.ExportTraceServiceRequest
			if err := proto.Unmarshal(body, &req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			c.spans = append(c.spans, &req)
		case "/v1/metrics":
			c.metrics++
			var req colmetric.ExportMetricsServiceRequest
			if err := proto.Unmarshal(body, &req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			c.metricReq = &req
		case "/v1/logs":
			c.logs++
			var req colotlp.ExportLogsServiceRequest
			if err := proto.Unmarshal(body, &req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			c.logReq = &req
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	})
}

func readRequest(r *http.Request) ([]byte, error) {
	var reader io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		reader = gz
	}
	return io.ReadAll(reader)
}

func TestExportOTLP(t *testing.T) {
	clearExportEnv(t)
	c := &collector{}
	srv := httptest.NewServer(c.handler())
	t.Cleanup(srv.Close)

	start := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	code := 0
	cost := 0.05
	rep := &report.Report{
		Session: &store.Session{
			ID: 4, Repo: "/repos/demo", Label: "wire", StartedAt: start, EndedAt: &end,
			ExitCode: &code, Command: []string{"claude"}, CostUSD: &cost, FilesChanged: 0,
		},
		Actions: []store.Action{{
			Seq: 1, Agent: "claude-code", At: start.Add(time.Second), Kind: transcript.Command,
			Tool: "Bash", Summary: "go test", Duration: time.Second,
		}},
		Transcripts: []store.Transcript{{Agent: "claude-code", Models: []string{"claude-sonnet"}, Output: 10, CostUSD: &cost}},
	}
	res := Export(context.Background(), rep, Settings{
		Enabled:          true,
		Endpoint:         srv.URL,
		Protocol:         ProtocolHTTPProtobuf,
		ProtocolExplicit: true,
		Service:          "tracelet-test",
		Headers:          map[string]string{"Authorization": "Bearer test-key"},
	})
	if err := res.Err(); err != nil {
		t.Fatal(err)
	}
	if w := res.Warnings(); len(w) > 0 {
		t.Fatal(w)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.traces == 0 || c.metrics == 0 || c.logs == 0 {
		t.Fatalf("requests traces=%d metrics=%d logs=%d", c.traces, c.metrics, c.logs)
	}
	if c.auth != "Bearer test-key" {
		t.Fatalf("auth = %q", c.auth)
	}
	var traceID []byte
	var sawSession bool
	var service string
	for _, req := range c.spans {
		for _, rs := range req.GetResourceSpans() {
			for _, attr := range rs.GetResource().GetAttributes() {
				if attr.GetKey() == "service.name" {
					service = attr.GetValue().GetStringValue()
				}
			}
			for _, ss := range rs.GetScopeSpans() {
				for _, sp := range ss.GetSpans() {
					if sp.GetName() == "invoke_agent claude-code" {
						sawSession = true
						traceID = sp.GetTraceId()
					}
				}
			}
		}
	}
	if !sawSession || len(traceID) == 0 {
		t.Fatal("session span did not arrive")
	}
	if service != "tracelet-test" {
		t.Fatalf("service.name = %q", service)
	}
	if c.metricReq == nil || len(c.metricReq.GetResourceMetrics()) == 0 {
		t.Fatal("no metrics")
	}
	var names []string
	for _, rm := range c.metricReq.GetResourceMetrics() {
		for _, sm := range rm.GetScopeMetrics() {
			for _, m := range sm.GetMetrics() {
				names = append(names, m.GetName())
			}
		}
	}
	wantMetric := map[string]bool{
		"gen_ai.client.token.usage":        false,
		"gen_ai.client.operation.duration": false,
		"tracelet.sessions":                false,
		"tracelet.session.cost":            false,
		"tracelet.commands":                false,
	}
	for _, n := range names {
		if _, ok := wantMetric[n]; ok {
			wantMetric[n] = true
		}
	}
	for n, ok := range wantMetric {
		if !ok {
			t.Errorf("missing metric %s (got %v)", n, names)
		}
	}
	var linked bool
	for _, rl := range c.logReq.GetResourceLogs() {
		for _, sl := range rl.GetScopeLogs() {
			for _, rec := range sl.GetLogRecords() {
				if string(rec.GetTraceId()) == string(traceID) && len(rec.GetSpanId()) > 0 {
					linked = true
				}
			}
		}
	}
	if !linked {
		t.Fatal("logs were not correlated with the session trace")
	}
}

func TestExportHTTPJSONTraces(t *testing.T) {
	clearExportEnv(t)
	c := &collector{}
	srv := httptest.NewServer(c.handler())
	t.Cleanup(srv.Close)
	start := time.Now().Add(-time.Second)
	end := time.Now()
	code := 0
	rep := &report.Report{Session: &store.Session{ID: 1, StartedAt: start, EndedAt: &end, ExitCode: &code}}
	res := Export(context.Background(), rep, Settings{
		Endpoint: srv.URL, Protocol: ProtocolHTTPJSON, ProtocolExplicit: true, DefaultService: "tracelet",
	})
	if err := res.Err(); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.jsonBody == "" || !strings.Contains(c.jsonBody, "invoke_agent") {
		t.Fatalf("json body = %q", c.jsonBody)
	}
}
