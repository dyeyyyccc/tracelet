package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/dyeyyyccc/tracelet/internal/otlp"
	"github.com/dyeyyyccc/tracelet/internal/report"
	"github.com/dyeyyyccc/tracelet/internal/store"
)

// otlpFlagSet is the --otlp family shared by run, watch and export.
type otlpFlagSet struct {
	on       bool
	endpoint string
	protocol string
}

func (f *otlpFlagSet) add(c *cobra.Command, defaultOn bool) {
	usage := "export this session as OpenTelemetry (OTLP) when it ends (also TRACELET_OTLP=1, or export.otlp in the config file)"
	if defaultOn {
		usage = "send the session as OpenTelemetry (OTLP)"
	}
	c.Flags().BoolVar(&f.on, "otlp", defaultOn, usage)
	c.Flags().StringVar(&f.endpoint, "otlp-endpoint", "", "OTLP endpoint (overrides OTEL_EXPORTER_OTLP_ENDPOINT)")
	c.Flags().StringVar(&f.protocol, "otlp-protocol", "", "OTLP protocol: http/protobuf, http/json, or grpc (overrides OTEL_EXPORTER_OTLP_PROTOCOL)")
}

func otlpSettings(cmd *cobra.Command, f *otlpFlagSet, exportCmd bool) (otlp.Settings, error) {
	s, err := otlp.Resolve(otlp.Flag{
		Set:      cmd.Flags().Changed("otlp"),
		On:       f.on,
		Endpoint: f.endpoint,
		Protocol: f.protocol,
	}, exportCmd)
	if err != nil {
		return otlp.Settings{}, err
	}
	s.ServiceVersion = Version
	return s, nil
}

func newExportCmd() *cobra.Command {
	flags := &otlpFlagSet{}
	c := &cobra.Command{
		Use:   "export [session-id]",
		Short: "Export a recorded session as OpenTelemetry (OTLP)",
		Long: "Sends one recorded session to an OTLP collector as traces, metrics and logs.\n" +
			"Nothing is sent until you run this command, pass --otlp to run or watch, set\n" +
			"TRACELET_OTLP=1, or set export.otlp in the config file.\n\n" +
			"The endpoint, headers and protocol come from the standard OTEL_EXPORTER_OTLP_*\n" +
			"environment variables. OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES are copied\n" +
			"onto the resource. http/protobuf is the default, which is what `maple start`\n" +
			"speaks on http://localhost:4318.",
		Example: `  OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 tracelet export --otlp
  tracelet export --otlp 3
  tracelet export --otlp --otlp-endpoint https://ingest.maple.dev`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			settings, err := otlpSettings(cmd, flags, true)
			if err != nil {
				return err
			}
			if !settings.Enabled {
				return errors.New("nothing to export (pass --otlp)")
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			sess, err := resolveSession(st, args)
			if err != nil {
				return err
			}
			return exportSession(st, sess.ID, settings)
		},
	}
	flags.add(c, true)
	return c
}

// exportSession loads a saved session and sends it. A returned error means the
// traces did not leave the machine. Metric and log problems are printed and
// do not fail the command: the trace is the session.
func exportSession(st *store.Store, id int64, settings otlp.Settings) error {
	sess, err := st.Get(id)
	if err != nil {
		return err
	}
	rep, err := report.Load(st, sess)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	res := otlp.Export(ctx, rep, settings)
	if err := res.Err(); err != nil {
		return fmt.Errorf("otlp export: %w", err)
	}
	fmt.Fprintf(os.Stderr, "tracelet: exported session #%d as OTLP to %s\n", id, settings.Destination())
	for _, w := range res.Warnings() {
		fmt.Fprintf(os.Stderr, "tracelet: otlp export: %s\n", w)
	}
	return nil
}
