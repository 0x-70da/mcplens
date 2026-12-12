package capture_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/0x-70da/mcplens/internal/capture"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

type memorySink struct {
	mu     sync.Mutex
	events []capture.Event
	err    error
	block  chan struct{}
}

func (s *memorySink) Write(ev capture.Event) error {
	if s.block != nil {
		<-s.block
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	return s.err
}

func (s *memorySink) Close() error { return nil }

func (s *memorySink) snapshot() []capture.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]capture.Event(nil), s.events...)
}

func TestRecorderCorrelatesPerDirection(t *testing.T) {
	t.Parallel()
	sink := &memorySink{}
	pipeline := capture.NewPipeline(16, sink, nil)
	recorder := capture.NewRecorder("session-1", "fake", pipeline)

	// Same id in both directions must not collide.
	recorder.Record(capture.ClientToServer, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"))
	recorder.Record(capture.ServerToClient, []byte(`{"jsonrpc":"2.0","id":1,"method":"roots/list"}`+"\n"))
	recorder.Record(capture.ServerToClient, []byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`+"\n"))
	recorder.Record(capture.ClientToServer, []byte(`{"jsonrpc":"2.0","id":1,"result":{"roots":[]}}`+"\n"))
	recorder.Record(capture.ClientToServer, []byte("not json\n"))
	pipeline.Close()

	events := sink.snapshot()
	if len(events) != 5 {
		t.Fatalf("got %d events, want 5", len(events))
	}
	if events[2].Method != "tools/list" || events[2].LatencyMs == nil {
		t.Errorf("s2c response not correlated: %+v", events[2])
	}
	if events[3].Method != "roots/list" || events[3].LatencyMs == nil {
		t.Errorf("c2s response not correlated: %+v", events[3])
	}
	if events[4].Kind != "unknown" || string(events[4].Payload) != `"not json"` {
		t.Errorf("unparseable line: %+v payload=%s", events[4], events[4].Payload)
	}
	if recorder.PendingRequests() != 0 {
		t.Errorf("pending = %d, want 0", recorder.PendingRequests())
	}
	for i, ev := range events {
		if ev.ID != int64(i+1) || ev.SessionID != "session-1" || ev.ServerName != "fake" {
			t.Errorf("event %d metadata: %+v", i, ev)
		}
	}
}

func TestPipelineDropsWhenFull(t *testing.T) {
	t.Parallel()
	sink := &memorySink{block: make(chan struct{})}
	pipeline := capture.NewPipeline(1, sink, nil)
	recorder := capture.NewRecorder("s", "fake", pipeline)
	// First event occupies the writer, second fills the buffer, rest drop.
	for range 10 {
		recorder.Record(capture.ClientToServer, []byte(`{"jsonrpc":"2.0","method":"ping"}`+"\n"))
	}
	if recorder.Dropped() == 0 {
		t.Fatal("expected drops with a blocked sink and tiny buffer")
	}
	close(sink.block)
	pipeline.Close()
}

func TestPipelineReportsSinkErrors(t *testing.T) {
	t.Parallel()
	sink := &memorySink{err: errors.New("disk full")}
	errs := make(chan error, 1)
	pipeline := capture.NewPipeline(4, sink, func(err error) { errs <- err })
	pipeline.Submit(capture.Event{Time: time.Now()})
	pipeline.Close()
	select {
	case err := <-errs:
		if err == nil {
			t.Fatal("reported sink error was nil")
		}
	default:
		t.Fatal("sink error was not reported")
	}
}

func TestJSONLSink(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	sink := capture.NewJSONLSink(&buf)
	latency := 1.5
	ev := capture.Event{
		ID: 1, SessionID: "abc", Time: time.Unix(0, 0).UTC(),
		Direction: capture.ClientToServer, Kind: "request", Method: "ping",
		RPCID: json.RawMessage(`1`), ServerName: "fake", LatencyMs: &latency,
		SizeBytes: 42, Payload: json.RawMessage(`{"id":1}`),
	}
	if err := sink.Write(ev); err != nil {
		t.Fatal(err)
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(buf.String())
	var decoded map[string]any
	if err := json.Unmarshal([]byte(line), &decoded); err != nil {
		t.Fatalf("invalid JSONL: %v (%s)", err, line)
	}
	if decoded["method"] != "ping" || decoded["direction"] != "c2s" {
		t.Errorf("decoded = %v", decoded)
	}
}

func BenchmarkRecorderRecord(b *testing.B) {
	sink := &memorySink{}
	pipeline := capture.NewPipeline(8192, sink, nil)
	defer pipeline.Close()
	recorder := capture.NewRecorder("bench", "fake", pipeline)
	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hello"}}}` + "\n")
	b.ReportAllocs()
	for b.Loop() {
		recorder.Record(capture.ClientToServer, frame)
	}
}
