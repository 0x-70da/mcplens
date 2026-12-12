// Package capture defines the traffic event model and the bounded async
// pipeline that carries events from the forwarding path to a sink. The
// pipeline never blocks forwarding: when its buffer is full, events are
// dropped and counted.
package capture

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/0x-70da/mcplens/internal/jsonrpc"
)

// Direction identifies which way a message travelled.
type Direction string

// Message directions.
const (
	ClientToServer Direction = "c2s"
	ServerToClient Direction = "s2c"
)

// Opposite returns the reverse direction, used to correlate a response with
// the request that travelled the other way.
func (d Direction) Opposite() Direction {
	if d == ClientToServer {
		return ServerToClient
	}
	return ClientToServer
}

// Event is one captured message. Payload is the raw JSON message; for lines
// that are not valid JSON it is a JSON string holding the raw text.
type Event struct {
	ID         int64           `json:"id"`
	SessionID  string          `json:"session_id"`
	Time       time.Time       `json:"time"`
	Direction  Direction       `json:"direction"`
	Kind       jsonrpc.Kind    `json:"kind"`
	Method     string          `json:"method,omitempty"`
	RPCID      json.RawMessage `json:"rpc_id,omitempty"`
	ServerName string          `json:"server_name"`
	LatencyMs  *float64        `json:"latency_ms,omitempty"`
	SizeBytes  int             `json:"size_bytes"`
	Payload    json.RawMessage `json:"payload"`
	Error      json.RawMessage `json:"error,omitempty"`
	// HTTP proxy fields (proxy/llm modes); empty for stdio wrap.
	Provider   string          `json:"provider,omitempty"`
	Model      string          `json:"model,omitempty"`
	StatusCode int             `json:"status_code,omitempty"`
	Usage      json.RawMessage `json:"usage,omitempty"`
}

// Sink receives events from the pipeline's writer goroutine. Implementations
// must be safe for use from that single goroutine only.
type Sink interface {
	Write(Event) error
	Close() error
}

// Pipeline is a bounded async queue between the forwarding path and a Sink.
type Pipeline struct {
	events  chan Event
	done    chan struct{}
	dropped atomic.Int64
	onError func(error)
}

// NewPipeline starts the writer goroutine. onError (may be nil) is called
// for sink write failures; the pipeline keeps running after them.
func NewPipeline(buffer int, sink Sink, onError func(error)) *Pipeline {
	if buffer <= 0 {
		buffer = 1024
	}
	p := &Pipeline{events: make(chan Event, buffer), done: make(chan struct{}), onError: onError}
	go p.run(sink)
	return p
}

func (p *Pipeline) run(sink Sink) {
	defer close(p.done)
	for ev := range p.events {
		if err := sink.Write(ev); err != nil && p.onError != nil {
			p.onError(err)
		}
	}
	if err := sink.Close(); err != nil && p.onError != nil {
		p.onError(err)
	}
}

// Submit queues ev without blocking. It reports false (and counts a drop)
// when the buffer is full.
func (p *Pipeline) Submit(ev Event) bool {
	select {
	case p.events <- ev:
		return true
	default:
		p.dropped.Add(1)
		return false
	}
}

// Dropped returns how many events were dropped because the buffer was full.
func (p *Pipeline) Dropped() int64 { return p.dropped.Load() }

// Close flushes queued events and waits for the sink to close. Submit must
// not be called after Close.
func (p *Pipeline) Close() {
	close(p.events)
	<-p.done
}

// Correlator matches responses to earlier requests, per direction: a
// response travelling s2c answers a request that travelled c2s, and servers
// may also send requests to clients.
type Correlator struct {
	mu      sync.Mutex
	pending map[string]pendingRequest
}

type pendingRequest struct {
	at     time.Time
	method string
}

// NewCorrelator returns an empty Correlator.
func NewCorrelator() *Correlator {
	return &Correlator{pending: make(map[string]pendingRequest)}
}

// Observe registers requests and annotates responses in place with the
// matched method and latency. Unmatched responses are left unannotated.
func (c *Correlator) Observe(ev *Event) {
	if ev.RPCID == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch ev.Kind {
	case jsonrpc.KindRequest:
		key := string(ev.Direction) + "\x00" + jsonrpc.IDKey(ev.RPCID)
		c.pending[key] = pendingRequest{at: ev.Time, method: ev.Method}
	case jsonrpc.KindResponse:
		key := string(ev.Direction.Opposite()) + "\x00" + jsonrpc.IDKey(ev.RPCID)
		if req, ok := c.pending[key]; ok {
			delete(c.pending, key)
			latency := float64(ev.Time.Sub(req.at)) / float64(time.Millisecond)
			ev.LatencyMs = &latency
			if ev.Method == "" {
				ev.Method = req.method
			}
		}
	case jsonrpc.KindNotification, jsonrpc.KindUnknown:
	}
}

// Pending returns how many requests still await a response.
func (c *Correlator) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending)
}

// Recorder turns raw frames into events for one session and submits them to
// a pipeline. Record never blocks the forwarding path.
type Recorder struct {
	sessionID  string
	serverName string
	pipeline   *Pipeline
	correlator *Correlator
	seq        atomic.Int64
	now        func() time.Time
}

// NewRecorder builds a Recorder for one wrapped session.
func NewRecorder(sessionID, serverName string, pipeline *Pipeline) *Recorder {
	return &Recorder{
		sessionID:  sessionID,
		serverName: serverName,
		pipeline:   pipeline,
		correlator: NewCorrelator(),
		now:        time.Now,
	}
}

// Record captures one raw frame travelling in dir. The frame is copied, so
// the caller may reuse its buffer.
func (r *Recorder) Record(dir Direction, frame []byte) {
	ev := Event{
		ID:         r.seq.Add(1),
		SessionID:  r.sessionID,
		Time:       r.now().UTC(),
		Direction:  dir,
		ServerName: r.serverName,
		SizeBytes:  len(frame),
	}
	msg, err := jsonrpc.Parse(frame)
	ev.Kind = msg.Kind
	ev.Method = msg.Method
	ev.RPCID = msg.ID
	ev.Error = msg.Error
	if err == nil {
		trimmed := trimFrame(frame)
		payload := make(json.RawMessage, len(trimmed))
		copy(payload, trimmed)
		ev.Payload = payload
	} else {
		encoded, _ := json.Marshal(string(trimFrame(frame))) // string marshal cannot fail
		ev.Payload = encoded
	}
	r.correlator.Observe(&ev)
	r.pipeline.Submit(ev)
}

// PendingRequests returns how many requests still await a response.
func (r *Recorder) PendingRequests() int { return r.correlator.Pending() }

// Dropped returns how many events the pipeline dropped.
func (r *Recorder) Dropped() int64 { return r.pipeline.Dropped() }

func trimFrame(frame []byte) []byte {
	for len(frame) > 0 && (frame[len(frame)-1] == '\n' || frame[len(frame)-1] == '\r') {
		frame = frame[:len(frame)-1]
	}
	return frame
}
