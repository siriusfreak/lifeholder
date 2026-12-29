package parsebox

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
)

// Defaults of Options, for a pod of 1536 MiB whose main process normally holds 50–300 MiB: two
// workers of at most 512 MiB of heap each (plus a few MiB of mapped binary) leave about 400 MiB
// to the main process even when both are at their limit.
const (
	DefaultWorkers    = 2
	DefaultDataBytes  = 512 << 20
	DefaultSoftMemory = 400 << 20
	// DefaultCPUSeconds: the costliest legitimate call measured (a compression ladder over a
	// 16-page 300-dpi colour scan) takes about 4 s. A hostile file the pre-checks miss holds one
	// of the Workers slots until this runs out (a single-threaded decoder: as long in wall time),
	// so it is kept to a few times the legitimate worst case.
	DefaultCPUSeconds = 20
	// DefaultTimeout is past DefaultCPUSeconds of a single-threaded op on a throttled node.
	DefaultTimeout = time.Minute
)

// workerProcs is the worker's GOMAXPROCS: the parser is sequential, the collector gets a thread.
const workerProcs = 2

// Options configure a Runner; zero fields take the defaults.
type Options struct {
	// Executable is the worker binary (this binary: os.Executable()). It is run with the single
	// argument WorkerCommand.
	Executable string
	// Workers bounds the workers running at once; a call waits for a free one (or its ctx).
	Workers int
	// DataBytes, SoftMemory and CPUSeconds are each worker's limits (see limits); the hard ones
	// apply on Linux only.
	DataBytes  int64
	SoftMemory int64
	CPUSeconds uint64
	// Timeout bounds one call's wall time besides the caller's ctx.
	Timeout time.Duration
	Logger  *slog.Logger
	// Stopped, when set, is told of every worker that did not end cleanly and of every worker
	// that could not be started (a metric): the op and one of the reasons "killed", "exit",
	// "timeout", "protocol", "start".
	Stopped func(op, reason string)
}

// Runner runs the parse ops in worker processes. A nil *Runner runs them in this process.
type Runner struct {
	o   Options
	sem chan struct{}
	// running and peak count the workers alive (tests check the bound).
	running, peak atomic.Int64
	// done, when set, sees every call's stats (tests).
	done func(callStats)
}

// callStats is what one worker call cost.
type callStats struct {
	Op       string
	Input    int
	Duration time.Duration
	MaxRSS   int64 // the worker's own peak (response.Peak) in bytes; 0 when unknown or it died
	Exit     string
	Err      error
	// reason is Exit as one word for a metric ("killed", "exit", "timeout", "protocol", "start");
	// empty for a canceled call.
	reason string
}

// NewRunner checks o and fills in its defaults.
func NewRunner(o Options) (*Runner, error) {
	if o.Executable == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("parsebox: own executable: %w", err)
		}
		o.Executable = exe
	}
	if o.Workers <= 0 {
		o.Workers = DefaultWorkers
	}
	if o.DataBytes <= 0 {
		o.DataBytes = DefaultDataBytes
	}
	if o.SoftMemory <= 0 {
		o.SoftMemory = min(DefaultSoftMemory, o.DataBytes*4/5)
	}
	// The race detector slows a worker tenfold (tests only).
	slow := uint64(1)
	if raceBuild {
		slow = 10
	}
	if o.CPUSeconds == 0 {
		o.CPUSeconds = DefaultCPUSeconds * slow
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout * time.Duration(slow)
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return &Runner{o: o, sem: make(chan struct{}, o.Workers)}, nil
}

// Check runs a worker that only touches some memory: it fails when workers cannot start or run
// under the limits on this system (a kernel that counts more toward RLIMIT_DATA, say).
func (r *Runner) Check(ctx context.Context) error {
	resp, _, err := r.call(ctx, &request{Op: "ping"}, nil)
	if err != nil {
		return err
	}
	if !resp.OK {
		return errors.New("parsebox: worker check failed")
	}
	return nil
}

// ErrStopped: the worker died (out of memory, out of CPU time, its own timeout) or broke the
// protocol. It is a pdfops.ErrTooLarge, a file that cannot be read within the limits, to callers
// that only check that; a job that can try again later checks ErrStopped itself, since the worker
// may also have been killed by pressure on the whole pod.
var ErrStopped = fmt.Errorf("%w: parse worker stopped", pdfops.ErrTooLarge)

// ErrUnavailable: no worker could be started (the system is out of processes or memory). It is
// neither the file's fault nor a final answer about it: callers that retry, retry.
var ErrUnavailable = errors.New("parsebox: no parse worker available")

type runTimeoutKey struct{}

// WithRunTimeout bounds every call made with ctx to d of running, counted from when a worker is
// free: waiting for one of the Workers slots does not count, so a busy pod is not taken for a
// slow file. In this process (no Runner) FindGiroCode honours it.
func WithRunTimeout(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, runTimeoutKey{}, d)
}

// runContext applies ctx's run timeout, if any.
func runContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if d, ok := ctx.Value(runTimeoutKey{}).(time.Duration); ok && d > 0 {
		return context.WithTimeout(ctx, d)
	}
	return ctx, func() {}
}

// call runs req in a new worker: one process per call, so a file cannot leave anything behind for
// the next one and a worker's memory goes back to the system when it exits. The ctx's decode
// budget is handed to the worker and charged with what it spent (all of it when it died).
func (r *Runner) call(ctx context.Context, req *request, files [][]byte) (*response, [][]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	select {
	case r.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	defer func() { <-r.sem }()
	caller := ctx
	ctx, cancel := runContext(ctx)
	defer cancel()
	req.Limits = limits{DataBytes: r.o.DataBytes, SoftMemory: r.o.SoftMemory, CPUSeconds: r.o.CPUSeconds}
	if b, ok := pdfops.BudgetLeft(ctx); ok {
		req.Budget = &b
	}
	input := inputBytes(files)

	start := time.Now()
	resp, out, st, err := r.spawn(ctx, req, files)
	st.Op, st.Input, st.Duration = req.Op, input, time.Since(start)
	if st.Exit == "canceled" && caller.Err() == nil {
		// Only the run timeout ended (WithRunTimeout): the file held the worker that long, a
		// stop like any other, not a caller that went away.
		st.Exit, st.reason = "run timeout", "timeout"
	}
	switch {
	case err == nil:
		if req.Budget != nil {
			pdfops.SpendBudget(ctx, resp.Spent)
		}
	case ctx.Err() != nil:
		err = ctx.Err()
		if st.reason != "" && req.Budget != nil {
			pdfops.SpendBudget(ctx, *req.Budget)
		}
	case errors.Is(err, ErrStopped):
		// A dead worker spent all it was given.
		if req.Budget != nil {
			pdfops.SpendBudget(ctx, *req.Budget)
		}
	}
	st.Err = err
	switch {
	case st.reason != "":
		// Never the file's content, name or title: the op, how it ended, what it cost. (Not its
		// memory: a dead worker reports none, and its rusage counts the parent's.)
		r.o.Logger.WarnContext(ctx, "parsebox: worker stopped", "op", req.Op, "exit", st.Exit,
			"duration_ms", st.Duration.Milliseconds(), "input_bytes", input)
		if r.o.Stopped != nil {
			r.o.Stopped(req.Op, st.reason)
		}
	case st.Exit != "":
		// The caller went away (a client hung up, a job was stopped): no stop of the worker's.
		r.o.Logger.DebugContext(ctx, "parsebox: worker canceled", "op", req.Op,
			"duration_ms", st.Duration.Milliseconds(), "input_bytes", input)
	}
	if r.done != nil {
		r.done(st)
	}
	if err != nil {
		return nil, nil, err
	}
	if err := codeErr(resp.Code, resp.Reason); err != nil {
		return nil, nil, err
	}
	return resp, out, nil
}

// spawn starts the worker, writes the request, reads the response and reaps the worker. st.Exit
// is set when the worker did not end cleanly.
func (r *Runner) spawn(ctx context.Context, req *request, files [][]byte) (resp *response, out [][]byte, st callStats, err error) {
	wctx, cancel := context.WithTimeout(ctx, r.o.Timeout)
	defer cancel()
	cmd := exec.CommandContext(wctx, r.o.Executable, WorkerCommand)
	// A scrubbed environment: nothing of the main process's (database, S3, keys) reaches the
	// worker. Its only descriptors are the three pipes (Go opens everything else close-on-exec).
	cmd.Env = []string{"GOMAXPROCS=" + strconv.Itoa(workerProcs), "GOTRACEBACK=none"}
	cmd.Dir = "/"
	// After a kill, the pipes are not waited on for long.
	cmd.WaitDelay = 5 * time.Second
	var stderr countingDiscard
	cmd.Stderr = &stderr
	// A worker that cannot be started is ErrUnavailable (the error names the binary, never the
	// file).
	unavailable := func(err error) (*response, [][]byte, callStats, error) {
		st.Exit, st.reason = "not started", "start"
		return nil, nil, st, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return unavailable(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return unavailable(err)
	}
	if err := cmd.Start(); err != nil {
		return unavailable(err)
	}
	for n := r.running.Add(1); ; {
		p := r.peak.Load()
		if n <= p || r.peak.CompareAndSwap(p, n) {
			break
		}
	}
	defer r.running.Add(-1)

	go func() {
		// A worker that dies early breaks the pipe; its exit says why.
		_ = writeMessage(stdin, req, files)
		_ = stdin.Close()
	}()
	in := bufio.NewReaderSize(stdout, 64<<10)
	var rsp response
	headerMax, blobsMax := responseBounds(req.Op, files)
	readErr := readHeader(in, &rsp, headerMax)
	if readErr == nil {
		out, readErr = readBlobs(in, blobsMax)
	}
	if readErr != nil {
		// A worker that wrote no valid response is done for (and may block on a full pipe).
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	switch {
	case ctx.Err() != nil:
		st.Exit = "canceled"
		return nil, nil, st, ctx.Err()
	case wctx.Err() != nil:
		st.Exit, st.reason = "timeout", "timeout"
		return nil, nil, st, ErrStopped
	case errors.Is(readErr, errMalformed):
		// Killed above for what it wrote, not dead of its own.
		st.Exit, st.reason = "protocol", "protocol"
		return nil, nil, st, ErrStopped
	case waitErr != nil:
		st.Exit, st.reason = exitReason(waitErr, stderr.n)
		return nil, nil, st, ErrStopped
	case readErr != nil:
		st.Exit, st.reason = "protocol", "protocol"
		return nil, nil, st, ErrStopped
	}
	st.MaxRSS = rsp.Peak
	return &rsp, out, st, nil
}

// exitReason says how a worker ended ("signal: killed", "exit status 2"), never what it wrote,
// and that as one word: "killed" (a signal) or "exit".
func exitReason(err error, stderrBytes int64) (exit, reason string) {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		reason = "exit"
		if ee.ProcessState.ExitCode() < 0 {
			reason = "killed"
		}
		return ee.ProcessState.String() + " (stderr " + strconv.FormatInt(stderrBytes, 10) + " bytes)", reason
	}
	return "wait failed", "exit"
}

// inputBytes is the size of a call's files.
func inputBytes(files [][]byte) int {
	n := 0
	for _, f := range files {
		n += len(f)
	}
	return n
}

// countingDiscard drops a worker's stderr (a runtime crash report about a hostile file), keeping
// only its size.
type countingDiscard struct{ n int64 }

func (c *countingDiscard) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}
