package observability

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RequestIDHeader is echoed on every response and accepted from the gateway when well-formed.
const RequestIDHeader = "X-Request-Id"

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{8,128}$`)

// HTTP wraps the root handler (normally the ServeMux) with request ids, tracing, access logs and
// metrics. It takes the mux itself rather than being a plain middleware because the route label
// is read from Request.Pattern, which the mux sets on the request value it receives; otelhttp
// passes down a copy, so the pattern is captured right next to the mux. A nested mux (the module
// API mux behind auth) reports its more specific pattern through SetRoute.
//
// Values that only exist deeper in the chain reach the access log through the recorder held in
// the context: the span context (otelhttp starts the span inside) and the user (auth binds it).
func HTTP(next http.Handler, logger *slog.Logger, m *HTTPMetrics, tp trace.TracerProvider) http.Handler {
	capture := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		holder, ok := r.Context().Value(routeKey{}).(*recorder)
		if !ok {
			return
		}
		if holder.route == "" {
			holder.route = r.Pattern
		}
		holder.span = trace.SpanContextFromContext(r.Context())
		// otelhttp records url.path when the span starts, before a handler that takes a secret
		// out of the path (an invite's or a share link's token, which the access log below
		// must not record either) has run: record the path the handler left, so the span
		// carries no more than the access log.
		if r.URL != nil && r.URL.Path != "" {
			trace.SpanFromContext(r.Context()).SetAttributes(semconv.URLPath(r.URL.Path))
		}
		if holder.route != "" {
			// The started span is named "GET" until here; raw paths would carry ids and
			// sometimes PII, so the template is the name.
			span := trace.SpanFromContext(r.Context())
			tmpl := routeTemplate(holder.route)
			span.SetName(r.Method + " " + tmpl)
			span.SetAttributes(semconv.HTTPRoute(tmpl))
		}
	})
	traced := otelhttp.NewHandler(capture, "http",
		otelhttp.WithTracerProvider(tp),
		otelhttp.WithPropagators(Propagator()),
		// otelhttp re-applies the formatter once the handler returned, so it must know the route
		// too, or it would overwrite the name capture set.
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
			if holder, ok := r.Context().Value(routeKey{}).(*recorder); ok && holder.route != "" {
				return r.Method + " " + routeTemplate(holder.route)
			}
			return r.Method
		}),
	)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		id := r.Header.Get(RequestIDHeader)
		if !requestIDPattern.MatchString(id) {
			id = newRequestID()
		}
		w.Header().Set(RequestIDHeader, id)

		rec := &recorder{ResponseWriter: w, status: http.StatusOK}
		ctx := WithRequestID(r.Context(), id)
		ctx = contextWithRoute(ctx, rec)
		m.InFlight.Inc()
		defer m.InFlight.Dec()

		traced.ServeHTTP(rec, r.WithContext(ctx))

		route := rec.route
		if route == "" {
			route = "unmatched"
		}
		dur := time.Since(start)
		m.Requests.WithLabelValues(r.Method, route, strconv.Itoa(rec.status/100)+"xx").Inc()
		m.Duration.WithLabelValues(r.Method, route).Observe(dur.Seconds())

		level := slog.LevelInfo
		if rec.status >= 500 {
			level = slog.LevelError
		}
		// The request ctx has neither the span nor the user yet; add what the chain recorded so
		// the access line correlates with traces and the user's other log lines.
		logCtx := ctx
		if rec.span.IsValid() {
			logCtx = trace.ContextWithSpanContext(logCtx, rec.span)
		}
		if rec.scope.Valid() {
			logCtx = scope.With(logCtx, rec.scope)
		}
		// Path only: query strings can carry OAuth codes, search terms or emails.
		logger.LogAttrs(logCtx, level, "http request",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.String("route", route),
			slog.Int("status", rec.status),
			slog.Int64("bytes", rec.bytes),
			slog.Int64("duration_ms", dur.Milliseconds()),
		)
	})
}

func newRequestID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// routeTemplate turns a mux pattern ("GET /api/documents/{id}") into the http.route template.
func routeTemplate(pattern string) string {
	if i := strings.IndexByte(pattern, ' '); i >= 0 {
		return strings.TrimSpace(pattern[i+1:])
	}
	return pattern
}

// SetRoute records the matched pattern of a nested mux for the metrics label, span name and
// access log. Outside HTTP it does nothing.
func SetRoute(ctx context.Context, pattern string) {
	if holder, ok := ctx.Value(routeKey{}).(*recorder); ok && pattern != "" {
		holder.route = pattern
	}
}

// SetUser records the authenticated scope for the access log line. Auth middleware calls it;
// outside HTTP it does nothing.
func SetUser(ctx context.Context, s scope.Scope) {
	if holder, ok := ctx.Value(routeKey{}).(*recorder); ok {
		holder.scope = s
	}
}

type routeKey struct{}

// recorder captures the status and size. otelhttp wraps it in its own writer, so the route (and
// the span and user) are delivered back through the context (routeKey) rather than by
// type-asserting the writer.
type recorder struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
	route       string
	span        trace.SpanContext
	scope       scope.Scope
}

func (r *recorder) WriteHeader(code int) {
	if !r.wroteHeader {
		r.status = code
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(p []byte) (int, error) {
	if !r.wroteHeader {
		r.wroteHeader = true
	}
	n, err := r.ResponseWriter.Write(p)
	r.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach Flush and SetWriteDeadline (SSE needs both).
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
