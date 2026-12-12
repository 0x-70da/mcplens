package testutil_test

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/0x-70da/mcplens/internal/testutil"
)

func TestMain(m *testing.M) {
	if testutil.IsFakeMCPProcess() {
		os.Exit(testutil.RunFakeMCPFromEnv())
	}
	goleak.VerifyTestMain(m)
}

// startFake spawns the fake server and returns its stdin writer and a
// decoder for its stdout.
func startFake(t *testing.T, opts testutil.FakeMCPOptions) (io.Writer, *json.Decoder) {
	t.Helper()
	cmd := testutil.Command(t, opts)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	})
	return stdin, json.NewDecoder(bufio.NewReader(stdout))
}

type response struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func send(t *testing.T, w io.Writer, msg string) {
	t.Helper()
	if _, err := io.WriteString(w, msg+"\n"); err != nil {
		t.Fatal(err)
	}
}

func recv(t *testing.T, dec *json.Decoder) response {
	t.Helper()
	var resp response
	if err := dec.Decode(&resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestFakeMCPInitializeAndTools(t *testing.T) {
	t.Parallel()
	stdin, dec := startFake(t, testutil.FakeMCPOptions{ServerName: "test-server"})

	send(t, stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`)
	resp := recv(t, dec)
	if string(resp.ID) != "1" {
		t.Errorf("id = %s, want 1", resp.ID)
	}
	if !strings.Contains(string(resp.Result), `"protocolVersion":"2025-06-18"`) {
		t.Errorf("result does not echo protocol version: %s", resp.Result)
	}
	if !strings.Contains(string(resp.Result), `"name":"test-server"`) {
		t.Errorf("result missing server name: %s", resp.Result)
	}

	send(t, stdin, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(t, stdin, `{"jsonrpc":"2.0","id":"abc","method":"tools/list"}`)
	resp = recv(t, dec)
	if string(resp.ID) != `"abc"` {
		t.Errorf("string id = %s, want \"abc\"", resp.ID)
	}
	if !strings.Contains(string(resp.Result), `"name":"echo"`) {
		t.Errorf("tools/list missing echo tool: %s", resp.Result)
	}

	send(t, stdin, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`)
	resp = recv(t, dec)
	if resp.Error != nil {
		t.Fatalf("tools/call error: %+v", resp.Error)
	}
	if !strings.Contains(string(resp.Result), "hi") {
		t.Errorf("echo result missing argument: %s", resp.Result)
	}

	send(t, stdin, `{"jsonrpc":"2.0","id":3,"method":"no/such"}`)
	resp = recv(t, dec)
	if resp.Error == nil || resp.Error.Code != -32601 {
		t.Errorf("unknown method error = %+v, want code -32601", resp.Error)
	}
}

func TestFakeMCPErrorMode(t *testing.T) {
	t.Parallel()
	stdin, dec := startFake(t, testutil.FakeMCPOptions{Error: true})
	send(t, stdin, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{}}}`)
	resp := recv(t, dec)
	if resp.Error == nil {
		t.Fatal("expected JSON-RPC error in error mode")
	}
}

func TestFakeMCPLargeOutput(t *testing.T) {
	t.Parallel()
	const size = 1 << 20
	stdin, dec := startFake(t, testutil.FakeMCPOptions{LargeBytes: size})
	send(t, stdin, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{}}}`)
	resp := recv(t, dec)
	if len(resp.Result) < size {
		t.Errorf("result size = %d, want at least %d", len(resp.Result), size)
	}
}

func TestFakeMCPLatency(t *testing.T) {
	t.Parallel()
	stdin, dec := startFake(t, testutil.FakeMCPOptions{Latency: 50 * time.Millisecond})
	start := time.Now()
	send(t, stdin, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	_ = recv(t, dec)
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Errorf("ping returned after %v, want >= 50ms latency", elapsed)
	}
}
