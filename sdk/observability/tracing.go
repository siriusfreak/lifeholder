package observability

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/siriusfreak/lifeholder/sdk/netguard"
)

// TracingConfig selects the exporter. An installation without an OTLP collector leaves the
// endpoint empty, which yields a no-op provider with zero overhead.
type TracingConfig struct {
	Endpoint    string // OTLP/HTTP base URL, e.g. http://otel-collector:4318
	ServiceName string
	Version     string
}

// NewTracerProvider returns the provider and a shutdown func that flushes pending spans. Callers
// pass the provider explicitly to otelhttp/otelriver instead of setting the global one.
func NewTracerProvider(ctx context.Context, cfg TracingConfig) (trace.TracerProvider, func(context.Context) error, error) {
	if cfg.Endpoint == "" {
		return noop.NewTracerProvider(), func(context.Context) error { return nil }, nil
	}
	exp, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(cfg.Endpoint+"/v1/traces"))
	if err != nil {
		return nil, nil, fmt.Errorf("otlp exporter: %w", err)
	}
	res := resource.NewWithAttributes(semconv.SchemaURL,
		semconv.ServiceName(cfg.ServiceName),
		semconv.ServiceVersion(cfg.Version),
	)
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(res))
	return tp, tp.Shutdown, nil
}

// Propagator is W3C trace context + baggage, used for incoming HTTP and River job metadata.
func Propagator() propagation.TextMapPropagator {
	return propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})
}

// HTTPClient returns a client for outbound calls (LLM providers, Tavily, TEI, carrier APIs) whose
// requests become client spans under the caller's span. Trace headers are not sent: these are
// third parties, and the household's trace ids are none of their business. The recorded url.full
// keeps only scheme and host: paths and query strings carry ids and credentials (the IBKR Flex
// token is a query parameter, the Enable Banking session id a path segment).
func HTTPClient(tp trace.TracerProvider, timeout time.Duration) *http.Client {
	return tracedClient(tp, timeout, http.DefaultTransport.(*http.Transport).Clone())
}

// PublicHTTPClient is HTTPClient for URLs a user supplied (a calendar feed): it dials public
// addresses only (netguard), so a name resolving into the cluster or the host is refused.
func PublicHTTPClient(tp trace.TracerProvider, timeout time.Duration) *http.Client {
	return tracedClient(tp, timeout, netguard.Transport())
}

func tracedClient(tp trace.TracerProvider, timeout time.Duration, base *http.Transport) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: otelhttp.NewTransport(base,
			otelhttp.WithTracerProvider(redactingProvider{tp}),
			otelhttp.WithPropagators(propagation.NewCompositeTextMapPropagator()),
			// Low-cardinality names: method and host only (the path carries ids).
			otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string { return r.Method + " " + r.URL.Host }),
		),
	}
}

// redactingProvider hands out spans that strip url.full down to scheme and host. otelhttp sets
// the URL attribute after the span starts, so the rewrite has to sit on SetAttributes.
type redactingProvider struct{ trace.TracerProvider }

func (p redactingProvider) Tracer(name string, opts ...trace.TracerOption) trace.Tracer {
	return redactingTracer{p.TracerProvider.Tracer(name, opts...)}
}

type redactingTracer struct{ trace.Tracer }

func (t redactingTracer) Start(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	ctx, span := t.Tracer.Start(ctx, name, opts...)
	rs := redactingSpan{span}
	return trace.ContextWithSpan(ctx, rs), rs
}

type redactingSpan struct{ trace.Span }

func (s redactingSpan) SetAttributes(kv ...attribute.KeyValue) {
	for i, a := range kv {
		if a.Key == semconv.URLFullKey {
			kv[i] = semconv.URLFull(redactURL(a.Value.AsString()))
		}
	}
	s.Span.SetAttributes(kv...)
}

// redactURL keeps scheme and host; anything unparsable is dropped entirely.
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
