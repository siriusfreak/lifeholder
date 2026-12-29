package rpc

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectinprocess"
	"connectrpc.com/connect/v2/connectproto"
	"connectrpc.com/otelconnect"
	"connectrpc.com/validate"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/observability"
)

// Config wires the servers' interceptors.
type Config struct {
	Logger         *slog.Logger
	TracerProvider trace.TracerProvider
	// Authorize checks Public methods beyond authentication; nil allows every member.
	Authorize Authorizer
	// AgentScopes names the token scopes each Agent method needs (lhtools.ScopesFor); a method it
	// names none for is denied (AgentAuth), and nil denies every Agent call.
	AgentScopes ScopesFor
	// HistoryKinds overrides the history actor kind per procedure (imports).
	HistoryKinds map[string]history.Kind
	// Audit receives every Agent call; nil logs them (LogAudit).
	Audit AuditSink
	// Now is the audit clock; nil is time.Now.
	Now func() time.Time
}

// Servers are the Public (HTTP) and Agent (in-process only) Connect servers. Modules register
// their services on them through module.Module.RPC before Mount.
type Servers struct {
	Public *connect.Server
	Agent  *connect.Server
	logger *slog.Logger
	// limits are the body limits of services stricter than MaxMessageBytes (LimitBody).
	limits map[string]int64
}

// LimitBody bounds the request bodies of one Public service (its full name, e.g.
// lifeholder.mcp.v1.TokenService) below MaxMessageBytes, as its REST routes are (4 KiB for the
// token and export settings). Call it before Mount.
func (s *Servers) LimitBody(service string, n int64) {
	if s.limits == nil {
		s.limits = map[string]int64{}
	}
	s.limits[service] = n
}

// New builds both servers with their interceptor chains (doc.go has the order).
func New(cfg Config) (*Servers, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	otelOpts := []otelconnect.Option{otelconnect.WithPropagator(observability.Propagator()), otelconnect.WithoutMetrics()}
	if cfg.TracerProvider != nil {
		otelOpts = append(otelOpts, otelconnect.WithTracerProvider(cfg.TracerProvider))
	}
	publicOtel, err := otelconnect.NewServerInterceptor(otelOpts...)
	if err != nil {
		return nil, fmt.Errorf("rpc: otel: %w", err)
	}
	agentOtel, err := otelconnect.NewServerInterceptor(otelOpts...)
	if err != nil {
		return nil, fmt.Errorf("rpc: otel: %w", err)
	}
	audit := cfg.Audit
	if audit == nil {
		audit = LogAudit(logger)
	}
	errs := Errors(logger)
	return &Servers{
		Public: connect.NewServer(publicOtel, Auth(cfg.Authorize), validate.NewServerInterceptor(), errs,
			History(cfg.HistoryKinds)),
		Agent: connect.NewServer(agentOtel, Audit(audit, cfg.Now), AgentAuth(cfg.AgentScopes), validate.NewServerInterceptor(),
			errs, AgentHistory(cfg.HistoryKinds)),
		logger: logger,
	}, nil
}

// AgentClient is the in-process client of the Agent server, for generated *AgentServiceClients
// (MCP, the assistant, schedules). The caller's context carries scope, Caller and actor across.
func (s *Servers) AgentClient() *connect.Client {
	return connect.NewClient(connectinprocess.New(s.Agent))
}

// MaxMessageBytes bounds a request message, as httpx.MaxJSONBody bounds a REST body (connect's
// default is 4 MiB; uploads stay on their multipart routes).
const MaxMessageBytes = httpx.MaxJSONBody

// StreamWriteWindow is how long a streaming procedure may go without writing before its write
// deadline cuts it; streams send keepalives well inside it (the chat every 20 s). Unary calls keep
// the server's WriteTimeout.
const StreamWriteWindow = 2 * time.Minute

// Codec is the JSON codec of the API: proto field names (snake_case, the wire names of the REST
// API) and default values written out (empty lists as [], zero as 0), so a JSON client never has
// to tell a missing field from an empty one. Unknown fields are dropped, so an open tab with an
// older build does not break on a newer server's fields.
func Codec() *connectproto.JSONCodec {
	c := connectproto.NewJSONCodec()
	c.MarshalOptions = protojson.MarshalOptions{UseProtoNames: true, EmitDefaultValues: true}
	c.UnmarshalOptions = protojson.UnmarshalOptions{DiscardUnknown: true}
	return c
}

// HTTPOptions are the connecthttp options of the Public server's procedures.
func HTTPOptions() []connecthttp.Option {
	return []connecthttp.Option{
		connecthttp.WithCodecs(connectproto.NewBinaryCodec(), Codec()),
		connecthttp.WithReadMaxBytes(MaxMessageBytes),
		// A Connect-protocol call must say so: a plain cross-site POST cannot pass for one.
		connecthttp.WithRequireConnectProtocolHeader(),
	}
}

// Mount puts every Public procedure on mux at its procedure path, each behind chain (the REST
// API's: auth → history → CSRF → idempotency) and answered with Cache-Control: no-store. Streaming procedures get a write deadline that
// moves with each write instead of the server's WriteTimeout. It fails for an *AgentService (those
// are in-process only) and for a procedure outside /lifeholder. (CSRF lets RPC bodies through
// only there).
func (s *Servers) Mount(mux *http.ServeMux, chain httpx.Chain) error {
	streams := map[string]bool{}
	var errs []error
	for spec := range s.Public.Specs() {
		svc := spec.Procedure
		if i := strings.LastIndexByte(svc, '/'); i > 0 {
			svc = svc[:i]
		}
		if strings.HasSuffix(svc, "AgentService") {
			errs = append(errs, fmt.Errorf("rpc: %s is an agent service: register it on Agent, never on the public mux", svc))
		}
		if !strings.HasPrefix(spec.Procedure, httpx.RPCPathPrefix) {
			errs = append(errs, fmt.Errorf("rpc: procedure %s is outside %s", spec.Procedure, httpx.RPCPathPrefix))
		}
		if spec.StreamType != connect.StreamTypeUnary {
			streams[spec.Procedure] = true
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	connecthttp.Mount(chainMux{mux: mux, chain: chain, streams: streams, limits: s.limits}, s.Public, HTTPOptions()...)
	return nil
}

// chainMux is the connecthttp.ServeMux Mount registers on: each procedure (and each service's
// unknown-method catch-all) gets the chain around it and the stream writer inside it.
type chainMux struct {
	mux     *http.ServeMux
	chain   httpx.Chain
	streams map[string]bool
	limits  map[string]int64
}

func (c chainMux) Handle(pattern string, h http.Handler) {
	window := time.Duration(0)
	if c.streams[pattern] {
		window = StreamWriteWindow
	}
	h = c.chain.Then(streamWriter(h, window))
	// pattern is /<service>/<method> or the service's catch-all /<service>/.
	if service, _, _ := strings.Cut(strings.TrimPrefix(pattern, "/"), "/"); c.limits[service] > 0 {
		h = maxBody(h, c.limits[service])
	}
	c.mux.Handle(pattern, noStore(h))
}

// maxBody caps the request body at n bytes: connect answers a longer message resource_exhausted,
// as it does past MaxMessageBytes.
func maxBody(next http.Handler, n int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, n)
		next.ServeHTTP(w, r)
	})
}

// noStore keeps every RPC answer out of the browser's disk and back/forward caches, as the REST
// API's JSON answers are (httpx.WriteJSON): a GET of a read-only method carries the household's
// data like any other answer, and a shared profile must not keep the last member's forecast. It
// wraps the chain, so its 401s and 403s and connect's errors carry it too.
func noStore(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

// streamWriter gives connect a writer that flushes through the middlewares' wrappers (connect
// refuses a server stream on a writer without http.Flusher, and the access-log and idempotency
// recorders do not implement it), and for streams moves the write deadline on each write.
func streamWriter(h http.Handler, window time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &flushWriter{ResponseWriter: w, rc: http.NewResponseController(w), window: window}
		sw.extend()
		h.ServeHTTP(sw, r)
	})
}

type flushWriter struct {
	http.ResponseWriter
	rc     *http.ResponseController
	window time.Duration
}

func (w *flushWriter) extend() {
	if w.window > 0 {
		_ = w.rc.SetWriteDeadline(time.Now().Add(w.window))
	}
}

func (w *flushWriter) Write(p []byte) (int, error) {
	w.extend()
	return w.ResponseWriter.Write(p)
}

func (w *flushWriter) Flush() { _ = w.rc.Flush() }

// Unwrap lets http.ResponseController reach the connection.
func (w *flushWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// UnknownService answers paths under /lifeholder. that no mounted service claims with a 404 behind
// chain (an outsider gets the chain's 401 first, as for /api/), so a call to a service this build
// does not have fails as Unimplemented in a Connect client instead of getting the SPA's index.html
// with 200. Everything else goes to next (the SPA).
func UnknownService(chain httpx.Chain, next http.Handler) http.Handler {
	notFound := noStore(chain.Then(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "not_found", "")
	})))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, httpx.RPCPathPrefix) {
			notFound.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
