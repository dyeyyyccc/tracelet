package otlp

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Protocols the OTLP exporter understands. http/protobuf is the OpenTelemetry
// default and the one Maple's local ingest (port 4318) speaks.
const (
	ProtocolHTTPProtobuf = "http/protobuf"
	ProtocolHTTPJSON     = "http/json"
	ProtocolGRPC         = "grpc"
)

// Flag is the --otlp family of command-line flags.
type Flag struct {
	// Set reports whether the user passed --otlp or --otlp=false.
	Set bool
	// On is the value of --otlp.
	On bool
	// Endpoint is --otlp-endpoint, a base URL such as http://localhost:4318.
	Endpoint string
	// Protocol is --otlp-protocol.
	Protocol string
}

// Settings is a resolved export configuration. The zero value exports nothing.
type Settings struct {
	Enabled bool
	// Endpoint is an explicit base URL. Empty means the exporter reads
	// OTEL_EXPORTER_OTLP_ENDPOINT (SDK default https://localhost:4318).
	Endpoint string
	// Protocol is http/protobuf, http/json, or grpc.
	Protocol string
	// ProtocolExplicit forces Protocol for every signal. When it is false
	// the exporters keep the signal-specific OTEL_EXPORTER_OTLP_*_PROTOCOL
	// variables.
	ProtocolExplicit bool
	// Service overrides OTEL_SERVICE_NAME when set.
	Service string
	// DefaultService is service.name when the environment does not set one.
	DefaultService string
	ServiceVersion string
	// Headers are sent only when no OTEL_EXPORTER_OTLP_*HEADERS variable is
	// set, so those variables win.
	Headers map[string]string
}

// Destination is the endpoint a success message can print. Secrets in a URL
// userinfo are not included.
func (s Settings) Destination() string {
	raw := s.Endpoint
	if raw == "" {
		raw = os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	}
	if raw == "" {
		if s.Protocol == ProtocolGRPC {
			return "https://localhost:4317"
		}
		return "https://localhost:4318"
	}
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}

// ConfigPath is the user config file: $TRACELET_CONFIG, otherwise
// $XDG_CONFIG_HOME/tracelet/config.yml, otherwise ~/.config/tracelet/config.yml.
func ConfigPath() (string, error) {
	if p := os.Getenv("TRACELET_CONFIG"); p != "" {
		return p, nil
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "tracelet", "config.yml"), nil
}

type fileConfig struct {
	Export exportFile `yaml:"export"`
}

type exportFile struct {
	OTLP        bool              `yaml:"otlp"`
	Endpoint    string            `yaml:"endpoint"`
	Protocol    string            `yaml:"protocol"`
	ServiceName string            `yaml:"service_name"`
	Headers     map[string]string `yaml:"headers"`
}

// Resolve decides whether to export and where.
//
// exportCmd is true for `tracelet export`, which sends OTLP unless the user
// passed --otlp=false. run and watch stay quiet unless a flag, TRACELET_OTLP,
// or export.otlp turns them on.
//
// Precedence for the switch is the flag, then TRACELET_OTLP, then the config
// file. For the endpoint, protocol and service name, a flag wins, then the
// standard OTEL_EXPORTER_OTLP_* / OTEL_SERVICE_NAME variables, then the file.
func Resolve(flag Flag, exportCmd bool) (Settings, error) {
	file, path, err := loadConfig()
	if err != nil {
		return Settings{}, err
	}
	_ = path

	s := Settings{
		Protocol:       ProtocolHTTPProtobuf,
		DefaultService: "tracelet",
	}
	if file.Export.ServiceName != "" {
		s.DefaultService = file.Export.ServiceName
	}

	enabled, err := enabledFrom(flag, exportCmd, file.Export.OTLP)
	if err != nil {
		return Settings{}, err
	}
	s.Enabled = enabled

	if err := applyEndpoint(&s, flag, file.Export); err != nil {
		return Settings{}, err
	}
	if err := applyProtocol(&s, flag, file.Export); err != nil {
		return Settings{}, err
	}
	if !envHeadersSet() && len(file.Export.Headers) > 0 {
		s.Headers = copyHeaders(file.Export.Headers)
	}
	return s, nil
}

func enabledFrom(flag Flag, exportCmd, fileOn bool) (bool, error) {
	if flag.Set {
		return flag.On, nil
	}
	if exportCmd {
		return true, nil
	}
	on, ok, err := envBool("TRACELET_OTLP")
	if err != nil {
		return false, err
	}
	if ok {
		return on, nil
	}
	return fileOn, nil
}

func applyEndpoint(s *Settings, flag Flag, file exportFile) error {
	switch {
	case flag.Endpoint != "":
		if _, err := signalURL(flag.Endpoint, "/v1/traces"); err != nil {
			return err
		}
		s.Endpoint = flag.Endpoint
	case os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != "":
		// The SDK reads the variable. Leave Endpoint empty so it can.
	case file.Endpoint != "":
		if _, err := signalURL(file.Endpoint, "/v1/traces"); err != nil {
			return fmt.Errorf("config endpoint: %w", err)
		}
		s.Endpoint = file.Endpoint
	}
	return nil
}

func applyProtocol(s *Settings, flag Flag, file exportFile) error {
	switch {
	case flag.Protocol != "":
		p, err := normalizeProtocol(flag.Protocol)
		if err != nil {
			return err
		}
		s.Protocol, s.ProtocolExplicit = p, true
	case envProtocol() != "":
		p, err := normalizeProtocol(envProtocol())
		if err != nil {
			return err
		}
		// Not explicit: HTTP exporters still honour per-signal protocol variables.
		s.Protocol = p
	case file.Protocol != "":
		p, err := normalizeProtocol(file.Protocol)
		if err != nil {
			return fmt.Errorf("config protocol: %w", err)
		}
		s.Protocol, s.ProtocolExplicit = p, true
	}
	return nil
}

// envProtocol is the protocol used to choose HTTP or gRPC. A single
// OTEL_EXPORTER_OTLP_PROTOCOL applies to every signal. Per-signal variables
// may narrow it only when they agree; a mix of grpc and http is rejected
// because one export uses one transport.
func envProtocol() string {
	general := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL"))
	signals := []string{
		os.Getenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL"),
		os.Getenv("OTEL_EXPORTER_OTLP_METRICS_PROTOCOL"),
		os.Getenv("OTEL_EXPORTER_OTLP_LOGS_PROTOCOL"),
	}
	var specific string
	for _, raw := range signals {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if specific == "" {
			specific = v
			continue
		}
		if !strings.EqualFold(specific, v) {
			return "invalid-mix:" + specific + "/" + v
		}
	}
	if general != "" {
		return general
	}
	return specific
}

func normalizeProtocol(p string) (string, error) {
	if strings.HasPrefix(p, "invalid-mix:") {
		return "", errors.New("OTLP signal protocols disagree; set OTEL_EXPORTER_OTLP_PROTOCOL to http/protobuf, http/json, or grpc")
	}
	switch strings.ToLower(strings.TrimSpace(p)) {
	case ProtocolHTTPProtobuf, "http_protobuf":
		return ProtocolHTTPProtobuf, nil
	case ProtocolHTTPJSON, "http_json":
		return ProtocolHTTPJSON, nil
	case ProtocolGRPC:
		return ProtocolGRPC, nil
	default:
		return "", fmt.Errorf("unknown OTLP protocol %q (use http/protobuf, http/json, or grpc)", p)
	}
}

func envHeadersSet() bool {
	for _, k := range []string{
		"OTEL_EXPORTER_OTLP_HEADERS",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS",
		"OTEL_EXPORTER_OTLP_METRICS_HEADERS",
		"OTEL_EXPORTER_OTLP_LOGS_HEADERS",
	} {
		if strings.TrimSpace(os.Getenv(k)) != "" {
			return true
		}
	}
	return false
}

func envBool(key string) (value, ok bool, err error) {
	v, exists := os.LookupEnv(key)
	v = strings.TrimSpace(v)
	if !exists || v == "" {
		return false, false, nil
	}
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true, true, nil
	case "0", "false", "no", "off":
		return false, true, nil
	default:
		return false, true, fmt.Errorf("%s=%q is not a boolean (use 1 or 0)", key, v)
	}
}

func copyHeaders(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func loadConfig() (fileConfig, string, error) {
	path, err := ConfigPath()
	if err != nil || path == "" {
		return fileConfig{}, "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return fileConfig{}, path, nil
	}
	if err != nil {
		return fileConfig{}, path, err
	}
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	var cfg fileConfig
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return fileConfig{}, path, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, path, nil
}

// signalURL appends an OTLP signal path (/v1/traces, /v1/metrics, /v1/logs)
// to a base URL, matching OTEL_EXPORTER_OTLP_ENDPOINT. A URL that already
// ends in a signal path is rewritten to signalPath.
func signalURL(base, signalPath string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("OTLP endpoint %q must be an http or https URL", base)
	}
	if u.User != nil {
		return "", fmt.Errorf("OTLP endpoint %q must not include a username or password; use OTEL_EXPORTER_OTLP_HEADERS", base)
	}
	p := strings.TrimRight(u.Path, "/")
	for _, suffix := range []string{"/v1/traces", "/v1/metrics", "/v1/logs"} {
		if strings.HasSuffix(p, suffix) {
			p = strings.TrimSuffix(p, suffix)
			break
		}
	}
	p = strings.TrimRight(p, "/")
	u.Path = p + signalPath
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}
