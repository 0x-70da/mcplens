package llm_test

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
	"github.com/0x-70da/mcplens/internal/proxy/llm"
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

func setup(t *testing.T, openai, anthropic http.Handler) (*httptest.Server, *memSink) {
	t.Helper()
	oa := httptest.NewServer(openai)
	t.Cleanup(oa.Close)
	an := httptest.NewServer(anthropic)
	t.Cleanup(an.Close)
	oaURL, _ := url.Parse(oa.URL)
	anURL, _ := url.Parse(an.URL)
	sink := &memSink{}
	pipeline := capture.NewPipeline(64, sink, nil)
	t.Cleanup(pipeline.Close)
	proxy := httptest.NewServer(llm.New(llm.Options{
		OpenAIUpstream: oaURL, AnthropicUpstream: anURL,
		SessionID: "sess", Pipeline: pipeline,
	}))
	t.Cleanup(proxy.Close)
	return proxy, sink
}

func TestOpenAIStreamingUsageAndAuthNotStored(t *testing.T) {
	var gotAuth string
	proxy, sink := setup(t,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			_, _ = fmt.Fprint(w, "data: {\"model\":\"gpt-x\",\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
			flusher.Flush()
			_, _ = fmt.Fprint(w, "data: {\"model\":\"gpt-x\",\"choices\":[{\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			flusher.Flush()
		}),
		http.NotFoundHandler())
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, proxy.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-x","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer secret-token-value")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), "[DONE]") {
		t.Errorf("body = %s", body)
	}
	if gotAuth != "Bearer secret-token-value" {
		t.Errorf("auth not forwarded: %q", gotAuth)
	}
	evs := waitEvents(t, sink, 2)
	if evs[0].Provider != "openai" || evs[0].Model != "gpt-x" {
		t.Errorf("request event = %+v", evs[0])
	}
	if evs[1].Model != "gpt-x" || !strings.Contains(string(evs[1].Usage), `"total_tokens":15`) {
		t.Errorf("response event = %+v usage=%s", evs[1], evs[1].Usage)
	}
	for _, ev := range evs {
		if strings.Contains(string(ev.Payload), "secret-token-value") {
			t.Error("auth token leaked into captured payload")
		}
	}
}

func TestAnthropicNonStreaming(t *testing.T) {
	proxy, sink := setup(t,
		http.NotFoundHandler(),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/messages" {
				t.Errorf("path = %s", r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"id":"msg_1","model":"claude-x","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":12,"output_tokens":3}}`)
		}))
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, proxy.URL+"/v1/messages",
		strings.NewReader(`{"model":"claude-x","max_tokens":100,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("x-api-key", "sk-ant-secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	evs := waitEvents(t, sink, 2)
	if evs[1].Provider != "anthropic" || evs[1].Model != "claude-x" ||
		!strings.Contains(string(evs[1].Usage), `"input_tokens":12`) {
		t.Errorf("events = %+v", evs)
	}
	for _, ev := range evs {
		if strings.Contains(string(ev.Payload), "sk-ant-secret") {
			t.Error("api key leaked into captured payload")
		}
	}
}

func TestAnthropicStreamingUsageMerge(t *testing.T) {
	proxy, sink := setup(t,
		http.NotFoundHandler(),
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-x\",\"usage\":{\"input_tokens\":12,\"output_tokens\":1}}}\n\n")
			_, _ = fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":9}}\n\n")
		}))
	resp, err := postJSON(t, proxy.URL+"/v1/messages", `{"model":"claude-x","stream":true,"max_tokens":100,"messages":[]}`)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	evs := waitEvents(t, sink, 2)
	usage := string(evs[1].Usage)
	if !strings.Contains(usage, `"input_tokens":12`) || !strings.Contains(usage, `"output_tokens":9`) {
		t.Errorf("merged usage = %s", usage)
	}
	if !strings.Contains(string(evs[1].Payload), `"stop_reason":"end_turn"`) {
		t.Errorf("payload = %s", evs[1].Payload)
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
