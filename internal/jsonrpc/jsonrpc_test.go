package jsonrpc_test

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/0x-70da/mcplens/internal/jsonrpc"
)

func TestParse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		line   string
		kind   jsonrpc.Kind
		method string
		hasID  bool
	}{
		{"request number id", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, jsonrpc.KindRequest, "tools/list", true},
		{"request string id", `{"jsonrpc":"2.0","id":"abc","method":"ping"}`, jsonrpc.KindRequest, "ping", true},
		{"notification", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, jsonrpc.KindNotification, "notifications/initialized", false},
		{"response result", `{"jsonrpc":"2.0","id":1,"result":{}}`, jsonrpc.KindResponse, "", true},
		{"response error", `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"no"}}`, jsonrpc.KindResponse, "", true},
		{"unknown object", `{"jsonrpc":"2.0"}`, jsonrpc.KindUnknown, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			msg, err := jsonrpc.Parse([]byte(tt.line))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if msg.Kind != tt.kind || msg.Method != tt.method || msg.HasID != tt.hasID {
				t.Errorf("got %+v, want kind=%s method=%s hasID=%v", msg, tt.kind, tt.method, tt.hasID)
			}
		})
	}
}

func TestParseInvalid(t *testing.T) {
	t.Parallel()
	for _, line := range []string{"", "  ", "not json", `{"id":`} {
		if _, err := jsonrpc.Parse([]byte(line)); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", line)
		}
	}
}

func TestIDKeyDistinguishesStringAndNumber(t *testing.T) {
	t.Parallel()
	if jsonrpc.IDKey([]byte(`"1"`)) == jsonrpc.IDKey([]byte(`1`)) {
		t.Error("string and number ids must not collide")
	}
}

func TestReaderLargeFrameAndUnterminatedTail(t *testing.T) {
	t.Parallel()
	large := strings.Repeat("x", 2<<20)
	input := large + "\n" + `{"id":1}`
	r := jsonrpc.NewReader(strings.NewReader(input))
	frame, err := r.ReadFrame()
	if err != nil || len(frame) != len(large)+1 {
		t.Fatalf("large frame: len=%d err=%v", len(frame), err)
	}
	frame, err = r.ReadFrame()
	if err != nil || string(frame) != `{"id":1}` {
		t.Fatalf("tail frame: %q err=%v", frame, err)
	}
	if _, err = r.ReadFrame(); !errors.Is(err, io.EOF) {
		t.Fatalf("final read err = %v, want EOF", err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	f.Add([]byte(`{"jsonrpc":"2.0","id":"x","result":{"tools":[]}}`))
	f.Add([]byte(`not json`))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, line []byte) {
		msg, err := jsonrpc.Parse(line)
		if err == nil && msg.Kind == "" {
			t.Fatal("successful parse must classify the message")
		}
		// Framing must never lose bytes: frames reassemble the input.
		r := jsonrpc.NewReader(strings.NewReader(string(line)))
		var got []byte
		for {
			frame, ferr := r.ReadFrame()
			got = append(got, frame...)
			if ferr != nil {
				break
			}
		}
		if string(got) != string(line) {
			t.Fatalf("frames reassembled to %q, want %q", got, line)
		}
	})
}
