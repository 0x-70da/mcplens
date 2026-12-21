// Package llm is the LLM API proxy: point an agent's base URL at mcplens
// and model calls are forwarded with streaming pass-through while request,
// assembled response, model and usage are captured. Auth headers are
// forwarded upstream and never stored (headers are not persisted at all).
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/0x-70da/mcplens/internal/capture"
	"github.com/0x-70da/mcplens/internal/jsonrpc"
	"github.com/0x-70da/mcplens/internal/proxy/httpx"
)

// Options configures the LLM proxy.
type Options struct {
	OpenAIUpstream    *url.URL
	AnthropicUpstream *url.URL
	// ZenUpstream serves OpenCode Zen (big-pickle etc.) under /zen/.
	ZenUpstream *url.URL
	// OpenRouterUpstream serves OpenRouter under /openrouter/.
	OpenRouterUpstream *url.URL
	SessionID          string
	Pipeline           *capture.Pipeline
	Logger             *slog.Logger
}

type ctxKey struct{}

type exchange struct {
	provider string
	model    string
	path     string
	started  time.Time
}

// Server routes by path: /v1/messages to Anthropic, everything else
// (/v1/chat/completions, /v1/responses, ...) to the OpenAI-compatible
// upstream.
type Server struct {
	opts       Options
	openai     *httpx.Proxy
	anthropic  *httpx.Proxy
	zen        *httpx.Proxy
	openrouter *httpx.Proxy
}

// New creates the LLM proxy handler.
func New(opts Options) *Server {
	s := &Server{opts: opts}
	s.openai = s.makeProxy(opts.OpenAIUpstream, "openai")
	s.anthropic = s.makeProxy(opts.AnthropicUpstream, "anthropic")
	zen := opts.ZenUpstream
	if zen == nil {
		zen, _ = url.Parse("https://opencode.ai/zen")
	}
	s.zen = s.makeProxy(zen, "opencode-zen")
	or := opts.OpenRouterUpstream
	if or == nil {
		or, _ = url.Parse("https://openrouter.ai/api")
	}
	s.openrouter = s.makeProxy(or, "openrouter")
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/zen/") {
		r2 := r.Clone(r.Context())
		r2.URL.Path = strings.TrimPrefix(r.URL.Path, "/zen")
		s.zen.ServeHTTP(w, r2)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/openrouter/") {
		r2 := r.Clone(r.Context())
		r2.URL.Path = strings.TrimPrefix(r.URL.Path, "/openrouter")
		s.openrouter.ServeHTTP(w, r2)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/messages") {
		s.anthropic.ServeHTTP(w, r)
		return
	}
	s.openai.ServeHTTP(w, r)
}

func (s *Server) makeProxy(upstream *url.URL, provider string) *httpx.Proxy {
	return &httpx.Proxy{
		Upstream: upstream,
		OnRequest: func(r *http.Request, body []byte) context.Context {
			ex := &exchange{provider: provider, path: r.URL.Path, started: time.Now()}
			ex.model = extractModel(body)
			s.record(capture.Event{
				Direction: capture.ClientToServer, Kind: jsonrpc.KindRequest,
				Method: r.Method + " " + r.URL.Path, Provider: provider,
				Model: ex.model, SizeBytes: len(body),
				Payload: httpx.PayloadOrString(body),
			})
			return context.WithValue(r.Context(), ctxKey{}, ex)
		},
		OnResponseDone: func(ctx context.Context, status int, header http.Header, body []byte, truncated bool) {
			ex, _ := ctx.Value(ctxKey{}).(*exchange)
			if ex == nil {
				return
			}
			latency := float64(time.Since(ex.started).Microseconds()) / 1000
			payload, model, usage := assemble(provider, header, body)
			if model == "" {
				model = ex.model
			}
			ev := capture.Event{
				Direction: capture.ServerToClient, Kind: jsonrpc.KindResponse,
				Method: http.MethodPost + " " + ex.path, Provider: provider,
				Model: model, StatusCode: status, LatencyMs: &latency,
				SizeBytes: len(body), Payload: payload, Usage: usage,
			}
			if status >= 400 {
				ev.Error = payload
			}
			s.record(ev)
			_ = truncated // payload cap already applied to assembled body
		},
		ErrorBody: func(err error) []byte {
			msg := strings.ReplaceAll(err.Error(), `"`, `'`)
			if provider == "anthropic" {
				return []byte(fmt.Sprintf(
					`{"type":"error","error":{"type":"api_error","message":"mcplens: upstream unreachable: %s"}}`, msg))
			}
			return []byte(fmt.Sprintf(
				`{"error":{"message":"mcplens: upstream unreachable: %s","type":"api_error"}}`, msg))
		},
	}
}

func (s *Server) record(ev capture.Event) {
	rec := &httpx.Recorder{
		Pipeline: s.opts.Pipeline, SessionID: s.opts.SessionID, ServerName: "llm",
	}
	rec.Submit(ev)
}

func extractModel(body []byte) string {
	var probe struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &probe)
	return probe.Model
}

// assemble turns a (possibly streamed) response into one captured payload
// plus model/usage. Non-streamed JSON passes through as-is. Streamed SSE
// chunks are collected into a summary object holding the chunks, final
// usage and stop reason, so nothing is lost.
func assemble(provider string, header http.Header, body []byte) (payload json.RawMessage, model string, usage json.RawMessage) {
	if !httpx.IsSSE(header) {
		var probe struct {
			Model string          `json:"model"`
			Usage json.RawMessage `json:"usage"`
		}
		_ = json.Unmarshal(body, &probe)
		return httpx.PayloadOrString(body), probe.Model, probe.Usage
	}
	var chunks []json.RawMessage
	var stopReason string
	for _, data := range httpx.SSEData(body) {
		if !json.Valid(data) {
			continue
		}
		chunks = append(chunks, json.RawMessage(data))
		var probe struct {
			Model string          `json:"model"`
			Usage json.RawMessage `json:"usage"`
			// Anthropic message_start/message_delta shapes.
			Message struct {
				Model string          `json:"model"`
				Usage json.RawMessage `json:"usage"`
			} `json:"message"`
			Delta struct {
				StopReason string `json:"stop_reason"`
			} `json:"delta"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Response struct {
				Model string          `json:"model"`
				Usage json.RawMessage `json:"usage"`
			} `json:"response"`
		}
		_ = json.Unmarshal(data, &probe)
		if probe.Model != "" {
			model = probe.Model
		}
		if probe.Message.Model != "" {
			model = probe.Message.Model
		}
		if probe.Response.Model != "" {
			model = probe.Response.Model
		}
		if len(probe.Usage) > 0 {
			usage = mergeUsage(usage, probe.Usage)
		}
		if len(probe.Message.Usage) > 0 {
			usage = mergeUsage(usage, probe.Message.Usage)
		}
		if len(probe.Response.Usage) > 0 {
			usage = mergeUsage(usage, probe.Response.Usage)
		}
		if probe.Delta.StopReason != "" {
			stopReason = probe.Delta.StopReason
		}
		for _, c := range probe.Choices {
			if c.FinishReason != "" {
				stopReason = c.FinishReason
			}
		}
	}
	summary := map[string]any{
		"streamed":    true,
		"provider":    provider,
		"model":       model,
		"stop_reason": stopReason,
		"chunks":      chunks,
	}
	if usage != nil {
		summary["usage"] = usage
	}
	encoded, err := json.Marshal(summary)
	if err != nil {
		return httpx.PayloadOrString(body), model, usage
	}
	return encoded, model, usage
}

// mergeUsage overlays newer usage fields onto earlier ones (Anthropic
// streams input tokens first, output tokens in the final delta).
func mergeUsage(old, newer json.RawMessage) json.RawMessage {
	if old == nil {
		return newer
	}
	var merged map[string]json.RawMessage
	if err := json.Unmarshal(old, &merged); err != nil {
		return newer
	}
	var overlay map[string]json.RawMessage
	if err := json.Unmarshal(newer, &overlay); err != nil {
		return newer
	}
	maps.Copy(merged, overlay)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	if err := enc.Encode(merged); err != nil {
		return newer
	}
	return bytes.TrimSpace(buf.Bytes())
}
