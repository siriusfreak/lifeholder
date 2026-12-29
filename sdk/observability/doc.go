// Package observability sets up slog JSON logging, the Prometheus registry served on the metrics
// port, OpenTelemetry tracing (OTLP only when OTEL_EXPORTER_OTLP_ENDPOINT is set) and HTTP
// middleware. Log messages never contain PII or content bodies.
//
// Stability: experimental
package observability
