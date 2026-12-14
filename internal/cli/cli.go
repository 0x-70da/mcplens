// Package cli implements the mcplens command tree.
package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime/debug"

	"github.com/spf13/cobra"

	"github.com/0x-70da/mcplens/internal/config"
)

// version is the release version of this build, bumped once per MVP:
// MVP n ships as v0.n.0 and the final MVP (8) as v1.0.0. Release builds may
// override it via ldflags; `go install` pseudo-versions are never shown.
const version = "v1.0.0"

// BuildInfo carries version metadata injected via ldflags at release time.
// Empty fields are filled from runtime/debug.ReadBuildInfo when available.
type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

type app struct {
	info     BuildInfo
	cfg      config.Config
	logger   *slog.Logger
	stdin    io.Reader
	stdout   io.Writer
	stderr   io.Writer
	exitCode int
}

// Execute runs the mcplens CLI and returns the process exit code.
// Program output goes to stdout; logs and errors go to stderr, so stdout
// stays clean for protocol bytes in wrap mode.
func Execute(ctx context.Context, args []string, stdout, stderr io.Writer, info BuildInfo) int {
	return ExecuteWithStdin(ctx, args, os.Stdin, stdout, stderr, info)
}

// ExecuteWithStdin is Execute with an explicit client stdin, used by wrap
// mode and tests.
func ExecuteWithStdin(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, info BuildInfo) int {
	root, a := newRootCmd(ctx, info, stdin, stdout, stderr)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.ExecuteContext(ctx); err != nil {
		_, _ = fmt.Fprintf(stderr, "mcplens: %v\n", err) // best-effort error report
		return 1
	}
	return a.exitCode
}

func newRootCmd(ctx context.Context, info BuildInfo, stdin io.Reader, stdout, stderr io.Writer) (*cobra.Command, *app) {
	a := &app{
		info:   resolveBuildInfo(info),
		logger: slog.New(slog.NewTextHandler(stderr, nil)),
		stdin:  stdin,
		stdout: stdout,
		stderr: stderr,
	}

	root := &cobra.Command{
		Use:   "mcplens",
		Short: "Local-first MCP gateway and AI traffic inspector",
		Long: `mcplens is a local-first MCP gateway and AI traffic inspector.
It sits between an AI agent/client and the MCP servers and LLM APIs
it talks to, and records what was actually sent: visibility, cost tracking,
secret-leak detection and policy control. Captured traffic stays local.`,
		Version:       a.info.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load("", cmd.Flags())
			if err != nil {
				return err
			}
			a.cfg = cfg
			a.logger = newLogger(stderr, cfg.Log)
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	root.SetVersionTemplate("mcplens {{.Version}}\n")

	flags := root.PersistentFlags()
	flags.String("config", "", "path to config file (default: <config dir>/config.yaml)")
	flags.String("log-level", "info", "log level: debug, info, warn or error")
	flags.String("log-format", "text", "log format: text or json")
	flags.String("data-dir", "", "directory for captured traffic data")

	root.AddCommand(newVersionCmd(a))
	root.AddCommand(newWrapCmd(ctx, a))
	root.AddCommand(newLogsCmd(ctx, a))
	root.AddCommand(newSessionsCmd(ctx, a))
	root.AddCommand(newShowCmd(ctx, a))
	root.AddCommand(newStatsCmd(ctx, a))
	root.AddCommand(newPurgeCmd(ctx, a))
	root.AddCommand(newUICmd(ctx, a))
	root.AddCommand(newProxyCmd(ctx, a))
	root.AddCommand(newLLMCmd(ctx, a))
	root.AddCommand(newPolicyCmd(ctx, a))
	root.AddCommand(newInitCmd(ctx, a))
	root.AddCommand(newSetupCmd(ctx, a))
	root.AddCommand(newUpCmd(ctx, a))
	root.AddCommand(newAutostartCmd(ctx, a))
	return root, a
}

func newVersionCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version, commit and build date",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "mcplens %s (commit %s, built %s)\n",
				a.info.Version, a.info.Commit, a.info.Date)
			return err
		},
	}
}

func newLogger(w io.Writer, cfg config.LogConfig) *slog.Logger {
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.Level)); err != nil {
		level = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: level}
	if cfg.Format == "json" {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}

// resolveBuildInfo fills empty fields from the embedded build info. The
// version defaults to the embedded release version (v0.<MVP>.0), never a
// Go pseudo-version.
func resolveBuildInfo(info BuildInfo) BuildInfo {
	if info.Commit == "" || info.Date == "" {
		if bi, ok := debug.ReadBuildInfo(); ok {
			for _, setting := range bi.Settings {
				switch setting.Key {
				case "vcs.revision":
					if info.Commit == "" {
						info.Commit = setting.Value
					}
				case "vcs.time":
					if info.Date == "" {
						info.Date = setting.Value
					}
				}
			}
		}
	}
	if info.Version == "" {
		info.Version = version
	}
	if len(info.Commit) > 12 {
		info.Commit = info.Commit[:12]
	}
	if info.Commit == "" {
		info.Commit = "unknown"
	}
	if info.Date == "" {
		info.Date = "unknown"
	}
	return info
}

// Main is a convenience entry point for the real binary.
func Main(info BuildInfo) int {
	return Execute(context.Background(), os.Args[1:], os.Stdout, os.Stderr, info)
}
