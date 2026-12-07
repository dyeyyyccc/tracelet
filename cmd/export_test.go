package cmd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dyeyyyccc/tracelet/internal/store"
	"github.com/dyeyyyccc/tracelet/internal/transcript"
)

func TestExportCommandSendsOTLP(t *testing.T) {
	var traces, metrics, logs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/traces":
			traces.Add(1)
		case "/v1/metrics":
			metrics.Add(1)
		case "/v1/logs":
			logs.Add(1)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	t.Setenv("TRACELET_DB", filepath.Join(t.TempDir(), "tracelet.db"))
	t.Setenv("TRACELET_CONFIG", filepath.Join(t.TempDir(), "no-config.yml"))
	t.Setenv("TRACELET_OTLP", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer%20test-key")
	for _, k := range []string{
		"OTEL_EXPORTER_OTLP_TRACES_PROTOCOL",
		"OTEL_EXPORTER_OTLP_METRICS_PROTOCOL",
		"OTEL_EXPORTER_OTLP_LOGS_PROTOCOL",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS",
		"OTEL_EXPORTER_OTLP_METRICS_HEADERS",
		"OTEL_EXPORTER_OTLP_LOGS_HEADERS",
		"OTEL_SERVICE_NAME",
	} {
		t.Setenv(k, "")
	}

	st, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-time.Minute)
	sess := &store.Session{
		Repo: t.TempDir(), Cwd: t.TempDir(), Command: []string{"claude"},
		Label: "export me", StartedAt: start, BeforeSHA: "",
	}
	if err := st.Start(sess); err != nil {
		t.Fatal(err)
	}
	end := time.Now()
	code := 0
	sess.EndedAt, sess.ExitCode = &end, &code
	if err := st.Finish(sess, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTranscripts(sess.ID, []store.Transcript{{
		Agent: "claude-code", Models: []string{"claude-sonnet"}, Output: 12,
	}}, []store.Action{{
		Agent: "claude-code", At: start.Add(time.Second), Kind: transcript.Command,
		Tool: "Bash", Summary: "go test", Duration: time.Second,
	}}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	c := newExportCmd()
	c.SetArgs([]string{"--otlp", "--otlp-endpoint", srv.URL, "--otlp-protocol", "http/protobuf", fmt.Sprint(sess.ID)})
	c.SetOut(os.Stdout)
	c.SetErr(os.Stderr)
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	if traces.Load() == 0 || metrics.Load() == 0 || logs.Load() == 0 {
		t.Fatalf("OTLP requests traces=%d metrics=%d logs=%d", traces.Load(), metrics.Load(), logs.Load())
	}
}

func TestRunDoesNotExportByDefault(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	repo := t.TempDir()
	gitCmd := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitCmd("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd("add", ".")
	gitCmd("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "init")
	t.Chdir(repo)
	t.Setenv("TRACELET_DB", filepath.Join(t.TempDir(), "tracelet.db"))
	t.Setenv("TRACELET_CONFIG", filepath.Join(t.TempDir(), "no-config.yml"))
	t.Setenv("TRACELET_OTLP", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "")

	c := newRunCmd()
	c.SetArgs([]string{"--alerts", "off", "--", "true"})
	c.SetOut(os.Stdout)
	c.SetErr(os.Stderr)
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("run dialed the OTLP endpoint %d times with export left off", n)
	}
}

func TestRunExportsWhenOtlpIsSet(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/traces" {
			hits.Add(1)
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	repo := t.TempDir()
	gitCmd := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitCmd("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd("add", ".")
	gitCmd("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "init")
	t.Chdir(repo)
	t.Setenv("TRACELET_DB", filepath.Join(t.TempDir(), "tracelet.db"))
	t.Setenv("TRACELET_CONFIG", filepath.Join(t.TempDir(), "no-config.yml"))
	t.Setenv("TRACELET_OTLP", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "")

	c := newRunCmd()
	c.SetArgs([]string{"--alerts", "off", "--otlp", "--otlp-endpoint", srv.URL, "--otlp-protocol", "http/protobuf", "--", "true"})
	c.SetOut(os.Stdout)
	c.SetErr(os.Stderr)
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	if hits.Load() == 0 {
		t.Fatal("run --otlp did not send traces")
	}
}
