package cli

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/spf13/cobra"

	"github.com/0x-70da/mcplens/internal/capture"
	"github.com/0x-70da/mcplens/internal/proxy/stdio"
)

func newWrapCmd(ctx context.Context, a *app) *cobra.Command {
	var (
		name            string
		out             string
		shutdownTimeout time.Duration
	)
	cmd := &cobra.Command{
		Use:   "wrap [--name <name>] [--out <path>] -- <command> [args...]",
		Short: "Wrap a stdio MCP server and record its traffic",
		Long: `wrap spawns a stdio MCP server and forwards newline-delimited JSON-RPC
between the client and the server byte-faithfully, recording every message
to a JSONL capture file. Point your MCP client at mcplens instead of the
server, for example:

  mcplens wrap -- npx -y @modelcontextprotocol/server-filesystem /data`,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				return errNoCommand
			}
			return nil
		},
		RunE: func(_ *cobra.Command, args []string) error {
			return a.runWrap(ctx, args, name, out, shutdownTimeout)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&name, "name", "", "server name recorded in events (default: command base name)")
	flags.StringVar(&out, "out", "", "capture file path (default: <data-dir>/sessions/<session-id>.jsonl)")
	flags.DurationVar(&shutdownTimeout, "shutdown-timeout", 5*time.Second,
		"how long to wait for the server to exit after stdin closes before killing it")
	return cmd
}

func (a *app) runWrap(ctx context.Context, argv []string, name, out string, shutdownTimeout time.Duration) error {
	if name == "" {
		name = serverName(argv[0])
	}
	sessionID := ulid.Make().String()
	if out == "" {
		out = filepath.Join(a.cfg.DataDir, "sessions", sessionID+".jsonl")
	}
	recorder, closeCapture, err := a.openRecorder(sessionID, name, out)
	if err != nil {
		// Storage failures never affect traffic: warn and run uncaptured.
		a.logger.Warn("capture disabled", "error", err)
		recorder = nil
		closeCapture = func() {}
	}
	defer closeCapture()

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	a.logger.Info("wrapping MCP server", "name", name, "session", sessionID, "capture", out)
	code, err := stdio.Run(ctx, stdio.Options{
		Command:         argv,
		Name:            name,
		Stdin:           a.stdin,
		Stdout:          a.stdout,
		Stderr:          a.stderr,
		Recorder:        recorder,
		ShutdownTimeout: shutdownTimeout,
		Logger:          a.logger,
	})
	if err != nil {
		return err
	}
	if recorder != nil {
		if dropped := recorder.Dropped(); dropped > 0 {
			a.logger.Warn("capture events dropped (pipeline full)", "dropped", dropped)
		}
		if pending := recorder.PendingRequests(); pending > 0 {
			a.logger.Debug("session ended with unanswered requests", "pending", pending)
		}
	}
	a.exitCode = code
	return nil
}

// openRecorder opens the JSONL sink and pipeline. Sink write failures warn
// once on stderr and never affect forwarding.
func (a *app) openRecorder(sessionID, name, out string) (*capture.Recorder, func(), error) {
	sink, err := capture.OpenJSONLSink(out)
	if err != nil {
		return nil, nil, err
	}
	var warnOnce sync.Once
	pipeline := capture.NewPipeline(1024, sink, func(err error) {
		warnOnce.Do(func() { a.logger.Warn("capture write failed", "error", err) })
	})
	return capture.NewRecorder(sessionID, name, pipeline), pipeline.Close, nil
}

// serverName derives a display name from the command path.
func serverName(command string) string {
	base := filepath.Base(command)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	if base == "" || base == "." {
		return command
	}
	return base
}

var errNoCommand = errors.New("wrap: no command given (usage: mcplens wrap -- <command> [args...])")
