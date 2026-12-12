// Package httpx holds shared machinery for the HTTP proxies (remote MCP
// and LLM): a streaming reverse proxy that tees bodies into capture
// without buffering whole streams, and never persists auth headers.
package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/0x-70da/mcplens/internal/capture"
)

// MaxCaptureBytes caps a captured payload; forwarding is never capped.
const MaxCaptureBytes = 10 << 20

// Recorder submits captured events to the pipeline.
type Recorder struct {
	Pipeline   *capture.Pipeline
	SessionID  string
	ServerName string
}

// Submit queues one event; never blocks forwarding.
func (r *Recorder) Submit(ev capture.Event) {
	if r == nil || r.Pipeline == nil {
		return
	}
	if ev.SessionID == "" {
		ev.SessionID = r.SessionID
	}
	if ev.ServerName == "" {
		ev.ServerName = r.ServerName
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	r.Pipeline.Submit(ev)
}

// Transport is the upstream transport: dial and response-header timeouts,
// but no total timeout so long SSE streams stay alive.
func Transport() *http.Transport {
	return &http.Transport{
		DialContext: (&net.Dialer{
			Timeout: 10 * time.Second,
		}).DialContext,
		ResponseHeaderTimeout: 60 * time.Second,
		ForceAttemptHTTP2:     true,
	}
}

// Proxy is a streaming reverse proxy to one upstream origin. Hooks observe
// request/response bodies incrementally; they must not block.
type Proxy struct {
	Upstream *url.URL
	// OnRequest is called with the full request body (capped read; the
	// forwarded body is always complete) before forwarding.
	OnRequest func(r *http.Request, body []byte) context.Context
	// OnResponseChunk observes each response chunk as it streams.
	OnResponseChunk func(ctx context.Context, chunk []byte)
	// OnResponseDone is called once with status and the assembled
	// (capped) response body when the stream ends.
	OnResponseDone func(ctx context.Context, status int, header http.Header, body []byte, truncated bool)
	// ErrorBody renders the 502 body when the upstream is unreachable.
	ErrorBody func(err error) []byte

	reverse *httputil.ReverseProxy
	once    sync.Once
}

func (p *Proxy) handler() http.Handler {
	p.once.Do(func() {
		p.reverse = &httputil.ReverseProxy{
			FlushInterval: -1, // flush every write: SSE streams live
			Transport:     Transport(),
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(p.Upstream)
				// Preserve the incoming path/query joined onto the
				// upstream base path.
				pr.Out.URL.Path = joinPath(p.Upstream.Path, pr.In.URL.Path)
				pr.Out.URL.RawQuery = pr.In.URL.RawQuery
				pr.Out.Host = p.Upstream.Host
			},
			ModifyResponse: func(resp *http.Response) error {
				if p.OnResponseChunk == nil && p.OnResponseDone == nil {
					return nil
				}
				ctx := resp.Request.Context()
				resp.Body = &teeBody{
					body: resp.Body,
					onChunk: func(chunk []byte) {
						if p.OnResponseChunk != nil {
							p.OnResponseChunk(ctx, chunk)
						}
					},
					onDone: func(body []byte, truncated bool) {
						if p.OnResponseDone != nil {
							p.OnResponseDone(ctx, resp.StatusCode, resp.Header, body, truncated)
						}
					},
				}
				return nil
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				body := []byte(`{"error":"upstream unreachable"}`)
				if p.ErrorBody != nil {
					body = p.ErrorBody(err)
				}
				if p.OnResponseDone != nil {
					p.OnResponseDone(r.Context(), http.StatusBadGateway, w.Header(), body, false) //nolint:contextcheck // request context is the exchange context
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write(body)
			},
		}
	})
	return p.reverse
}

// ServeHTTP captures the request body, then streams the exchange.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p.OnRequest != nil && r.Body != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, MaxCaptureBytes+1))
		if err == nil {
			// Reattach the complete body for forwarding. Requests over
			// the capture cap are read fully here; MCP/LLM requests are
			// JSON payloads, and forwarding correctness beats streaming
			// the request side.
			if int64(len(body)) > MaxCaptureBytes {
				rest, _ := io.ReadAll(r.Body)
				body = append(body, rest...)
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
			if ctx := p.OnRequest(r, body); ctx != nil {
				r = r.WithContext(ctx) //nolint:contextcheck // ctx derives from r.Context() in OnRequest hooks
			}
		}
	}
	p.handler().ServeHTTP(w, r) //nolint:contextcheck // context travels in the request
}

func joinPath(base, req string) string {
	if base == "" || base == "/" {
		return req
	}
	if req == "" || req == "/" {
		return base
	}
	return strings.TrimSuffix(base, "/") + "/" + strings.TrimPrefix(req, "/")
}

// teeBody forwards bytes untouched while assembling a capped copy.
type teeBody struct {
	body      io.ReadCloser
	onChunk   func([]byte)
	onDone    func([]byte, bool)
	buf       bytes.Buffer
	truncated bool
	done      bool
}

func (t *teeBody) Read(p []byte) (int, error) {
	n, err := t.body.Read(p)
	if n > 0 {
		chunk := p[:n]
		if t.onChunk != nil {
			t.onChunk(chunk)
		}
		if t.buf.Len() < MaxCaptureBytes {
			room := MaxCaptureBytes - t.buf.Len()
			if n > room {
				t.buf.Write(chunk[:room])
				t.truncated = true
			} else {
				t.buf.Write(chunk)
			}
		} else {
			t.truncated = true
		}
	}
	if err != nil && !t.done {
		t.done = true
		if t.onDone != nil {
			t.onDone(t.buf.Bytes(), t.truncated)
		}
	}
	return n, err
}

func (t *teeBody) Close() error {
	if !t.done {
		t.done = true
		if t.onDone != nil {
			t.onDone(t.buf.Bytes(), t.truncated)
		}
	}
	return t.body.Close()
}

// PayloadOrString returns body as raw JSON when valid, else a JSON string.
func PayloadOrString(body []byte) json.RawMessage {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return json.RawMessage(`null`)
	}
	if json.Valid(trimmed) {
		return json.RawMessage(trimmed)
	}
	encoded, _ := json.Marshal(string(body))
	return encoded
}

// IsSSE reports whether the response is a server-sent event stream.
func IsSSE(header http.Header) bool {
	return strings.Contains(header.Get("Content-Type"), "text/event-stream")
}

// SSEData extracts data: payloads from an assembled SSE body.
func SSEData(body []byte) [][]byte {
	var out [][]byte
	for line := range strings.SplitSeq(string(body), "\n") {
		line = strings.TrimRight(line, "\r")
		if data, ok := strings.CutPrefix(line, "data:"); ok {
			data = strings.TrimSpace(data)
			if data != "" && data != "[DONE]" {
				out = append(out, []byte(data))
			}
		}
	}
	return out
}
