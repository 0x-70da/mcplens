package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/0x-70da/mcplens/internal/cost"
	"github.com/0x-70da/mcplens/internal/web"
)

func newUICmd(ctx context.Context, a *app) *cobra.Command {
	var (
		port      int
		addr      string
		noOpen    bool
		authToken string
	)
	cmd := &cobra.Command{
		Use:   "ui [--port 7777] [--addr 127.0.0.1] [--no-open]",
		Short: "Open the local dashboard in your browser",
		Long: `ui serves the dashboard on http://127.0.0.1:7777 and opens your
default browser at a tokenized URL (the token becomes a SameSite=Strict
cookie). Binding a non-loopback --addr requires an explicit --auth-token.`,
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return a.runUI(ctx, addr, port, noOpen, authToken)
		},
	}
	flags := cmd.Flags()
	flags.IntVar(&port, "port", 7777, "dashboard port")
	flags.StringVar(&addr, "addr", "127.0.0.1", "bind address (non-loopback requires --auth-token)")
	flags.BoolVar(&noOpen, "no-open", false, "do not open the browser")
	flags.StringVar(&authToken, "auth-token", "", "dashboard token (default: random per run)")
	return cmd
}

func (a *app) runUI(ctx context.Context, addr string, port int, noOpen bool, authToken string) error {
	ip := net.ParseIP(addr)
	loopback := addr == "localhost" || (ip != nil && ip.IsLoopback())
	if !loopback && authToken == "" {
		return errors.New("non-loopback --addr requires an explicit --auth-token")
	}
	token := authToken
	if token == "" {
		var err error
		if token, err = web.NewToken(); err != nil {
			return err
		}
	}
	st, err := a.openStore(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	srv, err := web.New(st, token, a.logger)
	if err != nil {
		return err
	}
	if pricing, err := cost.Load(a.cfg.ConfigDir); err == nil {
		srv.SetCost(pricing, a.cfg.BudgetMonthlyUSD)
	}
	listenAddr := net.JoinHostPort(addr, strconv.Itoa(port))
	url := fmt.Sprintf("http://%s/?token=%s", listenAddr, token)
	if _, err := fmt.Fprintf(a.stderr, "mcplens dashboard: %s\n", url); err != nil {
		return err
	}
	if !noOpen {
		if err := openBrowser(ctx, url); err != nil {
			a.logger.Warn("could not open browser", "error", err)
		}
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return srv.ListenAndServe(ctx, listenAddr)
}

// openBrowser opens url in the default browser, best effort.
func openBrowser(ctx context.Context, url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", url)
	case "windows":
		cmd = exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", url)
	}
	return cmd.Start()
}
