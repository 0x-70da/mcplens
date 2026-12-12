package web_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0x-70da/mcplens/internal/capture"
	"github.com/0x-70da/mcplens/internal/jsonrpc"
	"github.com/0x-70da/mcplens/internal/store"
	"github.com/0x-70da/mcplens/internal/web"
)

const testToken = "test-token-123"

func setup(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "mcplens.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.StartSession(ctx, "sess1", "fake", "fake-cmd", time.Now()); err != nil {
		t.Fatal(err)
	}
	latency := 3.5
	err = st.InsertEvents(ctx, []capture.Event{{
		SessionID: "sess1", Time: time.Now().UTC(),
		Direction: capture.ClientToServer, Kind: jsonrpc.KindRequest,
		Method: "tools/call", RPCID: json.RawMessage(`7`), LatencyMs: &latency,
		SizeBytes: 60,
		Payload:   json.RawMessage(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"<script>alert(1)</script>"}}`),
	}})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := web.New(st, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, st
}

func authedGet(t *testing.T, ts *httptest.Server, path string) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, ts.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: "mcplens_token", Value: testToken}) //nolint:gosec // test cookie
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body), resp.Header
}

func TestDashboardPages(t *testing.T) {
	ts, _ := setup(t)

	code, body, header := authedGet(t, ts, "/")
	if code != http.StatusOK || !strings.Contains(body, "tools/call") ||
		!strings.Contains(body, "Live timeline") {
		t.Fatalf("timeline code=%d body=%.200s", code, body)
	}
	if csp := header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Errorf("CSP = %q", csp)
	}
	if code, body, _ := authedGet(t, ts, "/events?q=tools"); code != 200 ||
		!strings.Contains(body, "tools/call") {
		t.Errorf("fragment code=%d", code)
	}
	if code, body, _ := authedGet(t, ts, "/events?q=nomatch"); code != 200 ||
		strings.Contains(body, "tools/call") {
		t.Errorf("search filter code=%d body=%s", code, body)
	}
	code, body, _ = authedGet(t, ts, "/events/1")
	if code != 200 || !strings.Contains(body, "Payload") {
		t.Fatalf("event detail code=%d", code)
	}
	// Untrusted payload must be escaped, never raw script.
	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Error("payload not escaped")
	}
	if code, body, _ := authedGet(t, ts, "/sessions"); code != 200 ||
		!strings.Contains(body, "sess1") {
		t.Errorf("sessions code=%d", code)
	}
	if code, body, _ := authedGet(t, ts, "/sessions/sess1"); code != 200 ||
		!strings.Contains(body, "tools/call") {
		t.Errorf("session detail code=%d", code)
	}
	if code, body, _ := authedGet(t, ts, "/stats"); code != 200 ||
		!strings.Contains(body, "tools/call") {
		t.Errorf("stats code=%d", code)
	}
	if code, _, _ := authedGet(t, ts, "/static/htmx.min.js"); code != 200 {
		t.Errorf("static code=%d", code)
	}
	if code, _, _ := authedGet(t, ts, "/events/999"); code != http.StatusNotFound {
		t.Errorf("missing event code=%d", code)
	}
}

func TestDashboardAuth(t *testing.T) {
	ts, _ := setup(t)
	// No cookie -> 401.
	resp, err := http.Get(ts.URL + "/") //nolint:noctx // test helper
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no auth code=%d", resp.StatusCode)
	}
	// Token URL sets cookie and redirects to clean URL.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err = client.Get(ts.URL + "/?token=" + testToken) //nolint:noctx // test helper
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("token redirect code=%d", resp.StatusCode)
	}
	cookies := resp.Cookies()
	if len(cookies) != 1 || cookies[0].SameSite != http.SameSiteStrictMode || !cookies[0].HttpOnly {
		t.Errorf("cookies = %+v", cookies)
	}
	// Wrong token -> 401. Bad Host (rebinding) -> 403.
	resp, err = client.Get(ts.URL + "/?token=wrong") //nolint:noctx // test helper
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong token code=%d", resp.StatusCode)
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, ts.URL+"/", nil)
	req.Host = "evil.example.com"
	req.AddCookie(&http.Cookie{Name: "mcplens_token", Value: testToken}) //nolint:gosec // test cookie
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("bad host code=%d", resp.StatusCode)
	}
}

func TestDashboardStream(t *testing.T) {
	ts, st := setup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: "mcplens_token", Value: testToken}) //nolint:gosec // test cookie
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	reader := bufio.NewReader(resp.Body)
	// Insert after connecting; the poller should push the new row.
	go func() {
		time.Sleep(400 * time.Millisecond)
		_ = st.InsertEvents(context.Background(), []capture.Event{{
			SessionID: "sess1", Time: time.Now().UTC(),
			Direction: capture.ServerToClient, Kind: jsonrpc.KindResponse,
			Method: "tools/call", SizeBytes: 10,
			Payload: json.RawMessage(`{"jsonrpc":"2.0","id":7,"result":{}}`),
		}})
	}()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read stream: %v", err)
		}
		if strings.HasPrefix(line, "data:") && strings.Contains(line, "tools/call") {
			return // live row received
		}
	}
	t.Fatal("no live row received over SSE")
}
