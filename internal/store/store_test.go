package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"go.uber.org/goleak"

	"github.com/0x-70da/mcplens/internal/capture"
	"github.com/0x-70da/mcplens/internal/jsonrpc"
	"github.com/0x-70da/mcplens/internal/store"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func openTemp(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mcplens.db")
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, path
}

func sampleEvent(session string, method string) capture.Event {
	latency := 12.5
	return capture.Event{
		SessionID: session,
		Time:      time.Now().UTC(),
		Direction: capture.ClientToServer,
		Kind:      jsonrpc.KindRequest,
		Method:    method,
		RPCID:     json.RawMessage(`1`),
		LatencyMs: &latency,
		SizeBytes: 42,
		Payload:   json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"` + method + `"}`),
	}
}

func TestStoreRoundTrip(t *testing.T) {
	st, path := openTemp(t)
	ctx := context.Background()
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("db perms = %o, want 600", info.Mode().Perm())
		}
	}
	now := time.Now().UTC()
	if err := st.StartSession(ctx, "sess1", "fake", "fake-cmd", now); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertEvents(ctx, []capture.Event{
		sampleEvent("sess1", "initialize"),
		sampleEvent("sess1", "tools/list"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.EndSession(ctx, "sess1", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}

	events, err := st.ListEvents(ctx, store.EventFilter{Server: "fake", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Method != "tools/list" {
		t.Fatalf("events = %+v", events)
	}
	filtered, err := st.ListEvents(ctx, store.EventFilter{Method: "initialize"})
	if err != nil || len(filtered) != 1 {
		t.Fatalf("filtered = %+v err=%v", filtered, err)
	}
	one, err := st.GetEvent(ctx, events[1].ID)
	if err != nil || one.ServerName != "fake" || one.LatencyMs == nil {
		t.Fatalf("one = %+v err=%v", one, err)
	}
	sessions, err := st.ListSessions(ctx, 10)
	if err != nil || len(sessions) != 1 || sessions[0].EventCount != 2 || sessions[0].EndedAt == nil {
		t.Fatalf("sessions = %+v err=%v", sessions, err)
	}
	stats, err := st.Stats(ctx, time.Time{})
	if err != nil || stats.TotalCalls != 2 || stats.Samples != 2 || stats.P50Ms != 12.5 {
		t.Fatalf("stats = %+v err=%v", stats, err)
	}
	// Data survives reopen.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	events, err = reopened.ListEvents(ctx, store.EventFilter{})
	if err != nil || len(events) != 2 {
		t.Fatalf("after reopen events=%d err=%v", len(events), err)
	}
	// Purge everything.
	purged, purgedSessions, err := reopened.Purge(ctx, now.Add(time.Hour))
	if err != nil || purged != 2 || purgedSessions != 1 {
		t.Fatalf("purge = %d/%d err=%v", purged, purgedSessions, err)
	}
}

func TestConcurrentWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcplens.db")
	ctx := context.Background()
	const writers = 8
	const perWriter = 50
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for w := range writers {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			st, err := store.Open(ctx, path)
			if err != nil {
				errs <- err
				return
			}
			defer func() { _ = st.Close() }()
			session := fmt.Sprintf("sess-%d", w)
			if err := st.StartSession(ctx, session, fmt.Sprintf("server-%d", w), "cmd", time.Now()); err != nil {
				errs <- err
				return
			}
			sink := store.NewBatchSink(ctx, st, func(err error) { errs <- err })
			for range perWriter {
				if err := sink.Write(sampleEvent(session, "tools/call")); err != nil {
					errs <- err
					return
				}
			}
			if err := sink.Close(); err != nil {
				errs <- err
				return
			}
			if sink.Dropped() != 0 {
				errs <- fmt.Errorf("writer %d dropped %d", w, sink.Dropped())
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	maxID, err := st.MaxEventID(ctx)
	if err != nil || maxID != writers*perWriter {
		t.Fatalf("maxID = %d err=%v, want %d", maxID, err, writers*perWriter)
	}
	sessions, err := st.ListSessions(ctx, 100)
	if err != nil || len(sessions) != writers {
		t.Fatalf("sessions = %d err=%v", len(sessions), err)
	}
}

func TestMigrationDownUp(t *testing.T) {
	st, _ := openTemp(t)
	ctx := context.Background()
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	// Migrations are embedded via store.Open; down needs the same FS, which
	// Open already registered and cleared. Re-register from the package dir.
	goose.SetBaseFS(os.DirFS("migrations"))
	defer goose.SetBaseFS(nil)
	for {
		version, err := goose.GetDBVersionContext(ctx, st.DB())
		if err != nil || version == 0 {
			break
		}
		if err := goose.DownContext(ctx, st.DB(), "."); err != nil {
			t.Fatalf("down: %v", err)
		}
	}
	if _, err := st.ListSessions(ctx, 1); err == nil {
		t.Fatal("sessions table should be gone after down")
	}
	if err := goose.UpContext(ctx, st.DB(), "."); err != nil {
		t.Fatalf("up: %v", err)
	}
	if _, err := st.ListSessions(ctx, 1); err != nil {
		t.Fatalf("after up: %v", err)
	}
}
