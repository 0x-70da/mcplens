// Package jsonrpc provides minimal JSON-RPC 2.0 envelope parsing and
// newline-delimited framing. It parses only enough to correlate and label
// messages; unknown methods, fields and protocol versions pass through.
package jsonrpc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Kind classifies a JSON-RPC message.
type Kind string

// Message kinds.
const (
	KindRequest      Kind = "request"
	KindResponse     Kind = "response"
	KindNotification Kind = "notification"
	KindUnknown      Kind = "unknown"
)

// Message is the parsed envelope of one JSON-RPC message. ID and Error keep
// their raw JSON form so string and number ids survive untouched.
type Message struct {
	Kind   Kind
	Method string
	ID     json.RawMessage
	HasID  bool
	Error  json.RawMessage
}

type envelope struct {
	Method string          `json:"method"`
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

// Parse classifies one newline-delimited message. A message with a method
// and an id is a request, with a method and no id a notification, and with
// an id plus result/error (and no method) a response.
func Parse(line []byte) (Message, error) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return Message{Kind: KindUnknown}, errors.New("empty message")
	}
	var env envelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return Message{Kind: KindUnknown}, fmt.Errorf("parse json-rpc envelope: %w", err)
	}
	msg := Message{Method: env.Method, ID: env.ID, HasID: env.ID != nil, Error: env.Error}
	switch {
	case env.Method != "" && msg.HasID:
		msg.Kind = KindRequest
	case env.Method != "":
		msg.Kind = KindNotification
	case msg.HasID && (env.Result != nil || env.Error != nil):
		msg.Kind = KindResponse
	default:
		msg.Kind = KindUnknown
	}
	return msg, nil
}

// IDKey returns a canonical map key for a raw JSON-RPC id. The raw bytes are
// used as-is, so the string "1" and the number 1 stay distinct.
func IDKey(id json.RawMessage) string {
	return string(bytes.TrimSpace(id))
}

// Reader reads newline-delimited frames of arbitrary size. Unlike
// bufio.Scanner it has no token-size limit, so multi-megabyte MCP messages
// are safe.
type Reader struct {
	r *bufio.Reader
}

// NewReader wraps r with a large-message-safe frame reader.
func NewReader(r io.Reader) *Reader {
	return &Reader{r: bufio.NewReaderSize(r, 64*1024)}
}

// ReadFrame returns the next frame exactly as read, including the trailing
// newline when present. A final frame without a newline is returned with a
// nil error; the following call returns io.EOF.
func (r *Reader) ReadFrame() ([]byte, error) {
	frame, err := r.r.ReadBytes('\n')
	if len(frame) > 0 {
		// Deliver the bytes now; surface a read error (usually EOF) on the
		// next call so a final unterminated frame is never lost.
		if err != nil && !errors.Is(err, io.EOF) {
			return frame, err
		}
		return frame, nil
	}
	return nil, err
}
