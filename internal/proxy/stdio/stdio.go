// Package stdio implements the `mcplens wrap` stdio proxy: it spawns an MCP
// server as a child process and forwards newline-delimited JSON-RPC between
// the client (our stdin/stdout) and the child, byte-faithfully, while
// recording every frame through the capture pipeline. Our stdout carries
// only the child's protocol bytes; diagnostics go to stderr.
package stdio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/0x-70da/mcplens/internal/capture"
	"github.com/0x-70da/mcplens/internal/jsonrpc"
)

// Options configures one wrapped session.
type Options struct {
	// Command is the child argv; Command[0] is resolved with exec.LookPath.
	Command []string
	// Name labels the server in captured events.
	Name string
	// Stdin, Stdout and Stderr are the client-facing streams. Child stderr
	// is forwarded to Stderr.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Recorder captures frames; it may be nil to disable capture.
	Recorder *capture.Recorder
	// ShutdownTimeout bounds how long to wait for the child after stdin
	// closes or the context is cancelled, before killing it.
	ShutdownTimeout time.Duration
	// Logger receives diagnostics on stderr; nil discards them.
	Logger *slog.Logger
	// Env adds KEY=value entries to the child's environment.
	Env []string
	// Intercept, when set, inspects client->server frames. Returning
	// blocked=true drops the frame and writes response to the client
	// instead (policy enforcement). Nil means fully transparent.
	Intercept func(frame []byte) (response []byte, blocked bool)
}

// Run spawns the child and forwards traffic until it exits. It returns the
// child's exit code (128+signal when killed by a signal on Unix). A non-nil
// error means the session itself failed (for example the command was not
// found); the exit code is then meaningless.
func Run(ctx context.Context, opts Options) (int, error) {
	if len(opts.Command) == 0 {
		return 0, errors.New("wrap: no command given")
	}
	if opts.ShutdownTimeout <= 0 {
		opts.ShutdownTimeout = 5 * time.Second
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	cmd, err := buildCommand(ctx, opts.Command)
	if err != nil {
		return 0, err
	}
	childStdin, err := cmd.StdinPipe()
	if err != nil {
		return 0, fmt.Errorf("wrap: child stdin pipe: %w", err)
	}
	childStdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, fmt.Errorf("wrap: child stdout pipe: %w", err)
	}
	cmd.Stderr = opts.Stderr
	if len(opts.Env) > 0 {
		cmd.Env = append(os.Environ(), opts.Env...)
	}
	configureProcess(cmd)
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("wrap: start %q: %w", opts.Command[0], err)
	}
	logger.Debug("wrapped server started", "name", opts.Name, "pid", cmd.Process.Pid)

	// Client -> child. When client stdin ends, close child stdin so the
	// server sees EOF and can shut down cleanly. This goroutine may stay
	// blocked reading client stdin after the child exits; Run does not wait
	// for it, because a blocking stdin read cannot be interrupted portably
	// and the process is about to exit anyway.
	var stdoutMu sync.Mutex
	go func() {
		pumpIntercept(opts.Stdin, childStdin, opts, &stdoutMu, logger)
		_ = childStdin.Close() // child may already have exited
	}()
	// Child -> client. Run waits for this pump so no response bytes or
	// capture events are lost when the child exits.
	stdoutDone := make(chan struct{})
	go func() {
		defer close(stdoutDone)
		pumpLocked(childStdout, opts.Stdout, capture.ServerToClient, opts.Recorder, &stdoutMu, logger)
	}()

	waitErr := waitForChild(ctx, cmd, childStdin, opts.ShutdownTimeout, logger)
	<-stdoutDone
	return exitCode(cmd, waitErr), nil
}

// waitForChild waits for exit, enforcing clean shutdown on context
// cancellation: close stdin, wait ShutdownTimeout, then kill the process
// group.
func waitForChild(ctx context.Context, cmd *exec.Cmd, childStdin io.Closer, timeout time.Duration, logger *slog.Logger) error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		logger.Debug("shutdown requested, closing child stdin")
		_ = childStdin.Close()
		select {
		case err := <-done:
			return err
		case <-time.After(timeout):
			logger.Debug("child did not exit in time, killing", "timeout", timeout)
			killProcess(cmd)
			return <-done
		}
	}
}

// exitCode extracts the process exit code, mapping signal deaths to
// 128+signal where the platform reports a signal.
func exitCode(cmd *exec.Cmd, waitErr error) int {
	if waitErr == nil {
		return 0
	}
	if code := signalExitCode(cmd); code > 0 {
		return code
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](waitErr); ok {
		if code := exitErr.ExitCode(); code > 0 {
			return code
		}
	}
	return 1
}

// buildCommand resolves argv[0] and handles Windows .cmd/.bat shims (such as
// npx) which cannot be executed directly.
func buildCommand(ctx context.Context, argv []string) (*exec.Cmd, error) {
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return nil, fmt.Errorf("wrap: %w", err)
	}
	if isBatchShim(path) {
		return batchCommand(ctx, path, argv[1:]), nil
	}
	// #nosec G204 -- argv is the operator-configured MCP server command.
	// WithoutCancel: shutdown is managed explicitly (stdin close, timeout,
	// process-group kill), not by CommandContext's immediate Kill.
	return exec.CommandContext(context.WithoutCancel(ctx), path, argv[1:]...), nil
}

func pumpLocked(src io.Reader, dst io.Writer, dir capture.Direction, recorder *capture.Recorder, mu *sync.Mutex, logger *slog.Logger) {
	reader := jsonrpc.NewReader(src)
	for {
		frame, err := reader.ReadFrame()
		if len(frame) > 0 {
			if recorder != nil {
				recorder.Record(dir, frame)
			}
			mu.Lock()
			_, werr := dst.Write(frame)
			mu.Unlock()
			if werr != nil {
				logger.Debug("forward write failed", "direction", dir, "error", werr)
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func pumpIntercept(src io.Reader, dst io.Writer, opts Options, stdoutMu *sync.Mutex, logger *slog.Logger) {
	reader := jsonrpc.NewReader(src)
	for {
		frame, err := reader.ReadFrame()
		if len(frame) > 0 {
			if opts.Intercept != nil {
				if response, blocked := opts.Intercept(frame); blocked {
					if opts.Recorder != nil {
						opts.Recorder.Record(capture.ClientToServer, frame)
						opts.Recorder.Record(capture.ServerToClient, response)
					}
					stdoutMu.Lock()
					_, _ = opts.Stdout.Write(response)
					stdoutMu.Unlock()
					continue
				}
			}
			if opts.Recorder != nil {
				opts.Recorder.Record(capture.ClientToServer, frame)
			}
			if _, werr := dst.Write(frame); werr != nil {
				logger.Debug("forward write failed", "error", werr)
				return
			}
		}
		if err != nil {
			return
		}
	}
}
