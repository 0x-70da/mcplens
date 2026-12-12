package capture

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// JSONLSink writes one JSON event per line. It is the temporary MVP 1 sink;
// SQLite replaces it in MVP 2.
type JSONLSink struct {
	w      *bufio.Writer
	closer io.Closer
	enc    *json.Encoder
}

// NewJSONLSink writes to w. If w is an io.Closer it is closed by Close.
func NewJSONLSink(w io.Writer) *JSONLSink {
	bw := bufio.NewWriter(w)
	s := &JSONLSink{w: bw, enc: json.NewEncoder(bw)}
	if c, ok := w.(io.Closer); ok {
		s.closer = c
	}
	return s
}

// OpenJSONLSink creates path (and its parent directory) with owner-only
// permissions, because captured traffic contains private data.
func OpenJSONLSink(path string) (*JSONLSink, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create capture directory: %w", err)
	}
	// #nosec G304 -- path is the operator-configured capture output.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open capture file: %w", err)
	}
	return NewJSONLSink(f), nil
}

// Write appends one event as a JSON line.
func (s *JSONLSink) Write(ev Event) error {
	if err := s.enc.Encode(ev); err != nil {
		return fmt.Errorf("encode event: %w", err)
	}
	return nil
}

// Close flushes buffered events and closes the underlying writer.
func (s *JSONLSink) Close() error {
	if err := s.w.Flush(); err != nil {
		return fmt.Errorf("flush capture file: %w", err)
	}
	if s.closer != nil {
		if err := s.closer.Close(); err != nil {
			return fmt.Errorf("close capture file: %w", err)
		}
	}
	return nil
}
