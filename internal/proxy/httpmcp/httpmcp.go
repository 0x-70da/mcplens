// Package httpmcp is the remote MCP reverse proxy: Streamable HTTP
// (POST JSON or SSE response, GET SSE stream) forwarded byte-faithfully,
// with every JSON-RPC message captured. Unknown fields and methods are
// never rejected, so newer protocol revisions pass through.
package httpmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/0x-70da/mcplens/internal/capture"
	"github.com/0x-70da/mcplens/internal/jsonrpc"
	"github.com/0x-70da/mcplens/internal/proxy/httpx"
	"github.com/0x-70da/mcplens/internal/store"
)

// Options configures the proxy.
type Options struct {
	Upstream     *url.URL
	Name         string
	Store        *store.Store
	Pipeline     *capture.Pipeline
	Logger       *slog.Logger
	OnNewSession func(sessionID string)
}

type ctxKey struct{}

type exchange struct {
	sessionID string
	started   time.Time
	requests  []jsonrpc.Message
}

// Server is the remote MCP proxy handler.
type Server struct {
	opts     Options
	proxy    *httpx.Proxy
	mu       sync.Mutex
	sessions map[string]string // Mcp-Session-Id -> mcplens session id
	fallback string
}

// New creates the proxy handler.
func New(opts Options) *Server {
	s := &Server{opts: opts, sessions: map[string]string{}}
	s.proxy = &httpx.Proxy{
		Upstream: opts.Upstream,
		OnRequest: func(r *http.Request, body []byte) context.Context {
			ex := &exchange{started: time.Now()}
			ex.sessionID = s.sessionFor(r.Header.Get("Mcp-Session-Id"))
			if r.Method == http.MethodPost {
				for _, raw := range splitMessages(body) {
					msg, _ := jsonrpc.Parse(raw)
					ex.requests = append(ex.requests, msg)
					s.record(ex.sessionID, capture.ClientToServer, msg, raw, 0, nil)
				}
			}
			return context.WithValue(r.Context(), ctxKey{}, ex)
		},
		OnResponseDone: func(ctx context.Context, status int, header http.Header, body []byte, _ bool) {
			ex, _ := ctx.Value(ctxKey{}).(*exchange)
			if ex == nil {
				return
			}
			// A newly assigned Mcp-Session-Id binds future requests to
			// this session.
			if assigned := header.Get("Mcp-Session-Id"); assigned != "" {
				s.bindSession(assigned, ex.sessionID)
			}
			latency := float64(time.Since(ex.started).Microseconds()) / 1000
			var messages [][]byte
			if httpx.IsSSE(header) {
				messages = httpx.SSEData(body)
			} else if len(body) > 0 {
				messages = splitMessages(body)
			}
			for _, raw := range messages {
				msg, _ := jsonrpc.Parse(raw)
				s.record(ex.sessionID, capture.ServerToClient, msg, raw, status, &latency)
			}
			if len(messages) == 0 && status >= 400 {
				s.recordRaw(ex.sessionID, capture.ServerToClient, status, body, &latency)
			}
		},
		ErrorBody: func(err error) []byte {
			return []byte(fmt.Sprintf(
				`{"jsonrpc":"2.0","id":null,"error":{"code":-32000,"message":"mcplens: upstream unreachable: %s"}}`,
				strings.ReplaceAll(err.Error(), `"`, `'`)))
		},
	}
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.proxy.ServeHTTP(w, r)
}

// sessionFor returns the mcplens session for an MCP session id, creating
// and registering it in the store on first sight.
func (s *Server) sessionFor(mcpSessionID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mcpSessionID != "" {
		if id, ok := s.sessions[mcpSessionID]; ok {
			return id
		}
	} else if s.fallback != "" {
		return s.fallback
	}
	id := ulid.Make().String()
	if mcpSessionID != "" {
		s.sessions[mcpSessionID] = id
	} else {
		s.fallback = id
	}
	if s.opts.Store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.opts.Store.StartSession(ctx, id, s.opts.Name,
			"proxy "+s.opts.Upstream.String(), time.Now()); err != nil && s.opts.Logger != nil {
			s.opts.Logger.Warn("start proxy session failed", "error", err)
		}
	}
	if s.opts.OnNewSession != nil {
		s.opts.OnNewSession(id)
	}
	return id
}

func (s *Server) bindSession(mcpSessionID, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[mcpSessionID] = id
	if s.fallback == id {
		s.fallback = ""
	}
}

func (s *Server) record(sessionID string, dir capture.Direction, msg jsonrpc.Message, raw []byte, status int, latency *float64) {
	rec := &httpx.Recorder{Pipeline: s.opts.Pipeline, SessionID: sessionID, ServerName: s.opts.Name}
	ev := capture.Event{
		Direction: dir, Kind: msg.Kind, Method: msg.Method,
		RPCID: msg.ID, SizeBytes: len(raw), Payload: httpx.PayloadOrString(raw),
		StatusCode: status, LatencyMs: latency,
	}
	if msg.Error != nil {
		ev.Error = msg.Error
	}
	rec.Submit(ev)
}

func (s *Server) recordRaw(sessionID string, dir capture.Direction, status int, body []byte, latency *float64) {
	rec := &httpx.Recorder{Pipeline: s.opts.Pipeline, SessionID: sessionID, ServerName: s.opts.Name}
	rec.Submit(capture.Event{
		Direction: dir, Kind: jsonrpc.KindUnknown, SizeBytes: len(body),
		Payload: httpx.PayloadOrString(body), StatusCode: status, LatencyMs: latency,
	})
}

// splitMessages splits a JSON-RPC body into messages (single or batch).
func splitMessages(body []byte) [][]byte {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var batch []json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &batch); err == nil {
			out := make([][]byte, 0, len(batch))
			for _, raw := range batch {
				out = append(out, raw)
			}
			return out
		}
	}
	return [][]byte{[]byte(trimmed)}
}
