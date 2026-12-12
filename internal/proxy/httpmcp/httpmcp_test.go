package httpmcp_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0x-70da/mcplens/internal/capture"
	"github.com/0x-70da/mcplens/internal/proxy/httpmcp"
	"github.com/0x-70da/mcplens/internal/store"
)

type memSink struct {
	mu     sync.Mutex
	events []capture.Event
}

func (m *memSink) Write(ev capture.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, ev)
	return nil
}
func (m *memSink) Close() error { return nil }
func (m *memSink) all() []capture.Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]capture.Event(nil), m.events...)
}

func setup(t *testing.T, upstream http.Handler) (*httptest.Server, *memSink) {
	t.Helper()
	up := httptest.NewServer(upstream)
	t.Cleanup(up.Close)
	upURL, _ := url.Parse(up.URL + "/mcp")
	sink := &memSink{}
	pipeline := capture.NewPipeline(64, sink, nil)
	t.Cleanup(pipeline.Close)
	st, err := store.Open(context.Background(), t.TempDir()+"/test.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	proxy := httptest.NewServer(httpmcp.New(httpmcp.Options{
		Upstream: upURL, Name: "remote", Store: st, Pipeline: pipeline,
	}))
	t.Cleanup(proxy.Close)
	return proxy, sink
}

func waitEvents(t *testing.T, sink *memSink, n int) []capture.Event {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if evs := sink.all(); len(evs) >= n {
			return evs
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("got %d events, want %d", len(sink.all()), n)
	return nil
}

func TestProxyJSONAndSession(t *testing.T) {
	proxy, sink := setup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" {
			t.Errorf("upstream path = %s", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"initialize"`) {
			t.Errorf("upstream body = %s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "sess-123")
		_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18"}}`)
	}))
	resp, err := postJSON(t, proxy.URL+"/", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if got := resp.Header.Get("Mcp-Session-Id"); got != "sess-123" {
		t.Errorf("Mcp-Session-Id = %q", got)
	}
	evs := waitEvents(t, sink, 2)
	if evs[0].Method != "initialize" || evs[1].StatusCode != http.StatusOK {
		t.Errorf("events = %+v", evs)
	}
	if evs[0].SessionID == "" || evs[0].SessionID != evs[1].SessionID {
		t.Errorf("session ids differ: %+v", evs)
	}
}

func TestProxySSEStream(t *testing.T) {
	proxy, sink := setup(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progress\":1}}\n\n")
		flusher.Flush()
		_, _ = fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{}}\n\n")
		flusher.Flush()
	}))
	resp, err := postJSON(t, proxy.URL+"/", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"x"}}`)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), "notifications/progress") {
		t.Errorf("streamed body = %s", body)
	}
	evs := waitEvents(t, sink, 3)
	if evs[1].Method != "notifications/progress" {
		t.Errorf("events = %+v", evs)
	}
}

func TestProxyUpstreamDown(t *testing.T) {
	sink := &memSink{}
	pipeline := capture.NewPipeline(64, sink, nil)
	defer pipeline.Close()
	upURL, _ := url.Parse("http://127.0.0.1:1/mcp")
	proxy := httptest.NewServer(httpmcp.New(httpmcp.Options{
		Upstream: upURL, Name: "down", Pipeline: pipeline,
	}))
	defer proxy.Close()
	resp, err := postJSON(t, proxy.URL+"/", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", resp.StatusCode)
	}
	evs := waitEvents(t, sink, 2)
	if evs[1].StatusCode != http.StatusBadGateway {
		t.Errorf("events = %+v", evs)
	}
}

func postJSON(t *testing.T, url, body string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return http.DefaultClient.Do(req)
}
