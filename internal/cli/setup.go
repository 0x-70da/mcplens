package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/spf13/cobra"

	"github.com/0x-70da/mcplens/internal/cost"
	"github.com/0x-70da/mcplens/internal/proxy/httpmcp"
	"github.com/0x-70da/mcplens/internal/proxy/llm"
	"github.com/0x-70da/mcplens/internal/setup"
	"github.com/0x-70da/mcplens/internal/web"
)

func newSetupCmd(_ context.Context, a *app) *cobra.Command {
	var (
		yes           bool
		dryRun        bool
		undo          bool
		excludeLLM    bool
		excludeWrap   bool
		excludeRemote bool
	)
	cmd := &cobra.Command{
		Use:   "setup [opencode|claude|claude-desktop|cursor|vscode|codex|copilot|antigravity|t3|all]",
		Short: "Wire your MCP clients through mcplens automatically",
		Long: `setup finds a client's MCP configuration and rewrites it so traffic
flows through mcplens: local servers get wrapped, remote servers point
at the mcplens gateway (mcplens remembers the real upstream). A backup
(<file>.mcplens-backup) is kept; setup --undo restores it. API keys stay
in the client and are never read or stored by mcplens.

After setup, run "mcplens up" and use your clients normally.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			target := "all"
			if len(args) == 1 {
				target = strings.ToLower(args[0])
			}
			if target == "t3" {
				return a.printT3Setup()
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			cwd, _ := os.Getwd()
			reg, err := setup.LoadRegistry(a.cfg.ConfigDir)
			if err != nil {
				return err
			}
			reg.ExcludeLLM, reg.ExcludeWrap, reg.ExcludeRemote = excludeLLM, excludeWrap, excludeRemote
			var clients []setup.Client
			for _, c := range setup.Clients() {
				if target == "all" || target == c.Name {
					clients = append(clients, c)
				}
			}
			if len(clients) == 0 {
				return fmt.Errorf("unknown client %q (opencode, claude, claude-desktop, cursor, vscode, codex, copilot, antigravity, t3, all)", target)
			}
			if undo {
				for _, c := range clients {
					restored, err := setup.Undo(c, home, cwd)
					if err != nil {
						return err
					}
					for _, path := range restored {
						if _, err := fmt.Fprintf(a.stdout, "%s: restored %s\n", c.Name, path); err != nil {
							return err
						}
					}
				}
				return nil
			}
			// Dry-run first to show the plan, then confirm.
			var planned []setup.Result
			for _, c := range clients {
				results, err := setup.Apply(c, home, cwd, reg, true)
				if err != nil {
					return err
				}
				planned = append(planned, results...)
			}
			total := 0
			for _, res := range planned {
				for _, ch := range res.Changes {
					total++
					if _, err := fmt.Fprintf(a.stdout, "%s (%s): %s %s — %s\n",
						res.Client, res.Path, ch.Kind, ch.Server, ch.Detail); err != nil {
						return err
					}
				}
				for _, skip := range res.Skipped {
					if _, err := fmt.Fprintf(a.stdout, "%s (%s): skip %s\n",
						res.Client, res.Path, skip); err != nil {
						return err
					}
				}
			}
			if total == 0 {
				_, err := fmt.Fprintln(a.stdout,
					"Nothing to change (no client configs found, or already set up).")
				return err
			}
			if dryRun {
				_, err := fmt.Fprintln(a.stdout, "Dry run: nothing written.")
				return err
			}
			if !yes {
				if _, err := fmt.Fprintf(a.stdout,
					"Apply %d change(s)? Backups are kept; undo with: mcplens setup %s --undo [y/N] ",
					total, target); err != nil {
					return err
				}
				reader := bufio.NewReader(a.stdin)
				answer, _ := reader.ReadString('\n')
				if strings.ToLower(strings.TrimSpace(answer)) != "y" {
					_, err := fmt.Fprintln(a.stdout, "Aborted.")
					return err
				}
			}
			for _, c := range clients {
				if _, err := setup.Apply(c, home, cwd, reg, false); err != nil {
					return err
				}
			}
			if err := reg.Save(); err != nil {
				return err
			}
			_, err = fmt.Fprintln(a.stdout,
				"Done. Now run: mcplens up   (then use your clients normally; dashboard at http://127.0.0.1:7777)")
			return err
		},
	}
	flags := cmd.Flags()
	flags.BoolVar(&yes, "yes", false, "apply without asking")
	flags.BoolVar(&dryRun, "dry-run", false, "show changes without writing")
	flags.BoolVar(&undo, "undo", false, "restore backups")
	flags.BoolVar(&excludeLLM, "exclude-llm", false, "do not route model providers through the LLM proxy")
	flags.BoolVar(&excludeWrap, "exclude-wrap", false, "do not wrap local MCP servers")
	flags.BoolVar(&excludeRemote, "exclude-remote", false, "do not route remote MCP servers via the gateway")
	return cmd
}

// printT3Setup explains wiring mcplens into T3 Code's MCP gateway, where
// one entry serves every provider/agent in T3.
func (a *app) printT3Setup() error {
	reg, err := setup.LoadRegistry(a.cfg.ConfigDir)
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString(`T3 Code (Settings -> Tools -> MCP gateway): add each server ONCE there,
pointing at mcplens, and every provider/agent in T3 gets it recorded.

1. Run: mcplens up
2. In the MCP gateway, add remote servers with these URLs:
`)
	if len(reg.Remotes) == 0 {
		b.WriteString("   (none registered yet — run: mcplens setup all, or add a remote\n" +
			"    server to any client first, then re-run this)\n")
	}
	for _, name := range sortedRemoteNames(reg) {
		fmt.Fprintf(&b, "   %-20s %s   (upstream %s)\n", name, setup.RemoteURL(name), reg.Remotes[name])
	}
	b.WriteString(`
3. For a local (stdio) server, add it in the gateway as a local command:
   mcplens wrap --name <name> -- <original command...>
   Example: mcplens wrap --name filesystem -- npx -y @modelcontextprotocol/server-filesystem /path/to/dir
`)
	_, err = fmt.Fprint(a.stdout, b.String())
	return err
}

func sortedRemoteNames(reg *setup.Registry) []string {
	names := make([]string, 0, len(reg.Remotes))
	for name := range reg.Remotes {
		names = append(names, name)
	}
	for i := 1; i < len(names); i++ {
		for j := i; j > 0 && names[j] < names[j-1]; j-- {
			names[j], names[j-1] = names[j-1], names[j]
		}
	}
	return names
}

// newUpCmd runs dashboard + MCP gateway + LLM proxy in one process.
func newUpCmd(ctx context.Context, a *app) *cobra.Command {
	var (
		addr              string
		openaiUpstream    string
		anthropicUpstream string
		permanent         bool
		excludeLLM        bool
		excludeWrap       bool
		excludeRemote     bool
	)
	cmd := &cobra.Command{
		Use:   "up",
		Short: "Run everything: dashboard + MCP gateway + LLM proxy",
		Long: `up starts the dashboard (7777), the MCP gateway for all remote
servers registered by setup (7778, /mcp/<name>), and the LLM proxy
(7779) in one process. Run setup once, then just keep "mcplens up"
running while you work. By default up is temporary: it first runs setup
for all clients and restores the original configs when it exits
(Ctrl+C), so nothing stays rewritten after the session; captured
traffic remains in the dashboard history either way. With --permanent
it serves only (configs already rewritten by setup stay rewritten;
pair with autostart).`,
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			if err := checkLoopback(addr); err != nil {
				return err
			}
			if !permanent {
				restore, err := a.applySetupAll(excludeLLM, excludeWrap, excludeRemote)
				if err != nil {
					return err
				}
				defer restore()
			}
			reg, err := setup.LoadRegistry(a.cfg.ConfigDir)
			if err != nil {
				return err
			}
			st, pipeline, closeCapture := a.capturePipeline(ctx)
			defer closeCapture()

			// MCP gateway: /mcp/<name> -> registered upstream.
			gateway := http.NewServeMux()
			for name, upstream := range reg.Remotes {
				up, err := url.Parse(upstream)
				if err != nil {
					a.logger.Warn("skip remote with bad upstream", "name", name, "error", err)
					continue
				}
				handler := httpmcp.New(httpmcp.Options{
					Upstream: up, Name: name, Store: st, Pipeline: pipeline, Logger: a.logger,
				})
				prefix := "/mcp/" + name
				gateway.Handle(prefix, http.StripPrefix(prefix, handler))
				gateway.Handle(prefix+"/", http.StripPrefix(prefix, handler))
			}
			gateway.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "mcplens gateway: use /mcp/<server-name> (run mcplens setup)", http.StatusNotFound)
			})

			openaiURL, err := url.Parse(openaiUpstream)
			if err != nil {
				return err
			}
			anthropicURL, err := url.Parse(anthropicUpstream)
			if err != nil {
				return err
			}
			sessionID := ulid.Make().String()
			if st != nil {
				if err := st.StartSession(ctx, sessionID, "llm", "llm (up)", time.Now()); err != nil {
					a.logger.Warn("start llm session failed", "error", err)
				}
			}
			llmHandler := llm.New(llm.Options{
				OpenAIUpstream: openaiURL, AnthropicUpstream: anthropicURL,
				SessionID: sessionID, Pipeline: pipeline, Logger: a.logger,
			})

			var uiHandler http.Handler
			if st != nil {
				token, err := web.NewToken()
				if err != nil {
					return err
				}
				srv, err := web.New(st, token, a.logger)
				if err != nil {
					return err
				}
				if pricing, err := cost.Load(a.cfg.ConfigDir); err == nil {
					srv.SetCost(pricing, a.cfg.BudgetMonthlyUSD)
				}
				uiHandler = srv.Handler()
				if _, err := fmt.Fprintf(a.stderr, "dashboard: http://127.0.0.1:7777/?token=%s\n", token); err != nil {
					return err
				}
			} else {
				uiHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					http.Error(w, "dashboard unavailable (storage failed)", http.StatusServiceUnavailable)
				})
			}

			errCh := make(chan error, 3)
			serve := func(port int, handler http.Handler) {
				srv := &http.Server{
					Addr:              net.JoinHostPort(addr, strconv.Itoa(port)),
					Handler:           handler,
					ReadHeaderTimeout: 10 * time.Second,
				}
				go func() { errCh <- srv.ListenAndServe() }()
				go func() {
					<-ctx.Done()
					shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
					defer cancel()
					_ = srv.Shutdown(shutdownCtx)
				}()
			}
			serve(7777, uiHandler)
			serve(7778, gateway)
			serve(7779, llmHandler)

			remotes := sortedRemoteNames(reg)
			if _, err := fmt.Fprintf(a.stderr,
				"mcplens up: dashboard http://127.0.0.1:7777 | MCP gateway http://127.0.0.1:7778/mcp/<name> (%s) | LLM http://127.0.0.1:7779\n",
				strings.Join(remotes, ", ")); err != nil {
				return err
			}
			if len(remotes) == 0 {
				if _, err := fmt.Fprintln(a.stderr,
					"hint: no remote servers registered yet — run: mcplens setup all"); err != nil {
					return err
				}
			}
			select {
			case <-ctx.Done():
				return nil
			case err := <-errCh:
				if errors.Is(err, http.ErrServerClosed) {
					return nil
				}
				return err
			}
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&addr, "addr", "127.0.0.1", "bind address (loopback only)")
	flags.StringVar(&openaiUpstream, "openai-upstream", "https://api.openai.com", "OpenAI-compatible upstream")
	flags.StringVar(&anthropicUpstream, "anthropic-upstream", "https://api.anthropic.com", "Anthropic upstream")
	flags.BoolVar(&permanent, "permanent", false,
		"serve only; do not run setup or restore configs on exit")
	flags.BoolVar(&excludeLLM, "exclude-llm", false, "do not route model providers through the LLM proxy")
	flags.BoolVar(&excludeWrap, "exclude-wrap", false, "do not wrap local MCP servers")
	flags.BoolVar(&excludeRemote, "exclude-remote", false, "do not route remote MCP servers via the gateway")
	return cmd
}

// applySetupAll rewrites all client configs and returns a restore func.
func (a *app) applySetupAll(excludeLLM, excludeWrap, excludeRemote bool) (func(), error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cwd, _ := os.Getwd()
	reg, err := setup.LoadRegistry(a.cfg.ConfigDir)
	if err != nil {
		return nil, err
	}
	reg.ExcludeLLM, reg.ExcludeWrap, reg.ExcludeRemote = excludeLLM, excludeWrap, excludeRemote
	for _, c := range setup.Clients() {
		results, err := setup.Apply(c, home, cwd, reg, false)
		if err != nil {
			return nil, err
		}
		for _, res := range results {
			for _, ch := range res.Changes {
				if _, err := fmt.Fprintf(a.stderr, "setup %s: %s %s\n", res.Client, ch.Kind, ch.Server); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := reg.Save(); err != nil {
		return nil, err
	}
	return func() {
		for _, c := range setup.Clients() {
			restored, err := setup.Undo(c, home, cwd)
			if err != nil {
				a.logger.Warn("restore config failed", "client", c.Name, "error", err)
				continue
			}
			for _, path := range restored {
				_, _ = fmt.Fprintf(a.stderr, "restored %s\n", path)
			}
		}
	}, nil
}

// newInitCmd is `mcplens init` = setup all (plan name for onboarding).
func newInitCmd(ctx context.Context, a *app) *cobra.Command {
	cmd := newSetupCmd(ctx, a)
	cmd.Use = "init"
	cmd.Short = "Detect MCP clients and wire them through mcplens (setup all)"
	cmd.Long = "init detects OpenCode, Claude Code, Claude Desktop, Cursor, VS Code,\nCodex and Copilot configs, shows the changes, backs up, and rewrites.\ninit --undo restores originals; --dry-run previews."
	return cmd
}
