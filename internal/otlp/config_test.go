package otlp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func clearExportEnv(t *testing.T) {
	t.Helper()
	t.Setenv("TRACELET_CONFIG", filepath.Join(t.TempDir(), "missing.yml"))
	t.Setenv("TRACELET_OTLP", "")
	for _, k := range []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_EXPORTER_OTLP_PROTOCOL",
		"OTEL_EXPORTER_OTLP_TRACES_PROTOCOL",
		"OTEL_EXPORTER_OTLP_METRICS_PROTOCOL",
		"OTEL_EXPORTER_OTLP_LOGS_PROTOCOL",
		"OTEL_EXPORTER_OTLP_HEADERS",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS",
		"OTEL_EXPORTER_OTLP_METRICS_HEADERS",
		"OTEL_EXPORTER_OTLP_LOGS_HEADERS",
		"OTEL_SERVICE_NAME",
	} {
		t.Setenv(k, "")
	}
}

func TestResolveStaysOffByDefault(t *testing.T) {
	clearExportEnv(t)
	s, err := Resolve(Flag{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if s.Enabled {
		t.Fatal("export enabled with no flag, env, or config")
	}
	if s.Protocol != ProtocolHTTPProtobuf {
		t.Fatalf("protocol = %s", s.Protocol)
	}
	if s.DefaultService != "tracelet" {
		t.Fatalf("service = %s", s.DefaultService)
	}
}

func TestResolvePrecedence(t *testing.T) {
	clearExportEnv(t)
	path := filepath.Join(t.TempDir(), "config.yml")
	body := []byte("export:\n  otlp: true\n  endpoint: http://config.example:4318\n  protocol: grpc\n  service_name: from-file\n  headers:\n    Authorization: Bearer from-file\n")
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACELET_CONFIG", path)

	s, err := Resolve(Flag{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Enabled || s.Endpoint != "http://config.example:4318" || s.Protocol != ProtocolGRPC || !s.ProtocolExplicit {
		t.Fatalf("config: %+v", s)
	}
	if s.DefaultService != "from-file" {
		t.Fatalf("service = %s", s.DefaultService)
	}
	if s.Headers["Authorization"] != "Bearer from-file" {
		t.Fatalf("headers = %#v", s.Headers)
	}

	t.Setenv("TRACELET_OTLP", "0")
	s, err = Resolve(Flag{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if s.Enabled {
		t.Fatal("TRACELET_OTLP=0 should override the config file")
	}

	t.Setenv("TRACELET_OTLP", "1")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://env.example:4318")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/json")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer env")
	s, err = Resolve(Flag{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Enabled || s.Endpoint != "" || s.Protocol != ProtocolHTTPJSON || s.ProtocolExplicit {
		t.Fatalf("env: %+v", s)
	}
	if s.Headers != nil {
		t.Fatal("config headers must not override OTEL_EXPORTER_OTLP_HEADERS")
	}

	s, err = Resolve(Flag{Set: true, On: false, Endpoint: "http://flag.example:4318", Protocol: "http/protobuf"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if s.Enabled || s.Endpoint != "http://flag.example:4318" || s.Protocol != ProtocolHTTPProtobuf || !s.ProtocolExplicit {
		t.Fatalf("flag: %+v", s)
	}

	s, err = Resolve(Flag{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Enabled {
		t.Fatal("tracelet export sends OTLP without an extra switch")
	}
	s, err = Resolve(Flag{Set: true, On: false}, true)
	if err != nil {
		t.Fatal(err)
	}
	if s.Enabled {
		t.Fatal("--otlp=false on export should disable it")
	}
}

func TestResolveRejectsBadValues(t *testing.T) {
	clearExportEnv(t)
	if _, err := Resolve(Flag{Protocol: "mqtt"}, false); err == nil {
		t.Fatal("expected unknown protocol")
	}
	if _, err := Resolve(Flag{Endpoint: "localhost:4318"}, false); err == nil {
		t.Fatal("expected endpoint without a scheme")
	}
	if _, err := Resolve(Flag{Endpoint: "http://user:secret@localhost:4318"}, false); err == nil || !strings.Contains(err.Error(), "password") {
		t.Fatalf("userinfo error = %v", err)
	}
	t.Setenv("TRACELET_OTLP", "maybe")
	if _, err := Resolve(Flag{}, false); err == nil {
		t.Fatal("expected bad TRACELET_OTLP")
	}

	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte("export:\n  otlx: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACELET_CONFIG", path)
	t.Setenv("TRACELET_OTLP", "")
	if _, err := Resolve(Flag{}, false); err == nil {
		t.Fatal("expected unknown config field")
	}
}

func TestSignalURL(t *testing.T) {
	cases := []struct{ base, signal, want string }{
		{"http://localhost:4318", "/v1/traces", "http://localhost:4318/v1/traces"},
		{"http://localhost:4318/", "/v1/metrics", "http://localhost:4318/v1/metrics"},
		{"https://ingest.maple.dev", "/v1/logs", "https://ingest.maple.dev/v1/logs"},
		{"http://localhost:4318/v1/traces", "/v1/metrics", "http://localhost:4318/v1/metrics"},
		{"http://collector:4318/otlp", "/v1/traces", "http://collector:4318/otlp/v1/traces"},
	}
	for _, tc := range cases {
		got, err := signalURL(tc.base, tc.signal)
		if err != nil || got != tc.want {
			t.Errorf("signalURL(%q, %q) = %q, %v; want %q", tc.base, tc.signal, got, err, tc.want)
		}
	}
}

func TestEnvProtocolMix(t *testing.T) {
	clearExportEnv(t)
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "grpc")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_PROTOCOL", "http/protobuf")
	if _, err := Resolve(Flag{}, false); err == nil {
		t.Fatal("expected disagreeing signal protocols to fail")
	}
}
