package stdio_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/0x-70da/mcplens/internal/capture"
	"github.com/0x-70da/mcplens/internal/proxy/stdio"
	"github.com/0x-70da/mcplens/internal/testutil"
)

func TestMain(m *testing.M) {
	if testutil.IsFakeMCPProcess() {
		os.Exit(testutil.RunFakeMCPFromEnv())
	}
	goleak.VerifyTestMain(m)
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type memorySink struct {
	mu     sync.Mutex
	events []capture.Event
}

func (s *memorySink) Write(ev capture.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	return nil
}

func (s *memorySink) Close() error { return nil }

// runSession drives one wrapped fake-server session: it sends lines, reads
// wantResponses response lines, then closes stdin and waits for exit.
func runSession(t *testing.T, env []string, lines []string, wantResponses int) (int, []string, []capture.Event) {
	t.Helper()
	sink := &memorySink{}
	pipeline := capture.NewPipeline(64, sink, nil)
	recorder := capture.NewRecorder("test-session", "fake", pipeline)

	clientIn, clientInW := io.Pipe()
	clientOutR, clientOutW := io.Pipe()
	stderr := &lockedBuffer{}
	type result struct {
		code int
		err  error
	}
	done := make(chan result, 1)
	go func() {
		code, err := stdio.Run(t.Context(), stdio.Options{
			Command:         []string{os.Args[0]},
			Name:            "fake",
			Stdin:           clientIn,
			Stdout:          clientOutW,
			Stderr:          stderr,
			Recorder:        recorder,
			ShutdownTimeout: 2 * time.Second,
			Env:             append([]string{"MCPLENS_FAKE_MCP=1"}, env...),
		})
		done <- result{code, err}
	}()

	go func() {
		for _, line := range lines {
			_, _ = io.WriteString(clientInW, line+"\n")
		}
	}()

	var responses []string
	reader := bufio.NewReader(clientOutR)
	for range wantResponses {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("reading response %d: %v (stderr: %s)", len(responses), err, stderr.String())
		}
		responses = append(responses, strings.TrimSpace(line))
	}
	_ = clientInW.Close()

	var res result
	select {
	case res = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("wrapped session did not exit after stdin closed")
	}
	if res.err != nil {
		t.Fatalf("Run: %v (stderr: %s)", res.err, stderr.String())
	}
	pipeline.Close()
	sink.mu.Lock()
	defer sink.mu.Unlock()
	return res.code, responses, append([]capture.Event(nil), sink.events...)
}

func TestWrapFakeServerGolden(t *testing.T) {
	t.Parallel()
	code, responses, events := runSession(t, nil, []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":"call-1","method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`,
	}, 3)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if len(responses) != 3 || !strings.Contains(responses[0], `"protocolVersion":"2025-03-26"`) {
		t.Fatalf("responses = %v", responses)
	}

	// Golden event sequence (session/time/latency/size normalized away).
	type golden struct {
		Direction string
		Kind      string
		Method    string
		RPCID     string
		HasError  bool
	}
	want := []golden{
		{"c2s", "request", "initialize", "1", false},
		{"c2s", "notification", "notifications/initialized", "", false},
		{"c2s", "request", "tools/list", "2", false},
		{"c2s", "request", "tools/call", `"call-1"`, false},
		{"s2c", "response", "initialize", "1", false},
		{"s2c", "response", "tools/list", "2", false},
		{"s2c", "response", "tools/call", `"call-1"`, false},
	}
	// Request/response interleaving may vary; compare as multisets per kind.
	if len(events) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(events), len(want), events)
	}
	counts := map[golden]int{}
	for _, ev := range events {
		counts[golden{string(ev.Direction), string(ev.Kind), ev.Method, string(ev.RPCID), ev.Error != nil}]++
		if ev.Kind == "response" && ev.LatencyMs == nil {
			t.Errorf("response without latency: %+v", ev)
		}
		if !json.Valid(ev.Payload) {
			t.Errorf("payload not valid JSON: %s", ev.Payload)
		}
	}
	for _, w := range want {
		if counts[w] != 1 {
			t.Errorf("golden event %+v count = %d, want 1 (all: %v)", w, counts[w], counts)
		}
	}
}

func TestWrapLargePayload(t *testing.T) {
	t.Parallel()
	code, responses, events := runSession(t, []string{"MCPLENS_FAKE_MCP_LARGE_BYTES=1500000"}, []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{}}}`,
	}, 1)
	if code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	if len(responses[0]) < 1_500_000 {
		t.Fatalf("response truncated: %d bytes", len(responses[0]))
	}
	found := false
	for _, ev := range events {
		if ev.Direction == capture.ServerToClient && ev.SizeBytes > 1_500_000 {
			found = true
		}
	}
	if !found {
		t.Error("large response was not captured at full size")
	}
}

func TestWrapErrorResponseCaptured(t *testing.T) {
	t.Parallel()
	_, responses, events := runSession(t, []string{"MCPLENS_FAKE_MCP_ERROR=1"}, []string{
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"echo","arguments":{}}}`,
	}, 1)
	if !strings.Contains(responses[0], `"error"`) {
		t.Fatalf("response = %s", responses[0])
	}
	for _, ev := range events {
		if ev.Direction == capture.ServerToClient && ev.Error != nil {
			return
		}
	}
	t.Error("error response event missing Error field")
}

func TestWrapKillsSlowChildOnCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	clientIn, clientInW := io.Pipe()
	defer func() { _ = clientInW.Close() }()
	done := make(chan int, 1)
	go func() {
		code, err := stdio.Run(ctx, stdio.Options{
			Command:         []string{os.Args[0]},
			Name:            "fake",
			Stdin:           clientIn,
			Stdout:          io.Discard,
			Stderr:          io.Discard,
			ShutdownTimeout: 200 * time.Millisecond,
			Env:             []string{"MCPLENS_FAKE_MCP=1", "MCPLENS_FAKE_MCP_LATENCY_MS=60000"},
		})
		if err != nil {
			t.Errorf("Run: %v", err)
		}
		done <- code
	}()
	go func() {
		_, _ = io.WriteString(clientInW, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo"}}`+"\n")
	}()
	time.Sleep(300 * time.Millisecond)
	start := time.Now()
	cancel()
	select {
	case code := <-done:
		if code == 0 {
			t.Error("killed child should not exit 0")
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Errorf("shutdown took %v", elapsed)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func TestWrapUnknownCommand(t *testing.T) {
	t.Parallel()
	_, err := stdio.Run(t.Context(), stdio.Options{
		Command: []string{"mcplens-definitely-not-a-real-command-xyz"},
		Stdin:   strings.NewReader(""),
		Stdout:  io.Discard,
		Stderr:  io.Discard,
	})
	if err == nil {
		t.Fatal("expected error for unknown command")
	}
}

func BenchmarkWrapPingPong(b *testing.B) {
	sink := &memorySink{}
	pipeline := capture.NewPipeline(8192, sink, nil)
	defer pipeline.Close()
	recorder := capture.NewRecorder("bench", "fake", pipeline)
	clientIn, clientInW := io.Pipe()
	clientOutR, clientOutW := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = stdio.Run(context.Background(), stdio.Options{
			Command: []string{os.Args[0]},
			Name:    "fake",
			Stdin:   clientIn, Stdout: clientOutW, Stderr: io.Discard,
			Recorder: recorder,
			Env:      []string{"MCPLENS_FAKE_MCP=1"},
		})
	}()
	reader := bufio.NewReader(clientOutR)
	request := `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"
	b.ReportAllocs()
	for b.Loop() {
		if _, err := io.WriteString(clientInW, request); err != nil {
			b.Fatal(err)
		}
		if _, err := reader.ReadString('\n'); err != nil {
			b.Fatal(err)
		}
	}
	_ = clientInW.Close()
	<-done
}
