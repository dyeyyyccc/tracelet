// Package otlp exports a recorded tracelet session as OpenTelemetry
// traces, metrics and logs over OTLP.
//
// Nothing in this package opens a connection unless [Export] is called.
// tracelet calls it only after an explicit opt-in: tracelet export,
// --otlp on run or watch, TRACELET_OTLP, or export.otlp in the config file.
package otlp
