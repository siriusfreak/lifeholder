// Package server is the household data platform's server: the composition root (app.go: config →
// platform → modules → HTTP + River) and the process (this file: subcommands, listeners, signals
// and the graceful shutdown sequence of ARCHITECTURE.md §9.2). A binary is a main package that
// links the units of its build profile with blank imports (units.gen.go, written by lhbuild from
// lifeholder.units.yaml, ADR 0001 §8) and calls Main; cmd/lifeholder is the official one.
package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
	// Embedded zone database: HOUSEHOLD_TZ (Europe/Berlin) must resolve even in an image without
	// tzdata, or startup fails.
	_ "time/tzdata"
)

// version is the build the binary reports: Main sets it from WithVersion (the binary's own
// main.version, stamped with -ldflags "-X main.version=..."); "dev" otherwise and in tests.
var version = "dev"

// Main runs the binary: a parse worker, a subcommand (verify, migrate, household, the demo seeds)
// or the server until SIGTERM/SIGINT, and exits the process with its code. opts are WithVersion,
// WithWebFS and WithOverlay; the units are those the binary linked (plugin.Register and
// pack.Register from their init), the official profile's when its main package is cmd/lifeholder,
// a distribution's profile when it is the distribution's (ADR 0010 §1).
func Main(opts ...Option) {
	// A parse worker (the main process runs one per document parse, §9.49): before anything
	// else, so it reads no configuration and holds no secret.
	if len(os.Args) == 2 && os.Args[1] == parsebox.WorkerCommand {
		os.Exit(parsebox.Serve(os.Stdin, os.Stdout))
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if o.version != "" {
		version = o.version
	}
	overlayName = o.overlay
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if code, ok := runVerifyCommand(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr); ok {
		os.Exit(code)
	}
	if code, ok := runMigrateCommand(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr); ok {
		os.Exit(code)
	}
	if code, ok := runHouseholdCommand(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr); ok {
		os.Exit(code)
	}
	if code, ok := runCommand(ctx, os.Args[1:], os.Getenv, os.Stdout); ok {
		os.Exit(code)
	}
	if code, ok := runDevCommand(ctx, os.Args[1:], os.Getenv, os.Stdout); ok {
		os.Exit(code)
	}
	code := run(ctx, os.Getenv, os.Stdout, append(slices.Clone(opts), withParseWorkers())...)
	if code == restartExit {
		stop()
		code = reexec(os.Stdout)
	}
	os.Exit(code)
}

// restartExit is run's answer when the first-run setup asked for a restart (app.requestRestart):
// the process has shut down in order and closed its pools, and main re-executes the binary.
const restartExit = -1

// reexec replaces the process with a fresh start of the same binary, arguments and environment,
// so the next start enables the packs the first-run setup chose. It returns only when that fails:
// non-zero, so the orchestrator restarts the pod (one replica, Recreate).
func reexec(stdout io.Writer) int {
	logger := slog.New(slog.NewJSONHandler(stdout, nil))
	exe, err := os.Executable()
	if err == nil {
		err = syscall.Exec(exe, os.Args, os.Environ())
	}
	logger.Error("restart for the first-run setup failed; exiting so the orchestrator restarts the process", "error", err)
	return 1
}

// run starts the process and blocks until ctx is cancelled (a signal) or a server fails. It is
// split from Main so the exit path is testable without os.Exit.
func run(ctx context.Context, getenv func(string) string, stdout io.Writer, opts ...Option) int {
	a, err := newApp(ctx, getenv, stdout, opts...)
	if err != nil {
		slog.New(slog.NewJSONHandler(stdout, nil)).Error("startup failed", "error", err)
		return 1
	}
	defer a.close(context.Background())

	apiLn, err := net.Listen("tcp", a.cfg.HTTPAddr)
	if err != nil {
		a.logger.Error("listen", "addr", a.cfg.HTTPAddr, "error", err)
		return 1
	}
	metricsLn, err := net.Listen("tcp", a.cfg.MetricsAddr)
	if err != nil {
		_ = apiLn.Close()
		a.logger.Error("listen", "addr", a.cfg.MetricsAddr, "error", err)
		return 1
	}
	restart, err := serve(ctx, a, apiLn, metricsLn)
	if err != nil {
		a.logger.Error("lifeholder stopped with an error", "error", err)
		return 1
	}
	if restart {
		a.logger.Info("lifeholder restarting for the first-run setup")
		return restartExit
	}
	a.logger.Info("lifeholder stopped")
	return 0
}

// newServer sets timeouts for ordinary requests; SSE and streaming RPCs extend their own write
// deadline per write. It speaks HTTP/1.1 and HTTP/2 without TLS (h2c, prior knowledge), which
// native gRPC needs for trailers once the Service port says appProtocol kubernetes.io/h2c
// (ARCH-V2 §2.8); browsers and the reverse proxy keep using HTTP/1.1 until then.
func newServer(h http.Handler, logger *slog.Logger) *http.Server {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	return &http.Server{
		Handler:           h,
		Protocols:         &protocols,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute, // large uploads on a slow VPN link
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
}

// serve runs both servers and the background parts until ctx ends, or the first-run setup asks
// for a restart (restart true), then shuts down in order: readiness off → drain → SSE streams
// closed → HTTP shutdown (the setup's answer goes out) → River stop → pools closed (by run).
func serve(ctx context.Context, a *app, apiLn, metricsLn net.Listener) (restart bool, err error) {
	api := newServer(a.handler, a.logger)
	metrics := newServer(a.metrics, a.logger)
	errc := make(chan error, 2)
	go func() { errc <- ignoreClosed(api.Serve(apiLn)) }()
	go func() { errc <- ignoreClosed(metrics.Serve(metricsLn)) }()

	if err := a.start(ctx); err != nil {
		_ = api.Close()
		_ = metrics.Close()
		return false, err
	}
	a.logger.Info("lifeholder serving", "addr", apiLn.Addr().String(), "metrics_addr", metricsLn.Addr().String(), "version", version)

	var serveErr error
	select {
	case <-ctx.Done():
	case serveErr = <-errc:
	case <-a.restart:
		restart = true
	}

	// One budget for the whole sequence, the pod's terminationGracePeriodSeconds minus headroom.
	sctx, cancel := context.WithTimeout(context.Background(), a.cfg.ShutdownTimeout)
	defer cancel()
	a.logger.Info("lifeholder shutting down")
	a.beginShutdown(sctx)
	shutdownErr := api.Shutdown(sctx)
	jobsErr := a.stopJobs(sctx, a.cfg.ShutdownTimeout/2, a.cfg.ShutdownTimeout/4)
	_ = metrics.Shutdown(sctx)
	return restart, errors.Join(serveErr, shutdownErr, jobsErr)
}

func ignoreClosed(err error) error {
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
