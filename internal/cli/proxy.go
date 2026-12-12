package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/spf13/cobra"

	"github.com/0x-70da/mcplens/internal/capture"
	"github.com/0x-70da/mcplens/internal/proxy/httpmcp"
	"github.com/0x-70da/mcplens/internal/proxy/llm"
	"github.com/0x-70da/mcplens/internal/store"
)

// capturePipeline opens the store and batch pipeline shared by proxy/llm.
// Storage failure disables capture, never the proxy itself.
func (a *app) capturePipeline(ctx context.Context) (*store.Store, *capture.Pipeline, func()) {
	st, err := a.openStore(ctx)
	if err != nil {
		a.logger.Warn("capture disabled", "error", err)
		return nil, nil, func() {}
	}
	var warnOnce bool
	pipeline := capture.NewPipeline(1024, store.NewBatchSink(ctx, st, func(err error) {
		if !warnOnce {
			warnOnce = true
			a.logger.Warn("capture write failed", "error", err)
		}
	}), nil)
	return st, pipeline, func() {
		pipeline.Close()
		_ = st.Close()
	}
}

func serveHTTP(ctx context.Context, addr string, handler http.Handler) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

func checkLoopback(addr string) error {
	ip := net.ParseIP(addr)
	if addr != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("non-loopback --addr is not supported for proxy/llm yet (captured traffic is private)")
	}
	return nil
}

func newProxyCmd(ctx context.Context, a *app) *cobra.Command {
	var (
		upstream string
		name     string
		port     int
		addr     string
	)
	cmd := &cobra.Command{
		Use:   "proxy --upstream https://mcp.example.com/mcp [--port 7778]",
		Short: "Proxy a remote MCP server (Streamable HTTP/SSE) and record it",
		Long: `proxy forwards Streamable HTTP MCP traffic to one remote server and
records every JSON-RPC message. Point your MCP client at
http://127.0.0.1:7778 instead of the remote URL. Run one process per
remote server (different --port each).`,
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if upstream == "" {
				return errors.New("--upstream is required")
			}
			up, err := url.Parse(upstream)
			if err != nil || up.Scheme == "" || up.Host == "" {
				return fmt.Errorf("invalid --upstream %q", upstream)
			}
			if err := checkLoopback(addr); err != nil {
				return err
			}
			if name == "" {
				name = up.Host
			}
			st, pipeline, closeCapture := a.capturePipeline(ctx)
			defer closeCapture()
			handler := httpmcp.New(httpmcp.Options{
				Upstream: up, Name: name, Store: st, Pipeline: pipeline, Logger: a.logger,
			})
			listen := net.JoinHostPort(addr, strconv.Itoa(port))
			if _, err := fmt.Fprintf(a.stderr,
				"mcplens proxy: http://%s -> %s (server name %q)\n", listen, upstream, name); err != nil {
				return err
			}
			return serveHTTP(ctx, listen, handler)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&upstream, "upstream", "", "remote MCP server URL (required)")
	flags.StringVar(&name, "name", "", "server name recorded in events (default: upstream host)")
	flags.IntVar(&port, "port", 7778, "listen port")
	flags.StringVar(&addr, "addr", "127.0.0.1", "bind address (loopback only)")
	return cmd
}

func newLLMCmd(ctx context.Context, a *app) *cobra.Command {
	var (
		port              int
		addr              string
		openaiUpstream    string
		anthropicUpstream string
	)
	cmd := &cobra.Command{
		Use:   "llm [--port 7779]",
		Short: "Proxy LLM API calls (OpenAI-compatible + Anthropic) and record them",
		Long: `llm forwards model API calls and records requests, streamed
responses, model and usage. Point your agent's base URL at
http://127.0.0.1:7779 (e.g. ANTHROPIC_BASE_URL=http://127.0.0.1:7779 or
OPENAI_BASE_URL=http://127.0.0.1:7779/v1). Auth headers are forwarded
upstream and never stored.`,
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if err := checkLoopback(addr); err != nil {
				return err
			}
			openaiURL, err := url.Parse(openaiUpstream)
			if err != nil {
				return fmt.Errorf("invalid --openai-upstream: %w", err)
			}
			anthropicURL, err := url.Parse(anthropicUpstream)
			if err != nil {
				return fmt.Errorf("invalid --anthropic-upstream: %w", err)
			}
			st, pipeline, closeCapture := a.capturePipeline(ctx)
			defer closeCapture()
			sessionID := ulid.Make().String()
			if st != nil {
				if err := st.StartSession(ctx, sessionID, "llm",
					"llm openai="+openaiUpstream+" anthropic="+anthropicUpstream,
					time.Now()); err != nil {
					a.logger.Warn("start llm session failed", "error", err)
				} else {
					defer func() { //nolint:contextcheck // session end needs a fresh context after shutdown
						endCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second) //nolint:contextcheck // ctx is cancelled at shutdown; ending the session needs a fresh one
						defer cancel()
						_ = st.EndSession(endCtx, sessionID, time.Now())
					}()
				}
			}
			handler := llm.New(llm.Options{
				OpenAIUpstream: openaiURL, AnthropicUpstream: anthropicURL,
				SessionID: sessionID, Pipeline: pipeline, Logger: a.logger,
			})
			listen := net.JoinHostPort(addr, strconv.Itoa(port))
			if _, err := fmt.Fprintf(a.stderr,
				"mcplens llm: http://%s (openai -> %s, anthropic -> %s)\n",
				listen, strings.TrimSuffix(openaiUpstream, "/"),
				strings.TrimSuffix(anthropicUpstream, "/")); err != nil {
				return err
			}
			return serveHTTP(ctx, listen, handler)
		},
	}
	flags := cmd.Flags()
	flags.IntVar(&port, "port", 7779, "listen port")
	flags.StringVar(&addr, "addr", "127.0.0.1", "bind address (loopback only)")
	flags.StringVar(&openaiUpstream, "openai-upstream", "https://api.openai.com",
		"OpenAI-compatible upstream base URL")
	flags.StringVar(&anthropicUpstream, "anthropic-upstream", "https://api.anthropic.com",
		"Anthropic upstream base URL")
	return cmd
}
