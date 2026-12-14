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
	"github.com/0x-70da/mcplens/internal/store"
)

func newWrapCmd(ctx context.Context, a *app) *cobra.Command {
	var (
		name             string
		out              string
		shutdownTimeout  time.Duration
		approveSensitive bool
	)
	cmd := &cobra.Command{
		Use:   "wrap [--name <name>] [--out <path>] -- <command> [args...]",
		Short: "Wrap a stdio MCP server and record its traffic",
		Long: `wrap spawns a stdio MCP server and forwards newline-delimited JSON-RPC
between the client and the server byte-faithfully, recording every message
to the local SQLite history (or a JSONL file with --out). Point your MCP client at mcplens instead of the
server, for example:

  mcplens wrap -- npx -y @modelcontextprotocol/server-filesystem /data`,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				return errNoCommand
			}
			return nil
		},
		RunE: func(_ *cobra.Command, args []string) error {
			return a.runWrap(ctx, args, name, out, shutdownTimeout, approveSensitive)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&name, "name", "", "server name recorded in events (default: command base name)")
	flags.StringVar(&out, "out", "", "write JSONL capture to this file instead of the SQLite history")
	flags.BoolVar(&approveSensitive, "approve-sensitive", false, "approve require_approval tools in policy.yaml")
	flags.DurationVar(&shutdownTimeout, "shutdown-timeout", 5*time.Second,
		"how long to wait for the server to exit after stdin closes before killing it")
	return cmd
}

func (a *app) runWrap(ctx context.Context, argv []string, name, out string, shutdownTimeout time.Duration, approveSensitive bool) error {
	if name == "" {
		name = serverName(argv[0])
	}
	sessionID := ulid.Make().String()
	captureTarget := out
	if captureTarget == "" {
		captureTarget = a.dbPath()
	}
	recorder, closeCapture, err := a.openRecorder(ctx, sessionID, name, strings.Join(argv, " "), out)
	if err != nil {
		// Storage failures never affect traffic: warn and run uncaptured.
		a.logger.Warn("capture disabled", "error", err)
		recorder = nil
		closeCapture = func() {}
	}
	defer closeCapture()

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	a.logger.Info("wrapping MCP server", "name", name, "session", sessionID, "capture", captureTarget)
	code, err := stdio.Run(ctx, stdio.Options{
		Command:         argv,
		Name:            name,
		Stdin:           a.stdin,
		Stdout:          a.stdout,
		Stderr:          a.stderr,
		Recorder:        recorder,
		ShutdownTimeout: shutdownTimeout,
		Logger:          a.logger,
		Intercept:       a.interceptor(name, approveSensitive),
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

// dbPath is the shared SQLite history location.
func (a *app) dbPath() string {
	return filepath.Join(a.cfg.DataDir, "mcplens.db")
}

// openRecorder opens the capture sink and pipeline: SQLite by default, or
// JSONL when --out is given. Sink write failures warn once on stderr and
// never affect forwarding.
func (a *app) openRecorder(ctx context.Context, sessionID, name, command, out string) (*capture.Recorder, func(), error) {
	var warnOnce sync.Once
	onError := func(err error) {
		warnOnce.Do(func() { a.logger.Warn("capture write failed", "error", err) })
	}
	if out != "" {
		sink, err := capture.OpenJSONLSink(out)
		if err != nil {
			return nil, nil, err
		}
		pipeline := capture.NewPipeline(1024, sink, onError)
		return capture.NewRecorder(sessionID, name, pipeline), pipeline.Close, nil
	}
	st, err := a.openStore(ctx)
	if err != nil {
		return nil, nil, err
	}
	if a.cfg.RetentionDays > 0 {
		before := time.Now().AddDate(0, 0, -a.cfg.RetentionDays)
		if _, _, err := st.Purge(ctx, before); err != nil {
			a.logger.Warn("retention purge failed", "error", err)
		}
	}
	if err := st.StartSession(ctx, sessionID, name, command, time.Now()); err != nil {
		_ = st.Close()
		return nil, nil, err
	}
	pipeline := capture.NewPipeline(1024, store.NewBatchSink(ctx, st, onError), onError)
	closeCapture := func() {
		pipeline.Close()
		endCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := st.EndSession(endCtx, sessionID, time.Now()); err != nil {
			a.logger.Warn("end session failed", "error", err)
		}
		_ = st.Close()
	}
	return capture.NewRecorder(sessionID, name, pipeline), closeCapture, nil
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
