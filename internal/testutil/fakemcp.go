// Package testutil provides test helpers, including a fake MCP server
// implemented with the test-binary re-exec pattern: a package's TestMain
// checks IsFakeMCPProcess and, when set, runs the fake server instead of
// the tests. Tests then spawn the test binary itself as the MCP server,
// so no pre-built binary is needed and it works on every OS.
package testutil

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Environment variables controlling the fake MCP server process.
const (
	EnvFakeMCP     = "MCPLENS_FAKE_MCP"
	EnvLatencyMs   = "MCPLENS_FAKE_MCP_LATENCY_MS"
	EnvError       = "MCPLENS_FAKE_MCP_ERROR"
	EnvLargeBytes  = "MCPLENS_FAKE_MCP_LARGE_BYTES"
	EnvServerName  = "MCPLENS_FAKE_MCP_NAME"
	defaultVersion = "2025-03-26"
)

// FakeMCPOptions controls a fake MCP server child process.
type FakeMCPOptions struct {
	// Latency is slept before every response.
	Latency time.Duration
	// Error makes tools/call return a JSON-RPC error.
	Error bool
	// LargeBytes makes tools/call return a text payload of this size.
	LargeBytes int
	// ServerName is reported in the initialize result.
	ServerName string
}

// IsFakeMCPProcess reports whether this process was re-executed as the
// fake MCP server. Call it first in TestMain:
//
//	func TestMain(m *testing.M) {
//		if testutil.IsFakeMCPProcess() {
//			os.Exit(testutil.RunFakeMCPFromEnv())
//		}
//		os.Exit(m.Run())
//	}
func IsFakeMCPProcess() bool {
	return os.Getenv(EnvFakeMCP) == "1"
}

// RunFakeMCPFromEnv runs the fake server on stdin/stdout using options
// from the environment and returns a process exit code.
func RunFakeMCPFromEnv() int {
	opts := FakeMCPOptions{ServerName: os.Getenv(EnvServerName)}
	if v := os.Getenv(EnvLatencyMs); v != "" {
		if ms, err := strconv.Atoi(v); err == nil {
			opts.Latency = time.Duration(ms) * time.Millisecond
		}
	}
	opts.Error = os.Getenv(EnvError) == "1"
	if v := os.Getenv(EnvLargeBytes); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			opts.LargeBytes = n
		}
	}
	if err := RunFakeMCPServer(context.Background(), os.Stdin, os.Stdout, opts); err != nil {
		fmt.Fprintf(os.Stderr, "fake mcp server: %v\n", err)
		return 1
	}
	return 0
}

// Command returns a command that re-executes the current test binary as a
// fake MCP server. The caller starts it and owns its stdin/stdout pipes.
func Command(t testing.TB, opts FakeMCPOptions) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0]) //nolint:gosec // re-exec of the test binary itself
	cmd.Env = append(os.Environ(),
		EnvFakeMCP+"=1",
		EnvLatencyMs+"="+strconv.FormatInt(opts.Latency.Milliseconds(), 10),
		EnvLargeBytes+"="+strconv.Itoa(opts.LargeBytes),
	)
	if opts.Error {
		cmd.Env = append(cmd.Env, EnvError+"=1")
	}
	if opts.ServerName != "" {
		cmd.Env = append(cmd.Env, EnvServerName+"="+opts.ServerName)
	}
	return cmd
}

// rpcMessage is a minimal JSON-RPC 2.0 envelope. ID is raw because it may
// be a string or a number and must be echoed back unchanged.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// RunFakeMCPServer serves newline-delimited JSON-RPC MCP messages until
// stdin closes. It implements initialize, ping, tools/list and tools/call
// (an echo tool); notifications get no response.
func RunFakeMCPServer(ctx context.Context, stdin io.Reader, stdout io.Writer, opts FakeMCPOptions) error {
	if opts.ServerName == "" {
		opts.ServerName = "fake-mcp"
	}
	reader := bufio.NewReader(stdin)
	encoder := json.NewEncoder(stdout)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if herr := handleLine(ctx, encoder, line, opts); herr != nil {
				return herr
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("read message: %w", err)
		}
	}
}

func handleLine(ctx context.Context, encoder *json.Encoder, line []byte, opts FakeMCPOptions) error {
	line = []byte(strings.TrimSpace(string(line)))
	if len(line) == 0 {
		return nil
	}
	var msg rpcMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		return encoder.Encode(rpcMessage{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "parse error"},
		})
	}
	if len(msg.ID) == 0 {
		return nil // notification: no response
	}
	if opts.Latency > 0 {
		select {
		case <-time.After(opts.Latency):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	resp := rpcMessage{JSONRPC: "2.0", ID: msg.ID}
	switch msg.Method {
	case "initialize":
		resp.Result = initializeResult(msg.Params, opts)
	case "ping":
		resp.Result = map[string]any{}
	case "tools/list":
		resp.Result = toolsListResult()
	case "tools/call":
		if opts.Error {
			resp.Error = &rpcError{Code: -32000, Message: "fake tool error"}
		} else {
			resp.Result = toolsCallResult(msg.Params, opts)
		}
	default:
		resp.Error = &rpcError{Code: -32601, Message: "method not found: " + msg.Method}
	}
	return encoder.Encode(resp)
}

func initializeResult(params json.RawMessage, opts FakeMCPOptions) map[string]any {
	version := defaultVersion
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(params, &p); err == nil && p.ProtocolVersion != "" {
		version = p.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": opts.ServerName, "version": "0.0.0-test"},
	}
}

func toolsListResult() map[string]any {
	return map[string]any{
		"tools": []map[string]any{
			{
				"name":        "echo",
				"description": "Echoes its arguments back as text",
				"inputSchema": map[string]any{
					"type":       "object",
					"properties": map[string]any{"text": map[string]any{"type": "string"}},
				},
			},
		},
	}
}

func toolsCallResult(params json.RawMessage, opts FakeMCPOptions) map[string]any {
	text := string(params)
	if opts.LargeBytes > 0 {
		text = strings.Repeat("x", opts.LargeBytes)
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": false,
	}
}
